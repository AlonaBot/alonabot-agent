package provider

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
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
	// ErrorBadRequest 标记 Provider 拒绝请求参数。
	ErrorBadRequest ErrorCategory = "bad_request"
	// ErrorTimeout 标记请求执行超时。
	ErrorTimeout ErrorCategory = "timeout"
	// ErrorNetwork 标记响应前连接失败。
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
}

// ClassifyError 优先按 HTTP 状态和请求阶段分类 Provider 错误，再生成脱敏诊断。
func ClassifyError(err error) ErrorReport {
	if err == nil {
		return ErrorReport{Category: ErrorUnknown}
	}

	var failure *requestFailure
	hasFailure := errors.As(err, &failure)
	status := 0
	if hasFailure {
		status = failure.status
	}
	rawSummary := extractSummary(err, failure)
	summary := SanitizeErrorSummary(rawSummary)
	lower := strings.ToLower(rawSummary)

	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ErrorReport{Category: ErrorAuth, StatusCode: status, Summary: summary}
	case status == http.StatusPaymentRequired:
		return ErrorReport{Category: ErrorQuota, StatusCode: status, Summary: summary}
	case status == http.StatusTooManyRequests:
		if looksLikeQuota(lower) {
			return ErrorReport{Category: ErrorQuota, StatusCode: status, Summary: summary}
		}
		return ErrorReport{Category: ErrorRateLimit, StatusCode: status, Summary: summary}
	case status == http.StatusNotFound:
		return ErrorReport{Category: ErrorNotFound, StatusCode: status, Summary: summary}
	case status == http.StatusRequestEntityTooLarge || (status == http.StatusBadRequest && looksLikeContextLength(lower)):
		return ErrorReport{Category: ErrorContextLength, StatusCode: status, Summary: summary}
	case status == http.StatusBadRequest || status == http.StatusUnprocessableEntity:
		return ErrorReport{Category: ErrorBadRequest, StatusCode: status, Summary: summary}
	case status == http.StatusRequestTimeout || status == http.StatusGatewayTimeout || isTimeoutError(err):
		return ErrorReport{Category: ErrorTimeout, StatusCode: status, Summary: summary}
	case status >= http.StatusInternalServerError && status < 600:
		return ErrorReport{Category: ErrorUpstream, StatusCode: status, Summary: summary}
	case isNetworkError(err, failure):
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

	cleaned = bearerPattern.ReplaceAllString(cleaned, "Bearer "+redactedAPIKey)
	cleaned = keyKVPattern.ReplaceAllString(cleaned, redactedAPIKey)
	cleaned = secretPattern.ReplaceAllString(cleaned, redactedAPIKey)
	cleaned = urlPattern.ReplaceAllString(cleaned, redactedURL)
	return strings.Join(strings.Fields(cleaned), " ")
}

// extractSummary 提取上游错误说明并去除本地固定前缀，保留实际失败文本。
func extractSummary(err error, failure *requestFailure) string {
	text := err.Error()
	if failure != nil && failure.message != "" {
		text = failure.message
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

// isTimeoutError 识别错误链中的 context 超时及网络超时。
func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// isNetworkError 结合请求阶段与底层网络错误判断连接失败。
func isNetworkError(err error, failure *requestFailure) bool {
	if failure != nil && failure.connection {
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
