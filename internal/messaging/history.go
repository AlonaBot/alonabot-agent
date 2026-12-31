package messaging

import (
	"context"

	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/i18n"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// RecordBody 把逐条正文投递写入聊天历史，只保存平台确认的内容并标明未完整送达的状态。
func (r *Round) RecordBody(deliveries ...turnapi.Delivery) {
	entry := memory.Entry{Role: provider.RoleAssistant}
	for _, delivery := range deliveries {
		entry.Content += delivery.Accepted
		entry.MessageRefs = append(entry.MessageRefs, delivery.Messages...)
		if delivery.Unknown {
			entry.DeliveryStatus = memory.DeliveryUnknown
		} else if delivery.Failure != nil && entry.DeliveryStatus == "" {
			entry.DeliveryStatus = memory.DeliveryFailed
		}
	}
	if entry.Content != "" || entry.DeliveryStatus != "" {
		entry.MessageAccount = r.accountID
		r.RememberMessages(r.accountID, entry.MessageRefs)
		r.History = append(r.History, entry)
	}
}

// recordRich 先报告完整投递事实，再把确认接受的富消息片段写入聊天历史。
func (r *Round) recordRich(parts deliveryParts, receipt Receipt, delivery turnapi.Delivery) {
	// 1. 部分成功只从完整确认的片段还原正文，工具结果仍保留全部物理回执。
	refs := receipt.Confirmed
	if receipt.Status == receiptPartial {
		parts, receipt = parts.accepted(receipt)
		delivery.Accepted = parts.summary()
	}
	r.OnDelivery(delivery)
	r.RememberMessages(r.accountID, refs)

	// 2. 保存格式摘要及已接受操作的回执。
	if receipt.Accepted() || receipt.Status == receiptPartial && len(parts) > 0 {
		r.History = append(r.History, memory.Entry{Role: provider.RoleAssistant, Category: memory.RichCategory, MessageAccount: r.accountID, MessageRefs: refs, Content: delivery.Accepted + "\n" + MessageJSON(receipt)})
	}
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
	text := "The response body is your reply and is sent automatically to the current chat. Use SendMessage only for rich messages such as media, mentions, buttons, quotes or forwards. When an image or rich message completes the answer, call SendMessage alone with terminate=true and no body. For progress or intermediate sends, omit terminate or set it to false. Send exactly the requested number of messages. For an image-only request send just the image. Do not repeat delivered content or add a redundant confirmation. In groups, check the latest speaker_id. When the addressee needs clarification, prefer a real mention part with their platform user_id. Otherwise mentions and quotes are optional. Apply each reply style request (language, length, format) only to the person who made it unless they explicitly say it applies to everyone. Default to the current speaker's language, even if you just replied to someone else in another language. Use actual newline characters (\\n) directly in the response body for paragraphs and line-by-line lists. Adjacent text parts in SendMessage concatenate inline; put needed newlines inside a single text part."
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
	confirmed := make(map[uint32]bool)
	for _, part := range receipt.Parts {
		if part.Status == receiptAccepted {
			accepted.Parts = append(accepted.Parts, part)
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
	return selected, accepted
}

// RecordOutcome 将结束原因作为独立的历史标记，避免泄露服务错误或未投递的正文。
func (r *Round) RecordOutcome(reason string, delivered bool) {
	if !delivered {
		reason += ". No output was confirmed delivered"
	}
	r.History = append(r.History, memory.Entry{Role: provider.RoleAssistant, Content: "[" + reason + ".]"})
}

// RanTools 排除授权拒绝和追补跳过的操作，结果未知时仍提醒用户核对。
func (r *Round) RanTools() bool {
	for _, call := range r.ToolCalls {
		if call.Status != "denied" && call.Status != "skipped" {
			return true
		}
	}
	return false
}

// FailureNotice 提醒用户在重新发起任务前检查已有操作。
func FailureNotice(ctx context.Context, text string, ranTools bool) string {
	if ranTools {
		text += "\n" + i18n.T(ctx, "agent.partial_actions")
	}
	return text
}
