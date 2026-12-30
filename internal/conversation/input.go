package conversation

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// InteractiveInput 在原调用中选定追补目标并预留输入位置，按钮沿用已有延续。
type InteractiveInput struct {
	ContinueInput  func(dispatch.InputHandler, func(*sdk.ContinuationContext, *dispatch.Position) error) error
	Converse       func(*sdk.ContinuationContext, *dispatch.Position, message.Chain, bool, string, *turn.Run) error
	FollowUpTarget func(*sdk.CommandContext, string) (*turn.Run, error)
	FollowUpWindow func(*sdk.MessageContext) (*turn.Run, error)
}

// Ask 按显式命令接纳正文，保留命令到达次序。
func (a InteractiveInput) Ask(c *sdk.CommandContext, text message.Chain) error {
	return a.ContinueInput(c, func(parent *sdk.ContinuationContext, position *dispatch.Position) error {
		return a.Converse(parent, position, text, true, "", nil)
	})
}

// SubmitFollowUp 先复核目标，再申请延续。接纳时再次核对轮次和重置代次。
func (a InteractiveInput) SubmitFollowUp(c *sdk.CommandContext, action string, content message.Chain) error {
	target, err := a.FollowUpTarget(c, action)
	if err != nil {
		return err
	}
	return a.ContinueInput(c, func(parent *sdk.ContinuationContext, position *dispatch.Position) error {
		return a.Converse(parent, position, content, true, action, target)
	})
}

// Message 处理已经通过触发条件的普通消息。
func (a InteractiveInput) Message(c *sdk.MessageContext) error {
	return a.ContinueInput(c, func(parent *sdk.ContinuationContext, position *dispatch.Position) error {
		return a.Converse(parent, position, nil, false, "", nil)
	})
}

// FollowUp 只接纳发起人窗口内的群消息，窗口关闭时跳过。
func (a InteractiveInput) FollowUp(c *sdk.MessageContext) error {
	target, err := a.FollowUpWindow(c)
	if err != nil || target == nil {
		return err
	}
	return a.ContinueInput(c, func(parent *sdk.ContinuationContext, position *dispatch.Position) error {
		return a.Converse(parent, position, nil, false, "", target)
	})
}

// Choose 把按钮标签作为显式输入交给当前延续。
func (a InteractiveInput) Choose(c *sdk.ContinuationContext, label string) error {
	return a.Converse(c, nil, message.Chain{message.Text(label)}, true, "", nil)
}
