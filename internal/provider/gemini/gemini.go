package gemini

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
)

// GeminiProvider 复用 Gemini 流式生成与模型列表的连接。
type GeminiProvider struct {
	connection *transport.Connection
}

// defaultAPIVersion 是地址未写版本号时使用的 Gemini API 版本，与官方 SDK 的默认值一致。
const defaultAPIVersion = "v1beta"

// apiVersion 匹配地址路径中的版本段，例如 v1、v1beta。
var apiVersion = regexp.MustCompile(`/v\d+(?:alpha|beta)?\d*(?:/|$)`)

// NewGeminiProvider 构造 Gemini 策略，地址缺少版本号时补上默认版本，连接无效时返回校验错误。
func NewGeminiProvider(connection provider.Connection, httpClient *http.Client) (*GeminiProvider, error) {
	if address, err := url.Parse(connection.BaseURL); err == nil && !apiVersion.MatchString(address.Path) {
		connection.BaseURL = address.JoinPath(defaultAPIVersion).String()
	}
	headers := http.Header{}
	if connection.APIKey != "" {
		headers.Set("X-Goog-Api-Key", connection.APIKey)
	}
	httpConnection, err := transport.NewConnection(connection, headers, httpClient)
	if err != nil {
		return nil, err
	}

	return &GeminiProvider{connection: httpConnection}, nil
}

// Stream 提交 Gemini 生成请求，并按事件顺序交付正文与工具调用。
func (c *GeminiProvider) Stream(ctx context.Context, request provider.Request, emit func(provider.Event) error) (provider.Result, error) {
	// 1. 校验消息并编码 Gemini 请求，模型 ID 写入请求地址。
	if err := provider.ValidateRequest(request); err != nil {
		return provider.Result{}, err
	}
	body, err := geminiBody(request)
	if err != nil {
		return provider.Result{}, err
	}

	// 2. 完整响应与 SSE 数据块共用候选项和签名解析。
	state := geminiStream{emit: transport.CancelableEmit(ctx, emit), connection: c.connection}
	if c.connection.NonStreaming {
		var chunk geminiChunk
		if err := c.connection.Complete(ctx, c.connection.Endpoint("models", url.PathEscape(request.Model)+":generateContent"), body, &chunk); err != nil {
			return provider.Result{}, err
		}
		if err := state.consume(chunk); err != nil {
			return state.result, err
		}
		return state.finish()
	}
	stream, err := c.connection.OpenStream(ctx, c.geminiURL(request.Model), transport.SSE, body)
	if err != nil {
		return provider.Result{}, err
	}
	defer func() { _ = stream.Close() }()
	if err := transport.ReadSSE(stream, state.chunk); err != nil {
		return state.result, err
	}
	return state.finish()
}

// ListModels 逐页读取 Gemini 模型 ID，并移除资源名称的 models/ 前缀。
func (c *GeminiProvider) ListModels(ctx context.Context) ([]provider.ListedModel, string, error) {
	return c.connection.ListModels(ctx, "models", "pageToken", func(list transport.ModelPage) ([]provider.ListedModel, string, error) {
		return transport.ListedModels(list.Models, list.NextPageToken, func(entry transport.ModelEntry) string {
			return strings.TrimPrefix(entry.Name, "models/")
		})
	})
}

// geminiURL 在已校验的基础地址上构造 Gemini 流式请求地址。
func (c *GeminiProvider) geminiURL(model string) *url.URL {
	target := c.connection.Endpoint("models", url.PathEscape(model)+":streamGenerateContent")
	target.RawQuery = "alt=sse"
	return target
}
