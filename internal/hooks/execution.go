package hooks

import (
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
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
	h.Records.Send(start, execution.Report{Stage: records.StageContext, Status: records.Status(err), Body: body})
}

// deliveryEvent 只在回执明确确认正文时填写已送达内容。
func (h *Run) deliveryEvent(d turnapi.Delivery) {
	b := &execution.Body{Delivery: d.Text, Confirmed: d.Accepted}
	e := execution.Report{Stage: records.StageDelivery, Name: fmt.Sprintf("part-%d", len(h.deliveries)), Status: records.StatusSucceeded, Body: b}
	if d.Unknown {
		e.Status = "unknown"
	} else if d.Failure != nil {
		e.Status = records.StatusFailed
		e.ErrorCode = d.Failure.Code
		b.Error = d.Failure.Message
		if d.Accepted != "" || len(d.Messages) > 0 {
			e.Status = records.StatusPartial
		}
	}
	h.Records.Send(time.Now(), e)
}
