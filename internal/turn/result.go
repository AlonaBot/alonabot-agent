package turn

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/records"
)

// Outcome 汇总一轮后台对话的结论，终态与失败快照由轮次服务补齐。
type Outcome struct {
	Result  turnapi.Result
	Err     error
	Skipped bool
}

// Snapshot 复制当前会话步骤与投递事实，供保留结果在终止前逐步可见。
func (o Outcome) Snapshot(h *agenthooks.Run) turnapi.Result {
	run := h.Result
	run.Steps = slices.Clone(run.Steps)
	return turnapi.Result{Model: o.Result.Model, Run: run, Deliveries: h.Deliveries()}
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

// status 读取轮次当前相位。
func (s *Service) status(run *Run) turnapi.Status {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return run.result.Status
}

// updateResult 保存尚未终止时的累计结果，使 Result 取消等待后能看到已产生的步骤与投递。
func (s *Service) updateResult(run *Run, result turnapi.Result) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if run.Ended() {
		return
	}
	result.Status = run.result.Status
	run.result = result
}

// partialResult 返回等待被取消时已累计的部分结果，未终止的轮次不带终态与失败原因。
func (s *Service) partialResult(run *Run) turnapi.Result {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if run.Ended() {
		return run.result
	}
	result := run.result
	result.Failure = nil
	return result
}

// finish 按执行结论决定终态，保存结果并通知订阅者。
func (s *Service) finish(ctx context.Context, run *Run, outcome Outcome) {
	// 1. 已生效的投递与部分结果先进入保留结果，失败原因保留原始错误链的快照。
	s.mutex.Lock()
	pending := run.pendingInput
	cancelled := run.Cancelled() || run.stopContext != nil || ctx.Err() == context.Canceled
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
	status := run.End(cause, outcome.Skipped, outcome.Err != nil || incomplete)
	result.Status = status

	// 3. 在同一把锁内固定终态并启动保留计时，由等待者和订阅者读取同一份结果。
	run.result = result
	run.cancel = nil
	run.startTimer.Stop()
	time.AfterFunc(s.configuration.TurnResultRetention, func() {
		s.mutex.Lock()
		defer s.mutex.Unlock()
		delete(s.runs, run.id)
	})
	run.pendingInput, run.stopContext = nil, nil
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
		events.Finish(result.Run.Text(), outcome.Skipped, outcome.Err)
	}
}
