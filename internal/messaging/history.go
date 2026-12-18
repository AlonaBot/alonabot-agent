package messaging

import (
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// RecordTurnBody 按原始单个文本片段核对插件轮次的正文投递。
func (r *Round) RecordTurnBody(text string, receipt Receipt) {
	r.recordTurnDelivery(deliveryParts{{text: text}}, receipt, "")
}

// recordTurnDelivery 只把确认接受的内容写入聊天历史，平台未给出 ID 时仍保留正文。
func (r *Round) recordTurnDelivery(parts deliveryParts, receipt Receipt, category string) {
	// 1. 部分成功时按物理回执匹配原始片段。同一片段有未确认的操作时，无法推断送达的子串。
	refs := receipt.Confirmed
	if !receipt.Accepted() {
		if receipt.Status != receiptPartial {
			return
		}
		var selected deliveryParts
		selected, receipt = parts.accepted(receipt)
		refs = receipt.Confirmed
		if len(selected) == 0 {
			return
		}
		parts = selected
	}

	// 2. 正文保存原文，富消息保存格式摘要及已接受操作的回执。
	content := parts[0].text
	if category == "rich" {
		content = parts.summary() + "\n" + MessageJSON(receipt)
	}
	r.History = append(r.History, memory.Entry{Role: provider.RoleAssistant, Category: category, Content: content, References: refs})
}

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

// accepted 按原始片段还原全部确认的内容和对应回执。
func (parts deliveryParts) accepted(receipt Receipt) (deliveryParts, Receipt) {
	accepted := Receipt{Status: receiptPartial}
	var refs []string
	confirmed := make(map[uint32]bool)
	for _, part := range receipt.Parts {
		if part.Status == receiptAccepted {
			accepted.Parts = append(accepted.Parts, part)
			refs = append(refs, part.MessageReferences...)
		}
		for _, index := range part.Segments {
			if _, seen := confirmed[index]; !seen || part.Status != receiptAccepted {
				confirmed[index] = part.Status == receiptAccepted
			}
		}
	}
	var selected deliveryParts
	for i, part := range parts {
		if confirmed[uint32(i)] {
			selected = append(selected, part)
		}
	}
	accepted.Confirmed = refs
	return selected, accepted
}
