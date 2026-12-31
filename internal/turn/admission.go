package turn

import (
	"context"
	"io"
	"maps"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
	"gorm.io/gorm"
)

// Admission 保存交互输入和需要等待的前驱。登记成功后调用方负责调用 Close。
type Admission struct {
	Run          *Run
	Input        *agentmessaging.TurnInput
	predecessor  <-chan struct{}
	*Reservation // 同一发起人的轮次按接纳顺序进入历史执行队列。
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
	if incoming.Action == flow.PolicySteer {
		policy = flow.PolicyAuto
	}
	if policy == "" {
		policy, err = busyPolicy(c, db)
		if err != nil {
			return nil, err
		}
	}

	service.mutex.Lock()
	active, _ := service.selectTargetAndCountQueued(c, incoming.Session, incoming.Action)
	path := "message"
	if active != nil && incoming.Action != flow.PolicyQueue {
		path += "." + id
	}
	service.mutex.Unlock()
	var save agentmessaging.SaveFile
	if c.User() != "" && c.Has(permissionapi.Admin) {
		allowed, err := service.shellAvailable(c)
		if err != nil {
			return nil, reply.Markdown(c, models.FormatServiceError(c, "agent.tools_error", err))
		}
		if allowed {
			save = func(filename string, content io.Reader) (string, error) {
				return service.memory.SaveAttachment(c, incoming.Session, filename, content)
			}
		}
	}
	input, err := service.inputs.ReadConversationInput(c, incoming.Chain, incoming.Explicit, path, save, service.models.AttachmentModalities(incoming.Model))
	if err != nil {
		return nil, reply.Markdown(c, models.FormatErrorSummary(c, "agent.input_error", err))
	}

	// 2. 在媒体读取后复核代次，再决定追补或单独排队。
	lock := service.memory.SessionLock(incoming.Session)
	run := &Run{
		id: id, cancel: cancel, done: make(chan struct{}), result: turnapi.Result{Status: turnapi.Queued},
		target:  turnTarget{sid: c.Session(), instance: c.Instance(), adapterID: c.AdapterID(), historyKey: incoming.Session, Generation: incoming.ResetGeneration},
		service: service, owner: c.User(), admitted: incoming.Arrived, State: flow.NewState(&service.mutex, id, false, incoming.Model.AcceptsImages()),
	}
	run.deferred = incoming.Action == flow.PolicyQueue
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
	active, _ = service.selectTargetAndCountQueued(c, incoming.Session, incoming.Action)
	missed := incoming.Expected != nil && (incoming.Expected.target.Generation != incoming.ResetGeneration || incoming.Expected.target.historyKey != incoming.Session || incoming.Action != flow.PolicyQueue && incoming.Expected != active)
	if incoming.Action == "" && active != nil && active.Expired(incoming.Arrived) {
		active = nil
		missed = incoming.Expected != nil
	}
	if missed || incoming.Action == flow.PolicyInterrupt && (active == nil || active.Stage() != flow.Waiting) {
		service.mutex.Unlock()
		if incoming.Action == "" {
			return nil, nil
		}
		return nil, reply.Markdown(c, c.T("agent.missed"))
	}
	if active != nil && active.target.Generation == incoming.ResetGeneration && active.Accepts(incoming.Action, policy) && (incoming.Action != "" || !service.hasQueued(active)) {
		input.Text = agentmessaging.EventHeader(c.Event(), c.Config().Bool(agentconfig.ShowGroupNameKey)) + input.Text
		err = active.Offer(*input, policy, incoming.Arrived)
		service.mutex.Unlock()
		if err != nil {
			return nil, reply.Markdown(c, c.T("agent.no_vision"))
		}
		if incoming.Action != "" {
			return nil, reply.Markdown(c, c.T("agent.adjusted"))
		}
		return nil, nil
	}
	if incoming.Action == flow.PolicySteer || incoming.Action == flow.PolicyInterrupt {
		service.mutex.Unlock()
		return nil, reply.Markdown(c, c.T("agent.missed"))
	}
	if incoming.Action == "" && !incoming.Explicit && c.Config().Bool(agentconfig.MergeMessagesKey) {
		run.Merge(incoming.Arrived, time.Duration(c.Config().Float(agentconfig.MergeQuietSecondsKey)*float64(time.Second)), time.Duration(c.Config().Float(agentconfig.MergeMaxSecondsKey)*float64(time.Second)))
	}
	// 收集中的前驱尚未占用历史槽，显式排队须等它完成再入槽。
	admission := &Admission{Run: run, Input: input}
	if incoming.Action == flow.PolicyQueue && (incoming.Expected.Stage() == flow.Collecting || incoming.Expected.Stage() == flow.Queued) {
		admission.predecessor = incoming.Expected.done
	}
	admission.Reservation = Reserve(service.sessions, incoming.Session, run.owner, id)
	service.runs[id] = run
	service.mutex.Unlock()
	return admission, nil
}

// hasQueued 在登记锁内检查同一发起人是否已有较晚的普通消息在排队，此时追补当前轮次会越过它。
func (service *Service) hasQueued(active *Run) bool {
	for _, r := range service.runs {
		if r.Live() && r.Stage() == flow.Queued && !r.deferred && r.owner == active.owner && r.target.historyKey == active.target.historyKey && r.target.sid == active.target.sid && r.target.instance == active.target.instance {
			return true
		}
	}
	return false
}

// Close 在执行退出后移除交互轮次，唤醒显式排队的后继。
func (a *Admission) Close(cause error, silent, failed bool) {
	a.Release()
	run := a.Run
	service := run.service
	service.mutex.Lock()
	defer service.mutex.Unlock()
	run.End(cause, silent, failed)
	service.forget(run.id)
	close(run.done)
}

// Collect 合并收集期内的追补，按原顺序处理空提及与前驱等待。返回 false 时调用方结束本轮。
func (a *Admission) Collect(ctx context.Context, c *sdk.ContinuationContext, explicit bool) (bool, error) {
	run, input := a.Run, a.Input
	additions, err := run.Collect(ctx, func(ctx context.Context) (func(), error) {
		return run.service.sessions.AcquireInput(ctx, run.target.sid, run.owner)
	})
	if err != nil {
		return false, err
	}
	for _, part := range additions {
		for _, pos := range part.Positions {
			input.Positions = append(input.Positions, len(input.Text)+1+pos)
		}
		input.Text += "\n" + part.Text
		if part.MessageAccount == input.MessageAccount {
			input.MessageRefs = append(input.MessageRefs, part.MessageRefs...)
		}
		input.MediaPaths = append(input.MediaPaths, part.MediaPaths...)
		if input.Review == nil || part.Review == nil {
			input.Review = nil
		} else {
			input.Review.Content += "\n" + part.Review.Content
			input.Review.Images = append(input.Review.Images, part.Review.Images...)
		}
		input.Images = append(input.Images, part.Images...)
		input.Inline = append(input.Inline, part.Inline...)
		input.Media = append(input.Media, part.Media...)
		input.ImagePaths = append(input.ImagePaths, part.ImagePaths...)
		maps.Copy(input.Attachments, part.Attachments)
	}
	if !explicit && strings.TrimSpace(input.Text) == "" {
		if !agentmessaging.MentionOnly(c.Event()) || !c.Config().Bool(agentconfig.RespondToBareMentionKey) {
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

// Caller 返回提交插件的认证身份，交互轮次为空。
func (r *Run) Caller() string { return r.caller }

// InteractiveCall 让交互投递沿用登记时的会话代次和本轮取消信号。
func (r *Run) InteractiveCall(ctx context.Context, c *sdk.ContinuationContext) Call {
	return Call{Context: ctx, Parent: c, Target: r.target, memory: r.service.memory}
}
