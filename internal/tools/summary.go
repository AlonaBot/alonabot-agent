package tools

import (
	"unicode/utf8"
)

// ConfirmSummary 在 UTF-8 字符边界截取 Core 确认摘要，并标明省略内容。
func ConfirmSummary(summary string) string {
	if len(summary) <= ToolSummaryBytes {
		return summary
	}
	const omitted = "…"
	end := ToolSummaryBytes - len(omitted)
	for !utf8.RuneStart(summary[end]) {
		end--
	}
	return summary[:end] + omitted
}
