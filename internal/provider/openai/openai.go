package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
	openai "github.com/openai/openai-go/v3"
	openaioption "github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/ssestream"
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

// OpenAI 语音合成响应支持的音频和二进制媒体类型。
const (
	audioMediaTypePrefix = "audio/"
	binaryMediaType      = "application/octet-stream"
)

// OpenAIProvider 复用 Chat Completions 连接，兼顾该协议的单次模型能力。
type OpenAIProvider struct {
	provider.Provider
	provider.Transcriber
	provider.Synthesizer
	provider.Embedder
	provider.Reranker
	provider.Decider

	connection *transport.Connection
	service    openai.ChatCompletionService
	official   bool // 官方模式使用 max_completion_tokens 并请求流式用量。
}

// OpenAIResponsesProvider 复用 Responses 协议连接。
type OpenAIResponsesProvider struct {
	provider.Provider

	connection *transport.Connection
	service    responses.ResponseService
}

// NewOpenAIProvider 构造官方或兼容策略，连接无效时返回校验错误。
func NewOpenAIProvider(connection provider.Connection, httpClient *http.Client, official bool) (*OpenAIProvider, error) {
	httpConnection, err := transport.NewConnection(connection, true, transport.BearerHeaders(connection.APIKey), httpClient)
	if err != nil {
		return nil, err
	}

	service := openai.NewChatCompletionService(streamOptions(connection, httpConnection)...)
	return &OpenAIProvider{connection: httpConnection, service: service, official: official}, nil
}

// NewOpenAIResponsesProvider 构造 Responses 策略，连接无效时返回校验错误。
func NewOpenAIResponsesProvider(connection provider.Connection, httpClient *http.Client) (*OpenAIResponsesProvider, error) {
	httpConnection, err := transport.NewConnection(connection, true, transport.BearerHeaders(connection.APIKey), httpClient)
	if err != nil {
		return nil, err
	}

	service := responses.NewResponseService(streamOptions(connection, httpConnection)...)
	return &OpenAIResponsesProvider{connection: httpConnection, service: service}, nil
}

// streamOptions 配置显式 SDK 连接与流式请求头，重试交由模型目录管理。
func streamOptions(connection provider.Connection, httpClient *transport.Connection) []openaioption.RequestOption {
	return []openaioption.RequestOption{
		openaioption.WithHTTPClient(httpClient), openaioption.WithBaseURL(connection.BaseURL),
		openaioption.WithAPIKey(connection.APIKey), openaioption.WithMaxRetries(0),
		openaioption.WithHeader("Accept", transport.SSE),
	}
}

// ListModels 读取 Chat Completions 连接的模型 ID 与可选的端点说明。
func (c *OpenAIProvider) ListModels(ctx context.Context) ([]provider.ListedModel, string, error) {
	return listModels(ctx, c.connection)
}

// ListModels 读取 Responses 连接的模型 ID 与可选的端点说明。
func (c *OpenAIResponsesProvider) ListModels(ctx context.Context) ([]provider.ListedModel, string, error) {
	return listModels(ctx, c.connection)
}

// listModels 读取 OpenAI 两种策略共用的模型列表响应。
func listModels(ctx context.Context, connection *transport.Connection) ([]provider.ListedModel, string, error) {
	return connection.ListModels(ctx, "models", "", func(list transport.ModelPage) ([]provider.ListedModel, string, error) {
		if list.Entries == nil {
			return nil, "", transport.ErrMissingModelList
		}

		ids := make([]provider.ListedModel, 0, len(list.Entries))
		for _, entry := range list.Entries {
			ids = append(ids, entry.Listed(entry.ID))
		}
		return ids, "", nil
	})
}

// sdkError 保留 OpenAI SDK 的响应状态、流事件说明与原始错误链。
func sdkError(connection *transport.Connection, err error, response *http.Response) error {
	var apiError *openai.Error
	if errors.As(err, &apiError) {
		return transport.StatusError(apiError.StatusCode, apiError.Response, connection.DescribeError(json.RawMessage(apiError.RawJSON())), err)
	}
	if response != nil && transport.FailedStatus(response.StatusCode) {
		return connection.SDKRequestError(err, response)
	}

	var streamError *ssestream.StreamError
	if errors.As(err, &streamError) {
		var body struct {
			Error json.RawMessage `json:"error"`
		}
		if decodeErr := json.Unmarshal(streamError.Event.Data, &body); decodeErr != nil {
			return fmt.Errorf("decode provider error event: %w", decodeErr)
		}
		return transport.StreamFailure("OpenAI-compatible provider reported an error"+connection.DescribeError(body.Error), err)
	}

	return connection.SDKRequestError(err, response)
}

// Stream 消费 Chat Completions 增量，按调用索引组装参数并验证完成原因。
func (c *OpenAIProvider) Stream(ctx context.Context, request provider.Request, emit func(provider.Event) error) (provider.Result, error) {
	// 1. 校验请求并建立 SDK 流，先处理请求阶段的 HTTP 失败。
	if err := provider.ValidateRequest(request); err != nil {
		return provider.Result{}, err
	}
	var response *http.Response
	params := chatParams(c.official, request)
	if c.connection.NonStreaming {
		params.StreamOptions = openai.ChatCompletionStreamOptionsParam{}
		params.SetExtraFields(map[string]any{"stream": false})
		var completion openai.ChatCompletion
		if err := c.connection.Complete(ctx, c.connection.Endpoint("chat/completions"), params, &completion); err != nil {
			return provider.Result{}, err
		}
		state := chatStream{emit: transport.CancelableEmit(ctx, emit), calls: make(map[int64]*provider.ToolCall)}
		return state.complete(completion)
	}
	stream := c.service.NewStreaming(ctx, params, openaioption.WithResponseInto(&response))
	defer func() { _ = stream.Close() }()
	if response != nil && transport.FailedStatus(response.StatusCode) {
		return provider.Result{}, sdkError(c.connection, stream.Err(), response)
	}

	// 2. 消费全部数据块，再按调用索引交付完成的工具参数。
	state := chatStream{emit: transport.CancelableEmit(ctx, emit), calls: make(map[int64]*provider.ToolCall)}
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
	if s.result.Usage == nil {
		s.result.Usage = &provider.Usage{}
	}
	counts := s.result.Usage
	if u.JSON.PromptTokens.Valid() {
		counts.InputTokens = new(int(u.PromptTokens))
	}
	if u.JSON.CompletionTokens.Valid() {
		counts.OutputTokens = new(int(u.CompletionTokens))
	}
	if u.CompletionTokensDetails.JSON.ReasoningTokens.Valid() {
		counts.ReasoningTokens = new(int(u.CompletionTokensDetails.ReasoningTokens))
	}
	if u.PromptTokensDetails.JSON.CachedTokens.Valid() {
		counts.CacheReadTokens = new(int(u.PromptTokensDetails.CachedTokens))
	}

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
		if call.ID == "" || call.Name == "" || !transport.IsJSONObject(call.Arguments) {
			return s.result, errors.New("invalid tool call in OpenAI-compatible stream")
		}
		if err := s.emit(provider.Event{ToolCall: call}); err != nil {
			return s.result, err
		}
	}
	return s.result, nil
}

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
	if c.connection.NonStreaming {
		params.SetExtraFields(map[string]any{"stream": false})
		var result responses.Response
		if err := c.connection.Complete(ctx, c.connection.Endpoint("responses"), params, &result); err != nil {
			return provider.Result{}, err
		}
		state := responseStream{emit: transport.CancelableEmit(ctx, emit), connection: c.connection}
		return state.complete(result)
	}
	stream := c.service.NewStreaming(ctx, params, openaioption.WithResponseInto(&response))
	defer func() { _ = stream.Close() }()
	if response != nil && transport.FailedStatus(response.StatusCode) {
		return provider.Result{}, sdkError(c.connection, stream.Err(), response)
	}

	// 2. 分派 SDK 事件，收到成功或未完成的终止事件后立即返回。
	state := responseStream{emit: transport.CancelableEmit(ctx, emit), connection: c.connection}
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
	if call.ID == "" || call.Name == "" || !transport.IsJSONObject(call.Arguments) {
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

// Transcribe 向当前模型提交 WAV 音频并返回转写正文。
func (c *OpenAIProvider) Transcribe(ctx context.Context, model string, audio []byte) (string, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := c.connection.WriteFormFields(form); err != nil {
		return "", fmt.Errorf("write transcription fields: %w", err)
	}
	if err := form.WriteField("model", model); err != nil {
		return "", err
	}
	file, err := form.CreateFormFile("file", "audio.wav")
	if err != nil {
		return "", err
	}
	if _, err := file.Write(audio); err != nil {
		return "", err
	}
	if err := form.Close(); err != nil {
		return "", err
	}
	var result struct{ Text *string }
	if err := c.singleJSON(ctx, "audio/transcriptions", form.FormDataContentType(), &body, &result); err != nil {
		return "", err
	}
	if result.Text == nil {
		return "", errors.New("provider response is missing transcription text")
	}
	return *result.Text, nil
}

// Synthesize 提交待合成文本并返回原始音频及媒体类型。
func (c *OpenAIProvider) Synthesize(ctx context.Context, model string, text string) ([]byte, string, error) {
	const testVoice = "alloy" // OpenAI 的语音请求要求 voice；接口固定使用一种声音。
	request := map[string]string{"model": model, "input": text, "voice": testVoice}
	response, err := c.singleRequest(ctx, "audio/speech", transport.JSON, jsonBody(request))
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = response.Body.Close() }()
	audio, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, "", fmt.Errorf("read provider audio: %w", c.connection.SafeRequestError(err))
	}
	mime := response.Header.Get("Content-Type")
	if len(audio) == 0 || !strings.HasPrefix(mime, audioMediaTypePrefix) && mime != binaryMediaType {
		return nil, "", errors.New("provider response is missing audio")
	}
	return audio, mime, nil
}

// Embed 发起一次向量请求，校验序号后返回与输入同序的向量及可选用量。
func (c *OpenAIProvider) Embed(ctx context.Context, model string, texts []string) ([][]float32, *provider.Usage, error) {
	request := map[string]any{"model": model, "input": texts, "encoding_format": "float"}
	var result struct {
		Vectors []struct {
			Index     *int
			Embedding []float32
		} `json:"data"`
		Usage *struct {
			PromptTokens int `json:"prompt_tokens"`
		}
	}
	if err := c.singleJSON(ctx, "embeddings", transport.JSON, jsonBody(request), &result); err != nil {
		return nil, nil, err
	}
	if len(result.Vectors) != len(texts) {
		return nil, nil, errors.New("provider response must include an embedding vector for each input")
	}
	vectors := make([][]float32, len(texts))
	for _, entry := range result.Vectors {
		if entry.Index == nil || *entry.Index < 0 || *entry.Index >= len(texts) || vectors[*entry.Index] != nil || len(entry.Embedding) == 0 {
			return nil, nil, errors.New("provider returned an invalid embedding vector index or value")
		}
		vectors[*entry.Index] = entry.Embedding
	}
	var usage *provider.Usage
	if result.Usage != nil {
		usage = &provider.Usage{InputTokens: &result.Usage.PromptTokens}
	}
	return vectors, usage, nil
}

// Rerank 返回上游按相关性排列的输入序号与分数。
func (c *OpenAIProvider) Rerank(ctx context.Context, model string, query string, texts []string) ([]provider.RankedText, error) {
	request := map[string]any{"model": model, "query": query, "documents": texts}
	var result struct {
		Results []struct {
			Index *int     `json:"index"`
			Score *float64 `json:"relevance_score"`
		}
	}
	if err := c.singleJSON(ctx, "rerank", transport.JSON, jsonBody(request), &result); err != nil {
		return nil, err
	}
	if result.Results == nil || len(result.Results) != len(texts) {
		return nil, errors.New("provider response must include a rerank result for each document")
	}
	seen := make([]bool, len(texts))
	ranked := make([]provider.RankedText, 0, len(result.Results))
	for _, item := range result.Results {
		if item.Index == nil || *item.Index < 0 || *item.Index >= len(texts) || seen[*item.Index] || item.Score == nil {
			return nil, errors.New("provider returned an invalid rerank result")
		}
		seen[*item.Index] = true
		ranked = append(ranked, provider.RankedText{Index: *item.Index, Score: *item.Score})
	}
	return ranked, nil
}

// Decide 返回肯定答案概率，并校验其落在闭区间 0 到 1。
func (c *OpenAIProvider) Decide(ctx context.Context, model string, prompt string) (float64, error) {
	request := map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": provider.RoleSystem, "content": `Return a JSON object with one number, "probability": the probability that the answer is yes, between 0 and 1.`},
			{"role": provider.RoleUser, "content": prompt},
		},
		"response_format": map[string]string{"type": "json_object"},
	}
	var result struct {
		Choices []struct{ Message struct{ Content string } }
	}
	if err := c.singleJSON(ctx, "chat/completions", transport.JSON, jsonBody(request), &result); err != nil {
		return 0, err
	}
	var decision struct{ Probability *float64 }
	if len(result.Choices) == 0 || json.Unmarshal([]byte(result.Choices[0].Message.Content), &decision) != nil ||
		decision.Probability == nil || *decision.Probability < 0 || *decision.Probability > 1 {
		return 0, errors.New("provider decision must be a JSON object with a probability between 0 and 1")
	}
	return *decision.Probability, nil
}

// singleJSON 发起一次 JSON 模型请求并完整解码响应，失败时保留原始原因。
func (c *OpenAIProvider) singleJSON(ctx context.Context, path, contentType string, body io.Reader, result any) error {
	response, err := c.singleRequest(ctx, path, contentType, body)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	return c.connection.DecodeJSON(response.Body, result)
}

// singleRequest 按请求路径构造端点并执行一次模型调用。
func (c *OpenAIProvider) singleRequest(ctx context.Context, path, contentType string, body io.Reader) (*http.Response, error) {
	response, err := c.connection.RequestOnce(ctx, http.MethodPost, c.connection.Endpoint(path), contentType, body)
	if err != nil {
		return nil, err
	}
	if transport.FailedStatus(response.StatusCode) {
		defer func() { _ = response.Body.Close() }()
		return nil, c.connection.SingleStatusError(response)
	}
	return response, nil
}
