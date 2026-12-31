package scheduled

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	agenttasks "github.com/AlonaBot/alonabot-agent/internal/tasks"
)

// runScheduled 运行后台轮次的钩子、压缩和工具。每次调用工具前发送累计正文，
// 循环退出后统一保存投递记录和工具调用摘要。
func (a *Service) runScheduled(c *sdk.TaskContext, key string, task agenttasks.ScheduledPrompt) (turnError error) {
	const historyPrefix = "task/"
	session := historyPrefix + key
	ctx := context.WithoutCancel(c)
	db, err := gormdb.Open(ctx)
	if err != nil {
		return err
	}
	lock := a.Memory.SessionLock(session)
	lock.Lock()
	initial, err := a.Memory.Settings(ctx, session, db)
	lock.Unlock()
	if err != nil {
		return err
	}
	call := scheduledCall{TaskContext: c, memory: a.Memory, db: db, settings: initial}
	attempt := &attempt{scheduledCall: call, task: task, key: key, session: session, round: &agentmessaging.Round{}, service: a}
	defer func() { turnError = attempt.notify(turnError) }()
	events := records.New(c, "", "", a.Services.Catalog.Sanitize)
	h, err := a.Services.Hooks.NewHookRun(c, hook.Meta{Session: task.Target.SID, Persona: c.Config().String(agentconfig.DefaultPersonaKey)}, []hook.TurnInput{{Text: task.Prompt}}, false, events)
	h.SkipSupported, h.HoldText = true, true
	attempt.events, attempt.hooks = events, h
	_, turnError = a.Executor.Execute(c, flow.Request{
		Wait: func(ctx context.Context) (func(), error) {
			if err != nil {
				return nil, err
			}
			events.MarkQueued()
			return a.Queue.Acquire(ctx, session)
		},
		Unstarted: func(cause error) error {
			if c.Err() != context.Canceled {
				return cause
			}
			if _, err := attempt.read(nil); err != nil {
				return errors.Join(cause, err)
			}
			return attempt.save(cause)
		},
		Prepare: func(completion *flow.Completion) (*flow.Round, error) {
			completion.Save = nil
			events.MarkRunning()
			history, err := attempt.read(completion)
			if err != nil {
				return nil, err
			}
			plan, err := attempt.prepare(history)
			completion.Silent = h.Skip
			return plan, err
		},
		Publish: func(_ agentapi.RunResult, err error) {
			h.AfterRun(c, err)
			events.Finish(h.Result.Text(), h.Skip || h.EndReason == agenthooks.Filtered, err)
		},
	})
	return turnError
}

// attempt 保留本次触发的历史代次和投递回执，等待取消时也能保存用户输入。
type attempt struct {
	scheduledCall
	service                         *Service
	task                            agenttasks.ScheduledPrompt
	key, session, header, usedModel string
	missingTarget                   bool
	events                          *records.Run
	hooks                           *agenthooks.Run
	round                           *agentmessaging.Round
}

// read 在出队或取消后复核代次，只有取得执行槽才读取对话正文。
func (t *attempt) read(completion *flow.Completion) ([]agentmemory.Entry, error) {
	c := t.TaskContext
	lock := t.memory.SessionLock(t.session)
	lock.Lock()
	defer lock.Unlock()
	settings, err := t.memory.Settings(context.WithoutCancel(c), t.session, t.db)
	if err != nil {
		return nil, err
	}
	if settings.ResetGeneration != t.settings.ResetGeneration {
		return nil, agentmemory.ErrConversationReset
	}
	t.settings = settings
	now := time.Now()
	scheduledAt := c.Event().Payload.(*message.ScheduledPayload).ScheduledAt.In(now.Location())
	t.header = fmt.Sprintf("[Scheduled task session=%q time=%s scheduled_at=%s]\n", t.task.Target.SID, now.Format(time.RFC3339), scheduledAt.Format(time.RFC3339))
	if completion == nil {
		return nil, nil
	}
	history, err := t.memory.ReadConversation(c, t.session)
	if err == nil || c.Err() == context.Canceled {
		completion.Save = t.save
	}
	return history, err
}
