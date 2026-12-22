package transport

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// requestFailure 的文本可写日志，原始原因仅供错误链分类。
type requestFailure struct {
	message    string
	cause      error
	status     int
	connection bool
	retryAt    time.Time
}

// Error 返回调用方可显示的错误说明。
func (e *requestFailure) Error() string { return e.message }

// Unwrap 返回原始失败原因以保留错误码和取消语义。
func (e *requestFailure) Unwrap() error { return e.cause }

// StatusError 构造保留 HTTP 状态与原始原因的 Provider 失败。
func StatusError(status int, response *http.Response, description string, cause error) error {
	failure := &requestFailure{message: fmt.Sprintf("provider returned HTTP status %d%s", status, description), cause: cause, status: status}
	if status == http.StatusTooManyRequests && response != nil {
		failure.retryAt = resetTime(response.Header)
	}
	return failure
}

// resetTime 优先采用 Retry-After，其次读取协议的请求与令牌重置时间。
func resetTime(header http.Header) time.Time {
	now := time.Now()
	value := header.Get("Retry-After")
	if seconds, err := strconv.ParseUint(value, 10, 32); err == nil {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if at, err := http.ParseTime(value); err == nil {
		return at
	}
	var latest time.Time
	for _, name := range []string{"X-Ratelimit-Reset-Requests", "X-Ratelimit-Reset-Tokens", "Anthropic-Ratelimit-Requests-Reset", "Anthropic-Ratelimit-Tokens-Reset"} {
		raw := header.Get(name)
		if raw == "" {
			continue
		}
		at, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			d, err := time.ParseDuration(raw)
			if err != nil {
				continue
			}
			at = now.Add(d)
		}
		if at.After(latest) {
			latest = at
		}
	}
	return latest
}

// RetryAt 返回上游限流恢复时间，未提供时为零值。
func RetryAt(err error) time.Time {
	var failure *requestFailure
	if errors.As(err, &failure) {
		return failure.retryAt
	}
	return time.Time{}
}

// RequestError 保留请求错误链并清除认证信息，同时标记响应前的连接失败。
func (c *Connection) RequestError(err error, beforeResponse bool) error {
	cause := err
	var request *url.Error
	connection := false
	if errors.As(err, &request) {
		// net/http 的外层错误会回显地址；只用内层说明。
		err = request.Err
		var operation *net.OpError
		var dns *net.DNSError
		connection = beforeResponse && (errors.As(err, &operation) || errors.As(err, &dns) ||
			errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF))
	}
	message := err.Error()
	if request != nil && request.URL != "" {
		message = strings.ReplaceAll(message, request.URL, RedactedCredential)
	}
	message = c.redact(message)
	return &requestFailure{message: message, cause: cause, connection: connection}
}

// DescribeError 提取字符串或对象形式的 Provider 错误说明并复用凭据脱敏。
func (c *Connection) DescribeError(raw json.RawMessage) string {
	message := providerErrorMessage(raw)
	if message == "" {
		return ""
	}
	return ": " + c.redact(message)
}

// providerErrorMessage 从字符串或对象形式的上游错误字段读取说明。
func providerErrorMessage(raw json.RawMessage) string {
	var message string
	if json.Unmarshal(raw, &message) != nil {
		var object struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &object) // 不是对象时没有说明
		message = object.Message
	}
	return message
}

// ErrorMessage 为非空上游错误说明添加分隔符并清除连接凭据。
func (c *Connection) ErrorMessage(message string) string {
	if message == "" {
		return ""
	}
	return ": " + c.redact(message)
}

// ErrorSummary 提取上游错误说明并去除本地固定前缀，保留实际失败文本。
func ErrorSummary(err error, message string) string {
	text := err.Error()
	if message != "" {
		text = message
	}

	if strings.HasPrefix(text, "provider returned HTTP status ") {
		if _, detail, ok := strings.Cut(text, ": "); ok {
			return detail
		}
		return ""
	}
	for _, prefix := range []string{
		"OpenAI-compatible provider reported an error: ",
		"Anthropic provider reported an error: ",
		"send provider request: ",
		"provider stream: ",
	} {
		if trimmed, ok := strings.CutPrefix(text, prefix); ok {
			return trimmed
		}
	}

	return text
}

// FailureDetails 返回错误链中记录的状态、连接阶段及安全说明。
func FailureDetails(err error) (status int, connection bool, message string) {
	var failure *requestFailure
	if errors.As(err, &failure) {
		return failure.status, failure.connection, failure.message
	}

	return 0, false, ""
}

// StreamFailure 保留 SDK 事件失败的安全说明与原始原因。
func StreamFailure(message string, cause error) error {
	return &requestFailure{message: message, cause: cause}
}

// ResponseDescription 读取错误响应中的说明，并返回正文解码失败。
func (c *Connection) ResponseDescription(body io.Reader) (string, error) {
	var envelope struct {
		Error  json.RawMessage `json:"error"`
		Detail json.RawMessage `json:"detail"`
	}
	err := json.NewDecoder(body).Decode(&envelope)
	if len(envelope.Detail) > 0 && string(envelope.Detail) != jsonNull && (len(envelope.Error) == 0 || string(envelope.Error) == jsonNull) {
		if description := c.DescribeError(envelope.Detail); description != "" {
			return description, err
		}
		return c.ErrorMessage(string(envelope.Detail)), err
	}
	return c.DescribeError(envelope.Error), err
}

// SDKRequestError 保留 SDK 未能解码的 HTTP 状态或底层连接失败。
func (c *Connection) SDKRequestError(err error, response *http.Response) error {
	if response != nil && FailedStatus(response.StatusCode) {
		description, _ := c.ResponseDescription(response.Body)
		return StatusError(response.StatusCode, response, description, err)
	}

	return fmt.Errorf("provider stream: %w", c.RequestError(err, response == nil))
}
