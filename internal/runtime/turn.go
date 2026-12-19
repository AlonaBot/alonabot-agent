package runtime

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
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	sendapi "github.com/AlonaBot/AlonaBot/sdk/send"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/records"
)

// TurnService 拥有轮次状态、控制入口与事件订阅，对话执行交给 Engine。
type TurnService struct {
	Engine *Engine

	mutex sync.Mutex
	runs  map[string]*turnRun // runs 按 ID 保存排队中、执行中和待领取的轮次。
}

// turnRun 保存一轮的相位、保留结果、控制入口与订阅者，字段由 TurnService.mutex 保护。
type turnRun struct {
	id          string
	target      turnTarget  // target 保留原会话、历史键与重置代次，追加时使用新延续的可信身份。
	expiry      *time.Timer // expiry 登记后等待回调开始，终态发布后改为结果保留计时，领取结果后停止。
	caller      string
	status      agentapi.TurnStatus
	result      agentapi.TurnResult
	cancel      context.CancelFunc
	steers      []string
	subs        []*turnSubscriber
	ended       agentapi.TurnEvent // ended 在发布期间保存下一序号和最近请求，关闭 done 前固定终态。
	cancelled   bool               // cancelled 记录调用方请求取消，用于与插件中断区分。
	interrupted bool               // interrupted 记录插件关闭导致的中止。
	closing     bool               // closing 表示本轮不再接受新的转向输入。
	finished    bool
	done        chan struct{}
}

// turnSubscriber 是一次事件订阅；events 由轮次顺序写入，done 关闭后丢弃后续事件。
type turnSubscriber struct {
	events chan agentapi.TurnEvent
	done   chan struct{}
}

// turnTarget 固定原会话的存储与投递目标，供 FollowUp 复用。
type turnTarget struct {
	sid         string
	instance    string
	adapterID   string
	historyKey  string
	generation  uint64
	readProfile bool // 本次可信调用是否允许向目标注入发起人档案。
}

// turnCall 以可取消的延续调用工具与记忆服务，显式目标只改变会话作用域。
type turnCall struct {
	context.Context
	parent    *sdk.ContinuationContext
	target    turnTarget
	memory    *agentmemory.Store
	reentrant bool
}

// Reentrant 沿用提交 RPC 的重入标记，避免工具和钩子重入时再次派发钩子。
func (c turnCall) Reentrant() bool { return c.reentrant }

// checkGeneration 拒绝重置前提交的轮次，防止旧输入进入新会话。
func (t turnTarget) checkGeneration(settings agentmemory.Settings) error {
	if settings.ResetGeneration != t.generation {
		return errcode.FailedPrecondition.New(agentmemory.ErrConversationReset.Message)
	}
	return nil
}

// CheckGeneration 在模型请求、工具调用和投递前核对提交时的历史代次。
func (c turnCall) CheckGeneration() error {
	settings, err := turnSettings(c, c.memory, c.target.historyKey)
	if err != nil {
		return err
	}
	return c.target.checkGeneration(settings)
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
func (c turnCall) Config() config.Config { return c.parent.Config() }

// T 使用当前延续的翻译资源。
func (c turnCall) T(key string, args ...any) string { return c.parent.T(key, args...) }

// AdapterFor 通过服务延续的调用身份解析本轮显式目标。
func (c turnCall) AdapterFor(sid string) (*sdk.AdapterClient, error) {
	return c.parent.AdapterFor(sid)
}

// AdapterID 返回目标会话所属平台。
func (c turnCall) AdapterID() string { return c.target.adapterID }

// Session 返回本轮目标会话的 SID。
func (c turnCall) Session() string { return c.target.sid }

// Instance 返回本轮目标会话的适配器实例。
func (c turnCall) Instance() string { return c.target.instance }

// User 返回当前延续的可信用户标识，无 Actor 时为空。
func (c turnCall) User() string { return c.parent.User() }

// SendTo 在会话锁内核对代次并投递，使正文、富消息与重置有明确的先后顺序。
func (c turnCall) SendTo(sid string, content message.Content, options ...sendapi.Options) (*message.SendResult, error) {
	if err := c.Err(); err != nil {
		return nil, err
	}
	lock := c.memory.SessionLock(c.target.historyKey)
	lock.Lock()
	defer lock.Unlock()
	if err := c.CheckGeneration(); err != nil {
		return nil, err
	}
	if err := c.Err(); err != nil {
		return nil, err
	}
	return c.parent.SendTo(sid, content, options...)
}

// Stop 取消在途轮次并等待其收尾，未完成的轮次标记为插件中断。
func (s *TurnService) Stop(ctx context.Context) error {
	// 1. 先把全部在途轮次标记为中断并取消，排队中的轮次不再开始执行。
	s.mutex.Lock()
	var waits []chan struct{}
	var pending []*turnRun
	for _, run := range s.runs {
		if run.finished {
			continue
		}
		if !run.cancelled && !run.interrupted {
			run.interrupted = true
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
		s.finish(ctx, run, turnOutcome{err: context.Canceled})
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
func (s *TurnService) Run(c *sdk.RPCContext, input agentapi.TurnSubmission) (agentapi.TurnReference, error) {
	// 1. 解析目标会话：缺省使用调用上下文继承的可信会话。
	session := input.Session
	if session == "" {
		session = c.Session()
	}
	target, err := readTurnTarget(c, session)
	if err != nil {
		return agentapi.TurnReference{}, err
	}

	// 2. 在本次调用的媒体授权失效前展开消息链并读取媒体。
	turnInput, err := readTurnInput(c, input.Input)
	if err != nil {
		return agentapi.TurnReference{}, err
	}
	return s.submit(c, target, turnInput, input.Instruction, input.Metadata, nil)
}

// GetTurn 核对调用方对保留轮次的所有权。
func (s *TurnService) GetTurn(c *sdk.RPCContext, input agentapi.TurnReference) (agentapi.TurnReference, error) {
	run, err := s.access(c, input.RunID)
	if err != nil {
		return agentapi.TurnReference{}, err
	}
	return agentapi.TurnReference{RunID: run.id}, nil
}

// Status 查询轮次最新相位。
func (s *TurnService) Status(c *sdk.RPCContext, input agentapi.TurnReference) (agentapi.TurnStatus, error) {
	run, err := s.access(c, input.RunID)
	if err != nil {
		return "", err
	}
	return s.status(run), nil
}

// Result 等到终态后领取并移除结果；取消等待只返回已有快照，保留轮次。
func (s *TurnService) Result(c *sdk.RPCContext, input agentapi.TurnReference) (agentapi.TurnResult, error) {
	run, err := s.access(c, input.RunID)
	if err != nil {
		return agentapi.TurnResult{}, err
	}
	select {
	case <-run.done:
		s.mutex.Lock()
		defer s.mutex.Unlock()
		if err := c.Err(); err != nil {
			return run.result, err
		}
		if s.runs[run.id] != run {
			return agentapi.TurnResult{}, errcode.NotFound.New("agent turn not found")
		}
		run.expiry.Stop()
		delete(s.runs, run.id)
		return run.result, nil
	case <-c.Done():
		return s.partialResult(run), c.Err()
	}
}

// Events 实时转交轮次事件并返回终态；订阅结束后仍可继续查询结果。
func (s *TurnService) Events(c *sdk.RPCContext, input agentapi.TurnReference, emit func(agentapi.TurnEvent) error) (agentapi.TurnStatus, error) {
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
func (s *TurnService) Cancel(c *sdk.RPCContext, input agentapi.TurnReference) (agentapi.TurnStatus, error) {
	run, err := s.access(c, input.RunID)
	if err != nil {
		return "", err
	}

	// 1. 仅对在途轮次标记取消，执行中的模型请求与投递按 ctx 结束。
	s.mutex.Lock()
	if run.finished {
		status := run.status
		s.mutex.Unlock()
		return status, nil
	}
	pending := run.cancel == nil && !run.interrupted && !run.cancelled
	run.cancelled = true
	if run.cancel != nil {
		run.cancel()
	}
	done := run.done
	s.mutex.Unlock()
	if pending {
		events := records.New(c, run.id, run.id, s.Engine.Configuration.Sanitize)
		s.finish(events.Context(c), run, turnOutcome{err: context.Canceled})
	}

	// 2. 等待本轮确认相位；请求自身结束时返回错误，取消确认之后才能读到终态。
	select {
	case <-done:
	case <-c.Done():
		return s.status(run), c.Err()
	}
	return s.status(run), nil
}

// FollowUp 沿用原会话和历史键，以本次调用的身份提交新轮次。
func (s *TurnService) FollowUp(c *sdk.RPCContext, input agentapi.TurnAddition) (agentapi.TurnReference, error) {
	run, err := s.access(c, input.RunID)
	if err != nil {
		return agentapi.TurnReference{}, err
	}
	target, err := readTurnTarget(c, run.target.sid)
	if err != nil {
		return agentapi.TurnReference{}, err
	}
	if target.historyKey != run.target.historyKey {
		return agentapi.TurnReference{}, errcode.FailedPrecondition.New("follow-up would change the original member history key")
	}
	target.generation = run.target.generation

	turnInput, err := readTurnInput(c, input.Input)
	if err != nil {
		return agentapi.TurnReference{}, err
	}
	return s.submit(c, target, turnInput, "", nil, run.done)
}

// Steer 给当前轮追加输入；已终止或正在收尾的轮次拒绝，接受的输入交给下一次模型请求。
func (s *TurnService) Steer(c *sdk.RPCContext, input agentapi.TurnAddition) (agentapi.SteerReceipt, error) {
	run, err := s.access(c, input.RunID)
	if err != nil {
		return "", err
	}

	// 1. 先核对片段类型，再读取媒体，避免为不会接受的输入读取或消耗媒体。
	chain, err := decodeTurnChain(input.Input)
	if err != nil {
		return "", err
	}
	if err := agentmessaging.ValidateSteerChain(chain); err != nil {
		return "", err
	}
	turnInput, err := agentmessaging.ReadTurnChain(c, chain)
	if err != nil {
		return "", err
	}

	// 2. 会话重置、轮次收尾或已终止后拒绝新输入。
	settings, err := turnSettings(c, s.Engine.Memory, run.target.historyKey)
	if err != nil {
		return "", err
	}
	if run.target.checkGeneration(settings) != nil {
		return agentapi.SteerRejected, nil
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if run.cancelled || run.interrupted || run.closing || run.finished {
		return agentapi.SteerRejected, nil
	}
	if turnInput.Text != "" {
		run.steers = append(run.steers, turnInput.Text)
	}
	return agentapi.SteerAccepted, nil
}

// submit 仅在 Core 接受延续后登记轮次，回调在本次 Handler 成功返回后启动。
func (s *TurnService) submit(c *sdk.RPCContext, target turnTarget, input agentmessaging.TurnInput, instruction string, metadata map[string]string, predecessor <-chan struct{}) (agentapi.TurnReference, error) {
	// 1. 新轮次绑定当前代次，追加轮次沿用前驱的代次和历史键。
	settings, err := turnSettings(c, s.Engine.Memory, target.historyKey)
	if err != nil {
		return agentapi.TurnReference{}, err
	}
	if predecessor == nil {
		target.generation = settings.ResetGeneration
	} else if err := target.checkGeneration(settings); err != nil {
		return agentapi.TurnReference{}, err
	}

	// 2. 只传递原 RPC 的重入标记，执行身份由 Core 在延续中恢复。
	reentrant := c.Reentrant()
	id, err := newTurnID()
	if err != nil {
		return agentapi.TurnReference{}, err
	}
	run := &turnRun{id: id, target: target, caller: c.Caller(), status: agentapi.TurnQueued, done: make(chan struct{})}
	err = c.Continue(func(parent *sdk.ContinuationContext) error {
		ctx, cancel := context.WithCancel(parent)
		defer cancel()
		s.mutex.Lock()
		if run.interrupted || run.cancelled {
			s.mutex.Unlock()
			return nil
		}
		run.expiry.Stop()
		run.cancel = cancel
		s.mutex.Unlock()

		execution := &turnExecution{
			historyKey: target.historyKey, turnInput: input, instruction: instruction, metadata: metadata,
			predecessor: predecessor,
			call:        turnCall{Context: ctx, parent: parent, target: target, memory: s.Engine.Memory, reentrant: reentrant},
			publish:     func(event agentapi.TurnEvent) { s.publish(ctx, run, event) },
			steer:       func(closing bool) []string { return s.takeSteers(run, closing) },
			progress:    func(result agentapi.TurnResult) { s.updateResult(run, result) },
		}
		return s.execute(run, execution)
	})
	if err != nil {
		return agentapi.TurnReference{}, err
	}

	// 3. Core 在本次 Handler 成功后立即重发延续；保留时长内仍未开始的回调已被丢弃（如延续预算不足），按中断结束。
	s.mutex.Lock()
	s.runs[id] = run
	run.expiry = time.AfterFunc(s.Engine.Configuration.TurnResultRetention, func() { s.abandon(run) })
	s.mutex.Unlock()
	records.New(c, id, id, s.Engine.Configuration.Sanitize).Event("queue", "queued")
	return agentapi.TurnReference{RunID: id}, nil
}

// abandon 结束一直没有开始执行的轮次；回调已开始或轮次已终止时不做任何事。
func (s *TurnService) abandon(run *turnRun) {
	s.mutex.Lock()
	pending := run.cancel == nil && !run.finished && !run.interrupted && !run.cancelled
	run.interrupted = run.interrupted || pending
	s.mutex.Unlock()
	if pending {
		s.finish(context.Background(), run, turnOutcome{err: errors.New("agent turn continuation did not start")})
	}
}

// execute 在延续期限内等待前驱和会话槽；异常退出也发布部分结果，并向 SDK 返回原始 panic 原因。
func (s *TurnService) execute(run *turnRun, execution *turnExecution) (failure error) {
	events := records.New(execution.call, run.id, run.id, s.Engine.Configuration.Sanitize)
	execution.call.Context = events.Context(execution.call.Context)
	ctx := execution.call.Context
	var outcome turnOutcome
	defer func() {
		if p := recover(); p != nil {
			slog.Error("Agent turn panicked", "run", run.id, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			failure = errcode.Internal.Errorf("agent turn panic: %v", p)
			outcome.err = failure
		}
		s.finish(ctx, run, outcome)
	}()

	// 1. 延续可能先于前驱启动，等待期间必须为前驱留出会话槽。
	if execution.predecessor != nil {
		select {
		case <-execution.predecessor:
		case <-ctx.Done():
			outcome.err = fmt.Errorf("wait for preceding agent turn: %w", ctx.Err())
			return nil
		}
	}

	// 2. 获得空位后再次检查与令牌同时到达的取消。
	release, err := s.Engine.sessions.acquire(ctx, execution.call.Session())
	if err == nil {
		defer release()
		err = ctx.Err()
	}
	if err != nil {
		outcome.err = fmt.Errorf("wait for agent turn session: %w", err)
		return nil
	}

	events.Event("run", "running")
	s.advance(run, agentapi.TurnRunning)
	s.Engine.executeTurn(execution, &outcome)
	return nil
}

// finish 按执行结论决定终态，保存结果并通知订阅者。
func (s *TurnService) finish(ctx context.Context, run *turnRun, outcome turnOutcome) {
	// 1. 已生效的投递与部分结果先进入保留结果，失败原因保留原始错误链的快照。
	result := outcome.result
	delivered := false
	incomplete := false
	for _, delivery := range result.Deliveries {
		delivered = delivered || len(delivery.Messages) > 0 || delivery.Accepted != ""
		incomplete = incomplete || delivery.Failure != nil || delivery.Unknown
	}

	// 2. 调用方取消优先于延续中断，显式沉默优先于执行错误，空响应按失败处理。
	s.mutex.Lock()
	cause := ctx.Err()
	if cause != nil && !errors.Is(outcome.err, cause) {
		outcome.err = errors.Join(outcome.err, fmt.Errorf("agent turn continuation: %w", cause))
	}
	result.Failure = agenthooks.FailureOf(outcome.err)
	status := agentapi.TurnCompleted
	switch {
	case run.cancelled:
		status = agentapi.TurnCancelled
	case run.interrupted || cause != nil:
		status = agentapi.TurnInterrupted
	case outcome.skipped:
		status = agentapi.TurnSilent
	case outcome.err != nil || incomplete:
		status = agentapi.TurnFailed
	case !delivered:
		status = agentapi.TurnFailed
		result.Failure = &agentapi.Failure{Code: errcode.Internal.String(), Message: "the turn produced no output"}
	}
	result.Status = status

	// 3. 在同一把锁内固定终态并启动保留计时，由等待者和订阅者读取同一份结果。
	run.result = result
	run.status = status
	run.closing = true
	run.finished = true
	run.cancel = nil
	run.expiry.Stop()
	run.expiry = time.AfterFunc(s.Engine.Configuration.TurnResultRetention, func() {
		s.mutex.Lock()
		defer s.mutex.Unlock()
		delete(s.runs, run.id)
	})
	run.steers = nil
	run.subs = nil
	run.ended.Kind, run.ended.RunID, run.ended.Status = agentapi.TurnEnded, run.id, status
	close(run.done)
	s.mutex.Unlock()
	if status == agentapi.TurnCancelled || status == agentapi.TurnInterrupted {
		outcome.err = context.Canceled
	} else if status == agentapi.TurnFailed && outcome.err == nil {
		outcome.err = errcode.Internal.New("turn delivery incomplete")
	}
	if events := records.From(ctx); events != nil {
		events.Finish(result.Run.Text, outcome.skipped, outcome.err)
	}
}

// advance 推进轮次相位，已终止的轮次不再变更。
func (s *TurnService) advance(run *turnRun, status agentapi.TurnStatus) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if run.finished {
		return
	}
	run.status = status
}

// status 读取轮次当前相位。
func (s *TurnService) status(run *turnRun) agentapi.TurnStatus {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return run.status
}

// access 返回调用方拥有的一轮，区分无权和不存在。
func (s *TurnService) access(c *sdk.RPCContext, id string) (*turnRun, error) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	run, ok := s.runs[id]
	if !ok {
		return nil, errcode.NotFound.New("agent turn not found")
	}
	if run.caller != c.Caller() {
		return nil, errcode.PermissionDenied.New("agent turn belongs to another plugin")
	}
	return run, nil
}

// subscribe 登记事件订阅；已结束的轮次直接返回终态且不建立订阅。
func (s *TurnService) subscribe(run *turnRun) (*turnSubscriber, agentapi.TurnStatus, bool) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if run.finished {
		return nil, run.status, true
	}
	subscriber := &turnSubscriber{events: make(chan agentapi.TurnEvent), done: make(chan struct{})}
	run.subs = append(run.subs, subscriber)
	return subscriber, run.status, false
}

// unsubscribe 结束订阅并移除登记；订阅已因终态从列表摘除时仍须关闭 done，使等待发布的事件立即返回。
func (s *TurnService) unsubscribe(run *turnRun, subscriber *turnSubscriber) {
	s.mutex.Lock()
	index := slices.Index(run.subs, subscriber)
	if index >= 0 {
		run.subs = slices.Delete(run.subs, index, index+1)
	}
	s.mutex.Unlock()
	close(subscriber.done)
}

// publish 按执行顺序把事件交给当前订阅者，订阅结束的订阅者不再接收。
func (s *TurnService) publish(ctx context.Context, run *turnRun, event agentapi.TurnEvent) {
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
func (s *TurnService) updateResult(run *turnRun, result agentapi.TurnResult) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if run.finished {
		return
	}
	result.Status = run.status
	run.result = result
}

// partialResult 返回等待被取消时已累计的部分结果，未终止的轮次不带终态与失败原因。
func (s *TurnService) partialResult(run *turnRun) agentapi.TurnResult {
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

// takeSteers 取走本轮尚未消费的转向输入，按追加顺序交给下一次模型请求；收尾时仅在队列为空时关闭接收。
func (s *TurnService) takeSteers(run *turnRun, closing bool) []string {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if closing && len(run.steers) == 0 {
		run.closing = true
	}
	steers := run.steers
	run.steers = nil
	return steers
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
	return turnTarget{sid: session, instance: instance, adapterID: c.AdapterID(), historyKey: key, readProfile: readProfile}, nil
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
	return agentmessaging.ReadTurnChain(ctx, chain)
}

// newTurnID 生成轮次的稳定标识。
func newTurnID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}
