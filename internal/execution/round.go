package execution

import (
	"context"
	"errors"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	agenttools "github.com/AlonaBot/alonabot-agent/internal/tools"
)

const skippedOperation = "The user added instructions. This operation was skipped."

// ErrToolLimit 表示工具次数用尽后又收到调用请求。
var ErrToolLimit = errors.New("tool call limit reached")

// ErrToolFailures 表示已知工具单独或未知工具合计的连续失败与重复拒绝达到阈值。
var ErrToolFailures = errors.New("too many consecutive tool failures")

// Round 绑定一轮执行共用的模型、工具和投递回调。执行器在退出后调用已登记的收尾动作。
type Round struct {
	Context      context.Context // Context 保留入口身份和本轮取消信号。
	Input        provider.Request
	Deliver      func(func() error) error
	Review       agenttools.Review
	Generate     models.ConversationStream
	Emit         func(agentmessaging.Delta) error // Emit 接收正文增量，收到 Flush 时等待本段投递完成。
	Catalog      Catalog
	Hooks        ToolHooks
	resultImages []provider.Image
	Records      *[]agentmemory.ToolCallRecord // Records 按执行顺序追加到调用方的历史记录。
	Publish      func(agentapi.RunEvent) error // Publish 可选，向订阅方发布工具开始与完成事件。
	Finish       func(error) error             // Finish 等待剩余投递并记录本轮能力。
	state        *State
	CallLimit    int64 // CallLimit 为零时不限次数，追补沿用本轮计数。
	steps        int64
	repeats      repetition
	stopReason   error
}

// run 交互投递跨越整个模型循环，退出流并收到回执后才检查投递结果。
func (l *Round) run() error {
	var err error
	if l.Deliver != nil {
		err = l.Deliver(l.advance)
	} else {
		err = l.advance()
	}
	l.state.advance(finish)
	if l.Finish != nil {
		return l.Finish(err)
	}
	return err
}

// advance 每次只执行当前状态允许的一次生成或一批工具。总结和追补都沿用本轮预算。
func (l *Round) advance() error {
	var calls []provider.ToolCall
	for phase := l.state.advance(prepared); ; {
		if err := l.Context.Err(); err != nil {
			return err
		}
		switch phase {
		case nextModel, summarizing:
			redirected, err := l.state.beginModel(l.Context, &l.Input)
			if err != nil {
				return err
			}
			if redirected {
				l.stopReason = nil
			}
			l.Hooks.SetEndReason("")
			reply, err := l.generate(l.Context, l.Input)
			if err != nil {
				if l.stopReason != nil && l.Context.Err() == nil && !errors.Is(err, agentmemory.ErrConversationReset) {
					return errors.Join(l.stopReason, err)
				}
				return err
			}
			calls = reply.ToolCalls
			if len(calls) > 0 || reply.Content != "" {
				l.Input.Messages = append(l.Input.Messages, reply)
			}
			if len(calls) > 0 {
				phase = l.state.advance(toolsRequested)
			} else {
				phase = l.state.advance(answerReady)
			}
		case batch:
			results, terminate, err := l.executeTools(l.Context, calls)
			if err != nil {
				return err
			}
			l.Input.Messages = append(l.Input.Messages, provider.Message{Role: provider.RoleUser, ToolResults: results, Images: l.resultImages})
			l.resultImages = nil
			if l.stopReason != nil {
				phase = l.state.advance(summaryRequested)
			} else if terminate {
				l.Hooks.SetEndReason(agenthooks.ToolEnded)
				phase = l.state.advance(answerReady)
			} else {
				phase = l.state.advance(toolsReturned)
			}
		case Finishing:
			return l.stopReason
		}
	}
}
