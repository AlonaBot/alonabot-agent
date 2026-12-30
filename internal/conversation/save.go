package conversation

import (
	"context"
	"errors"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
)

// saveCancelled 只处理尚未建立钩子快照的取消。用户取消后仍需保留输入。
func (t *interactive) saveCancelled(err error) error {
	if t.call.Err() == nil {
		return err
	}
	_, saveErr := t.run.Save(t.call.Parent, t.saved)
	if saveErr != nil {
		return errors.Join(err, saveErr)
	}
	return err
}

// save 先保存已确认的投递，再在同一代次记录实际使用的模型。
func (t *interactive) save(turnError error) error {
	h, c, call := t.hooks, t.call.Parent, t.call
	if h.Skip {
		t.replied = true
		return turnError
	}

	if t.saved.Note == "" && (turnError != nil || t.reported != nil) {
		t.saved.Note = flow.FailedTurnNote
	}
	var saveErr error
	h.HistoryWritten, saveErr = t.run.Save(c, t.saved)
	if t.usedModel != "" && call.Err() == nil && !errors.Is(saveErr, agentmemory.ErrConversationReset) {
		lock := t.service.Memory.SessionLock(t.session)
		lock.Lock()
		modelErr := call.CheckGeneration()
		if modelErr == nil {
			modelErr = t.service.Memory.RecordUsedModel(context.WithoutCancel(c), t.db, t.session, t.usedModel)
		}
		lock.Unlock()
		saveErr = errors.Join(saveErr, modelErr)
	}
	if saveErr != nil {
		turnError = errors.Join(turnError, saveErr)
	}
	return turnError
}

// afterRun 向钩子同时提供已提示的错误和收尾错误。
func (t *interactive) afterRun(err error) agentapi.RunResult {
	h := t.hooks
	h.AfterRun(t.call.Parent, errors.Join(t.reported, err))
	t.silent = h.Skip || h.EndReason == agenthooks.Filtered
	return h.Result
}

// publish 只结束已经入队的记录，收集阶段可能已消费整次输入。
func (t *interactive) publish(result agentapi.RunResult, err error) {
	if t.events != nil {
		t.events.Finish(result.Text(), t.silent, errors.Join(t.reported, err))
	}
}
