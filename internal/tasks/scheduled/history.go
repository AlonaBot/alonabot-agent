package scheduled

import (
	"context"
	"errors"
	"fmt"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// save 保留取消与重载的不同记录，重置过的历史不再追加。
func (t *attempt) save(turnError error) error {
	c, task, key, session, h, round := t.TaskContext, t.task, t.key, t.session, t.hooks, t.round
	ctx := context.WithoutCancel(c)
	if h.Skip {
		return turnError
	}
	cancelled := c.Err() == context.Canceled
	if cancelled && turnError == nil {
		turnError = context.Canceled
	}
	delivered, note, runErr := flow.FinishRound(h, round, turnError)
	if delivered && round.SendError != nil {
		runErr = errors.Join(runErr, round.SendError)
		if note == "" {
			note = flow.FailedTurnNote
		}
	}
	if errors.Is(runErr, agentmemory.ErrConversationReset) {
		turnError = runErr
		return turnError
	}
	user := agentmemory.Entry{Role: provider.RoleUser, Content: task.Prompt, EventHeader: t.header}
	if cancelled && t.service.TaskRuns.UserCancelled(key) {
		note = "The user cancelled the scheduled task"
	} else if cancelled {
		instance, _, _, _, _ := message.ParseSID(task.Target.SID)
		pending := turn.Interruption{RunID: t.events.ID, Session: session, SID: task.Target.SID, Instance: instance, Generation: t.settings.ResetGeneration, Input: user, Delivered: delivered}
		turnError = errors.Join(runErr, pending.Store(ctx, round))
		return turnError
	}
	if note != "" {
		round.RecordOutcome(note, delivered)
	}
	lock := t.memory.SessionLock(session)
	lock.Lock()
	var err error
	defer lock.Unlock()
	h.HistoryWritten, err = t.memory.AppendImages(ctx, t.db, session, t.settings.ResetGeneration, user, round.History, nil)
	turnError = errors.Join(runErr, err)
	if t.usedModel != "" && !errors.Is(err, agentmemory.ErrConversationReset) {
		turnError = errors.Join(turnError, t.memory.RecordUsedModel(ctx, t.db, session, t.usedModel))
	}
	return turnError
}

// notify 在钩子和记录发布后发送必要的失败提示，保留已有投递错误。
func (t *attempt) notify(turnError error) error {
	c, task, key, call, round := t.TaskContext, t.task, t.key, t.scheduledCall, t.round
	if turnError == nil || errors.Is(turnError, agentmemory.ErrConversationReset) || c.Err() != nil || t.missingTarget || errcode.Of(turnError) == errcode.PermissionDenied {
		return turnError
	}
	// SendMessage 通过工具回执返回失败，保留原始错误码以免向失效目标再次发送。
	if code := errcode.Of(round.SendError); code == errcode.NotFound || code == errcode.PermissionDenied {
		return turnError
	}
	text := flow.ToolStopNotice(c, turnError, c.Config().Int(agentconfig.ToolCallLimitKey))
	if text == "" {
		text = c.T("agent.scheduled_failed", "task", key)
	}
	text = agentmessaging.FailureNotice(c, text, round.RanTools())
	if _, notifyErr := call.SendTo(task.Target.SID, message.Text(text)); notifyErr != nil && !errors.Is(notifyErr, agentmemory.ErrConversationReset) {
		turnError = errors.Join(turnError, fmt.Errorf("send scheduled failure notice: %w", notifyErr))
	}
	return turnError
}
