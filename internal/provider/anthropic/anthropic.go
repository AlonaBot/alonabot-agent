package anthropic

import (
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
	headers := http.Header{"X-Api-Key": {connection.APIKey}, "Anthropic-Version": {anthropicVersion}}
	httpConnection, err := transport.NewConnection(connection.BaseURL, connection.APIKey, true, headers, httpClient)
	if err != nil {
		return nil, err
	}

	service := anthropic.NewClient(
		anthropicoption.WithoutEnvironmentDefaults(),
		anthropicoption.WithHTTPClient(httpClient), anthropicoption.WithBaseURL(connection.BaseURL),
		anthropicoption.WithAPIKey(connection.APIKey), anthropicoption.WithMaxRetries(0),
		anthropicoption.WithHeaderDel("Authorization"),
		anthropicoption.WithHeader("x-api-key", connection.APIKey),
		anthropicoption.WithHeader("anthropic-version", anthropicVersion),
		anthropicoption.WithHeader("Accept", transport.SSE),
	).Messages
	return &AnthropicProvider{connection: httpConnection, service: service}, nil
}

// Stream 按 Anthropic 事件顺序交付文本与完整工具调用，核对终止原因并汇总用量。
func (c *AnthropicProvider) Stream(ctx context.Context, request provider.Request, emit func(provider.Event) error) (provider.Result, error) {
	if err := provider.ValidateRequest(request); err != nil {
		return provider.Result{}, err
	}
	emit = transport.CancelableEmit(ctx, emit)

	// 1. 按 content block 索引累积工具参数，结束 block 时交出。
	var response *http.Response
	stream := c.service.NewStreaming(ctx, anthropicParams(request.Model, request), anthropicoption.WithResponseInto(&response))
	defer func() { _ = stream.Close() }()
	if response != nil && (transport.FailedStatus(response.StatusCode)) {
		return provider.Result{}, c.sdkError(stream.Err(), response)
	}
	toolUses := map[int64]*provider.ToolCall{} // 未结束的 tool_use block，按 block 序号索引
	stopped := false
	var result provider.Result
	for stream.Next() {
		if err := ctx.Err(); err != nil {
			return provider.Result{}, err
		}
		event := stream.Current()
		if !transport.SDKFieldsValid[string](event.JSON.Type) {
			return provider.Result{}, errors.New("invalid field type in Anthropic stream")
		}

		switch event.Type {
		case eventMessageStart:
			if !transport.SDKFieldsValid[struct{}](event.JSON.Message, event.Message.JSON.Usage) {
				return provider.Result{}, errors.New("invalid field type in Anthropic stream")
			}

			if usage := event.Message.Usage; event.Message.JSON.Usage.Valid() {
				if !transport.SDKFieldsValid[int64](usage.JSON.InputTokens, usage.JSON.CacheCreationInputTokens, usage.JSON.CacheReadInputTokens, usage.JSON.OutputTokens) {
					return provider.Result{}, errors.New("invalid field type in Anthropic stream")
				}
				result.Usage = &provider.Usage{
					InputTokens:  int(usage.InputTokens + usage.CacheCreationInputTokens + usage.CacheReadInputTokens),
					OutputTokens: int(usage.OutputTokens),
				}
			}
		case eventMessageDelta:
			if !transport.SDKFieldsValid[struct{}](event.JSON.Delta, event.JSON.Usage) || !transport.SDKFieldsValid[string](event.Delta.JSON.StopReason) {
				return provider.Result{}, errors.New("invalid field type in Anthropic stream")
			}

			if event.Delta.StopReason != "" {
				result.StopReason = anthropicStopReason(event.Delta.StopReason)
			}
			if event.JSON.Usage.Valid() {
				if !transport.SDKFieldsValid[int64](event.Usage.JSON.OutputTokens) {
					return provider.Result{}, errors.New("invalid field type in Anthropic stream")
				}

				if result.Usage == nil {
					result.Usage = &provider.Usage{}
				}
				result.Usage.OutputTokens = int(event.Usage.OutputTokens)
			}
		case eventContentBlockStart:
			if !transport.SDKFieldsValid[struct{}](event.JSON.ContentBlock) || !transport.SDKFieldsValid[string](event.ContentBlock.JSON.Type) {
				return provider.Result{}, errors.New("invalid field type in Anthropic stream")
			}

			if event.ContentBlock.Type == contentBlockToolUse {
				if !transport.SDKFieldsValid[int64](event.JSON.Index) || !transport.SDKFieldsValid[string](event.ContentBlock.JSON.ID, event.ContentBlock.JSON.Name) {
					return provider.Result{}, errors.New("invalid field type in Anthropic stream")
				}

				toolUses[event.Index] = &provider.ToolCall{ID: event.ContentBlock.ID, Name: event.ContentBlock.Name}
			}
		case eventContentBlockDelta:
			if !transport.SDKFieldsValid[struct{}](event.JSON.Delta) || !transport.SDKFieldsValid[string](event.Delta.JSON.Type) {
				return provider.Result{}, errors.New("invalid field type in Anthropic stream")
			}

			switch event.Delta.Type {
			case deltaText:
				if !transport.SDKFieldsValid[string](event.Delta.JSON.Text) {
					return provider.Result{}, errors.New("invalid field type in Anthropic stream")
				}

				if event.Delta.Text != "" {
					if err := emit(provider.Event{Text: event.Delta.Text}); err != nil {
						return provider.Result{}, err
					}
				}
			case deltaInputJSON:
				if !transport.SDKFieldsValid[int64](event.JSON.Index) || !transport.SDKFieldsValid[string](event.Delta.JSON.PartialJSON) {
					return provider.Result{}, errors.New("invalid field type in Anthropic stream")
				}

				call := toolUses[event.Index]
				if call == nil {
					return provider.Result{}, errors.New("anthropic tool input delta has no matching tool_use block")
				}
				call.Arguments = append(call.Arguments, event.Delta.PartialJSON...)
			}
		case eventContentBlockStop:
			if !transport.SDKFieldsValid[int64](event.JSON.Index) {
				return provider.Result{}, errors.New("invalid field type in Anthropic stream")
			}

			call := toolUses[event.Index]
			if call == nil {
				continue
			}
			delete(toolUses, event.Index)
			if call.ID == "" || call.Name == "" || !transport.IsJSONObject(call.Arguments) {
				return provider.Result{}, errors.New("invalid tool call in Anthropic stream")
			}
			if err := emit(provider.Event{ToolCall: call}); err != nil {
				return provider.Result{}, err
			}
		case eventMessageStop:
			stopped = true
		}
		if stopped {
			break
		}
	}
	if err := stream.Err(); err != nil {
		return provider.Result{}, c.sdkError(err, response)
	}
	if !stopped {
		return provider.Result{}, errors.New("anthropic stream ended without message_stop")
	}
	if len(toolUses) > 0 {
		return provider.Result{}, errors.New("anthropic stream has unfinished tool_use blocks")
	}
	return result, nil
}

// ListModels 读取 Anthropic 模型并用上一页最后一个 ID 继续分页。
func (c *AnthropicProvider) ListModels(ctx context.Context) ([]string, string, error) {
	return c.connection.ListModels(ctx, "v1/models", "after_id", func(list transport.ModelPage) ([]string, string, error) {
		if list.Entries == nil {
			return nil, "", transport.ErrMissingModelList
		}

		ids := make([]string, 0, len(list.Entries))
		for _, entry := range list.Entries {
			ids = append(ids, entry.ID)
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
			return transport.StatusError(apiError.StatusCode, description, err)
		}
		return transport.StreamFailure("Anthropic provider reported an error"+description, err)
	}

	return c.connection.SDKRequestError(err, response)
}
