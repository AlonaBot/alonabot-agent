package agent

import (
	"errors"
	"strconv"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	"github.com/AlonaBot/alonabot-agent/provider"
)

// formatProviderError 按失败类别组装面向用户的回复；有模型尝试记录时，类别取最后一次尝试的结果。
// 管理员在私聊中另附诊断行：原因、尝试记录、脱敏摘要和处理建议，后三项有内容时才出现。
func formatProviderError(c *sdk.ContinuationContext, err error) string {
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

	userMessage := userProviderMessage(c, report.Category, interrupted)
	if !showDiagnostics(c) {
		return userMessage
	}

	var lines []string
	lines = append(lines, c.T("agent.diag.cause", "value", formatCause(c, report)))
	if len(attempts) > 0 {
		lines = append(lines, c.T("agent.diag.attempts", "value", formatAttempts(c, attempts)))
	}
	if report.Summary != "" {
		lines = append(lines, c.T("agent.diag.summary", "value", report.Summary))
	}
	if suggestion := adminSuggestion(c, report.Category); suggestion != "" {
		lines = append(lines, c.T("agent.diag.suggestion", "value", suggestion))
	}

	return userMessage + "\n\n" + strings.Join(lines, "\n")
}

// userProviderMessage 选择不含诊断的用户提示；已中途交付过正文时只提示中断，不再按类别区分。
func userProviderMessage(c *sdk.ContinuationContext, category provider.ErrorCategory, interrupted bool) string {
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
	case provider.ErrorBadRequest:
		return c.T("agent.error.bad_request")
	case provider.ErrorTimeout:
		return c.T("agent.error.timeout")
	default:
		return c.T("agent.error.unavailable")
	}
}

// formatCause 返回失败类别标签，有 HTTP 状态时附带状态码。
func formatCause(c *sdk.ContinuationContext, report provider.ErrorReport) string {
	label := categoryLabel(c, report.Category)
	if report.StatusCode > 0 {
		return c.T("agent.diag.cause_status", "reason", label, "status", strconv.Itoa(report.StatusCode))
	}
	return label
}

// formatAttempts 按回退顺序列出每个模型的尝试次数和最后一次失败：有 HTTP 状态时显示状态码，否则显示类别标签。
func formatAttempts(c *sdk.ContinuationContext, attempts []modelAttempt) string {
	parts := make([]string, 0, len(attempts))
	for _, entry := range attempts {
		detail := categoryLabel(c, entry.report.Category)
		if entry.report.StatusCode > 0 {
			detail = "HTTP " + strconv.Itoa(entry.report.StatusCode)
		}
		parts = append(parts, c.T("agent.diag.attempt_entry",
			"model", entry.model,
			"count", strconv.FormatInt(entry.attempts, 10),
			"detail", detail,
		))
	}

	return strings.Join(parts, " → ")
}

// categoryLabel 返回失败类别的本地化名称，未列出的类别使用 unknown。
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

// adminSuggestion 返回给管理员的处理建议；没有对应建议的类别返回空串，调用方据此省略建议行。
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
	case provider.ErrorTimeout, provider.ErrorNetwork:
		return c.T("agent.diag.suggest.network")
	default:
		return ""
	}
}

// formatErrorSummary 返回 baseKey 的友好提示；管理员私聊中附带脱敏后的错误摘要。
func formatErrorSummary(c *sdk.ContinuationContext, baseKey string, err error) string {
	base := c.T(baseKey)
	if !showDiagnostics(c) {
		return base
	}

	summary := provider.SanitizeErrorSummary(err.Error())
	if summary == "" {
		return base
	}

	return base + "\n\n" + c.T("agent.diag.summary", "value", summary)
}

// formatServiceError 返回 baseKey 的友好提示；管理员私聊中只附带 errcode 码，不展示错误正文，
// 错误不带码时按 Unavailable 显示。
func formatServiceError(c *sdk.ContinuationContext, baseKey string, err error) string {
	base := c.T(baseKey)
	if !showDiagnostics(c) {
		return base
	}

	code := errcode.Of(err)
	if code == 0 {
		code = errcode.Unavailable
	}

	return base + "\n\n" + c.T("agent.diag.code", "code", code.String())
}

// showDiagnostics 只在 Core 管理员的私聊中附带诊断；群聊成员都能看到回复，模型名与上游摘要不应外露。
func showDiagnostics(c *sdk.ContinuationContext) bool {
	return c.Has(permissionapi.Admin) && c.ChatType() == message.ChatPrivate
}
