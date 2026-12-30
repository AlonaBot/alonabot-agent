package handler

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/AlonaBot/sdk/permission"
	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// registerCommands 集中登记所有命令，菜单与执行时共用相同的权限判定。
func registerCommands(p *sdk.Plugin, a settingsCommands, s controls, q queries, compact compaction) {
	registerControls(p, s)
	p.Command("ask").Permission(permission.User).Description("Ask the agent").Menu().Handle(func(c *sdk.CommandContext, args struct {
		Text message.Chain `arg:"text"`
	}) error {
		c.StopPropagation()
		return s.ContinueInput(c, func(c *sdk.ContinuationContext, position *dispatch.Position) error {
			return s.Converse(c, position, args.Text, true, "", nil)
		})
	})
	p.Command("compact").Permission(permission.User).AvailableWhen(canManageConversation).Description("Compact this conversation, optionally specifying preservation priorities").Menu().Handle(compact.compact)
	p.Command(turn.StatusCommand).Permission(permission.User).Description("Show your current task and context usage").Menu().AvailableWhen(func(c *sdk.CheckContext) (bool, error) {
		if c.Caller() == "" {
			return true, nil
		}
		state, _, _, err := q.OwnTask(c)
		return state.Task.RunID != "", err
	}).Handle(q.status)
	p.Command("usage").Permission(permission.User).Description("Show your model usage").Menu().Handle(usage)
	p.Command("agent", "on").Permission(permission.Admin).Description("Enable the Agent for all chats using the current profile").Handle(func(c *sdk.CommandContext) error {
		c.StopPropagation()
		return a.SetAgent(c, true)
	})
	p.Command("agent", "off").Permission(permission.Admin).Description("Disable the Agent for all chats using the current profile").Handle(func(c *sdk.CommandContext) error {
		c.StopPropagation()
		return a.SetAgent(c, false)
	})
	p.Command("persona").Permission(permission.Admin).Description("List personas or select one for the active preset").Menu().Handle(a.selectPersona)
	p.Command("provider").Permission(permission.Admin).Description("List chat models or select one for the active preset").Menu().Handle(a.selectModel)
	p.Command("profile").Permission(permission.Admin).Description("Show or select a configuration profile").Menu().Handle(a.selectProfile)
	p.Command("think").Permission(permission.User).AvailableWhen(canManageConversation).Description("Show or set the thinking level of the current chat model").Menu().Handle(a.selectThinkingLevel)
	p.Command("new").Alias("reset").Permission(permission.User).AvailableWhen(canManageConversation).Description("Clear this conversation").Menu().Handle(func(c *sdk.CommandContext) error {
		c.StopPropagation()
		if !turn.ManagesHistory(c) {
			return reply.Markdown(c, c.T("agent.missed"))
		}
		key, err := memory.ConversationKey(c)
		if err != nil {
			return err
		}
		if err := a.Memory.ResetConversation(c, key, a.ResetRuns); err != nil {
			return err
		}
		return reply.Markdown(c, a.formatResetReply(c))
	})
}

// registerControls 保留排队命令的可选参数，其余追补命令要求正文。
func registerControls(p *sdk.Plugin, s controls) {
	for _, spec := range []struct{ name, description string }{
		{"busy", "Show or set your busy policy"},
		{flow.PolicyQueue, "List your queue or add a follow-up"},
		{flow.PolicySteer, "Adjust your current task"},
		{flow.PolicyInterrupt, "Restart a pending model request with new input"},
		{"stop", "Stop the current task"},
	} {
		action := spec.name
		route := p.Command(action).Permission(permission.User).Description(spec.description).Menu().AvailableWhen(func(c *sdk.CheckContext) (bool, error) {
			r, n, ok, err := s.Control(c, action)
			if r == nil && (action == "stop" || action == flow.PolicyQueue || action == "busy" && n == 0) {
				return c.Caller() == "", err
			}
			return ok, err
		})
		switch action {
		case "busy":
			route.Handle(s.busy)
		case "stop":
			route.Handle(s.stop)
		default:
			if action == flow.PolicyQueue {
				route.Handle(func(c *sdk.CommandContext, args struct {
					Content *message.Chain `arg:"content"`
				}) error {
					if args.Content == nil {
						return s.adjust(c, action, nil)
					}
					return s.adjust(c, action, *args.Content)
				})
			} else {
				route.Handle(func(c *sdk.CommandContext, args struct {
					Content message.Chain `arg:"content"`
				}) error {
					return s.adjust(c, action, args.Content)
				})
			}
		}
	}
}
