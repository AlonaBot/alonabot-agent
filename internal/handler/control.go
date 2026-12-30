package handler

import (
	"errors"
	"strconv"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// ControlCommands 仅接收命令正文、菜单可用性和用户可见的操作结果。
type ControlCommands struct {
	Ask              func(*sdk.CommandContext, message.Chain) error
	SubmitFollowUp   func(*sdk.CommandContext, string, message.Chain) error
	CommandAvailable func(*sdk.CheckContext, string) (bool, error)
	QueueCount       func(*sdk.CommandContext) (int, error)
	StopCurrent      func(*sdk.CommandContext) (bool, bool, error)
	BusyPolicy       func(*sdk.CommandContext, string) (turn.BusyState, error)
}

// busy 在会话内读写调用者自己的忙碌策略。
func (s ControlCommands) busy(c *sdk.CommandContext, args struct {
	Policy *string `arg:"policy"`
}) error {
	c.StopPropagation()
	state, err := s.BusyPolicy(c, commandText(args.Policy))
	if errors.Is(err, turn.ErrNoTarget) {
		return reply.Markdown(c, c.T("agent.status.none"))
	}
	if errors.Is(err, turn.ErrControlDenied) {
		return reply.Markdown(c, c.T("agent.missed"))
	}
	if errors.Is(err, turn.ErrPolicy) {
		return reply.Markdown(c, c.T("agent.busy_invalid"))
	}
	if err != nil {
		return err
	}
	return reply.Markdown(c, c.T("agent.busy_state", "policy", reply.InlineCode(state.Policy), "phase", reply.Escape(c.T("agent.phase."+state.Phase)), "count", strconv.Itoa(state.Queued)))
}

// stop 根据工具是否已运行或结果未知展示停止提示。
func (s ControlCommands) stop(c *sdk.CommandContext) error {
	c.StopPropagation()
	unknown, ranTools, err := s.StopCurrent(c)
	if errors.Is(err, turn.ErrNoTarget) {
		return reply.Markdown(c, c.T("agent.status.none"))
	}
	if err != nil {
		return err
	}
	text := c.T("agent.stopped")
	if unknown {
		text = c.T("agent.stop_unknown")
	}
	return reply.Markdown(c, messaging.FailureNotice(c, text, ranTools))
}

// queryQueue 区分无目标和排队数为零的回复。
func (s ControlCommands) queryQueue(c *sdk.CommandContext) error {
	count, err := s.QueueCount(c)
	if errors.Is(err, turn.ErrNoTarget) {
		return reply.Markdown(c, c.T("agent.status.none"))
	}
	if err != nil {
		return err
	}
	return reply.Markdown(c, c.T("agent.queue_count", "count", strconv.Itoa(count)))
}

// submitFollowUp 对未命中目标的排队和即时追补分别提示。
func (s ControlCommands) submitFollowUp(c *sdk.CommandContext, action string, chain message.Chain) error {
	err := s.SubmitFollowUp(c, action, chain)
	if errors.Is(err, turn.ErrNoTarget) {
		if action == turn.QueueCommand {
			return reply.Markdown(c, c.T("agent.status.none"))
		}
		return reply.Markdown(c, c.T("agent.missed"))
	}
	return err
}
