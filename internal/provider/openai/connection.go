package openai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
	openai "github.com/openai/openai-go/v3"
	openaioption "github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/ssestream"
	"github.com/openai/openai-go/v3/responses"
)

// ChatCompletions 复用 Chat Completions 连接，兼顾该协议的单次模型能力。
type ChatCompletions struct {
	connection *transport.Connection
	service    openai.ChatCompletionService
	official   bool // 官方模式使用 max_completion_tokens 并请求流式用量。
}

// Responses 复用 Responses 协议连接。
type Responses struct {
	connection *transport.Connection
	service    responses.ResponseService
}

// NewChatCompletions 构造官方或兼容策略，连接无效时返回校验错误。
func NewChatCompletions(connection provider.Connection, httpClient *http.Client, official bool) (*ChatCompletions, error) {
	httpConnection, err := transport.NewConnection(connection.BaseURL, connection.APIKey, true, transport.BearerHeaders(connection.APIKey), httpClient)
	if err != nil {
		return nil, err
	}

	service := openai.NewChatCompletionService(streamOptions(connection, httpClient)...)
	return &ChatCompletions{connection: httpConnection, service: service, official: official}, nil
}

// NewResponses 构造 Responses 策略，连接无效时返回校验错误。
func NewResponses(connection provider.Connection, httpClient *http.Client) (*Responses, error) {
	httpConnection, err := transport.NewConnection(connection.BaseURL, connection.APIKey, true, transport.BearerHeaders(connection.APIKey), httpClient)
	if err != nil {
		return nil, err
	}

	service := responses.NewResponseService(streamOptions(connection, httpClient)...)
	return &Responses{connection: httpConnection, service: service}, nil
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
func (c *ChatCompletions) ListModels(ctx context.Context) ([]string, string, error) {
	return listModels(ctx, c.connection)
}

// ListModels 读取 Responses 连接的模型 ID 与可选的端点说明。
func (c *Responses) ListModels(ctx context.Context) ([]string, string, error) {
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
