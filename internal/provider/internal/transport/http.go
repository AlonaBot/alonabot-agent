package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
)

// Provider 连接允许使用的 HTTP URL scheme。
const (
	schemeHTTP  = "http"
	schemeHTTPS = "https"
)

// jsonNull 是 JSON 的空值字面量。
const jsonNull = "null"

// connectionURL 在连接信任边界校验 HTTP 地址并拒绝凭据、查询和片段。
func connectionURL(raw string) (*url.URL, error) {
	baseURL, err := url.Parse(raw)
	if err != nil || baseURL.Host == "" || (baseURL.Scheme != schemeHTTP && baseURL.Scheme != schemeHTTPS) ||
		baseURL.User != nil || baseURL.RawQuery != "" || baseURL.Fragment != "" {
		return nil, errors.New("provider base URL must be HTTP(S) without credentials, query, or fragment")
	}
	return baseURL, nil
}

// RequestOnce 执行一次带认证的 HTTP 请求，禁止重定向。
func (c *Connection) RequestOnce(ctx context.Context, method string, endpoint *url.URL, contentType string, body io.Reader) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, endpoint.String(), body)
	if err != nil {
		return nil, fmt.Errorf("build provider request: %w", c.SafeRequestError(err))
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	maps.Copy(request.Header, c.headers.Clone())
	client := *c.httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("send provider request: %w", c.SafeRequestError(err))
	}
	return response, nil
}

// DecodeJSON 验证单次模型响应的 JSON 布局，并识别上游声明的错误。
func (c *Connection) DecodeJSON(body io.Reader, result any) error {
	var payload json.RawMessage
	decoder := json.NewDecoder(body)
	if err := decoder.Decode(&payload); err != nil {
		return fmt.Errorf("decode provider response: %w", c.SafeRequestError(err))
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		if err == nil {
			return errors.New("provider response contains more than one JSON value")
		}
		return fmt.Errorf("decode provider response after JSON value: %w", c.SafeRequestError(err))
	}
	var envelope struct{ Error json.RawMessage }
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return fmt.Errorf("decode provider response: %w", c.SafeRequestError(err))
	}
	if raw := envelope.Error; len(raw) > 0 && string(raw) != jsonNull {
		if message := providerErrorMessage(raw); message != "" {
			return fmt.Errorf("provider reported an error: %s", c.redact(message))
		}
		return errors.New("provider reported an error")
	}
	if err := json.Unmarshal(payload, result); err != nil {
		return fmt.Errorf("decode provider response: %w", c.SafeRequestError(err))
	}
	return nil
}

// SingleStatusError 读取非成功 HTTP 响应并返回脱敏后的上游说明。
func (c *Connection) SingleStatusError(response *http.Response) error {
	description, _ := c.ResponseDescription(response.Body) // 非 JSON 响应仍保留 HTTP 状态。
	return fmt.Errorf("provider returned HTTP status %d%s", response.StatusCode, description)
}

// ErrMissingModelOrKey 保留连接或模型缺少必填值时的错误。
var ErrMissingModelOrKey = errors.New("provider model and API key are required")

// JSON 表示 JSON 请求正文的媒体类型。
const JSON = "application/json"

// SSE 表示流式 SSE 响应的媒体类型。
const SSE = "text/event-stream"

// Connection 保存已校验的 HTTP 地址、认证头与可复用客户端。
type Connection struct {
	baseURL    *url.URL
	apiKey     string
	headers    http.Header
	httpClient *http.Client
}

// NewConnection 校验连接凭据与地址，后续请求复用固定的连接配置。
func NewConnection(baseURL, apiKey string, requireKey bool, headers http.Header, httpClient *http.Client) (*Connection, error) {
	if requireKey && apiKey == "" {
		return nil, ErrMissingModelOrKey
	}
	address, err := connectionURL(baseURL)
	if err != nil {
		return nil, err
	}

	return &Connection{baseURL: address, apiKey: apiKey, headers: headers, httpClient: httpClient}, nil
}

// Endpoint 返回与当前连接地址拼接后的新端点。
func (c *Connection) Endpoint(parts ...string) *url.URL {
	return c.baseURL.JoinPath(parts...)
}

// BearerHeaders 按非空密钥生成 Bearer 认证头。
func BearerHeaders(apiKey string) http.Header {
	if apiKey == "" {
		return nil
	}

	return http.Header{"Authorization": {"Bearer " + apiKey}}
}

// FailedStatus 判断响应状态是否超出 HTTP 成功范围。
func FailedStatus(status int) bool {
	return status < 200 || status >= 300
}

// OpenStream 提交 JSON 请求并移交成功响应正文的所有权，失败时保留上游状态或请求错误链。
func (c *Connection) OpenStream(ctx context.Context, target *url.URL, accept string, body map[string]any) (io.ReadCloser, error) {
	// 1. 按连接端点和认证头构造流式请求。
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("encode provider request: %w", err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("build provider request: %w", err)
	}
	request.Header.Set("Content-Type", JSON)
	request.Header.Set("Accept", accept)
	maps.Copy(request.Header, c.headers.Clone())

	// 2. 请求失败时保留响应阶段；仅将成功的流交给协议解析器关闭。
	response, err := c.httpClient.Do(request)
	if err != nil {
		return nil, fmt.Errorf("send provider request: %w", c.RequestError(err, response == nil))
	}
	if FailedStatus(response.StatusCode) {
		defer func() { _ = response.Body.Close() }()
		description, decodeErr := c.ResponseDescription(response.Body)
		return nil, StatusError(response.StatusCode, response, description, decodeErr)
	}

	return response.Body, nil
}
