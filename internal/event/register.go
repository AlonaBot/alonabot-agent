// Package event 登记普通消息、群内追补和按钮事件。
package event

import (
	"log/slog"
	"sync"

	"github.com/AlonaBot/AlonaBot/sdk"
	eventapi "github.com/AlonaBot/AlonaBot/sdk/event"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	ruleapi "github.com/AlonaBot/AlonaBot/sdk/rule"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
)

// Messages 只接收已通过路由过滤的消息和按钮。
type Messages interface {
	Message(*sdk.MessageContext) error
	FollowUp(*sdk.MessageContext) error
	Choose(*sdk.ContinuationContext, string) error
}

// Register 仅在普通消息成功申请延续后停止传播，群内追补允许其他路由继续处理。
func Register(p *sdk.Plugin, messages Messages, model func(string) *models.Model) {
	p.OnButton(agentmessaging.AgentChoice).Permission(permissionapi.User).Continue().Handle(messages.Choose)
	var missingChatModel sync.Once // 同一 Agent 实例只提示一次，避免未配置模型时逐条刷屏。
	p.OnMessage().Filter(eventapi.MessageFilter{TriggersConfig: agentconfig.TriggersKey, WakeWordsConfig: agentconfig.WakeWordsKey}).Rule(ruleapi.NotCommand()).Handle(func(c *sdk.MessageContext) error {
		if !c.Config().Bool(agentconfig.ConversationEnabledKey) {
			return nil
		}
		if !agentmessaging.AcceptMessage(c.Event(), c.Config().Bool(agentconfig.RespondToBareMentionKey) || c.Config().Bool(agentconfig.MergeMessagesKey)) {
			return nil
		}
		selected := model(c.Config().String(agentconfig.ChatModelKey))
		if selected == nil || selected.ModelType != agentconfig.ModelChat {
			missingChatModel.Do(func() {
				slog.Warn("Agent skipped a triggered conversation because no default chat model is available; set a default chat model on the WebUI Models page")
			})
			return nil
		}
		if err := messages.Message(c); err != nil {
			return err
		}
		c.StopPropagation()
		return nil
	})
	// 未点名的消息只旁听本人的有效窗口，其他路由仍可处理。
	p.OnMessage().ID("follow-up").Filter(eventapi.MessageFilter{ChatTypes: []message.ChatType{message.ChatGroup}}).Rule(ruleapi.NotCommand()).Handle(func(c *sdk.MessageContext) error {
		if !c.Config().Bool(agentconfig.ConversationEnabledKey) {
			return nil
		}
		if !agentmessaging.AcceptMessage(c.Event(), false) {
			return nil
		}
		return messages.FollowUp(c)
	})
}
