package execution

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
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

// FailedTurnNote 标记未成功结束的历史轮次。
const FailedTurnNote = "The turn failed"

// ErrEmptyReply 表示生成结束后没有可确认的投递。
var ErrEmptyReply = errors.New("the model returned no reply")

// FinishRound 以平台回执判断当前会话是否收到输出，包括插件工具自行发送的消息；
// 保留工具执行结果，移除可能含未发送正文的参数。
func FinishRound(h *hooks.Run, round *messaging.Round, err error) (bool, string, error) {
	delivered := false
	for _, d := range h.Deliveries() {
		delivered = delivered || d.Accepted != "" || len(d.Messages) > 0
	}
	for _, result := range h.ToolDeliveries {
		delivered = delivered || result.Session == h.Meta.Session && (result.Status == message.SendAccepted || result.Status == message.SendPartial)
	}
	builtin.PrepareHistory(round.ToolCalls)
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
		return false, "The model returned no reply", ErrEmptyReply
	case models.AttemptedModel(err):
		return delivered, "The model request failed", err
	case err != nil:
		return delivered, FailedTurnNote, err
	default:
		return delivered, "", nil
	}
}

// ToolStopNotice 使已投递总结的轮次也能单独说明停止原因。
func ToolStopNotice(ctx context.Context, err error, limit int64) string {
	switch {
	case errors.Is(err, ErrToolFailures):
		return i18n.T(ctx, "agent.tool_failures")
	case errors.Is(err, ErrToolLimit):
		return i18n.T(ctx, "agent.tool_limit", "limit", strconv.FormatInt(limit, 10))
	default:
		return ""
	}
}
