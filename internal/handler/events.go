package handler

import (
	"log/slog"
	"sync"

	"github.com/AlonaBot/AlonaBot/sdk"
	eventapi "github.com/AlonaBot/AlonaBot/sdk/event"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	ruleapi "github.com/AlonaBot/AlonaBot/sdk/rule"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/conversation"
	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// inputRoutes 保留入站到达顺序，交互延续只持有自己的输入位置。
type inputRoutes struct {
	ContinueInput func(dispatch.InputHandler, func(*sdk.ContinuationContext, *dispatch.Position) error) error
	Converse      func(*sdk.ContinuationContext, *dispatch.Position, message.Chain, bool, string, *turn.Run) error
}

// registerEvents 登记按钮、消息路由、群内追补和定时任务。
func registerEvents(p *sdk.Plugin, a inputRoutes, model func(string) *models.Model, inWindow func(*sdk.MessageContext) (*turn.Run, error), scheduled func(*sdk.TaskContext, tasks.ScheduledPrompt) error) {
	p.OnTask(tasks.AgentTask).Handle(scheduled)
	p.OnButton(agentmessaging.AgentChoice).Permission(permissionapi.User).Continue().Handle(func(c *sdk.ContinuationContext, label string) error {
		return a.Converse(c, nil, message.Chain{message.Text(label)}, true, "", nil)
	})
	var missingChatModel sync.Once // 同一 Agent 实例只提示一次，避免未配置模型时逐条刷屏。
	p.OnMessage().Filter(eventapi.MessageFilter{TriggersConfig: "triggers", WakeWordsConfig: "wake_words"}).Rule(ruleapi.NotCommand()).Handle(func(c *sdk.MessageContext) error {
		if !c.Config().Bool(conversation.Enabled) {
			return nil
		}
		if !agentmessaging.AcceptMessage(c.Event(), c.Config().Bool("respond_to_bare_mention") || c.Config().Bool("merge_messages")) {
			return nil
		}
		selected := model(c.Config().String("chat_model"))
		if selected == nil || selected.ModelType != agentconfig.ModelChat {
			missingChatModel.Do(func() {
				slog.Warn("Agent skipped a triggered conversation because no default chat model is available; set a default chat model on the WebUI Models page")
			})
			return nil
		}
		if err := a.ContinueInput(c, func(c *sdk.ContinuationContext, position *dispatch.Position) error {
			return a.Converse(c, position, nil, false, "", nil)
		}); err != nil {
			return err
		}
		c.StopPropagation()
		return nil
	})
	// 未点名的消息只旁听本人的有效窗口，其他路由仍可处理。
	p.OnMessage().ID("follow-up").Filter(eventapi.MessageFilter{ChatTypes: []message.ChatType{message.ChatGroup}}).Rule(ruleapi.NotCommand()).Handle(func(c *sdk.MessageContext) error {
		if !c.Config().Bool(conversation.Enabled) {
			return nil
		}
		if !agentmessaging.AcceptMessage(c.Event(), false) {
			return nil
		}
		r, err := inWindow(c)
		if err != nil || r == nil {
			return err
		}
		return a.ContinueInput(c, func(parent *sdk.ContinuationContext, position *dispatch.Position) error {
			return a.Converse(parent, position, nil, false, "", r)
		})
	})
}
