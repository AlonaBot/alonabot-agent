package messaging

import (
	"encoding/json"

	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// 消息工具对外返回的回执状态。
const (
	receiptAccepted     = "accepted"
	receiptUnknown      = "unknown"
	receiptRejected     = "rejected"
	receiptNotAttempted = "not_attempted"
	receiptPartial      = "partial"
)

// Receipt 保留一条逻辑消息的完整物理投递状态、失败和已确认句柄。
type Receipt struct {
	Confirmed []string          `json:"-"` // SDK 汇总去重的已确认句柄，包括无法还原物理片段的部分成功。
	Status    string            `json:"status"`
	Parts     []messageDelivery `json:"parts"` // SDK 未返回结果时为空。
	Error     string            `json:"error,omitempty"`
}

// Accepted 判断投递回执是否记录为全部接受。
func (r Receipt) Accepted() bool { return r.Status == receiptAccepted }

// messageDelivery 记录一次物理投递，片段下标沿用 SDK 回执。
type messageDelivery struct {
	Index             uint32   `json:"part_index"` // 物理投递的从零开始的序号。
	Segments          []uint32 `json:"segments"`   // 从零开始；富消息发送时对应原始 parts，可一次覆盖多项。
	Status            string   `json:"status"`
	MessageReferences []string `json:"message_refs"`              // 仅包含平台确认返回 ID 后构造的完整句柄。
	IDsUnavailable    bool     `json:"ids_unavailable,omitempty"` // 平台声明 ID 不可用，或 accepted 却没有返回 ID。
	Error             string   `json:"error,omitempty"`
	ResendSafe        bool     `json:"resend_safe,omitempty"` // 仅明确拒绝或尚未尝试的投递可补发。
}

// SendReceipt 将实际发送结果与错误转换为完整物理回执。
func SendReceipt(result *message.SendResult, err error) Receipt {
	receipt := Receipt{Status: receiptUnknown, Parts: []messageDelivery{}}
	if err != nil {
		receipt.Error = err.Error()
	}
	if result == nil {
		return receipt
	}
	receipt.Confirmed = result.Refs()
	receipt.Status = map[message.SendStatus]string{message.SendAccepted: receiptAccepted, message.SendPartial: receiptPartial, message.SendRejected: receiptRejected, message.SendUnknown: receiptUnknown}[result.Status]
	for _, part := range result.PartResults {
		delivery := messageDelivery{Index: part.PartIndex, Segments: part.SegmentIndexes, Status: partStatus(part.Status), MessageReferences: []string{}}
		if part.Status == message.PartAccepted {
			for _, id := range part.PlatformMessageIDs {
				delivery.MessageReferences = append(delivery.MessageReferences, message.Ref(result.Session, id))
			}
		}
		delivery.IDsUnavailable = part.MessageIDsUnavailable || part.Status == message.PartAccepted && len(delivery.MessageReferences) == 0
		delivery.ResendSafe = part.Status == message.PartRejected || part.Status == message.PartNotAttempted
		if part.Error != nil {
			delivery.Error = part.Error.Error()
		}
		receipt.Parts = append(receipt.Parts, delivery)
	}
	return receipt
}

func partStatus(status message.PartStatus) string {
	return map[message.PartStatus]string{message.PartAccepted: receiptAccepted, message.PartRejected: receiptRejected, message.PartUnknown: receiptUnknown, message.PartNotAttempted: receiptNotAttempted}[status]
}

// receiptResult 将逐项回执原样写入工具正文和结构化结果，保留失败时已确认的操作。
func receiptResult(receipt any, failed bool) tools.AgentToolResult {
	text := MessageJSON(receipt)
	result := tools.TextResult(text)
	result.Details = json.RawMessage(text)
	result.StructuredContent = result.Details
	result.IsError = failed
	return result
}
