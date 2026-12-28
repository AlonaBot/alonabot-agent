package turn

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	platformapi "github.com/AlonaBot/AlonaBot/sdk/platform"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	sendapi "github.com/AlonaBot/AlonaBot/sdk/send"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/dispatch"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/generation"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// Outcome 汇总一轮后台对话的结论，终态与失败快照由轮次服务补齐。
type Outcome struct {
	Result  turnapi.Result
	Err     error
	Skipped bool
}

// Execution 固定一轮后台对话的输入、目标身份与控制入口。
type Execution struct {
	HistoryKey  string
	Instruction string
	Metadata    map[string]string
	Input       agentmessaging.TurnInput
	predecessor <-chan struct{} // predecessor 仅追加轮次等待，先于会话排队。
	Call        Call
	Publish     func(turnapi.Event) // Publish 把正文、投递与工具事件交给订阅者。
	Run         *Run
	Progress    func(turnapi.Result) // Progress 保存尚未终止时已累计的模型与投递结果，供 Result 提前返回。
}

// Snapshot 复制当前会话步骤与投递事实，供保留结果在终止前逐步可见。
func (o Outcome) Snapshot(h *agenthooks.Run) turnapi.Result {
	run := h.Result
	run.Steps = slices.Clone(run.Steps)
	return turnapi.Result{Model: o.Result.Model, Run: run, Deliveries: h.Deliveries()}
}

// Service 拥有轮次状态、控制入口与事件订阅。
type Service struct {
	configuration *agentconfig.Configuration
	models        *models.Registry
	memory        *agentmemory.Store
	sessions      *dispatch.Queues
	estimate      func(*models.Model, provider.Request) int

	mutex    sync.Mutex
	endedIDs map[string]struct{}
	runs     map[string]*Run // runs 按 ID 保存排队中、执行中和保留中的轮次。
}

// Run 保存一轮的相位、保留结果、控制入口与订阅者，字段由 Service.mutex 保护。
type Run struct {
	id         string
	target     turnTarget  // target 保留原会话、历史键与重置代次，追加时使用新延续的可信身份。
	startTimer *time.Timer // 延续开始或轮次提前结束时停止等待。
	caller     string
	status     turnapi.Status
	result     turnapi.Result
	cancel     context.CancelFunc
	controlState
	subs            []*turnSubscriber
	ended           turnapi.Event             // ended 在发布期间保存下一序号和最近请求，关闭 done 前固定终态。
	ranTools        bool                      // done 关闭后供停止命令读取。
	pluginCancelled bool                      // 仅 turn.Handle.Cancel 由调用插件发起。
	stopContext     context.Context           // 旧实例收尾沿用 OnStop 的截止时间。
	pendingInput    *agentmessaging.TurnInput // 供延续开始前取消或排队退出时保存输入。
	cancelled       bool                      // cancelled 记录调用方请求取消，用于与插件中断区分。
	interrupted     bool                      // interrupted 记录插件关闭导致的中止。
	closing         bool                      // closing 表示本轮不再接受新的转向输入。
	finished        bool
	done            chan struct{}
}

// turnSubscriber 是一次事件订阅；events 由轮次顺序写入，done 关闭后丢弃后续事件。
type turnSubscriber struct {
	events chan turnapi.Event
	done   chan struct{}
}

// turnTarget 固定原会话的存储与投递目标，供 FollowUp 复用。
type turnTarget struct {
	sid         string
	instance    string
	adapterID   string
	historyKey  string
	Generation  uint64
	ReadProfile bool // 本次可信调用是否允许向目标注入发起人档案。
}

// Call 以可取消的延续调用工具与记忆服务，显式目标只改变会话作用域。
type Call struct {
	context.Context
	Parent    *sdk.ContinuationContext
	Target    turnTarget
	memory    *agentmemory.Store
	reentrant bool
}

// Reentrant 沿用提交 RPC 的重入标记，避免工具和钩子重入时再次派发钩子。
func (c Call) Reentrant() bool { return c.reentrant }

// CheckSettings 拒绝重置前提交的轮次，防止旧输入进入新会话。
func (t turnTarget) CheckSettings(settings agentmemory.Settings) error {
	if settings.ResetGeneration != t.Generation {
		return agentmemory.ErrConversationReset
	}
	return nil
}

// CheckGeneration 在模型请求、工具调用和投递前核对提交时的历史代次。
func (c Call) CheckGeneration() error {
	settings, err := turnSettings(c, c.memory, c.Target.historyKey)
	if err != nil {
		return err
	}
	return c.Target.CheckSettings(settings)
}

// turnSettings 读取目标会话的当前代次，供提交与投递核对。
func turnSettings(ctx context.Context, memory *agentmemory.Store, key string) (agentmemory.Settings, error) {
	db, err := gormdb.Open(ctx)
	if err != nil {
		return agentmemory.Settings{}, err
	}
	return memory.Settings(ctx, key, db)
}

// Config 读取当前延续的 Profile 配置。
func (c Call) Config() config.Config { return c.Parent.Config() }

// T 使用当前延续的翻译资源。
func (c Call) T(key string, args ...any) string { return c.Parent.T(key, args...) }

// AdapterFor 通过服务延续的调用身份解析本轮显式目标。
func (c Call) AdapterFor(sid string) (*platformapi.Client, error) {
	return c.Parent.AdapterFor(sid)
}

// AdapterID 返回目标会话所属平台。
func (c Call) AdapterID() string { return c.Target.adapterID }

// Session 返回本轮目标会话的 SID。
func (c Call) Session() string { return c.Target.sid }

// Instance 返回本轮目标会话的适配器实例。
func (c Call) Instance() string { return c.Target.instance }

// User 返回当前延续的可信用户标识，无 Actor 时为空。
func (c Call) User() string { return c.Parent.User() }

// SendTo 在会话锁内核对代次并投递，使正文、富消息与重置有明确的先后顺序。
func (c Call) SendTo(sid string, content message.Content, options ...sendapi.Options) (*message.SendResult, error) {
	if err := c.Err(); err != nil {
		return nil, err
	}
	lock := c.memory.SessionLock(c.Target.historyKey)
	lock.Lock()
	defer lock.Unlock()
	if err := c.CheckGeneration(); err != nil {
		return nil, err
	}
	if err := c.Err(); err != nil {
		return nil, err
	}
	return c.Parent.SendTo(sid, content, options...)
}

// Stop 取消在途轮次并等待其收尾，未完成的轮次标记为插件中断。
func (s *Service) Stop(ctx context.Context) error {
	// 1. 先把全部在途轮次标记为中断并取消，排队中的轮次不再开始执行。
	s.mutex.Lock()
	var waits []chan struct{}
	var pending []*Run
	for _, run := range s.runs {
		if run.finished {
			continue
		}
		if !run.cancelled && !run.interrupted {
			run.interrupted = true
			run.stopContext = ctx
			if run.cancel != nil {
				run.cancel()
			} else {
				pending = append(pending, run)
			}
		}
		waits = append(waits, run.done)
	}
	s.mutex.Unlock()

	// 2. Session 释放后尚未重发的回调会被丢弃，由停止入口直接结束这些轮次。
	for _, run := range pending {
		s.finish(ctx, run, Outcome{Err: context.Canceled})
	}

	// 3. 在关闭截止前等待各轮收尾，超时保留已记录的相位。
	for _, done := range waits {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

// Run 接受一轮新提交，登记后立即返回稳定 ID，由服务延续执行。
func (s submission) Run(c *sdk.RPCContext, input turnapi.Submission) (turnapi.Reference, error) {
	if err := generation.AllowModelService(c, s.configuration); err != nil {
		return turnapi.Reference{}, err
	}

	// 1. 解析目标会话：缺省使用调用上下文继承的可信会话。
	session := input.Session
	if session == "" {
		session = c.Session()
	}
	target, err := readTurnTarget(c, session)
	if err != nil {
		return turnapi.Reference{}, err
	}

	if session != c.Session() {
		if err := CheckSession(c, session); err != nil {
			return turnapi.Reference{}, err
		}
	}

	// 2. 在本次调用的媒体授权失效前展开消息链并读取媒体。
	turnInput, err := readTurnInput(c, input.Input)
	if err != nil {
		return turnapi.Reference{}, err
	}
	return s.submit(c, target, turnInput, input.Instruction, input.Metadata, nil)
}

// Get 核对调用方对保留轮次的所有权。
func (s *Service) Get(c *sdk.RPCContext, input turnapi.Reference) (turnapi.Reference, error) {
	run, err := s.access(c, input.RunID)
	if err != nil {
		return turnapi.Reference{}, err
	}
	return turnapi.Reference{RunID: run.id}, nil
}

// Status 查询轮次最新相位。
func (s *Service) Status(c *sdk.RPCContext, input turnapi.Reference) (turnapi.Status, error) {
	run, err := s.access(c, input.RunID)
	if err != nil {
		return "", err
	}
	return s.status(run), nil
}

// Result 在保留期内可重复读取终态结果；取消等待只返回已有快照，保留轮次。
func (s *Service) Result(c *sdk.RPCContext, input turnapi.Reference) (turnapi.Result, error) {
	run, err := s.access(c, input.RunID)
	if err != nil {
		return turnapi.Result{}, err
	}
	select {
	case <-run.done:
		return run.result, c.Err()
	case <-c.Done():
		return s.partialResult(run), c.Err()
	}
}

// Events 实时转交轮次事件并返回终态；订阅结束后仍可继续查询结果。
func (s *Service) Events(c *sdk.RPCContext, input turnapi.Reference, emit func(turnapi.Event) error) (turnapi.Status, error) {
	run, err := s.access(c, input.RunID)
	if err != nil {
		return "", err
	}

	// 1. 已终止的轮次没有后续事件，直接返回终态而不回放。
	subscriber, status, finished := s.subscribe(run)
	if finished {
		return status, nil
	}
	defer s.unsubscribe(run, subscriber)

	// 2. 逐条转交事件；回调失败、调用结束或订阅被结束都只结束订阅。
	for {
		select {
		case event := <-subscriber.events:
			if err := emit(event); err != nil {
				return s.status(run), err
			}
		case <-run.done:
			return run.ended.Status, emit(run.ended)
		case <-c.Done():
			return s.status(run), c.Err()
		}
	}
}

// Cancel 请求终止后续工作并返回确认的相位，已终止的轮次保持不变。
func (s *Service) Cancel(c *sdk.RPCContext, input turnapi.Reference) (turnapi.Status, error) {
	run, err := s.access(c, input.RunID)
	if err != nil {
		return "", err
	}

	s.cancelRun(c, run, true)
	// 等待本轮确认相位；请求自身结束时返回错误，取消确认之后才能读到终态。
	select {
	case <-run.done:
	case <-c.Done():
		return s.status(run), c.Err()
	}
	return s.status(run), nil
}

// FollowUp 沿用原会话和历史键，以本次调用的身份提交新轮次。
func (s submission) FollowUp(c *sdk.RPCContext, input turnapi.Addition) (turnapi.Reference, error) {
	if err := generation.AllowModelService(c, s.configuration); err != nil {
		return turnapi.Reference{}, err
	}
	run, err := s.access(c, input.RunID)
	if err != nil {
		return turnapi.Reference{}, err
	}
	target, err := readTurnTarget(c, run.target.sid)
	if err != nil {
		return turnapi.Reference{}, err
	}
	if target.historyKey != run.target.historyKey {
		return turnapi.Reference{}, errcode.FailedPrecondition.New("follow-up would change the original member history key")
	}
	target.Generation = run.target.Generation

	turnInput, err := readTurnInput(c, input.Input)
	if err != nil {
		return turnapi.Reference{}, err
	}
	return s.submit(c, target, turnInput, "", nil, run.done)
}

// Steer 给当前轮追加输入；已终止或正在收尾的轮次拒绝，接受的输入交给下一次模型请求。
func (s *Service) Steer(c *sdk.RPCContext, input turnapi.Addition) (turnapi.SteerReceipt, error) {
	if err := generation.AllowModelService(c, s.configuration); err != nil {
		return "", err
	}
	run, err := s.access(c, input.RunID)
	if err != nil {
		return "", err
	}

	// 1. 按提交者的权限读取消息，使用独立路径区分每次追加的附件。
	release, err := s.sessions.AcquireInput(c, run.target.sid, run.owner)
	if err != nil {
		return "", err
	}
	defer release()
	chain, err := decodeTurnChain(input.Input)
	if err != nil {
		return "", err
	}
	path, err := newTurnID()
	if err != nil {
		return "", err
	}
	turnInput, err := agentmessaging.ReadTurnChain(c, chain, "message."+path, true)
	if err != nil {
		return "", err
	}

	// 2. 会话重置、轮次收尾或已终止后拒绝新输入。
	settings, err := turnSettings(c, s.memory, run.target.historyKey)
	if err != nil {
		return "", err
	}
	if run.target.CheckSettings(settings) != nil {
		return turnapi.SteerRejected, nil
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if !run.active() {
		return turnapi.SteerRejected, nil
	}
	if err := run.offer(turnInput, policyAuto, time.Now()); err != nil {
		return "", err
	}
	return turnapi.SteerAccepted, nil
}

// submit 仅在 Core 接受延续后登记轮次，回调在本次 Handler 成功返回后启动。
func (s submission) submit(c *sdk.RPCContext, target turnTarget, input agentmessaging.TurnInput, instruction string, metadata map[string]string, predecessor <-chan struct{}) (turnapi.Reference, error) {
	// 1. 新轮次绑定当前代次，追加轮次沿用前驱的代次和历史键。
	lock := s.memory.SessionLock(target.historyKey)
	lock.Lock()
	defer lock.Unlock()
	settings, err := turnSettings(c, s.memory, target.historyKey)
	if err != nil {
		return turnapi.Reference{}, err
	}
	if predecessor == nil {
		target.Generation = settings.ResetGeneration
	} else if err := target.CheckSettings(settings); err != nil {
		return turnapi.Reference{}, errcode.FailedPrecondition.New(err.Error())
	}

	// 2. 只传递原 RPC 的重入标记，执行身份由 Core 在延续中恢复。
	reentrant := c.Reentrant()
	id, err := newTurnID()
	if err != nil {
		return turnapi.Reference{}, err
	}
	model := s.models.Model(c.Config().String("chat_model"))
	run := &Run{
		controlState: controlState{service: s.Service, owner: c.User(), admitted: time.Now(), phase: queued, vision: model != nil && model.AcceptsImages()},
		pendingInput: &input, id: id, target: target, caller: c.Caller(), status: turnapi.Queued, done: make(chan struct{}),
	}
	run.initializeTask(c.ProfileID(), model)
	err = c.Continue(func(parent *sdk.ContinuationContext) error {
		ctx, cancel := context.WithCancel(parent)
		defer cancel()
		s.mutex.Lock()
		if run.interrupted || run.cancelled {
			s.mutex.Unlock()
			return nil
		}
		run.startTimer.Stop()
		run.cancel = cancel
		s.mutex.Unlock()

		execution := &Execution{
			HistoryKey: target.historyKey, Input: input, Instruction: instruction, Metadata: metadata,
			predecessor: predecessor,
			Call:        Call{Context: ctx, Parent: parent, Target: target, memory: s.memory, reentrant: reentrant},
			Publish:     func(event turnapi.Event) { s.publish(ctx, run, event) },
			Run:         run,
			Progress:    func(result turnapi.Result) { s.updateResult(run, result) },
		}
		return s.execute(run, execution)
	})
	if err != nil {
		return turnapi.Reference{}, err
	}

	// 3. Core 在本次 Handler 成功后立即重发延续；保留时长内仍未开始的回调已被丢弃（如延续预算不足），按中断结束。
	s.mutex.Lock()
	s.runs[id] = run
	run.startTimer = time.AfterFunc(s.configuration.TurnResultRetention, func() { s.abandon(run) })
	s.mutex.Unlock()
	records.New(c, id, id, s.models.Sanitize).Event("queue", "queued")
	return turnapi.Reference{RunID: id}, nil
}

// abandon 结束一直没有开始执行的轮次；回调已开始或轮次已终止时不做任何事。
func (s *Service) abandon(run *Run) {
	s.mutex.Lock()
	pending := run.cancel == nil && !run.finished && !run.interrupted && !run.cancelled
	run.interrupted = run.interrupted || pending
	s.mutex.Unlock()
	if pending {
		s.finish(context.Background(), run, Outcome{Err: errors.New("agent turn continuation did not start")})
	}
}

// execute 在延续期限内等待前驱和会话槽；异常退出也发布部分结果，并向 SDK 返回原始 panic 原因。
func (s submission) execute(run *Run, execution *Execution) (failure error) {
	events := records.New(execution.Call, run.id, run.id, s.models.Sanitize)
	execution.Call.Context = events.Context(execution.Call.Context)
	ctx := execution.Call.Context
	var outcome Outcome
	defer func() {
		if p := recover(); p != nil {
			slog.Error("Agent turn panicked", "run", run.id, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			failure = errcode.Internal.Errorf("agent turn panic: %v", p)
			outcome.Err = failure
		}
		s.finish(ctx, run, outcome)
	}()

	// 1. 延续可能先于前驱启动，等待期间必须为前驱留出会话槽。
	if execution.predecessor != nil {
		select {
		case <-execution.predecessor:
		case <-ctx.Done():
			outcome.Err = fmt.Errorf("wait for preceding agent turn: %w", ctx.Err())
			return nil
		}
	}

	// 2. 获得空位后再次检查与令牌同时到达的取消。
	release, err := s.sessions.AcquireTurn(ctx, execution.HistoryKey, run.id)
	if err == nil {
		defer release()
		err = ctx.Err()
	}
	if err != nil {
		outcome.Err = fmt.Errorf("wait for agent turn session: %w", err)
		return nil
	}

	events.Event("run", "running")
	s.Start(run)
	s.executeTurn(execution, &outcome)
	return nil
}

// finish 按执行结论决定终态，保存结果并通知订阅者。
func (s *Service) finish(ctx context.Context, run *Run, outcome Outcome) {
	// 1. 已生效的投递与部分结果先进入保留结果，失败原因保留原始错误链的快照。
	s.mutex.Lock()
	pending := run.pendingInput
	cancelled := run.cancelled || run.stopContext != nil || ctx.Err() == context.Canceled
	s.mutex.Unlock()
	if pending != nil && cancelled {
		if _, err := run.Save(ctx, History{Input: pending, Header: run.PluginHeader(), Round: &agentmessaging.Round{}}); err != nil {
			slog.Error("Agent could not save an unfinished plugin turn", "run", run.id, "error", err)
			outcome.Err = errors.Join(outcome.Err, err)
		}
	}
	result := outcome.Result
	incomplete := false
	for _, delivery := range result.Deliveries {
		incomplete = incomplete || delivery.Failure != nil || delivery.Unknown
	}

	// 2. 调用方取消优先于延续中断，显式沉默优先于执行错误；空响应已由收尾判断并计入 outcome.Err。
	s.mutex.Lock()
	cause := ctx.Err()
	if cause != nil && !errors.Is(outcome.Err, cause) {
		outcome.Err = errors.Join(outcome.Err, fmt.Errorf("agent turn continuation: %w", cause))
	}
	result.Failure = agenthooks.FailureOf(outcome.Err)
	status := turnapi.Completed
	switch {
	case run.cancelled:
		status = turnapi.Cancelled
	case run.interrupted || cause != nil:
		status = turnapi.Interrupted
	case outcome.Skipped:
		status = turnapi.Silent
	case outcome.Err != nil || incomplete:
		status = turnapi.Failed
	}
	result.Status = status

	// 3. 在同一把锁内固定终态并启动保留计时，由等待者和订阅者读取同一份结果。
	run.result = result
	run.status = status
	run.closing = true
	run.finished = true
	run.cancel = nil
	run.startTimer.Stop()
	time.AfterFunc(s.configuration.TurnResultRetention, func() {
		s.mutex.Lock()
		defer s.mutex.Unlock()
		delete(s.runs, run.id)
	})
	run.pendingInput, run.stopContext = nil, nil
	run.steers, run.historyInputs, run.round = nil, nil, nil
	run.generation, run.cancelGeneration = nil, nil
	run.subs = nil
	run.ended.Kind, run.ended.RunID, run.ended.Status = turnapi.Ended, run.id, status
	close(run.done)
	s.mutex.Unlock()
	if status == turnapi.Cancelled || status == turnapi.Interrupted {
		outcome.Err = context.Canceled
	} else if status == turnapi.Failed && outcome.Err == nil {
		outcome.Err = errcode.Internal.New("turn delivery incomplete")
	}
	if events := records.From(ctx); events != nil {
		events.Finish(result.Run.Text, outcome.Skipped, outcome.Err)
	}
}

// Start 取得历史执行槽后开始计算免点名窗口。
func (s *Service) Start(run *Run) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if run.finished {
		return
	}
	run.pendingInput = nil
	run.status = turnapi.Running
	run.started = time.Now()
	run.setPhase(planning)
}

// status 读取轮次当前相位。
func (s *Service) status(run *Run) turnapi.Status {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return run.status
}

// access 返回调用方拥有的一轮，区分无权和不存在。
func (s *Service) access(c *sdk.RPCContext, id string) (*Run, error) {
	s.mutex.Lock()
	run, ok := s.runs[id]
	s.mutex.Unlock()
	if !ok {
		return nil, errcode.NotFound.New("agent turn not found")
	}
	if run.caller == "" || run.caller != c.Caller() {
		return nil, errcode.PermissionDenied.New("agent turn belongs to another plugin")
	}
	if run.target.sid != c.Session() {
		if err := CheckSession(c, run.target.sid); err != nil {
			return nil, err
		}
	}
	return run, nil
}

// subscribe 登记事件订阅；已结束的轮次直接返回终态且不建立订阅。
func (s *Service) subscribe(run *Run) (*turnSubscriber, turnapi.Status, bool) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if run.finished {
		return nil, run.status, true
	}
	subscriber := &turnSubscriber{events: make(chan turnapi.Event), done: make(chan struct{})}
	run.subs = append(run.subs, subscriber)
	return subscriber, run.status, false
}

// unsubscribe 结束订阅并移除登记；订阅已因终态从列表摘除时仍须关闭 done，使等待发布的事件立即返回。
func (s *Service) unsubscribe(run *Run, subscriber *turnSubscriber) {
	s.mutex.Lock()
	index := slices.Index(run.subs, subscriber)
	if index >= 0 {
		run.subs = slices.Delete(run.subs, index, index+1)
	}
	s.mutex.Unlock()
	close(subscriber.done)
}

// publish 按执行顺序把事件交给当前订阅者，订阅结束的订阅者不再接收。
func (s *Service) publish(ctx context.Context, run *Run, event turnapi.Event) {
	s.mutex.Lock()
	event.RunID, event.Sequence = run.id, run.ended.Sequence
	run.ended.Sequence++
	run.ended.RequestID = event.RequestID
	subs := slices.Clone(run.subs)
	s.mutex.Unlock()

	for _, subscriber := range subs {
		select {
		case <-ctx.Done():
			return
		case subscriber.events <- event:
		case <-subscriber.done:
		}
	}
}

// updateResult 保存尚未终止时的累计结果，使 Result 取消等待后能看到已产生的步骤与投递。
func (s *Service) updateResult(run *Run, result turnapi.Result) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if run.finished {
		return
	}
	result.Status = run.status
	run.result = result
}

// partialResult 返回等待被取消时已累计的部分结果，未终止的轮次不带终态与失败原因。
func (s *Service) partialResult(run *Run) turnapi.Result {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if run.finished {
		return run.result
	}
	result := run.result
	result.Status = run.status
	result.Failure = nil
	return result
}

var checkAgent = rpc.Proto[*wrapperspb.StringValue, *wrapperspb.BoolValue]("core.profile.check_agent")

// CheckSession 检查未由 Core 入站事件确定的目标，包括定时任务及跨会话轮次。
func CheckSession(ctx context.Context, session string) error {
	enabled, err := checkAgent.Call(ctx, wrapperspb.String(session))
	// Core v0.7.0 尚无此固定服务，沿用旧版的后台任务行为，其他查询失败照常返回。
	var failure *errcode.Error
	if errors.As(err, &failure) && failure.Code == errcode.NotFound && failure.Message == "Core service not found" {
		slog.Warn("Core does not support checking the Agent switch for a background session")
		return nil
	}
	if err != nil {
		return err
	}
	if !enabled.Value {
		return errcode.PermissionDenied.New("agent is disabled for this profile")
	}
	return nil
}

// readTurnTarget 按同一实例的可信平台与目标 SID 解析会话历史键。
func readTurnTarget(c *sdk.RPCContext, session string) (turnTarget, error) {
	if session == "" {
		return turnTarget{}, errcode.InvalidArgument.New("agent turn requires a session")
	}
	instance, chatType, chat, _, err := message.ParseSID(session)
	if err != nil {
		return turnTarget{}, errcode.InvalidArgument.Errorf("read agent turn session %q: %v", session, err)
	}
	if instance != c.Instance() || c.AdapterID() == "" {
		return turnTarget{}, errcode.FailedPrecondition.New("agent turn requires the target adapter platform to resolve its conversation key")
	}
	user := c.User()
	current := session == c.Session()
	readProfile := user != "" && (current || chatType == message.ChatPrivate && message.UID(c.AdapterID(), chat) == user)
	if !current {
		user = ""
	}
	key, err := agentmemory.ConversationKeyFor(c.AdapterID(), session, chatType, user, c.Config().Bool("member_sessions"))
	if err != nil {
		return turnTarget{}, err
	}
	return turnTarget{sid: session, instance: instance, adapterID: c.AdapterID(), historyKey: key, ReadProfile: readProfile}, nil
}

// decodeTurnChain 解码 SDK 提交的原生消息链。
func decodeTurnChain(raw json.RawMessage) (message.Chain, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var chain message.Chain
	if err := json.Unmarshal(raw, &chain); err != nil {
		return nil, errcode.InvalidArgument.Errorf("decode agent turn input: %v", err)
	}
	return chain, nil
}

// readTurnInput 解码并展开 SDK 提交的原生消息链，同时读取已授权的媒体。
func readTurnInput(ctx context.Context, raw json.RawMessage) (agentmessaging.TurnInput, error) {
	chain, err := decodeTurnChain(raw)
	if err != nil {
		return agentmessaging.TurnInput{}, err
	}
	return agentmessaging.ReadTurnChain(ctx, chain, "message", false)
}

// newTurnID 生成轮次的稳定标识。
func newTurnID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}
