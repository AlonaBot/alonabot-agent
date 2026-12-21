package runtime

import (
	"errors"
	"log/slog"

	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

const failedTurnNote = "The turn failed"

var errEmptyReply = errors.New("the model returned no reply")

// finishRound 以平台回执判断整轮是否有输出，保留工具执行结果，移除可能含未发送正文的参数。
func finishRound(h *hooks.Run, round *messaging.Round, err error) (bool, string, error) {
	delivered := false
	for _, d := range h.Deliveries() {
		delivered = delivered || d.Accepted != "" || len(d.Messages) > 0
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
	switch {
	case err == nil && !delivered:
		slog.Warn("Agent received no reply from the model and delivered no content", "run", h.Meta.RunID, "tool_calls", len(round.ToolCalls))
		return false, "The model returned no reply", errEmptyReply
	case models.AttemptedModel(err) && !errors.Is(err, models.ErrModelUsage):
		return delivered, "The model request failed", err
	case err != nil:
		return delivered, failedTurnNote, err
	default:
		return delivered, "", nil
	}
}
