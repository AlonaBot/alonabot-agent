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

// ErrorCategory 标识 Provider 请求失败的稳定分类。
type ErrorCategory string

// Provider 失败分类常量。
const (
	ErrorAuth          ErrorCategory = "auth"
	ErrorQuota         ErrorCategory = "quota"
	ErrorRateLimit     ErrorCategory = "rate_limit"
	ErrorNotFound      ErrorCategory = "not_found"
	ErrorContextLength ErrorCategory = "context_length"
	ErrorBadRequest    ErrorCategory = "bad_request"
	ErrorTimeout       ErrorCategory = "timeout"
	ErrorNetwork       ErrorCategory = "network"
	ErrorUpstream      ErrorCategory = "upstream"
	ErrorUnknown       ErrorCategory = "unknown"
)

// redactedURL 替换错误说明中的完整 URL。
const redactedURL = "[URL]"

var (
	bearerPattern = regexp.MustCompile(`(?i)\bBearer\s+[^\s,;"]+`)
	secretPattern = regexp.MustCompile(`\b(?:sk-[A-Za-z0-9_-]{8,}|AIza[A-Za-z0-9_-]{8,}|xox[a-z]-[A-Za-z0-9_-]{8,}|ghp_[A-Za-z0-9_-]{8,})\b`)
	keyKVPattern  = regexp.MustCompile(`(?i)\b(?:api[_-]?key|x-api-key|x-goog-api-key|access[_-]?token)\s*[:=]\s*[^\s,;"]+`)
	urlPattern    = regexp.MustCompile(`https?://[^\s"'<>]+`)
)

// ErrorReport 保存归类后的 Provider 失败结果与脱敏摘要。
type ErrorReport struct {
	Category   ErrorCategory
	StatusCode int // 上游 HTTP 状态码；没有 HTTP 响应（如连接失败）时为 0。
	Summary    string
}

// ClassifyError 将 Provider 错误归类为稳定类别，并生成脱敏后的诊断摘要。先按 HTTP 状态码判断
// （429 带额度措辞算 quota，400 带上下文超长措辞算 context_length），再看超时、5xx 和连接层错误，
// 最后按说明文字判断上下文超长和额度。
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

// SanitizeErrorSummary 把 Bearer 令牌、key=value 形式的密钥和完整 URL 替换为占位符，并把连续空白合并为一个空格。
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

// extractSummary 取出上游给出的错误说明，去掉本包错误消息的固定前缀；HTTP 状态错误只保留冒号后的说明，
// 没有说明时返回空串。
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

// isTimeoutError 报告错误链中是否有 context.DeadlineExceeded 或超时的 net.Error。
func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// isNetworkError 判断连接层失败：请求标记为连接错误，或错误链中有 net.OpError、net.DNSError、io.EOF 或 io.ErrUnexpectedEOF。
// net.OpError 也可能是超时，调用方须先用 isTimeoutError 排除。
func isNetworkError(err error, failure *requestFailure) bool {
	if failure != nil && failure.connection {
		return true
	}
	var operation *net.OpError
	var dns *net.DNSError
	return errors.As(err, &operation) || errors.As(err, &dns) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}

// looksLikeQuota 按常见上游措辞判断已转为小写的说明是否表示额度或余额耗尽。
func looksLikeQuota(lower string) bool {
	for _, marker := range []string{"insufficient_quota", "exceeded your current quota", "insufficient balance", "credit balance", "billing", "out of credits"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// looksLikeContextLength 按常见上游措辞判断已转为小写的说明是否表示输入超出上下文长度。
func looksLikeContextLength(lower string) bool {
	for _, marker := range []string{"context_length_exceeded", "context length", "maximum context", "too many tokens", "token limit", "prompt is too long", "input is too long", "exceeds the maximum"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}
