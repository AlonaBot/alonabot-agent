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
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/generation"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/records"
)

// Submissions 只在提交和追加时需要执行器，查询入口共用同一登记表。
type Submissions struct {
	*Service
	Executor flow.Executor
	Rounds   interface {
		PrepareTurn(*Execution, *Outcome, *flow.Completion) (*flow.Round, error)
	}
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

// Run 接受一轮新提交，登记后立即返回稳定 ID，由服务延续执行。
func (s Submissions) Run(c *sdk.RPCContext, input turnapi.Submission) (turnapi.Reference, error) {
	if err := generation.AllowModelService(c); err != nil {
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
	turnInput, err := s.readTurnInput(c, input.Input)
	if err != nil {
		return turnapi.Reference{}, err
	}
	return s.submit(c, target, turnInput, input.Instruction, input.Metadata, nil)
}

// FollowUp 沿用原会话和历史键，以本次调用的身份提交新轮次。
func (s Submissions) FollowUp(c *sdk.RPCContext, input turnapi.Addition) (turnapi.Reference, error) {
	if err := generation.AllowModelService(c); err != nil {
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

	turnInput, err := s.readTurnInput(c, input.Input)
	if err != nil {
		return turnapi.Reference{}, err
	}
	return s.submit(c, target, turnInput, "", nil, run.done)
}

// submit 仅在 Core 接受延续后登记轮次，回调在本次 Handler 成功返回后启动。
func (s Submissions) submit(c *sdk.RPCContext, target turnTarget, input agentmessaging.TurnInput, instruction string, metadata map[string]string, predecessor <-chan struct{}) (turnapi.Reference, error) {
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
	model := s.models.Model(c.Config().String(agentconfig.ChatModelKey))
	run := &Run{
		service: s.Service, owner: c.User(), admitted: time.Now(), State: flow.NewState(&s.mutex, id, true, model != nil && model.AcceptsImages()),
		pendingInput: &input, id: id, target: target, caller: c.Caller(), result: turnapi.Result{Status: turnapi.Queued}, done: make(chan struct{}),
	}
	run.initializeTask(c.ProfileID(), model)
	err = c.Continue(func(parent *sdk.ContinuationContext) error {
		ctx, cancel := context.WithCancel(parent)
		defer cancel()
		s.mutex.Lock()
		if !run.Live() {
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
	records.New(c, id, id, s.models.Sanitize).MarkQueued()
	return turnapi.Reference{RunID: id}, nil
}

// abandon 结束一直没有开始执行的轮次；回调已开始或轮次已终止时不做任何事。
func (s *Service) abandon(run *Run) {
	s.mutex.Lock()
	pending := run.cancel == nil && run.Live()
	if pending {
		run.Interrupt()
	}
	s.mutex.Unlock()
	if pending {
		s.finish(context.Background(), run, Outcome{Err: errors.New("agent turn continuation did not start")})
	}
}

// execute 在延续期限内等待前驱和会话槽；异常退出也发布部分结果，并向 SDK 返回原始 panic 原因。
func (s Submissions) execute(run *Run, execution *Execution) (failure error) {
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

	// 1. 等待前驱后才申请执行槽，取消时保留原始失败原因。
	request := flow.Request{State: run.State,
		Collect: func(ctx context.Context) (bool, error) {
			if execution.predecessor == nil {
				return true, nil
			}
			select {
			case <-execution.predecessor:
				return true, nil
			case <-ctx.Done():
				return false, fmt.Errorf("wait for preceding agent turn: %w", ctx.Err())
			}
		},
		Wait: func(ctx context.Context) (func(), error) {
			release, err := s.sessions.AcquireTurn(ctx, execution.HistoryKey, run.id)
			if err != nil {
				return nil, fmt.Errorf("wait for agent turn session: %w", err)
			}
			return release, nil
		},
		Prepare: func(completion *flow.Completion) (*flow.Round, error) {
			if err := ctx.Err(); err != nil {
				return nil, fmt.Errorf("wait for agent turn session: %w", err)
			}
			events.MarkRunning()
			s.Start(run)
			return s.Rounds.PrepareTurn(execution, &outcome, completion)
		},
	}

	// 2. 执行结束后由延续边界固定终态并唤醒所有等待方。
	_, outcome.Err = s.Executor.Execute(ctx, request)
	return nil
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
func (s *Service) readTurnInput(ctx context.Context, raw json.RawMessage) (agentmessaging.TurnInput, error) {
	chain, err := decodeTurnChain(raw)
	if err != nil {
		return agentmessaging.TurnInput{}, err
	}
	return s.inputs.ReadTurnChain(ctx, chain, "message")
}

// newTurnID 生成轮次的稳定标识。
func newTurnID() (string, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(id[:]), nil
}
