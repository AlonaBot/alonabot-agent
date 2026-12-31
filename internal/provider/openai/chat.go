package openai

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
	openai "github.com/openai/openai-go/v3"
	openaioption "github.com/openai/openai-go/v3/option"
)

// Stream 消费 Chat Completions 增量，按调用索引组装参数并验证完成原因。
func (c *OpenAIProvider) Stream(ctx context.Context, request provider.Request, emit func(provider.Event) error) (provider.Result, error) {
	// 1. 校验请求并建立 SDK 流，先处理请求阶段的 HTTP 失败。
	if err := provider.ValidateRequest(request); err != nil {
		return provider.Result{}, err
	}
	var response *http.Response
	params := chatParams(c.official, request)
	state := chatStream{emit: transport.CancelableEmit(ctx, emit), calls: make(map[int64]*provider.ToolCall)}
	if c.connection.NonStreaming {
		params.StreamOptions = openai.ChatCompletionStreamOptionsParam{}
		params.SetExtraFields(map[string]any{"stream": false})
		var completion openai.ChatCompletion
		if err := c.connection.Complete(ctx, c.connection.Endpoint("chat/completions"), params, &completion); err != nil {
			return provider.Result{}, err
		}
		return state.complete(completion)
	}
	stream := c.service.NewStreaming(ctx, params, openaioption.WithResponseInto(&response))
	defer func() { _ = stream.Close() }()
	if response != nil && transport.FailedStatus(response.StatusCode) {
		return provider.Result{}, sdkError(c.connection, stream.Err(), response)
	}

	// 2. 消费全部数据块，再按调用索引交付完成的工具参数。
	for stream.Next() {
		if err := ctx.Err(); err != nil {
			return state.result, err
		}
		if err := state.chunk(stream.Current()); err != nil {
			return state.result, err
		}
	}
	if err := stream.Err(); err != nil {
		return state.result, sdkError(c.connection, err, response)
	}

	return state.finish()
}

// invalidChatField 保留 Chat Completions 流字段类型校验失败的错误文本。
const invalidChatField = "invalid field type in OpenAI-compatible stream"

// chatStream 保存一次 Chat Completions 流的用量、完成原因和分段工具参数。
type chatStream struct {
	emit   func(provider.Event) error
	result provider.Result
	calls  map[int64]*provider.ToolCall
	done   bool
}

// chunk 校验并记录累计用量，再按顺序处理该块的候选输出。
func (s *chatStream) chunk(chunk openai.ChatCompletionChunk) error {
	if !transport.SDKFieldsValid[[]struct{}](chunk.JSON.Choices) || !transport.SDKFieldsValid[struct{}](chunk.JSON.Usage) {
		return errors.New(invalidChatField)
	}

	if chunk.JSON.Usage.Valid() {
		if err := s.usage(chunk.Usage); err != nil {
			return err
		}
	}
	for _, choice := range chunk.Choices {
		if err := s.choice(choice); err != nil {
			return err
		}
	}
	return nil
}

// usage 核对并记录对话用量。
func (s *chatStream) usage(u openai.CompletionUsage) error {
	if !transport.SDKFieldsValid[int64](u.JSON.PromptTokens, u.JSON.CompletionTokens) {
		return errors.New(invalidChatField)
	}
	s.result.UpdateUsage(provider.Usage{
		InputTokens:     transport.TokenCount(u.JSON.PromptTokens, u.PromptTokens),
		OutputTokens:    transport.TokenCount(u.JSON.CompletionTokens, u.CompletionTokens),
		ReasoningTokens: transport.TokenCount(u.CompletionTokensDetails.JSON.ReasoningTokens, u.CompletionTokensDetails.ReasoningTokens),
		CacheReadTokens: transport.TokenCount(u.PromptTokensDetails.JSON.CachedTokens, u.PromptTokensDetails.CachedTokens),
	})
	return nil
}

// complete 按消息顺序编号完整工具调用，复用流式结束校验与交付逻辑。
func (s *chatStream) complete(result openai.ChatCompletion) (provider.Result, error) {
	if !transport.SDKFieldsValid[[]struct{}](result.JSON.Choices) || !transport.SDKFieldsValid[struct{}](result.JSON.Usage) {
		return s.result, errors.New(invalidChatField)
	}
	if result.JSON.Usage.Valid() {
		if err := s.usage(result.Usage); err != nil {
			return s.result, err
		}
	}
	for _, choice := range result.Choices {
		m := choice.Message
		if !transport.SDKFieldsValid[string](choice.JSON.FinishReason, m.JSON.Content) || !transport.SDKFieldsValid[[]struct{}](m.JSON.ToolCalls) {
			return s.result, errors.New(invalidChatField)
		}
		if err := s.message(choice.FinishReason, m.Content); err != nil {
			return s.result, err
		}
		for _, part := range m.ToolCalls {
			s.calls[int64(len(s.calls))] = &provider.ToolCall{ID: part.ID, Name: part.Function.Name, Arguments: json.RawMessage(part.Function.Arguments)}
		}
	}
	return s.finish()
}

// choice 依次记录候选结束原因、交付文本并累积工具片段。
func (s *chatStream) choice(choice openai.ChatCompletionChunkChoice) error {
	if !transport.SDKFieldsValid[string](choice.JSON.FinishReason, choice.Delta.JSON.Content) || !transport.SDKFieldsValid[struct{}](choice.JSON.Delta) || !transport.SDKFieldsValid[[]struct{}](choice.Delta.JSON.ToolCalls) {
		return errors.New(invalidChatField)
	}

	if err := s.message(choice.FinishReason, choice.Delta.Content); err != nil {
		return err
	}
	for _, part := range choice.Delta.ToolCalls {
		if err := s.toolCall(part); err != nil {
			return err
		}
	}
	return nil
}

// message 记录候选结束原因并交付正文。
func (s *chatStream) message(reason, text string) error {
	if reason != "" {
		s.done = true
		s.result.StopReason = openAIStopReason(reason)
	}
	if text != "" {
		return s.emit(provider.Event{Text: text})
	}
	return nil
}

// toolCall 按索引累积参数片段，兼容重复发送编号和名称的端点。
func (s *chatStream) toolCall(part openai.ChatCompletionChunkChoiceDeltaToolCall) error {
	if !transport.SDKFieldsValid[int64](part.JSON.Index) || !transport.SDKFieldsValid[string](part.JSON.ID, part.Function.JSON.Name, part.Function.JSON.Arguments) || !transport.SDKFieldsValid[struct{}](part.JSON.Function) {
		return errors.New(invalidChatField)
	}

	call := s.calls[part.Index]
	if call == nil {
		call = &provider.ToolCall{}
		s.calls[part.Index] = call
	}
	// id 与 name 按规范只在首个分段出现；有的兼容实现在每个分段重复它们，所以取值而不拼接。
	if part.ID != "" {
		call.ID = part.ID
	}
	if part.Function.Name != "" {
		call.Name = part.Function.Name
	}
	call.Arguments = append(call.Arguments, part.Function.Arguments...)
	return nil
}

// finish 要求收到完成原因，并按索引交付已校验的工具调用。
func (s *chatStream) finish() (provider.Result, error) {
	if !s.done {
		return s.result, errors.New("openai-compatible stream ended without finish_reason")
	}

	for _, index := range slices.Sorted(maps.Keys(s.calls)) {
		call := s.calls[index]
		if !call.Complete() {
			return s.result, errors.New("invalid tool call in OpenAI-compatible stream")
		}
		if err := s.emit(provider.Event{ToolCall: call}); err != nil {
			return s.result, err
		}
	}
	return s.result, nil
}
