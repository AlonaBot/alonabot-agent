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

// singleCalls 共享两种对话协议的单次请求，官方连接使用 Decisions。
type singleCalls struct {
	connection *transport.Connection
	official   bool
}

// OpenAIProvider 通过 Chat Completions 发起对话。
type OpenAIProvider struct {
	singleCalls
	service openai.ChatCompletionService
}

// OpenAIResponsesProvider 通过 Responses 发起对话。
type OpenAIResponsesProvider struct {
	singleCalls
	service responses.ResponseService
}

// NewOpenAIProvider 构造官方或兼容策略，连接无效时返回校验错误。
func NewOpenAIProvider(connection provider.Connection, httpClient *http.Client, official bool) (*OpenAIProvider, error) {
	httpConnection, err := transport.NewConnection(connection, transport.BearerHeaders(connection.APIKey), httpClient)
	if err != nil {
		return nil, err
	}

	service := openai.NewChatCompletionService(streamOptions(connection, httpConnection)...)
	return &OpenAIProvider{singleCalls: singleCalls{httpConnection, official}, service: service}, nil
}

// NewOpenAIResponsesProvider 构造 Responses 策略，连接无效时返回校验错误。
func NewOpenAIResponsesProvider(connection provider.Connection, httpClient *http.Client) (*OpenAIResponsesProvider, error) {
	httpConnection, err := transport.NewConnection(connection, transport.BearerHeaders(connection.APIKey), httpClient)
	if err != nil {
		return nil, err
	}

	service := responses.NewResponseService(streamOptions(connection, httpConnection)...)
	return &OpenAIResponsesProvider{singleCalls: singleCalls{httpConnection, true}, service: service}, nil
}

// streamOptions 配置显式 SDK 连接与流式请求头，重试交由模型目录管理。
func streamOptions(connection provider.Connection, httpClient *transport.Connection) []openaioption.RequestOption {
	return []openaioption.RequestOption{
		openaioption.WithHTTPClient(httpClient), openaioption.WithBaseURL(connection.BaseURL),
		openaioption.WithAPIKey(connection.APIKey), openaioption.WithMaxRetries(0),
		openaioption.WithHeader("Accept", transport.SSE),
	}
}

// ListModels 同时接受 OpenAI 的 data[].id 和 TypeSafe 的 models[].name。
func (c *singleCalls) ListModels(ctx context.Context) ([]provider.ListedModel, string, error) {
	return c.connection.ListModels(ctx, "models", "", func(list transport.ModelPage) ([]provider.ListedModel, string, error) {
		if list.Entries != nil {
			return transport.ListedModels(list.Entries, "", func(entry transport.ModelEntry) string { return entry.ID })
		}
		return transport.ListedModels(list.Models, "", func(entry transport.ModelEntry) string { return entry.Name })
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
