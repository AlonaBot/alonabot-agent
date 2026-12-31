package handler

import (
	"errors"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/AlonaBot/sdk/permission"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// RegisterCommands 集中登记所有命令，菜单与执行时共用相同的权限判定。
func RegisterCommands(p *sdk.Plugin, settings SettingsCommands, control ControlCommands, history HistoryCommands) {
	registerControls(p, control)
	p.Command("ask").Permission(permission.User).Description("Ask the agent").Menu().Handle(func(c *sdk.CommandContext, args struct {
		Text message.Chain `arg:"text"`
	}) error {
		c.StopPropagation()
		return control.Ask(c, args.Text)
	})
	registerQueries(p, control, history)
	registerSettings(p, settings)
	registerReset(p, settings, history)
}

func registerQueries(p *sdk.Plugin, control ControlCommands, history HistoryCommands) {
	p.Command("compact").Permission(permission.User).AvailableWhen(canManageConversation).Description("Compact this conversation, optionally specifying preservation priorities").Menu().Handle(func(c *sdk.CommandContext, args struct {
		Focus *string `arg:"focus,raw"`
	}) error {
		c.StopPropagation()
		err := history.Compact(c, commandText(args.Focus), replyCompaction)
		if errors.Is(err, turn.ErrControlDenied) {
			return reply.Markdown(c, c.T("agent.missed"))
		}
		return err
	})
	p.Command(turn.StatusCommand).Permission(permission.User).Description("Show your current task and context usage").Menu().AvailableWhen(func(c *sdk.CheckContext) (bool, error) {
		return control.CommandAvailable(c, turn.StatusCommand)
	}).Handle(history.status)
	p.Command("usage").Permission(permission.User).Description("Show your model usage").Menu().Handle(history.usage)
}

func registerReset(p *sdk.Plugin, settings SettingsCommands, history HistoryCommands) {
	p.Command("new").Alias("reset").Permission(permission.User).AvailableWhen(canManageConversation).Description("Clear this conversation").Menu().Handle(func(c *sdk.CommandContext) error {
		c.StopPropagation()
		err := history.Reset(c)
		if errors.Is(err, turn.ErrControlDenied) {
			return reply.Markdown(c, c.T("agent.missed"))
		}
		if err != nil {
			return err
		}
		return reply.Markdown(c, settings.formatResetReply(c))
	})
}

func registerSettings(p *sdk.Plugin, a SettingsCommands) {
	p.Command("agent", "on").Permission(permission.Admin).Description("Enable the Agent for all chats using the current profile").Handle(func(c *sdk.CommandContext) error {
		return a.toggleAgent(c, true)
	})
	p.Command("agent", "off").Permission(permission.Admin).Description("Disable the Agent for all chats using the current profile").Handle(func(c *sdk.CommandContext) error {
		return a.toggleAgent(c, false)
	})
	p.Command("persona").Permission(permission.Admin).Description("List personas or select one for the active preset").Menu().Handle(a.selectPersona)
	p.Command("provider").Permission(permission.Admin).Description("List chat models or select one for the active preset").Menu().Handle(a.selectModel)
	p.Command("profile").Permission(permission.Admin).Description("Show or select a configuration profile").Menu().Handle(a.selectProfile)
	p.Command("think").Permission(permission.User).AvailableWhen(canManageConversation).Description("Show or set the thinking level of the current chat model").Menu().Handle(a.selectThinkingLevel)
}

// registerControls 保留排队命令的可选参数，其余追补命令要求正文。
func registerControls(p *sdk.Plugin, s ControlCommands) {
	for _, spec := range []struct{ name, description string }{
		{turn.BusyCommand, "Show or set your busy policy"},
		{turn.QueueCommand, "List your queue or add a follow-up"},
		{turn.SteerCommand, "Adjust your current task"},
		{turn.InterruptCommand, "Restart a pending model request with new input"},
		{turn.StopCommand, "Stop the current task"},
	} {
		action := spec.name
		route := p.Command(action).Permission(permission.User).Description(spec.description).Menu().AvailableWhen(func(c *sdk.CheckContext) (bool, error) {
			return s.CommandAvailable(c, action)
		})
		switch action {
		case turn.BusyCommand:
			route.Handle(s.busy)
		case turn.StopCommand:
			route.Handle(s.stop)
		case turn.QueueCommand:
			route.Handle(func(c *sdk.CommandContext, args struct {
				Content *message.Chain `arg:"content"`
			}) error {
				c.StopPropagation()
				if args.Content == nil || len(*args.Content) == 0 {
					return s.queryQueue(c)
				}
				return s.submitFollowUp(c, action, *args.Content)
			})
		default:
			route.Handle(func(c *sdk.CommandContext, args struct {
				Content message.Chain `arg:"content"`
			}) error {
				c.StopPropagation()
				return s.submitFollowUp(c, action, args.Content)
			})
		}
	}
}
