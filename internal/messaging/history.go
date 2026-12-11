package messaging

import (
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// RecordTools 将本轮所有调用按执行顺序附加到最后一个 assistant 条目，纯工具轮次也保存记录。
func (r *Round) RecordTools() {
	if len(r.ToolCalls) == 0 {
		return
	}
	if len(r.History) == 0 {
		r.History = append(r.History, memory.Entry{Role: provider.RoleAssistant})
	}
	r.History[len(r.History)-1].ToolCalls = append(r.History[len(r.History)-1].ToolCalls, r.ToolCalls...)
}

// FormattingInstructions 返回独立于用户人格的目标排版指引。
func (r *Round) FormattingInstructions() string {
	text := "Use actual newline characters (\\n) directly in the response body for paragraphs and line-by-line lists. Adjacent text parts in SendMessage concatenate inline; put needed newlines inside a single text part."
	for _, format := range r.description.Formats {
		if format.Name == string(message.StandardMarkdown) && format.Status == message.SupportUnsupported {
			return text + " This target declares markdown=unsupported. Write plain text with actual newlines; avoid Markdown syntax."
		}
	}
	return text
}
