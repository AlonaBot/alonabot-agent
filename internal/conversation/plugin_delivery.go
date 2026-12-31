package conversation

import (
	"context"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"slices"
	"strings"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// pluginDelivery 每段发送前在登记锁内认领，追补到达后只丢弃尚未尝试发送的后缀。
func (a *Responses) pluginDelivery(execution *turn.Execution, h *agenthooks.Run, outcome *turn.Outcome, round *agentmessaging.Round, catalog *tools.Catalog, stream models.ConversationStream) *flow.Round {
	c := execution.Call
	var assistant strings.Builder
	publish := func(event turnapi.Event) {
		event.RequestID = h.Meta.RequestID
		execution.Publish(event)
	}
	round.OnDelivery = func(delivery turnapi.Delivery) {
		h.Delivery(delivery)
		execution.Progress(outcome.Snapshot(h))
		publish(turnapi.Event{Kind: turnapi.Sent, Delivery: &delivery})
	}
	discardDraft := func(remaining string) {
		// OnResponse 已记录完整步骤，只从汇总中移除追补作废的后缀。
		parts := slices.Clone(h.Result.Content)
		for n := len(remaining); n > 0 && len(parts) > 0; {
			last := &parts[len(parts)-1]
			if last.Media != nil {
				break
			}
			if n < len(last.Text) {
				last.Text = last.Text[:len(last.Text)-n]
				break
			}
			n -= len(last.Text)
			parts = parts[:len(parts)-1]
		}
		h.Result.Content = parts
		execution.Progress(outcome.Snapshot(h))
	}
	flush := func() error {
		defer assistant.Reset()
		if assistant.Len() == 0 {
			return nil
		}
		if execution.Run.Pending() {
			discardDraft(assistant.String())
			return nil
		}
		text := assistant.String()
		chunks, err := agentmessaging.SplitDeliveryText(text, round.TextLimit())
		if err != nil {
			return err
		}

		publish(turnapi.Event{Kind: turnapi.OutputReady, Part: new(ai.Text(text))})
		var deliveries []turnapi.Delivery
		defer func() { round.RecordBody(deliveries...) }()
		for _, chunk := range chunks {
			if !execution.Run.BeginDelivery() {
				if execution.Run.Pending() {
					discardDraft(text)
				}
				return nil
			}
			text = text[len(chunk):]
			result, err := c.SendTo(c.Session(), message.Text(chunk))
			delivery := agentmessaging.SentDelivery(chunk, result, err)
			round.OnDelivery(delivery)
			deliveries = append(deliveries, delivery)
			if err != nil {
				return err
			}
		}

		return nil
	}

	h.DeliverMedia = func(data provider.InlineAttachment) (ai.Part, error) {
		if execution.Run.Pending() {
			return ai.Part{}, context.Canceled
		}
		if err := flush(); err != nil {
			return ai.Part{}, err
		}
		if !execution.Run.BeginDelivery() {
			return ai.Part{}, context.Canceled
		}
		return round.DeliverMedia(data, execution.Run.Caller(), func(part ai.Part) {
			publish(turnapi.Event{Kind: agentapi.ContentDelta, Part: &part})
			publish(turnapi.Event{Kind: turnapi.OutputReady, Part: &part})
		})
	}
	// 每次调用前复核代次，重置后停止同批剩余工具，也不发布其开始事件。
	toolEvent := func(event agentapi.RunEvent) error {
		if event.Kind == agentapi.ToolStarted {
			if err := c.CheckGeneration(); err != nil {
				return err
			}
		}
		publish(turnapi.Event{RunEvent: event})
		return nil
	}
	emit := func(delta agentmessaging.Delta) error {
		if delta.Flush {
			return flush()
		}
		assistant.WriteString(delta.Text)
		publish(turnapi.Event{Kind: agentapi.ContentDelta, Part: new(ai.Text(delta.Text))})
		return nil
	}
	if c.Config().Bool(agentconfig.ToolSearchKey) {
		builtin.EnableSearch(catalog)
	}
	return &flow.Round{Context: c,
		Review: a.Approval.Review(c.Config(), c.Session(), c.User(), func(context.Context) (provider.Message, error) {
			return execution.Run.ReviewInput(execution.Input.Review), nil
		}),
		CallLimit: c.Config().Int(agentconfig.ToolCallLimitKey),
		Generate:  stream, Catalog: catalog, Hooks: flow.BindHooks(h),
		Emit: emit, Records: &round.ToolCalls, Publish: toolEvent,
	}
}
