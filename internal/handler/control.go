package handler

import (
	"context"
	"errors"
	"strconv"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// controls 同时为菜单和实际执行复核目标轮次。
type controls struct {
	inputRoutes
	Control    func(turn.ControlActor, string) (*turn.Run, int, bool, error)
	StopRun    func(context.Context, *turn.Run) (bool, bool, error)
	BusyPolicy func(*sdk.CommandContext, *turn.Run, string) (string, string, error)
}

// busy 在会话内读写调用者自己的忙碌策略。
func (s controls) busy(c *sdk.CommandContext, args struct {
	Policy *string `arg:"policy"`
}) error {
	var value string
	if args.Policy != nil {
		value = *args.Policy
	}
	c.StopPropagation()
	r, n, ok, err := s.Control(c, "busy")
	if err != nil {
		return err
	}
	if r == nil && n == 0 {
		return reply.Markdown(c, c.T("agent.status.none"))
	}
	if !ok {
		return reply.Markdown(c, c.T("agent.missed"))
	}
	value, phase, err := s.BusyPolicy(c, r, value)
	if errors.Is(err, turn.ErrPolicy) {
		return reply.Markdown(c, c.T("agent.busy_invalid"))
	}
	if err != nil {
		return err
	}
	return reply.Markdown(c, c.T("agent.busy_state", "policy", reply.InlineCode(value), "phase", reply.Escape(c.T("agent.phase."+phase)), "count", strconv.Itoa(n)))
}

// stop 复核目标后等待已认领的工具退出，再报告未知结果。
func (s controls) stop(c *sdk.CommandContext) error {
	c.StopPropagation()
	r, _, ok, err := s.Control(c, "stop")
	if err != nil {
		return err
	}
	if !ok {
		return reply.Markdown(c, c.T("agent.status.none"))
	}
	unknown, ranTools, err := s.StopRun(c, r)
	if err != nil {
		return err
	}
	text := c.T("agent.stopped")
	if unknown {
		text = c.T("agent.stop_unknown")
	}
	return reply.Markdown(c, messaging.FailureNotice(c, text, ranTools))
}

// adjust 无参数排队只查询数量，提交追补时在原始事件到达处预留输入位置。
func (s controls) adjust(c *sdk.CommandContext, action string, chain message.Chain) error {
	c.StopPropagation()
	r, n, ok, err := s.Control(c, action)
	if err != nil {
		return err
	}
	if !ok {
		if action == flow.PolicyQueue {
			return reply.Markdown(c, c.T("agent.status.none"))
		}
		return reply.Markdown(c, c.T("agent.missed"))
	}
	if action == flow.PolicyQueue && len(chain) == 0 {
		return reply.Markdown(c, c.T("agent.queue_count", "count", strconv.Itoa(n)))
	}
	return s.ContinueInput(c, func(parent *sdk.ContinuationContext, position *dispatch.Position) error {
		return s.Converse(parent, position, chain, true, action, r)
	})
}
