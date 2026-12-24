package runtime

import (
	"errors"
	"log/slog"

	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

const failedTurnNote = "The turn failed"

var errEmptyReply = errors.New("the model returned no reply")

// finishRound 以平台回执判断当前会话是否收到输出，包括插件工具自行发送的消息；
// 保留工具执行结果，移除可能含未发送正文的参数。
func finishRound(h *hooks.Run, round *messaging.Round, err error) (bool, string, error) {
	delivered := false
	for _, d := range h.Deliveries() {
		delivered = delivered || d.Accepted != "" || len(d.Messages) > 0
	}
	for _, result := range h.ToolDeliveries {
		delivered = delivered || result.Session == h.Meta.Session && (result.Status == message.SendAccepted || result.Status == message.SendPartial)
	}
	for i := range round.ToolCalls {
		if round.ToolCalls[i].Name == builtin.SendMessageToolName {
			round.ToolCalls[i].ArgsSummary = ""
		}
	}
	round.RecordTools()
	if !delivered {
		err = errors.Join(err, round.SendError)
	}
	if delivered || err != nil {
		h.EndReason = ""
	}
	switch {
	case h.EndReason != "":
		return false, h.EndReason, nil
	case err == nil && !delivered:
		slog.Warn("Agent received no reply from the model and delivered no content", "run", h.Meta.RunID, "tool_calls", len(round.ToolCalls))
		return false, "The model returned no reply", errEmptyReply
	case models.AttemptedModel(err):
		return delivered, "The model request failed", err
	case err != nil:
		return delivered, failedTurnNote, err
	default:
		return delivered, "", nil
	}
}
