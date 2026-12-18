package hooks

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/records"
)

// contextEvent 首次记录历史与输入，后续只记录系统注入，避免将本轮工具结果和回复归入历史。
func (h *Run) contextEvent(start time.Time, system string, messages []hook.Message, err error) {
	body := &execution.Body{Context: system}
	if err != nil {
		body.Error = err.Error()
	} else if h.Meta.Iteration <= 1 {
		history := slices.Clone(messages)
		for i := range history {
			history[i].Replay = nil
		}
		raw, encodeErr := json.Marshal(struct {
			System   string         `json:"system"`
			Messages []hook.Message `json:"messages"`
		}{system, history})
		if encodeErr != nil {
			err = encodeErr
			body.Error = err.Error()
		} else {
			body.Context = string(raw)
		}
	}
	h.Records.Send(start, execution.Report{Stage: "context", Status: records.Status(err), Body: body})
}

// deliveryEvent 只在回执明确确认正文时填写已送达内容。
func (h *Run) deliveryEvent(d agent.TurnDelivery, receipts []messaging.Receipt) {
	b := &execution.Body{Delivery: d.Text}
	e := execution.Report{Stage: "delivery", Name: fmt.Sprintf("part-%d", len(h.deliveries)), Status: "succeeded", Body: b}
	if d.Failure == nil {
		b.Confirmed = d.Text
	} else {
		e.Status = "failed"
		e.ErrorCode = d.Failure.Code
		b.Error = d.Failure.Message
		for _, receipt := range receipts {
			if receipt.Status == "partial" || receipt.Accepted() || len(receipt.Confirmed) > 0 {
				e.Status = "partial"
				b.Confirmed = receipt.ConfirmedText
				break
			}
			if receipt.Status == "unknown" {
				e.Status = "unknown"
			}
		}
	}
	h.Records.Send(time.Now(), e)
}
