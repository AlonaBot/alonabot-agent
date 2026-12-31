package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
	openaioption "github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/responses"
)

// OpenAI Responses 流的事件、输出项类型与未完成原因。
const (
	eventOutputTextDelta            = "response.output_text.delta"
	eventOutputItemDone             = "response.output_item.done"
	eventResponseCompleted          = "response.completed"
	eventResponseIncomplete         = "response.incomplete"
	eventResponseFailed             = "response.failed"
	eventError                      = "error"
	outputItemReasoning             = "reasoning"
	functionCall                    = "function_call" // Responses 的输出项类型与 Chat Completions 的旧版结束原因。
	incompleteReasonMaxOutputTokens = "max_output_tokens"
)

// Stream 按 Responses 事件交付文本和工具调用，验证响应完成并汇总用量。
func (c *OpenAIResponsesProvider) Stream(ctx context.Context, request provider.Request, emit func(provider.Event) error) (provider.Result, error) {
	// 1. 校验请求并编码协议载荷，再建立 SDK 流。
	if err := provider.ValidateRequest(request); err != nil {
		return provider.Result{}, err
	}
	params, err := responsesParams(request.Model, request)
	if err != nil {
		return provider.Result{}, err
	}
	var response *http.Response
	state := responseStream{emit: transport.CancelableEmit(ctx, emit), connection: c.connection}
	if c.connection.NonStreaming {
		params.SetExtraFields(map[string]any{"stream": false})
		var result responses.Response
		if err := c.connection.Complete(ctx, c.connection.Endpoint("responses"), params, &result); err != nil {
			return provider.Result{}, err
		}
		return state.complete(result)
	}
	stream := c.service.NewStreaming(ctx, params, openaioption.WithResponseInto(&response))
	defer func() { _ = stream.Close() }()
	if response != nil && transport.FailedStatus(response.StatusCode) {
		return provider.Result{}, sdkError(c.connection, stream.Err(), response)
	}

	// 2. 分派 SDK 事件，收到成功或未完成的终止事件后立即返回。
	for stream.Next() {
		if err := ctx.Err(); err != nil {
			return state.result, err
		}
		if err := state.dispatch(stream.Current()); err != nil {
			return state.result, err
		}
		if state.stopped {
			return state.finish()
		}
	}
	if err := stream.Err(); err != nil {
		return state.result, sdkError(c.connection, err, response)
	}

	return state.finish()
}

// invalidResponseField 保留 Responses 流字段类型校验失败的错误文本。
const invalidResponseField = "invalid field type in Responses stream"

// responseStream 保存一次 Responses 流的推理重放、工具状态和结果。
type responseStream struct {
	emit        func(provider.Event) error
	connection  *transport.Connection
	result      provider.Result
	reasoning   []json.RawMessage
	hasToolCall bool
	stopped     bool
}

// responseEvents 将 Responses SSE 事件交给独立的流状态方法。
var responseEvents = map[string]func(*responseStream, responses.ResponseStreamEventUnion) error{
	eventOutputTextDelta:    (*responseStream).outputTextDelta,
	eventOutputItemDone:     (*responseStream).outputItemDone,
	eventResponseCompleted:  (*responseStream).streamStopped,
	eventResponseIncomplete: (*responseStream).streamStopped,
	eventResponseFailed:     (*responseStream).responseFailed,
	eventError:              (*responseStream).errorEvent,
}

// dispatch 校验事件类型字段并调用对应的方法，未知事件被忽略。
func (s *responseStream) dispatch(event responses.ResponseStreamEventUnion) error {
	if !transport.SDKFieldsValid[string](event.JSON.Type) {
		return errors.New(invalidResponseField)
	}

	if handle := responseEvents[event.Type]; handle != nil {
		return handle(s, event)
	}
	return nil
}

// outputTextDelta 校验并交付非空文本，保留回调错误。
func (s *responseStream) outputTextDelta(event responses.ResponseStreamEventUnion) error {
	if !transport.SDKFieldsValid[string](event.JSON.Delta) {
		return errors.New(invalidResponseField)
	}

	if event.Delta != "" {
		return s.emit(provider.Event{Text: event.Delta})
	}
	return nil
}

// outputItemDone 根据输出项类型保存推理片段或交付工具调用。
func (s *responseStream) outputItemDone(event responses.ResponseStreamEventUnion) error {
	if !transport.SDKFieldsValid[struct{}](event.JSON.Item) || !transport.SDKFieldsValid[string](event.Item.JSON.Type) {
		return errors.New(invalidResponseField)
	}

	switch event.Item.Type {
	case outputItemReasoning:
		return s.reasoningItem(event.Item)
	case functionCall:
		return s.functionCallItem(event.Item)
	}
	return nil
}

// complete 按输出顺序交付正文和工具调用，再处理终止状态。
func (s *responseStream) complete(result responses.Response) (provider.Result, error) {
	event := responses.ResponseStreamEventUnion{Response: result}
	switch result.Status {
	case "failed":
		err := s.responseFailed(event)
		return s.result, err
	case "completed", "incomplete":
		if err := s.responseUsage(event); err != nil {
			return s.result, err
		}
	default:
		return s.result, fmt.Errorf("unexpected Responses status%s", s.connection.ErrorMessage(string(result.Status)))
	}
	for _, item := range result.Output {
		if item.Type == "message" {
			for _, part := range item.Content {
				if part.Type == "output_text" && part.Text != "" {
					if err := s.emit(provider.Event{Text: part.Text}); err != nil {
						return s.result, err
					}
				}
			}
		} else if err := s.outputItemDone(responses.ResponseStreamEventUnion{Item: item}); err != nil {
			return s.result, err
		}
	}
	if err := s.terminalResponse(event, result.Status == "incomplete"); err != nil {
		return s.result, err
	}
	return s.finish()
}

// reasoningItem 将推理摘要累积到 Result.Reasoning，移除推理项的响应编号后保存重放载荷，供下一次工具调用使用。
func (s *responseStream) reasoningItem(item responses.ResponseOutputItemUnion) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(item.RawJSON()), &fields); err != nil {
		return fmt.Errorf("decode Responses reasoning item: %w", err)
	}
	for _, part := range item.Summary {
		s.result.Reasoning += part.Text
	}
	delete(fields, "id")
	raw, err := json.Marshal(fields)
	if err != nil {
		return fmt.Errorf("encode Responses reasoning replay: %w", err)
	}

	s.reasoning = append(s.reasoning, raw)
	return nil
}

// functionCallItem 校验工具调用，附带先前的推理项并交付回调。
func (s *responseStream) functionCallItem(output responses.ResponseOutputItemUnion) error {
	// 1. 校验完整工具调用及其参数对象。
	item := output.AsFunctionCall()
	if !transport.SDKFieldsValid[string](item.JSON.CallID, item.JSON.Name, item.JSON.Arguments) {
		return errors.New(invalidResponseField)
	}
	call := &provider.ToolCall{ID: item.CallID, Name: item.Name, Arguments: json.RawMessage(item.Arguments)}
	if !call.Complete() {
		return errors.New("invalid tool call in Responses stream")
	}

	// 2. 推理项仅跟随下一次工具调用，成功交付后记录工具状态。
	if len(s.reasoning) > 0 {
		var err error
		call.Replay, err = json.Marshal(s.reasoning)
		if err != nil {
			return fmt.Errorf("encode Responses tool replay: %w", err)
		}
		call.ReplayProtocol = provider.OpenAIResponses
		s.reasoning = nil
	}
	if err := s.emit(provider.Event{ToolCall: call}); err != nil {
		return err
	}
	s.hasToolCall = true
	return nil
}

// streamStopped 在流结束时收集用量并处理终止状态。
func (s *responseStream) streamStopped(event responses.ResponseStreamEventUnion) error {
	if err := s.responseUsage(event); err != nil {
		return err
	}
	return s.terminalResponse(event, event.Type == eventResponseIncomplete)
}

// responseUsage 在处理终止原因前保留上游已报告的计数。
func (s *responseStream) responseUsage(event responses.ResponseStreamEventUnion) error {
	if usage := event.Response.Usage; event.Response.JSON.Usage.Valid() {
		if !transport.SDKFieldsValid[int64](usage.JSON.InputTokens, usage.JSON.OutputTokens) {
			return errors.New(invalidResponseField)
		}
		s.result.Usage = &provider.Usage{InputTokens: transport.TokenCount(usage.JSON.InputTokens, usage.InputTokens),
			OutputTokens:    transport.TokenCount(usage.JSON.OutputTokens, usage.OutputTokens),
			ReasoningTokens: transport.TokenCount(usage.OutputTokensDetails.JSON.ReasoningTokens, usage.OutputTokensDetails.ReasoningTokens),
			CacheReadTokens: transport.TokenCount(usage.InputTokensDetails.JSON.CachedTokens, usage.InputTokensDetails.CachedTokens)}
	}
	return nil
}

// terminalResponse 校验终止事件，并根据已交付的工具调用记录结束原因。
func (s *responseStream) terminalResponse(event responses.ResponseStreamEventUnion, incomplete bool) error {
	if !transport.SDKFieldsValid[struct{}](event.JSON.Response, event.Response.JSON.Usage) {
		return errors.New(invalidResponseField)
	}

	s.result.StopReason = provider.StopEnd
	if s.hasToolCall {
		s.result.StopReason = provider.StopToolUse
	}
	if incomplete {
		if err := s.incompleteReason(event); err != nil {
			return err
		}
	}
	s.stopped = true
	return nil
}

// incompleteReason 校验并映射未完成原因，保留上游未知值。
func (s *responseStream) incompleteReason(event responses.ResponseStreamEventUnion) error {
	if !transport.SDKFieldsValid[struct{}](event.Response.JSON.IncompleteDetails) || !transport.SDKFieldsValid[string](event.Response.IncompleteDetails.JSON.Reason) {
		return errors.New(invalidResponseField)
	}

	s.result.StopReason = provider.StopReason(event.Response.IncompleteDetails.Reason)
	if s.result.StopReason == incompleteReasonMaxOutputTokens {
		s.result.StopReason = provider.StopMaxTokens
	}
	return nil
}

// responseFailed 返回响应失败事件的脱敏说明。
func (s *responseStream) responseFailed(event responses.ResponseStreamEventUnion) error {
	if err := s.responseUsage(event); err != nil {
		return err
	}
	if !transport.SDKFieldsValid[struct{}](event.JSON.Response, event.Response.JSON.Error) || !transport.SDKFieldsValid[string](event.Response.Error.JSON.Message) {
		return errors.New(invalidResponseField)
	}

	return fmt.Errorf("responses provider reported a failure%s", s.connection.ErrorMessage(event.Response.Error.Message))
}

// errorEvent 返回流级错误事件的脱敏说明。
func (s *responseStream) errorEvent(event responses.ResponseStreamEventUnion) error {
	if !transport.SDKFieldsValid[string](event.JSON.Message) {
		return errors.New(invalidResponseField)
	}

	return fmt.Errorf("responses provider reported an error%s", s.connection.ErrorMessage(event.Message))
}

// finish 返回终止事件的结果，缺少终止事件时报告流提前结束。
func (s *responseStream) finish() (provider.Result, error) {
	if !s.stopped {
		return s.result, errors.New("responses stream ended without a terminal event")
	}

	return s.result, nil
}
