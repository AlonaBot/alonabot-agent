package transport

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
	"net/url"
	"strings"
	"time"

	"github.com/AlonaBot/alonabot-agent/internal/records"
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

// RequestOnce 用连接的请求头执行一次 HTTP 请求，禁止重定向。收到响应后由调用方检查状态码并关闭响应体。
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
	response, err := c.send(&client, request)
	if err != nil {
		return nil, fmt.Errorf("send provider request: %w", c.SafeRequestError(err))
	}
	return response, nil
}

// DecodeJSON 将响应体中的单个 JSON 值解码到 result 指向的变量中。
// 如果响应包含多余内容，或顶层 error 字段非 null，则在写入 result 前返回错误。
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
	description, err := c.ResponseDescription(response.Body)
	return StatusError(response.StatusCode, response, description, err)
}

// JSON 表示 JSON 请求正文的媒体类型。
const JSON = "application/json"

// SSE 表示流式 SSE 响应的媒体类型。
const SSE = "text/event-stream"

// Settings 保存供应商连接策略和当前密钥，密钥为空时不发送认证头，构造后只读。
type Settings struct {
	BaseURL      string
	APIKey       string
	Headers      http.Header
	ExtraBody    map[string]json.RawMessage
	NonStreaming bool
	ProxyURL     *url.URL
	Direct       bool
	Timeout      time.Duration
}

// Connection 保存已校验的 HTTP 地址、认证头与可复用客户端。
type Connection struct {
	Settings
	baseURL    *url.URL
	headers    http.Header
	httpClient *http.Client
}

// NewConnection 校验连接地址，后续请求复用固定的连接配置。
func NewConnection(settings Settings, headers http.Header, httpClient *http.Client) (*Connection, error) {
	address, err := connectionURL(settings.BaseURL)
	if err != nil {
		return nil, err
	}

	return &Connection{Settings: settings, baseURL: address, headers: headers, httpClient: httpClient}, nil
}

// Do 让 SDK 与原生 HTTP 请求共用同一套连接设置。
func (c *Connection) Do(request *http.Request) (*http.Response, error) {
	return c.send(c.httpClient, request)
}

// send 在协议完成编码后应用自定义头和额外字段，重定向重放使用合并后的正文。
func (c *Connection) send(client *http.Client, r *http.Request) (*http.Response, error) {
	maps.Copy(r.Header, c.Headers.Clone())
	if len(c.ExtraBody) > 0 && r.Body != nil && strings.HasPrefix(r.Header.Get("Content-Type"), JSON) {
		raw, err := c.mergeBody(r.Body)
		if err != nil {
			return nil, fmt.Errorf("merge provider request: %w", err)
		}
		r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(raw)), nil }
		r.Body, _ = r.GetBody()
		r.ContentLength = int64(len(raw))
	}
	response, err := client.Do(r)
	var status int
	if response != nil {
		status = response.StatusCode
	}
	records.Sent(r.Context(), status)
	return response, err
}

// mergeBody 浅合并顶层字段，框架省略的工具、流式参数和输出上限也由框架控制。
func (c *Connection) mergeBody(body io.ReadCloser) ([]byte, error) {
	defer func() { _ = body.Close() }()
	fields := maps.Clone(c.ExtraBody)
	for _, key := range []string{"model", "messages", "tools", "stream", "stream_options", "max_tokens", "max_completion_tokens", "max_output_tokens"} {
		delete(fields, key)
	}
	if err := json.NewDecoder(body).Decode(&fields); err != nil {
		return nil, err
	}
	return json.Marshal(fields)
}

// WriteFormFields 将额外参数写成转写表单字段，字符串直接写入，其他类型保留 JSON。
func (c *Connection) WriteFormFields(form *multipart.Writer) error {
	for name, raw := range c.ExtraBody {
		if name == "model" || name == "file" || name == "stream" {
			continue
		}
		value := string(raw)
		if raw[0] == '"' {
			if err := json.Unmarshal(raw, &value); err != nil {
				return err
			}
		}
		if err := form.WriteField(name, value); err != nil {
			return err
		}
	}
	return nil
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

// Complete 读取完整对话响应，与流式请求共用状态分类和连接策略。
func (c *Connection) Complete(ctx context.Context, target *url.URL, body, result any) error {
	r, err := c.OpenStream(ctx, target, JSON, body)
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	return c.DecodeJSON(r, result)
}

// OpenStream 提交 JSON 请求并移交成功响应正文的所有权，失败时保留上游状态或请求错误链。
func (c *Connection) OpenStream(ctx context.Context, target *url.URL, accept string, body any) (io.ReadCloser, error) {
	// 1. 按连接端点和认证头构造对话请求。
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
	response, err := c.Do(request)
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

// PostJSON 编码单次请求，成功时由调用方读取并关闭正文。
func (c *Connection) PostJSON(ctx context.Context, path string, request any) (*http.Response, error) {
	raw, err := json.Marshal(request)
	if err != nil {
		return nil, fmt.Errorf("encode provider request: %w", err)
	}
	return c.SingleRequest(ctx, path, JSON, bytes.NewReader(raw))
}

// SingleJSON 发起一次 JSON 模型请求并完整解码响应，失败时保留原始原因。
func (c *Connection) SingleJSON(ctx context.Context, path string, request, result any) error {
	response, err := c.PostJSON(ctx, path, request)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	return c.DecodeJSON(response.Body, result)
}

// SingleRequest 禁止重定向，成功时由调用方关闭正文。
func (c *Connection) SingleRequest(ctx context.Context, path, contentType string, body io.Reader) (*http.Response, error) {
	response, err := c.RequestOnce(ctx, http.MethodPost, c.Endpoint(path), contentType, body)
	if err != nil {
		return nil, err
	}
	if FailedStatus(response.StatusCode) {
		defer func() { _ = response.Body.Close() }()
		return nil, c.SingleStatusError(response)
	}
	return response, nil
}
