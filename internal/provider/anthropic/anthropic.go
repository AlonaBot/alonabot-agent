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

// anthropicVersion 固定 Messages 与模型列表使用的 API 版本。
const anthropicVersion = "2023-06-01"

// AnthropicProvider 复用 Anthropic Messages 连接。
type AnthropicProvider struct {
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

// ListModels 读取 Anthropic 模型并用上一页最后一个 ID 继续分页。
func (c *AnthropicProvider) ListModels(ctx context.Context) ([]provider.ListedModel, string, error) {
	return c.connection.ListModels(ctx, "v1/models", "after_id", func(list transport.ModelPage) ([]provider.ListedModel, string, error) {
		var next string
		if list.HasMore {
			if list.Entries != nil && list.LastID == "" {
				return nil, "", errors.New("provider response is missing a model list cursor")
			}
			next = list.LastID
		}
		return transport.ListedModels(list.Entries, next, func(entry transport.ModelEntry) string { return entry.ID })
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
