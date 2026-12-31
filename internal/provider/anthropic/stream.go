package anthropic

import (
	"cmp"
	"encoding/json"
	"errors"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
	anthropic "github.com/anthropics/anthropic-sdk-go/v2"
)

// Anthropic Messages 的 SSE 事件、内容块与增量类型。
const (
	eventMessageStart      = "message_start"
	eventMessageDelta      = "message_delta"
	eventMessageStop       = "message_stop"
	eventContentBlockStart = "content_block_start"
	eventContentBlockDelta = "content_block_delta"
	eventContentBlockStop  = "content_block_stop"
	contentBlockToolUse    = "tool_use"
	deltaText              = "text_delta"
	deltaInputJSON         = "input_json_delta"
)

// complete 以内容块顺序交付完整消息，沿用流式用量和工具参数校验。
func (s *messageStream) complete(m anthropic.Message) (provider.Result, error) {
	if err := s.messageStart(anthropic.MessageStreamEventUnion{Message: m}); err != nil {
		return s.result, err
	}
	if m.StopReason == "" || !transport.SDKFieldsValid[[]struct{}](m.JSON.Content) {
		return s.result, errors.New(invalidMessageField)
	}
	for _, block := range m.Content {
		var err error
		switch block.Type {
		case "thinking":
			s.result.Reasoning += block.Thinking
		case "text":
			if block.Text != "" {
				err = s.emit(provider.Event{Text: block.Text})
			}
		case contentBlockToolUse:
			err = s.emitTool(&provider.ToolCall{ID: block.ID, Name: block.Name, Arguments: block.Input})
		}
		if err != nil {
			return s.result, err
		}
	}
	s.result.StopReason = anthropicStopReason(m.StopReason)
	return s.result, nil
}

// invalidMessageField 保留 Anthropic 流字段类型校验失败的错误文本。
const invalidMessageField = "invalid field type in Anthropic stream"

// messageStream 保存一次 Messages 流的用量、终止状态和待完成工具调用。
type messageStream struct {
	emit          func(provider.Event) error
	result        provider.Result
	uncachedInput *int                         // 保存累计的非缓存输入，缓存更新时重新计算总量。
	toolUses      map[int64]*provider.ToolCall // 按 content block 序号索引。
	stopped       bool
}

// messageEvents 将 Anthropic SSE 事件交给独立的流状态方法。
var messageEvents = map[string]func(*messageStream, anthropic.MessageStreamEventUnion) error{
	eventMessageStart:      (*messageStream).messageStart,
	eventMessageDelta:      (*messageStream).messageDelta,
	eventMessageStop:       (*messageStream).messageStop,
	eventContentBlockStart: (*messageStream).contentBlockStart,
	eventContentBlockDelta: (*messageStream).contentBlockDelta,
	eventContentBlockStop:  (*messageStream).contentBlockStop,
}

// dispatch 校验事件类型字段并调用对应的方法，未知事件被忽略。
func (s *messageStream) dispatch(event anthropic.MessageStreamEventUnion) error {
	if !transport.SDKFieldsValid[string](event.JSON.Type) {
		return errors.New(invalidMessageField)
	}

	if handle := messageEvents[event.Type]; handle != nil {
		return handle(s, event)
	}
	return nil
}

// messageStart 记录起始用量，将缓存写入和读取计入输入 token。
func (s *messageStream) messageStart(event anthropic.MessageStreamEventUnion) error {
	if !transport.SDKFieldsValid[struct{}](event.JSON.Message, event.Message.JSON.Usage) {
		return errors.New(invalidMessageField)
	}

	if !event.Message.JSON.Usage.Valid() {
		return nil
	}
	return s.updateUsage(event.Message.JSON.Usage.Raw())
}

// messageDelta 更新结束原因与累计用量。
func (s *messageStream) messageDelta(event anthropic.MessageStreamEventUnion) error {
	if !transport.SDKFieldsValid[struct{}](event.JSON.Delta, event.JSON.Usage) || !transport.SDKFieldsValid[string](event.Delta.JSON.StopReason) {
		return errors.New(invalidMessageField)
	}

	if event.Delta.StopReason != "" {
		s.result.StopReason = anthropicStopReason(event.Delta.StopReason)
	}
	if !event.JSON.Usage.Valid() {
		return nil
	}
	return s.updateUsage(event.JSON.Usage.Raw())
}

// updateUsage 按同一字段定义读取起始和增量事件。缓存计数可单独更新，推理已计入输出总量。
func (s *messageStream) updateUsage(raw string) error {
	var counts struct {
		Input   *int `json:"input_tokens"`
		Output  *int `json:"output_tokens"`
		Read    *int `json:"cache_read_input_tokens"`
		Write   *int `json:"cache_creation_input_tokens"`
		Details struct {
			Thinking *int `json:"thinking_tokens"`
		} `json:"output_tokens_details"`
	}
	if err := json.Unmarshal([]byte(raw), &counts); err != nil {
		return transport.StreamFailure(invalidMessageField, err)
	}
	s.uncachedInput = cmp.Or(counts.Input, s.uncachedInput)
	s.result.UpdateUsage(provider.Usage{
		OutputTokens: counts.Output, ReasoningTokens: counts.Details.Thinking,
		CacheReadTokens: counts.Read, CacheWriteTokens: counts.Write,
	})
	usage := s.result.Usage
	usage.InputTokens = transport.TokenTotal(s.uncachedInput, usage.CacheReadTokens, usage.CacheWriteTokens)
	return nil
}

// contentBlockStart 按块序号登记待累积参数的工具调用。
func (s *messageStream) contentBlockStart(event anthropic.MessageStreamEventUnion) error {
	if !transport.SDKFieldsValid[struct{}](event.JSON.ContentBlock) || !transport.SDKFieldsValid[string](event.ContentBlock.JSON.Type) {
		return errors.New(invalidMessageField)
	}

	if event.ContentBlock.Type == contentBlockToolUse {
		if !transport.SDKFieldsValid[int64](event.JSON.Index) || !transport.SDKFieldsValid[string](event.ContentBlock.JSON.ID, event.ContentBlock.JSON.Name) {
			return errors.New(invalidMessageField)
		}

		s.toolUses[event.Index] = &provider.ToolCall{ID: event.ContentBlock.ID, Name: event.ContentBlock.Name}
	}
	return nil
}

// contentBlockDelta 将内容增量交给文本或工具参数处理方法。
func (s *messageStream) contentBlockDelta(event anthropic.MessageStreamEventUnion) error {
	if !transport.SDKFieldsValid[struct{}](event.JSON.Delta) || !transport.SDKFieldsValid[string](event.Delta.JSON.Type) {
		return errors.New(invalidMessageField)
	}

	switch event.Delta.Type {
	case "thinking_delta":
		s.result.Reasoning += event.Delta.Thinking
	case deltaText:
		return s.textDelta(event)
	case deltaInputJSON:
		return s.inputJSONDelta(event)
	}
	return nil
}

// textDelta 校验并交付非空文本，保留回调错误。
func (s *messageStream) textDelta(event anthropic.MessageStreamEventUnion) error {
	if !transport.SDKFieldsValid[string](event.Delta.JSON.Text) {
		return errors.New(invalidMessageField)
	}

	if event.Delta.Text != "" {
		return s.emit(provider.Event{Text: event.Delta.Text})
	}
	return nil
}

// inputJSONDelta 将参数片段附到对应工具调用，缺少起始块时返回错误。
func (s *messageStream) inputJSONDelta(event anthropic.MessageStreamEventUnion) error {
	if !transport.SDKFieldsValid[int64](event.JSON.Index) || !transport.SDKFieldsValid[string](event.Delta.JSON.PartialJSON) {
		return errors.New(invalidMessageField)
	}

	call := s.toolUses[event.Index]
	if call == nil {
		return errors.New("anthropic tool input delta has no matching tool_use block")
	}
	call.Arguments = append(call.Arguments, event.Delta.PartialJSON...)
	return nil
}

// contentBlockStop 校验并交付完成的工具调用，未登记为工具调用的块直接结束。
func (s *messageStream) contentBlockStop(event anthropic.MessageStreamEventUnion) error {
	if !transport.SDKFieldsValid[int64](event.JSON.Index) {
		return errors.New(invalidMessageField)
	}

	call := s.toolUses[event.Index]
	if call == nil {
		return nil
	}
	delete(s.toolUses, event.Index)
	return s.emitTool(call)
}

// emitTool 校验完整输入对象后交付工具调用。
func (s *messageStream) emitTool(call *provider.ToolCall) error {
	if !call.Complete() {
		return errors.New("invalid tool call in Anthropic stream")
	}

	return s.emit(provider.Event{ToolCall: call})
}

// messageStop 标记流已收到结束事件。
func (s *messageStream) messageStop(anthropic.MessageStreamEventUnion) error {
	s.stopped = true
	return nil
}

// finish 核对流已结束且所有工具块都已交付，再返回用量和结束原因。
func (s *messageStream) finish() (provider.Result, error) {
	if !s.stopped {
		return s.result, errors.New("anthropic stream ended without message_stop")
	}
	if len(s.toolUses) > 0 {
		return s.result, errors.New("anthropic stream has unfinished tool_use blocks")
	}

	return s.result, nil
}
