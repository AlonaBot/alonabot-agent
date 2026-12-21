package turn

import (
	"context"
	"maps"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"gorm.io/gorm"
)

// Admission 保存交互输入和需要等待的前驱。登记成功后调用方负责调用 Close。
type Admission struct {
	Run         *Run
	Input       *agentmessaging.TurnInput
	predecessor <-chan struct{}
}

// Incoming 保存读取媒体前确定的会话代次、模型和触发信息。
type Incoming struct {
	Session         string
	ResetGeneration uint64
	Model           *models.Model
	Chain           message.Chain
	Explicit        bool
	Action          string
	Expected        *Run      // Expected 指向触发时匹配的轮次，读取媒体后须复核接纳窗口。
	Arrived         time.Time // Arrived 使用进入输入队列前的时间判断收集期限。
}

// Admit 在发起人的输入槽内读取媒体并决定合并或登记。已处理的追补和错过窗口的消息返回空登记。
func (service *Service) Admit(c *sdk.ContinuationContext, db *gorm.DB, incoming Incoming, cancel context.CancelFunc) (*Admission, error) {
	// 1. 读取策略并区分追补附件的来源路径。
	id, err := newTurnID()
	if err != nil {
		return nil, err
	}
	policy := incoming.Action
	if incoming.Action == policySteer {
		policy = policyAuto
	}
	if policy == "" {
		policy, err = busyPolicy(c, db)
		if err != nil {
			return nil, err
		}
	}

	service.mutex.Lock()
	active, _ := service.current(c, incoming.Session, incoming.Action)
	path := "message"
	if active != nil && incoming.Action != policyQueue {
		path += "." + id
	}
	service.mutex.Unlock()
	input, err := agentmessaging.ReadConversationInput(c, incoming.Chain, incoming.Explicit, path)
	if err != nil {
		return nil, c.Reply(models.FormatErrorSummary(c, "agent.input_error", err))
	}

	// 2. 在媒体读取后复核代次，再决定追补或单独排队。
	lock := service.memory.SessionLock(incoming.Session)
	run := &Run{
		id: id, cancel: cancel, done: make(chan struct{}), status: agentapi.TurnQueued,
		target:       turnTarget{sid: c.Session(), instance: c.Instance(), adapterID: c.AdapterID(), historyKey: incoming.Session, Generation: incoming.ResetGeneration},
		controlState: controlState{service: service, owner: c.User(), admitted: incoming.Arrived, phase: queued, vision: incoming.Model.AcceptsImages()},
	}
	run.initializeTask(c.ProfileID(), incoming.Model)

	// 放开历史锁前取得登记锁，确保重置能找到刚接纳的轮次。
	lock.Lock()
	latest, err := service.memory.Settings(c, incoming.Session, db)
	if err != nil || latest.ResetGeneration != incoming.ResetGeneration {
		lock.Unlock()
		return nil, err
	}
	service.mutex.Lock()
	lock.Unlock()
	active, _ = service.current(c, incoming.Session, incoming.Action)
	missed := incoming.Expected != nil && (incoming.Expected.target.Generation != incoming.ResetGeneration || incoming.Expected.target.historyKey != incoming.Session || incoming.Action != policyQueue && incoming.Expected != active)
	if incoming.Action == "" && active != nil && active.phase == collecting && (!incoming.Arrived.Before(active.deadline) || !incoming.Arrived.Before(active.maximum)) {
		active = nil
		missed = incoming.Expected != nil
	}
	if missed || incoming.Action == policyInterrupt && (active == nil || active.phase != waiting) {
		service.mutex.Unlock()
		if incoming.Action == "" {
			return nil, nil
		}
		return nil, c.Reply(c.T("agent.missed"))
	}
	if active != nil && active.target.Generation == incoming.ResetGeneration && active.accepts(incoming.Action, policy) {
		err = active.offer(*input, policy, incoming.Arrived)
		service.mutex.Unlock()
		if err != nil {
			return nil, c.Reply(c.T("agent.no_vision"))
		}
		if incoming.Action != "" {
			return nil, c.Reply(c.T("agent.adjusted"))
		}
		return nil, nil
	}
	if incoming.Action == policySteer || incoming.Action == policyInterrupt {
		service.mutex.Unlock()
		return nil, c.Reply(c.T("agent.missed"))
	}
	if incoming.Action == "" && !incoming.Explicit && c.Config().Bool("merge_messages") {
		run.setPhase(collecting)
		run.wake = make(chan struct{}, 1)
		run.quiet = time.Duration(c.Config().Float("merge_quiet_seconds") * float64(time.Second))
		run.deadline = incoming.Arrived.Add(run.quiet)
		run.maximum = incoming.Arrived.Add(time.Duration(c.Config().Float("merge_max_seconds") * float64(time.Second)))
	}
	// 收集中的前驱尚未占用历史槽，显式排队须等它完成再入槽。
	admission := &Admission{Run: run, Input: input}
	if incoming.Action == policyQueue && (incoming.Expected.phase == collecting || incoming.Expected.phase == queued) {
		admission.predecessor = incoming.Expected.done
	}
	service.runs[id] = run
	service.mutex.Unlock()
	return admission, nil
}

// Close 在执行退出后移除交互轮次，唤醒显式排队的后继。
func (a *Admission) Close() {
	run := a.Run
	service := run.service
	service.mutex.Lock()
	defer service.mutex.Unlock()
	run.finished = true
	service.forget(run.id)
	close(run.done)
}

// Collect 合并收集期内的追补，按原顺序处理空提及与前驱等待。返回 false 时调用方结束本轮。
func (a *Admission) Collect(ctx context.Context, c *sdk.ContinuationContext, explicit bool) (bool, error) {
	run, input := a.Run, a.Input
	if run.wake != nil {
		additions, err := run.collect(ctx)
		if err != nil {
			return false, err
		}
		for _, part := range additions {
			input.Text += "\n" + part.Text
			input.Images = append(input.Images, part.Images...)
			input.Media = append(input.Media, part.Media...)
			input.ImagePaths = append(input.ImagePaths, part.ImagePaths...)
			input.References = append(input.References, part.References...)
			maps.Copy(input.Attachments, part.Attachments)
		}
	}
	if !explicit && strings.TrimSpace(input.Text) == "" {
		if !agentmessaging.MentionOnly(c.Event()) || !c.Config().Bool("respond_to_bare_mention") {
			return false, nil
		}
		input.Text = c.T("agent.mention_only")
	}
	if a.predecessor != nil {
		select {
		case <-a.predecessor:
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	return true, nil
}

// ID 返回本轮在队列、钩子和记录中共用的标识。
func (r *Run) ID() string { return r.id }

// InteractiveCall 让交互投递沿用登记时的会话代次和本轮取消信号。
func (r *Run) InteractiveCall(ctx context.Context, c *sdk.ContinuationContext) Call {
	return Call{Context: ctx, Parent: c, Target: r.target, memory: r.service.memory}
}
