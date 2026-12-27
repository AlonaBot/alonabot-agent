package models

import (
	"errors"
	"strconv"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
)

// FormatProviderError 按最终 Provider 失败类别生成用户提示，管理员私聊附上脱敏诊断与尝试记录。
func FormatProviderError(c *sdk.ContinuationContext, err error, imagesRejected bool) string {
	var failure *attemptFailure
	interrupted := false
	var attempts []modelAttempt
	if errors.As(err, &failure) {
		interrupted = failure.interrupted
		attempts = failure.attempts
	}

	report := provider.ClassifyError(err)
	if len(attempts) > 0 {
		report = attempts[len(attempts)-1].report
	}

	userMessage := userProviderMessage(c, report.Category, interrupted, imagesRejected)
	if !showDiagnostics(c) {
		return userMessage
	}

	var lines []string
	lines = append(lines, "- "+c.T("agent.diag.cause", "value", formatCause(c, report)))
	if len(attempts) > 0 {
		lines = append(lines, "- "+c.T("agent.diag.attempts", "value", formatAttempts(c, attempts)))
	}
	if report.Summary != "" {
		lines = append(lines, "- "+c.T("agent.diag.summary", "value", reply.Escape(report.Summary)))
	}
	if suggestion := adminSuggestion(c, report.Category); suggestion != "" {
		lines = append(lines, "- "+c.T("agent.diag.suggestion", "value", suggestion))
	}

	return userMessage + "\n\n" + strings.Join(lines, "\n")
}

// userProviderMessage 按错误分类选择用户提示，已开始回调正文或工具调用时提示中断。
func userProviderMessage(c *sdk.ContinuationContext, category provider.ErrorCategory, interrupted, imagesRejected bool) string {
	if interrupted {
		return c.T("agent.error.interrupted")
	}
	switch category {
	case provider.ErrorAuth, provider.ErrorNotFound:
		return c.T("agent.error.config")
	case provider.ErrorRateLimit:
		return c.T("agent.error.rate_limit")
	case provider.ErrorQuota:
		return c.T("agent.error.quota")
	case provider.ErrorContextLength:
		return c.T("agent.error.context_length")
	case provider.ErrorRequestTooLarge:
		advice := "agent.error.new_conversation"
		if imagesRejected {
			advice = "agent.error.images_not_resent"
		}
		return c.T("agent.error.request_too_large") + "\n" + c.T(advice)
	case provider.ErrorBadRequest:
		return c.T("agent.error.bad_request")
	case provider.ErrorTimeout:
		return c.T("agent.error.timeout")
	default:
		return c.T("agent.error.unavailable")
	}
}

// formatCause 将失败类别和可选 HTTP 状态组合为本地化原因。
func formatCause(c *sdk.ContinuationContext, report provider.ErrorReport) string {
	label := categoryLabel(c, report.Category)
	if report.StatusCode > 0 {
		return c.T("agent.diag.cause_status", "reason", label, "status", strconv.Itoa(report.StatusCode))
	}
	return label
}

// formatAttempts 按尝试顺序逐条列出模型、尝试序号和当次 HTTP 状态码，缺少状态码时显示失败类别。
func formatAttempts(c *sdk.ContinuationContext, attempts []modelAttempt) string {
	parts := make([]string, 0, len(attempts))
	for _, entry := range attempts {
		detail := categoryLabel(c, entry.report.Category)
		if entry.report.StatusCode > 0 {
			detail = "HTTP " + strconv.Itoa(entry.report.StatusCode)
		}
		parts = append(parts, c.T("agent.diag.attempt_entry",
			"model", reply.InlineCode(entry.model),
			"count", strconv.FormatInt(entry.attempts, 10),
			"detail", detail,
		))
	}

	return strings.Join(parts, " → ")
}

// categoryLabel 把稳定的 Provider 失败类别转换为本地化标签。
func categoryLabel(c *sdk.ContinuationContext, category provider.ErrorCategory) string {
	switch category {
	case provider.ErrorAuth:
		return c.T("agent.diag.category.auth")
	case provider.ErrorQuota:
		return c.T("agent.diag.category.quota")
	case provider.ErrorRateLimit:
		return c.T("agent.diag.category.rate_limit")
	case provider.ErrorNotFound:
		return c.T("agent.diag.category.not_found")
	case provider.ErrorContextLength:
		return c.T("agent.diag.category.context_length")
	case provider.ErrorRequestTooLarge:
		return c.T("agent.diag.category.request_too_large")
	case provider.ErrorBadRequest:
		return c.T("agent.diag.category.bad_request")
	case provider.ErrorTimeout:
		return c.T("agent.diag.category.timeout")
	case provider.ErrorNetwork:
		return c.T("agent.diag.category.network")
	case provider.ErrorUpstream:
		return c.T("agent.diag.category.upstream")
	default:
		return c.T("agent.diag.category.unknown")
	}
}

// adminSuggestion 返回当前错误类别对应的管理员操作建议，缺少建议时省略该行。
func adminSuggestion(c *sdk.ContinuationContext, category provider.ErrorCategory) string {
	switch category {
	case provider.ErrorAuth:
		return c.T("agent.diag.suggest.auth")
	case provider.ErrorQuota:
		return c.T("agent.diag.suggest.quota")
	case provider.ErrorNotFound:
		return c.T("agent.diag.suggest.not_found")
	case provider.ErrorContextLength:
		return c.T("agent.diag.suggest.context_length")
	case provider.ErrorRequestTooLarge:
		return c.T("agent.diag.suggest.request_too_large")
	case provider.ErrorTimeout, provider.ErrorNetwork:
		return c.T("agent.diag.suggest.network")
	default:
		return ""
	}
}

// FormatErrorSummary 生成基础错误提示，并在管理员私聊中附上脱敏摘要。
func FormatErrorSummary(c *sdk.ContinuationContext, baseKey string, err error) string {
	base := c.T(baseKey)
	if !showDiagnostics(c) {
		return base
	}

	summary := provider.SanitizeErrorSummary(err.Error())
	if summary == "" {
		return base
	}

	return base + "\n\n- " + c.T("agent.diag.summary", "value", reply.Escape(summary))
}

// FormatServiceError 生成服务失败提示，并在管理员私聊中附上可识别错误码。
func FormatServiceError(c *sdk.ContinuationContext, baseKey string, err error) string {
	base := c.T(baseKey)
	if !showDiagnostics(c) {
		return base
	}

	code := errcode.Of(err)
	if code == 0 {
		code = errcode.Unavailable
	}

	return base + "\n\n- " + c.T("agent.diag.code", "code", reply.InlineCode(code.String()))
}

// showDiagnostics 限定诊断信息的展示身份和会话场景。
func showDiagnostics(c *sdk.ContinuationContext) bool {
	return c.Has(permissionapi.Admin) && c.ChatType() == message.ChatPrivate
}
