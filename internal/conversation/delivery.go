package conversation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/AlonaBot/AlonaBot/sdk/ai"
	agentcompression "github.com/AlonaBot/alonabot-agent/internal/compression"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// bindDelivery 在模型循环外打开一次会话流，完成前段回执后才发送媒体或继续调用工具。
func (t *interactive) bindDelivery(plan *flow.Round, scope agentmemory.CapabilityScope, catalog *tools.Catalog) {
	round, run, h := t.saved.Round, t.run, t.hooks
	plan.Deliver = func(advance func() error) error {
		return round.StreamConversation(func(emit func(agentmessaging.Delta) error) error {
			plan.Emit = emit
			h.DeliverMedia = func(data provider.InlineAttachment) (ai.Part, error) {
				if err := emit(agentmessaging.Delta{Flush: true}); err != nil {
					return ai.Part{}, err
				}
				if !run.BeginDelivery() {
					return ai.Part{}, context.Canceled
				}
				return round.DeliverMedia(data, "", nil)
			}
			return advance()
		}, h.Delivery)
	}
	plan.Finish = func(err error) error {
		if t.call.Err() != nil && err == nil {
			err = t.call.Err()
		}
		t.saved.Delivered, t.saved.Note, err = flow.FinishRound(h, round, err)
		t.replied = t.saved.Delivered
		round.RecordCapabilities(scope, catalog.RequestedTools())
		if t.call.Err() != nil {
			return t.call.Err()
		}
		if err == nil {
			return nil
		}
		return t.reportFailure(err, plan.CallLimit)
	}
}

// reportFailure 记录已经向用户解释的原始错误，保留提示本身的投递错误。
func (t *interactive) reportFailure(providerError error, limit int64) error {
	c, a, id := t.call.Parent, t.service, t.run.ID()
	switch {
	case errors.Is(providerError, flow.ErrEmptyReply):
		t.reported = providerError
		return t.reply(c.T("agent.empty_reply"))
	case errors.Is(providerError, flow.ErrToolFailures), errors.Is(providerError, flow.ErrToolLimit):
		t.reported = providerError
		return t.reply(flow.ToolStopNotice(c, providerError, limit))
	case errors.Is(providerError, agentcompression.ErrCompression):
		t.reported = providerError
		reason := provider.SanitizeErrorSummary(a.Models.Sanitize(providerError.Error()))
		slog.Error(fmt.Sprintf("Agent [%s] run %s could not compress the conversation: %s", c.Instance(), id, reason), "error", reason)
		return t.reply(models.FormatErrorSummary(c, "agent.compression_error", providerError))
	case models.AttemptedModel(providerError):
		t.reported = providerError
		slog.Debug(fmt.Sprintf("Agent [%s] run %s exhausted its model attempts", c.Instance(), id), "reason", models.ProviderErrorCategory(providerError))
		return t.reply(models.FormatProviderError(c, providerError, t.saved.ImagesRejected))
	default:
		return providerError
	}
}
