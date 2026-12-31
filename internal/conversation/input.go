package conversation

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
	"github.com/AlonaBot/alonabot-agent/internal/service"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// HasChatModel 供事件入口在接管消息前确认当前配置可用。
func (a *Service) HasChatModel(c *sdk.MessageContext) bool {
	return service.ChatModel(a.Services.Bind(c)) != nil
}

// enqueue 在原调用中占位，使用 SDK 新建的延续执行轮次。
func (a *Service) enqueue(c dispatch.InputHandler, incoming turn.Incoming) error {
	return a.Inputs.ContinueInput(c, func(parent *sdk.ContinuationContext, position *dispatch.Position) error {
		return a.converse(parent, position, incoming)
	})
}

// Ask 按显式命令接纳正文，保留命令到达次序。
func (a *Service) Ask(c *sdk.CommandContext, text message.Chain) error {
	return a.enqueue(c, turn.Incoming{Chain: text, Explicit: true})
}

// SubmitFollowUp 先复核目标，再申请延续。接纳时再次核对轮次和重置代次。
func (a *Service) SubmitFollowUp(c *sdk.CommandContext, action string, content message.Chain) error {
	target, err := a.Turns.FollowUpTarget(c, action)
	if err != nil {
		return err
	}
	return a.enqueue(c, turn.Incoming{Chain: content, Explicit: true, Action: action, Expected: target})
}

// Message 处理已经通过触发条件的普通消息。
func (a *Service) Message(c *sdk.MessageContext) error {
	return a.enqueue(c, turn.Incoming{})
}

// FollowUp 只接纳发起人窗口内的群消息，窗口关闭时跳过。
func (a *Service) FollowUp(c *sdk.MessageContext) error {
	target, err := a.Turns.FollowUpWindow(c)
	if err != nil || target == nil {
		return err
	}
	return a.enqueue(c, turn.Incoming{Expected: target})
}

// Choose 把按钮标签作为显式输入交给当前延续。
func (a *Service) Choose(c *sdk.ContinuationContext, label string) error {
	return a.converse(c, nil, turn.Incoming{Chain: message.Chain{message.Text(label)}, Explicit: true})
}
