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
	httpConnection, err := transport.NewConnection(connection.BaseURL, connection.APIKey, true, transport.BearerHeaders(connection.APIKey), httpClient)
	if err != nil {
		return nil, err
	}

	service := openai.NewChatCompletionService(streamOptions(connection, httpClient)...)
	return &OpenAIProvider{connection: httpConnection, service: service, official: official}, nil
}

// NewOpenAIResponsesProvider 构造 Responses 策略，连接无效时返回校验错误。
func NewOpenAIResponsesProvider(connection provider.Connection, httpClient *http.Client) (*OpenAIResponsesProvider, error) {
	httpConnection, err := transport.NewConnection(connection.BaseURL, connection.APIKey, true, transport.BearerHeaders(connection.APIKey), httpClient)
	if err != nil {
		return nil, err
	}

	service := responses.NewResponseService(streamOptions(connection, httpClient)...)
	return &OpenAIResponsesProvider{connection: httpConnection, service: service}, nil
}

// streamOptions 配置显式 SDK 连接与流式请求头，重试交由模型目录管理。
func streamOptions(connection provider.Connection, httpClient *http.Client) []openaioption.RequestOption {
	return []openaioption.RequestOption{
		openaioption.WithHTTPClient(httpClient), openaioption.WithBaseURL(connection.BaseURL),
		openaioption.WithAPIKey(connection.APIKey), openaioption.WithMaxRetries(0),
		openaioption.WithHeader("Accept", transport.SSE),
	}
}

// ListModels 读取 Chat Completions 连接的模型 ID 与可选的端点说明。
func (c *OpenAIProvider) ListModels(ctx context.Context) ([]string, string, error) {
	return listModels(ctx, c.connection)
}

// ListModels 读取 Responses 连接的模型 ID 与可选的端点说明。
func (c *OpenAIResponsesProvider) ListModels(ctx context.Context) ([]string, string, error) {
	return listModels(ctx, c.connection)
}

// listModels 读取 OpenAI 两种策略共用的模型列表响应。
func listModels(ctx context.Context, connection *transport.Connection) ([]string, string, error) {
	return connection.ListModels(ctx, "models", "", func(list transport.ModelPage) ([]string, string, error) {
		if list.Entries == nil {
			return nil, "", transport.ErrMissingModelList
		}

		ids := make([]string, 0, len(list.Entries))
		for _, entry := range list.Entries {
			ids = append(ids, entry.ID)
		}
		return ids, "", nil
	})
}

// sdkError 保留 OpenAI SDK 的响应状态、流事件说明与原始错误链。
func sdkError(connection *transport.Connection, err error, response *http.Response) error {
	var apiError *openai.Error
	if errors.As(err, &apiError) {
		return transport.StatusError(apiError.StatusCode, connection.DescribeError(json.RawMessage(apiError.RawJSON())), err)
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
	if err := provider.ValidateRequest(request); err != nil {
		return provider.Result{}, err
	}
	emit = transport.CancelableEmit(ctx, emit)

	// 1. 逐个读取 SDK chunk，自行按工具索引累积参数。
	var response *http.Response
	stream := c.service.NewStreaming(ctx, chatParams(c.official, request), openaioption.WithResponseInto(&response))
	defer func() { _ = stream.Close() }()
	if response != nil && (transport.FailedStatus(response.StatusCode)) {
		return provider.Result{}, sdkError(c.connection, stream.Err(), response)
	}
	calls := map[int64]*provider.ToolCall{}
	done := false
	var result provider.Result
	for stream.Next() {
		if err := ctx.Err(); err != nil {
			return provider.Result{}, err
		}
		chunk := stream.Current()
		if !transport.SDKFieldsValid[[]struct{}](chunk.JSON.Choices) || !transport.SDKFieldsValid[struct{}](chunk.JSON.Usage) {
			return provider.Result{}, errors.New("invalid field type in OpenAI-compatible stream")
		}

		if chunk.JSON.Usage.Valid() {
			if !transport.SDKFieldsValid[int64](chunk.Usage.JSON.PromptTokens, chunk.Usage.JSON.CompletionTokens) {
				return provider.Result{}, errors.New("invalid field type in OpenAI-compatible stream")
			}
			result.Usage = &provider.Usage{InputTokens: int(chunk.Usage.PromptTokens), OutputTokens: int(chunk.Usage.CompletionTokens)}
		}
		for _, choice := range chunk.Choices {
			if !transport.SDKFieldsValid[string](choice.JSON.FinishReason, choice.Delta.JSON.Content) || !transport.SDKFieldsValid[struct{}](choice.JSON.Delta) || !transport.SDKFieldsValid[[]struct{}](choice.Delta.JSON.ToolCalls) {
				return provider.Result{}, errors.New("invalid field type in OpenAI-compatible stream")
			}

			if choice.FinishReason != "" {
				done = true
				result.StopReason = openAIStopReason(choice.FinishReason)
			}
			if choice.Delta.Content != "" {
				if err := emit(provider.Event{Text: choice.Delta.Content}); err != nil {
					return provider.Result{}, err
				}
			}
			for _, part := range choice.Delta.ToolCalls {
				if !transport.SDKFieldsValid[int64](part.JSON.Index) || !transport.SDKFieldsValid[string](part.JSON.ID, part.Function.JSON.Name, part.Function.JSON.Arguments) || !transport.SDKFieldsValid[struct{}](part.JSON.Function) {
					return provider.Result{}, errors.New("invalid field type in OpenAI-compatible stream")
				}

				call := calls[part.Index]
				if call == nil {
					call = &provider.ToolCall{}
					calls[part.Index] = call
				}
				// id 与 name 按规范只在首个分段出现；有的兼容实现在每个分段重复它们，所以取值而不拼接。
				if part.ID != "" {
					call.ID = part.ID
				}
				if part.Function.Name != "" {
					call.Name = part.Function.Name
				}
				call.Arguments = append(call.Arguments, part.Function.Arguments...)
			}
		}
	}
	if err := stream.Err(); err != nil {
		return provider.Result{}, sdkError(c.connection, err, response)
	}
	if !done {
		return provider.Result{}, errors.New("openai-compatible stream ended without finish_reason")
	}

	// 2. 流无错误且收到 finish_reason 后，按索引交出完整工具调用。
	for _, index := range slices.Sorted(maps.Keys(calls)) {
		call := calls[index]
		if call.ID == "" || call.Name == "" || !transport.IsJSONObject(call.Arguments) {
			return provider.Result{}, errors.New("invalid tool call in OpenAI-compatible stream")
		}
		if err := emit(provider.Event{ToolCall: call}); err != nil {
			return provider.Result{}, err
		}
	}
	return result, nil
}

// Stream 按 Responses 事件交付文本和工具调用，验证响应完成并汇总用量。
func (c *OpenAIResponsesProvider) Stream(ctx context.Context, request provider.Request, emit func(provider.Event) error) (provider.Result, error) {
	if err := provider.ValidateRequest(request); err != nil {
		return provider.Result{}, err
	}
	emit = transport.CancelableEmit(ctx, emit)

	var result provider.Result
	var reasoning []json.RawMessage
	hasToolCall := false
	params, err := responsesParams(request.Model, request)
	if err != nil {
		return provider.Result{}, err
	}
	var response *http.Response
	stream := c.service.NewStreaming(ctx, params, openaioption.WithResponseInto(&response))
	defer func() { _ = stream.Close() }()
	if response != nil && (transport.FailedStatus(response.StatusCode)) {
		return provider.Result{}, sdkError(c.connection, stream.Err(), response)
	}
	for stream.Next() {
		if err := ctx.Err(); err != nil {
			return provider.Result{}, err
		}
		event := stream.Current()
		if !transport.SDKFieldsValid[string](event.JSON.Type) {
			return provider.Result{}, errors.New("invalid field type in Responses stream")
		}

		switch event.Type {
		case eventOutputTextDelta:
			if !transport.SDKFieldsValid[string](event.JSON.Delta) {
				return provider.Result{}, errors.New("invalid field type in Responses stream")
			}

			if event.Delta != "" {
				if err := emit(provider.Event{Text: event.Delta}); err != nil {
					return provider.Result{}, err
				}
			}
		case eventOutputItemDone:
			if !transport.SDKFieldsValid[struct{}](event.JSON.Item) || !transport.SDKFieldsValid[string](event.Item.JSON.Type) {
				return provider.Result{}, errors.New("invalid field type in Responses stream")
			}

			switch event.Item.Type {
			case outputItemReasoning:
				var fields map[string]json.RawMessage
				if err := json.Unmarshal([]byte(event.Item.RawJSON()), &fields); err != nil {
					return provider.Result{}, fmt.Errorf("decode Responses reasoning item: %w", err)
				}
				delete(fields, "id")
				raw, err := json.Marshal(fields)
				if err != nil {
					return provider.Result{}, fmt.Errorf("encode Responses reasoning replay: %w", err)
				}
				reasoning = append(reasoning, raw)
			case functionCall:
				item := event.Item.AsFunctionCall()
				if !transport.SDKFieldsValid[string](item.JSON.CallID, item.JSON.Name, item.JSON.Arguments) {
					return provider.Result{}, errors.New("invalid field type in Responses stream")
				}
				call := &provider.ToolCall{ID: item.CallID, Name: item.Name, Arguments: json.RawMessage(item.Arguments)}
				if call.ID == "" || call.Name == "" || !transport.IsJSONObject(call.Arguments) {
					return provider.Result{}, errors.New("invalid tool call in Responses stream")
				}
				if len(reasoning) > 0 {
					var err error
					call.Replay, err = json.Marshal(reasoning)
					if err != nil {
						return provider.Result{}, fmt.Errorf("encode Responses tool replay: %w", err)
					}
					call.ReplayProtocol = provider.OpenAIResponses
					reasoning = nil
				}
				if err := emit(provider.Event{ToolCall: call}); err != nil {
					return provider.Result{}, err
				}
				hasToolCall = true
			}
		case eventResponseCompleted, eventResponseIncomplete:
			if !transport.SDKFieldsValid[struct{}](event.JSON.Response, event.Response.JSON.Usage) {
				return provider.Result{}, errors.New("invalid field type in Responses stream")
			}

			result.StopReason = provider.StopEnd
			if hasToolCall {
				result.StopReason = provider.StopToolUse
			}
			if event.Type == eventResponseIncomplete {
				if !transport.SDKFieldsValid[struct{}](event.Response.JSON.IncompleteDetails) || !transport.SDKFieldsValid[string](event.Response.IncompleteDetails.JSON.Reason) {
					return provider.Result{}, errors.New("invalid field type in Responses stream")
				}
				result.StopReason = provider.StopReason(event.Response.IncompleteDetails.Reason)
				if result.StopReason == incompleteReasonMaxOutputTokens {
					result.StopReason = provider.StopMaxTokens
				}
			}
			if usage := event.Response.Usage; event.Response.JSON.Usage.Valid() {
				if !transport.SDKFieldsValid[int64](usage.JSON.InputTokens, usage.JSON.OutputTokens) {
					return provider.Result{}, errors.New("invalid field type in Responses stream")
				}
				result.Usage = &provider.Usage{InputTokens: int(usage.InputTokens), OutputTokens: int(usage.OutputTokens)}
			}
			return result, nil
		case eventResponseFailed:
			if !transport.SDKFieldsValid[struct{}](event.JSON.Response, event.Response.JSON.Error) || !transport.SDKFieldsValid[string](event.Response.Error.JSON.Message) {
				return provider.Result{}, errors.New("invalid field type in Responses stream")
			}

			return provider.Result{}, fmt.Errorf("responses provider reported a failure%s", c.connection.ErrorMessage(event.Response.Error.Message))
		case eventError:
			if !transport.SDKFieldsValid[string](event.JSON.Message) {
				return provider.Result{}, errors.New("invalid field type in Responses stream")
			}

			return provider.Result{}, fmt.Errorf("responses provider reported an error%s", c.connection.ErrorMessage(event.Message))
		}
	}
	if err := stream.Err(); err != nil {
		return provider.Result{}, sdkError(c.connection, err, response)
	}
	return provider.Result{}, errors.New("responses stream ended without a terminal event")
}

// Transcribe 向当前模型提交 WAV 音频并返回转写正文。
func (c *OpenAIProvider) Transcribe(ctx context.Context, model string, audio []byte) (string, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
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
		usage = &provider.Usage{InputTokens: result.Usage.PromptTokens}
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
