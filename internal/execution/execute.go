package execution

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/AlonaBot/AlonaBot/sdk/agent"
)

// Executor 供对话、插件轮次、定时任务和独立调用提交一次执行。
type Executor interface {
	Execute(context.Context, Request) (agent.RunResult, error)
}

// Request 绑定入口特有的接纳和排队规则。只有取得执行槽才交由执行器释放。
type Request struct {
	State     *State            // State 由可控轮次登记，独立调用与定时任务由执行器创建。
	Restore   func() error      // Restore 从中断事实直接恢复，跳过所有生成与工具操作。
	Unstarted func(error) error // Unstarted 在准备阶段登记 Save 前处理取消。

	Collect func(context.Context) (bool, error)
	Wait    func(context.Context) (func(), error)
	Prepare func(*Completion) (*Round, error)
	Publish func(agent.RunResult, error) // Publish 在释放执行槽后上报执行结果。
}

// Completion 在准备期间按已取得的资源登记收尾动作，准备失败时仍按顺序执行。
type Completion struct {
	Silent   bool              // Silent 标记钩子要求静默或过滤了全部输出。
	Save     func(error) error // Save 合并投递与历史错误，保留已经向用户解释的失败。
	AfterRun func(error) agent.RunResult
}

// Machine 依次驱动接纳、排队、请求准备、生成与工具循环、历史和结果发布。
type Machine struct{}

// Execute 把每次外部操作的结果送回同一状态。持锁期间只决定后继，执行槽只在成功取得后释放。
func (Machine) Execute(ctx context.Context, request Request) (result agent.RunResult, err error) {
	state := request.State
	if state == nil {
		state = NewState(new(sync.Mutex), "", false, false)
	}
	completion := Completion{Save: request.Unstarted}
	var release func()

	// 1. 每个已认领的收尾动作只运行一次。异常展开也沿相同路径继续释放资源。
	var settle func()
	settle = func() {
		if p := recover(); p != nil {
			// 先让后续动作看到失败。嵌套收尾也发生异常时，最早的原值最后抛给 SDK。
			defer panic(p)
			cause, ok := p.(error)
			if !ok {
				cause = fmt.Errorf("agent execution panic: %v", p)
			}
			err = errors.Join(err, cause)
		}
		switch state.advance(settleNext) {
		case saving:
			defer settle()
			if completion.Save != nil {
				err = completion.Save(err)
			}
		case notifying:
			defer settle()
			if completion.AfterRun != nil {
				result = completion.AfterRun(err)
			}
		case releasing:
			defer settle()
			if release != nil {
				release()
			}
		case publishing:
			// 登记过的轮次由登记表在发布终态的同一临界区结束。
			if request.State == nil {
				defer func() { state.End(ctx.Err(), completion.Silent, err != nil) }()
			}
			if request.Publish != nil {
				request.Publish(result, err)
			}
		}
	}
	defer settle()

	// 2. 恢复只消费原有事实。新请求根据入口选择收集、历史排队或直接准备。
	start := acquired
	switch {
	case request.Restore != nil:
		start = recoverHistory
	case request.Collect != nil:
		start = admit
	case request.Wait != nil:
		start = enqueue
	}

	for phase := state.advance(start); ; {
		switch phase {
		case restoring:
			return result, request.Restore()
		case admitted, Collecting:
			var ready bool
			ready, err = request.Collect(ctx)
			if err != nil || !ready {
				return result, err
			}
			if request.Wait == nil {
				phase = state.advance(acquired)
			} else {
				phase = state.advance(enqueue)
			}
		case Queued:
			slot, err := request.Wait(ctx)
			if err != nil {
				return result, err
			}
			release = slot
			phase = state.advance(acquired)
		case preparing:
			round, err := request.Prepare(&completion)
			if err != nil || round == nil {
				return result, err
			}
			round.state = state
			return result, round.run()
		case Finishing:
			return result, context.Canceled
		}
	}
}
