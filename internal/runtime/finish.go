package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"

	"github.com/AlonaBot/AlonaBot/sdk/i18n"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/toolloop"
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
		switch round.ToolCalls[i].Name {
		case builtin.SendMessageToolName, builtin.EditMessageToolName:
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
		detail := fmt.Sprintf("Agent run %s delivered no content after %d tool calls", h.Meta.RunID, len(round.ToolCalls))
		for i := len(h.Result.Steps) - 1; i >= 0; i-- {
			if model := h.Result.Steps[i].Model; model != nil {
				detail += fmt.Sprintf(" (model %s, stop reason %q)", model.Model, model.StopReason)
				break
			}
		}
		slog.Warn(detail, "run", h.Meta.RunID, "tool_calls", len(round.ToolCalls))
		return false, "The model returned no reply", errEmptyReply
	case models.AttemptedModel(err):
		return delivered, "The model request failed", err
	case err != nil:
		return delivered, failedTurnNote, err
	default:
		return delivered, "", nil
	}
}

// toolStopNotice 使已投递总结的轮次也能单独说明停止原因。
func toolStopNotice(ctx context.Context, err error, limit int64) string {
	switch {
	case errors.Is(err, toolloop.ErrToolFailures):
		return i18n.T(ctx, "agent.tool_failures")
	case errors.Is(err, toolloop.ErrToolLimit):
		return i18n.T(ctx, "agent.tool_limit", "limit", strconv.FormatInt(limit, 10))
	default:
		return ""
	}
}
