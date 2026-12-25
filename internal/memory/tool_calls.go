package memory

import (
	"fmt"
	"strings"
)

// ToolCallRecord 保存可读工具名、原始操作键、终态、耗时及脱敏后有界参数和结果摘要。
type ToolCallRecord struct {
	Name          string `json:"name"`
	OriginalName  string `json:"original_name"`
	Status        string `json:"status"`
	DurationMs    int64  `json:"duration_ms"`
	ArgsSummary   string `json:"args_summary"`
	ResultSummary string `json:"result_summary"`
}

// ToolCallSummary 按执行顺序生成紧凑工具活动文本，跨 Provider 重放沿用安全摘要。
func ToolCallSummary(records []ToolCallRecord) string {
	var text strings.Builder
	for _, record := range records {
		fmt.Fprintf(&text, "\n[Tool %s (%s): %s, %d ms] args=%s result=%s", record.Name, record.OriginalName, record.Status, record.DurationMs, record.ArgsSummary, record.ResultSummary)
	}
	return text.String()
}

// toolRecordHeader 标明历史工具摘要和富消息回执由系统记录，新的操作仍须实际调用工具。
const toolRecordHeader = "[Record of tool calls and their statuses; written by the system, not by you or the user. Never write such records in a reply; new actions require a real tool call.]"
