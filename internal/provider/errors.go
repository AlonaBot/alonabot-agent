package provider

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
)

// ErrorCategory 为 Provider 失败提供稳定、可本地化的类别值。
type ErrorCategory string

// Provider 失败分类常量。
const (
	// ErrorAuth 标记 Provider 凭据或认证无效。
	ErrorAuth ErrorCategory = "auth"
	// ErrorQuota 标记 Provider 余额或配额耗尽。
	ErrorQuota ErrorCategory = "quota"
	// ErrorRateLimit 标记 Provider 请求受到速率限制。
	ErrorRateLimit ErrorCategory = "rate_limit"
	// ErrorNotFound 标记所配置模型或端点不存在。
	ErrorNotFound ErrorCategory = "not_found"
	// ErrorContextLength 标记输入超过模型上下文容量。
	ErrorContextLength ErrorCategory = "context_length"
	// ErrorRequestTooLarge 标记上游拒收过大的请求体。
	ErrorRequestTooLarge ErrorCategory = "request_too_large"
	// ErrorBadRequest 标记 Provider 拒绝请求参数。
	ErrorBadRequest ErrorCategory = "bad_request"
	// ErrorTimeout 标记请求执行超时。
	ErrorTimeout ErrorCategory = "timeout"
	// ErrorNetwork 标记连接失败、网络读写错误或读取时遇到的 EOF。
	ErrorNetwork ErrorCategory = "network"
	// ErrorUpstream 标记 Provider 返回服务端失败。
	ErrorUpstream ErrorCategory = "upstream"
	// ErrorUnknown 保留尚无稳定类别的失败。
	ErrorUnknown ErrorCategory = "unknown"
)

// redactedURL 替换错误说明中的完整 URL。
const redactedURL = "[URL]"

var (
	bearerPattern = regexp.MustCompile(`(?i)\bBearer\s+[^\s,;"]+`)
	secretPattern = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{8,}|AIza[A-Za-z0-9_-]{8,}|xox[a-z]-[A-Za-z0-9_-]{8,}|ghp_[A-Za-z0-9_-]{8,})\b`)
	keyKVPattern  = regexp.MustCompile(`(?i)\b(?:api[_-]?key|x-api-key|x-goog-api-key|access[_-]?token)\s*[:=]\s*[^\s,;"]+`)
	urlPattern    = regexp.MustCompile(`https?://[^\s"'<>]+`)
)

// ErrorReport 同时保存失败类别、可选 HTTP 状态及已脱敏的诊断摘要。
type ErrorReport struct {
	Category   ErrorCategory
	StatusCode int // 上游 HTTP 状态码；没有 HTTP 响应（如连接失败）时为 0。
	Summary    string
	RetryAt    time.Time // HTTP 429 响应给出的恢复时间，适用于限流和额度耗尽两种分类。
}

// ClassifyError 优先按 HTTP 状态和请求阶段分类 Provider 错误，再生成脱敏诊断。
func ClassifyError(err error) ErrorReport {
	if err == nil {
		return ErrorReport{Category: ErrorUnknown}
	}

	status, connection, message := transport.FailureDetails(err)
	rawSummary := transport.ErrorSummary(err, message)
	summary := SanitizeErrorSummary(rawSummary)
	lower := strings.ToLower(rawSummary)

	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ErrorReport{Category: ErrorAuth, StatusCode: status, Summary: summary}
	case status == http.StatusPaymentRequired:
		return ErrorReport{Category: ErrorQuota, StatusCode: status, Summary: summary}
	case status == http.StatusTooManyRequests:
		if looksLikeQuota(lower) {
			return ErrorReport{Category: ErrorQuota, StatusCode: status, Summary: summary, RetryAt: transport.RetryAt(err)}
		}
		return ErrorReport{Category: ErrorRateLimit, StatusCode: status, Summary: summary, RetryAt: transport.RetryAt(err)}
	case status == http.StatusNotFound:
		return ErrorReport{Category: ErrorNotFound, StatusCode: status, Summary: summary}
	case status == http.StatusRequestEntityTooLarge:
		return ErrorReport{Category: ErrorRequestTooLarge, StatusCode: status, Summary: summary}
	case status == http.StatusBadRequest && looksLikeContextLength(lower):
		return ErrorReport{Category: ErrorContextLength, StatusCode: status, Summary: summary}
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
		return ErrorReport{Category: ErrorBadRequest, StatusCode: status, Summary: summary}
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout || isTimeoutError(err):
		return ErrorReport{Category: ErrorTimeout, StatusCode: status, Summary: summary}
	case status >= http.StatusInternalServerError && status < 600:
		return ErrorReport{Category: ErrorUpstream, StatusCode: status, Summary: summary}
	case isNetworkError(err, connection):
		return ErrorReport{Category: ErrorNetwork, StatusCode: status, Summary: summary}
	case looksLikeContextLength(lower):
		return ErrorReport{Category: ErrorContextLength, StatusCode: status, Summary: summary}
	case looksLikeQuota(lower):
		return ErrorReport{Category: ErrorQuota, StatusCode: status, Summary: summary}
	default:
		return ErrorReport{Category: ErrorUnknown, StatusCode: status, Summary: summary}
	}
}

// SanitizeErrorSummary 遮蔽常见令牌、密钥字段与完整 URL，合并空白供安全摘要展示。
func SanitizeErrorSummary(raw string) string {
	cleaned := strings.TrimSpace(raw)
	if cleaned == "" {
		return ""
	}

	cleaned = bearerPattern.ReplaceAllString(cleaned, "Bearer "+transport.RedactedCredential)
	cleaned = keyKVPattern.ReplaceAllString(cleaned, transport.RedactedCredential)
	cleaned = secretPattern.ReplaceAllString(cleaned, transport.RedactedCredential)
	cleaned = urlPattern.ReplaceAllString(cleaned, redactedURL)
	return strings.Join(strings.Fields(cleaned), " ")
}

// isTimeoutError 识别错误链中的 context 超时及网络超时。
func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// isNetworkError 结合请求阶段与底层网络错误判断连接失败。
func isNetworkError(err error, connection bool) bool {
	if connection {
		return true
	}
	var operation *net.OpError
	var dns *net.DNSError
	return errors.As(err, &operation) || errors.As(err, &dns) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// looksLikeQuota 按上游常见措辞识别额度或余额耗尽。
func looksLikeQuota(lower string) bool {
	for _, marker := range []string{"insufficient_quota", "exceeded your current quota", "insufficient balance", "credit balance", "billing", "out of credits"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// looksLikeContextLength 按上游常见措辞识别输入超出上下文窗口。
func looksLikeContextLength(lower string) bool {
	for _, marker := range []string{"context_length_exceeded", "context length", "maximum context", "too many tokens", "token limit", "prompt is too long", "input is too long", "exceeds the maximum"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// Retryable 识别响应前连接失败及允许重试的 HTTP 状态，已交付后的重试由调用方控制。
func Retryable(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	status, connection, _ := transport.FailureDetails(err)
	return connection || status == http.StatusRequestTimeout || status == http.StatusTooManyRequests ||
		status >= http.StatusInternalServerError && status < 600
}
