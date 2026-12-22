package anthropic

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
	anthropic "github.com/anthropics/anthropic-sdk-go/v2"
	anthropicoption "github.com/anthropics/anthropic-sdk-go/v2/option"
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

// anthropicVersion 固定 Messages 与模型列表使用的 API 版本。
const anthropicVersion = "2023-06-01"

// AnthropicProvider 复用 Anthropic Messages 连接。
type AnthropicProvider struct {
	provider.Provider

	connection *transport.Connection
	service    anthropic.MessageService
}

// NewAnthropicProvider 构造 Messages 策略，连接无效时返回校验错误。
func NewAnthropicProvider(connection provider.Connection, httpClient *http.Client) (*AnthropicProvider, error) {
	// 1. 模型列表与非流式请求使用连接头，无密钥时省略认证头。
	headers := http.Header{"Anthropic-Version": {anthropicVersion}}
	if connection.APIKey != "" {
		headers.Set("X-Api-Key", connection.APIKey)
	}
	httpConnection, err := transport.NewConnection(connection, headers, httpClient)
	if err != nil {
		return nil, err
	}

	// 2. 流式请求由 SDK 发送，仅在有密钥时设置凭据。
	options := []anthropicoption.RequestOption{
		anthropicoption.WithoutEnvironmentDefaults(),
		anthropicoption.WithHTTPClient(httpConnection), anthropicoption.WithBaseURL(connection.BaseURL),
		anthropicoption.WithMaxRetries(0),
		anthropicoption.WithHeader("anthropic-version", anthropicVersion),
		anthropicoption.WithHeader("Accept", transport.SSE),
	}
	if connection.APIKey != "" {
		options = append(options,
			anthropicoption.WithAPIKey(connection.APIKey),
			anthropicoption.WithHeaderDel("Authorization"),
			anthropicoption.WithHeader("x-api-key", connection.APIKey),
		)
	}
	service := anthropic.NewClient(options...).Messages
	return &AnthropicProvider{connection: httpConnection, service: service}, nil
}

// Stream 按顺序交付正文和完整工具调用，汇总用量。流式响应须收到 message_stop 且工具块全部结束，非流式响应须提供结束原因。
func (c *AnthropicProvider) Stream(ctx context.Context, request provider.Request, emit func(provider.Event) error) (provider.Result, error) {
	// 1. 校验请求并建立 SDK 流，先处理请求阶段的 HTTP 失败。
	if err := provider.ValidateRequest(request); err != nil {
		return provider.Result{}, err
	}
	params := anthropicParams(request.Model, request)
	state := messageStream{emit: transport.CancelableEmit(ctx, emit), toolUses: make(map[int64]*provider.ToolCall)}
	if c.connection.NonStreaming {
		params.ExtraFields()["stream"] = false
		var message anthropic.Message
		if err := c.connection.Complete(ctx, c.connection.Endpoint("v1/messages"), params, &message); err != nil {
			return provider.Result{}, err
		}
		return state.complete(message)
	}
	var response *http.Response
	stream := c.service.NewStreaming(ctx, params, anthropicoption.WithResponseInto(&response))
	defer func() { _ = stream.Close() }()
	if response != nil && transport.FailedStatus(response.StatusCode) {
		return state.result, c.sdkError(stream.Err(), response)
	}

	// 2. 逐事件交付内容，收到终止事件后核对剩余工具块。
	for !state.stopped && stream.Next() {
		if err := ctx.Err(); err != nil {
			return state.result, err
		}
		if err := state.dispatch(stream.Current()); err != nil {
			return state.result, err
		}
	}
	if err := stream.Err(); err != nil {
		return state.result, c.sdkError(err, response)
	}

	return state.finish()
}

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
	u := event.Message.Usage
	if !transport.SDKFieldsValid[struct{}](u.JSON.OutputTokensDetails) || !transport.SDKFieldsValid[int64](u.JSON.InputTokens, u.JSON.CacheCreationInputTokens, u.JSON.CacheReadInputTokens, u.JSON.OutputTokens, u.OutputTokensDetails.JSON.ThinkingTokens) {
		return errors.New(invalidMessageField)
	}
	s.updateUsage(transport.TokenCount(u.JSON.InputTokens, u.InputTokens), transport.TokenCount(u.JSON.OutputTokens, u.OutputTokens),
		transport.TokenCount(u.JSON.CacheReadInputTokens, u.CacheReadInputTokens), transport.TokenCount(u.JSON.CacheCreationInputTokens, u.CacheCreationInputTokens),
		transport.TokenCount(u.OutputTokensDetails.JSON.ThinkingTokens, u.OutputTokensDetails.ThinkingTokens))
	return nil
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
	u := event.Usage
	if !transport.SDKFieldsValid[struct{}](u.JSON.OutputTokensDetails) || !transport.SDKFieldsValid[int64](u.JSON.InputTokens, u.JSON.CacheCreationInputTokens, u.JSON.CacheReadInputTokens, u.JSON.OutputTokens, u.OutputTokensDetails.JSON.ThinkingTokens) {
		return errors.New(invalidMessageField)
	}
	s.updateUsage(transport.TokenCount(u.JSON.InputTokens, u.InputTokens), transport.TokenCount(u.JSON.OutputTokens, u.OutputTokens),
		transport.TokenCount(u.JSON.CacheReadInputTokens, u.CacheReadInputTokens), transport.TokenCount(u.JSON.CacheCreationInputTokens, u.CacheCreationInputTokens),
		transport.TokenCount(u.OutputTokensDetails.JSON.ThinkingTokens, u.OutputTokensDetails.ThinkingTokens))
	return nil
}

// updateUsage 仅覆盖本次报告的累计值，推理已计入输出总量。
func (s *messageStream) updateUsage(input, output, read, write, thinking *int) {
	if s.result.Usage == nil {
		s.result.Usage = &provider.Usage{}
	}
	u := s.result.Usage
	u.OutputTokens = cmp.Or(output, u.OutputTokens)
	u.ReasoningTokens = cmp.Or(thinking, u.ReasoningTokens)
	u.CacheReadTokens = cmp.Or(read, u.CacheReadTokens)
	u.CacheWriteTokens = cmp.Or(write, u.CacheWriteTokens)
	s.uncachedInput = cmp.Or(input, s.uncachedInput)
	if s.uncachedInput != nil {
		total := *s.uncachedInput
		if u.CacheReadTokens != nil {
			total += *u.CacheReadTokens
		}
		if u.CacheWriteTokens != nil {
			total += *u.CacheWriteTokens
		}
		u.InputTokens = &total
	}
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
	if call.ID == "" || call.Name == "" || !transport.IsJSONObject(call.Arguments) {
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

// ListModels 读取 Anthropic 模型并用上一页最后一个 ID 继续分页。
func (c *AnthropicProvider) ListModels(ctx context.Context) ([]provider.ListedModel, string, error) {
	return c.connection.ListModels(ctx, "v1/models", "after_id", func(list transport.ModelPage) ([]provider.ListedModel, string, error) {
		if list.Entries == nil {
			return nil, "", transport.ErrMissingModelList
		}

		ids := make([]provider.ListedModel, 0, len(list.Entries))
		for _, entry := range list.Entries {
			ids = append(ids, entry.Listed(entry.ID))
		}
		if list.HasMore {
			if list.LastID == "" {
				return nil, "", errors.New("provider response is missing a model list cursor")
			}
			return ids, list.LastID, nil
		}
		return ids, "", nil
	})
}

// sdkError 保留 Anthropic SDK 的状态和事件错误，并为可读说明清除凭据。
func (c *AnthropicProvider) sdkError(err error, response *http.Response) error {
	var apiError *anthropic.Error
	if errors.As(err, &apiError) {
		var envelope struct {
			Error json.RawMessage `json:"error"`
		}
		_ = json.Unmarshal([]byte(apiError.RawJSON()), &envelope)
		description := c.connection.DescribeError(envelope.Error)
		if transport.FailedStatus(apiError.StatusCode) {
			return transport.StatusError(apiError.StatusCode, apiError.Response, description, err)
		}
		return transport.StreamFailure("Anthropic provider reported an error"+description, err)
	}

	return c.connection.SDKRequestError(err, response)
}
