package tools

import (
	"encoding/json"
	"regexp"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// 安全摘要遮蔽的凭据词和完整字段名。
const (
	secretField        = "secret"
	passwordField      = "password"
	tokenField         = "token"
	apiKeyField        = "api_key"
	authorizationField = "authorization"
	headersField       = "headers"
	environmentField   = "env"
)

const (
	argumentSummaryLimit = 200
	resultSummaryLimit   = 300
)

// Redact 遮蔽 JSON 字段、文本凭据和 URL。
func Redact(raw string) string {
	var value any
	if json.Unmarshal([]byte(raw), &value) == nil {
		redactValue(value)
		encoded, err := json.Marshal(value)
		if err == nil {
			raw = string(encoded)
		}
	}
	raw = sensitiveAssignment.ReplaceAllString(raw, `${1}"[REDACTED]"`)
	return provider.SanitizeErrorSummary(raw)
}

// SafeSummary 在写入日志和会话前清除凭据，并按 Unicode 码点截取摘要。
func SafeSummary(raw string, limit int) string {
	text := Redact(raw)
	runes := []rune(text)
	if len(runes) > limit {
		text = string(runes[:limit-1]) + "…"
	}
	return text
}

// redactValue 就地遮蔽 JSON 对象中的凭据字段，数组元素递归使用同一规则。
func redactValue(value any) {
	switch value := value.(type) {
	case map[string]any:
		for key, entry := range value {
			normalized := strings.ToLower(strings.ReplaceAll(key, "-", "_"))
			if strings.Contains(normalized, secretField) || strings.Contains(normalized, passwordField) || strings.Contains(normalized, tokenField) || strings.Contains(normalized, apiKeyField) || normalized == authorizationField || normalized == headersField || normalized == environmentField {
				value[key] = "[REDACTED]"
			} else {
				redactValue(entry)
			}
		}
	case []any:
		for _, entry := range value {
			redactValue(entry)
		}
	}
}

var sensitiveAssignment = regexp.MustCompile(`(?i)("?(?:api[_-]?key|password|secret|access[_-]?token|authorization)"?\s*[:=]\s*)("(?:\\.|[^"\\])*"|[^\s,;}]+)`)
