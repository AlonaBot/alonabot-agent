package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

const (
	collecting       = "collecting"
	queued           = "queued"
	waiting          = "waiting"
	planning         = "planning"
	confirming       = "confirming"
	executing        = "executing"
	streaming        = "streaming"
	finishing        = "finishing"
	policyAuto       = "auto"
	policyQueue      = "queue"
	policySteer      = "steer"
	policyInterrupt  = "interrupt"
	skippedOperation = "用户补充了要求，该操作未执行"
)

// dispatch 保存本轮控制信号。阶段转换和输入接纳共用轮次登记锁，模型与工具只在执行协程内推进。
type dispatch struct {
	service *TurnService
	taskState
	owner            string
	phase            string
	admitted         time.Time
	started          time.Time
	vision           bool
	wake             chan struct{}
	deadline         time.Time
	maximum          time.Time
	quiet            time.Duration
	generation       context.Context
	cancelGeneration context.CancelFunc
	toolContext      context.Context
	cancelVoid       context.CancelFunc
	voidDone         chan error
	regenerations    int
	steers           []messaging.TurnInput
	consumed         []messaging.TurnInput
	unknown          bool
	round            *messaging.Round
}

// active 在登记锁内检查任务是否仍接收控制。
func (r *turnRun) active() bool { return r.live() && !r.closing }

// accepts 让显式排队独立成轮；中断仅在模型尚未输出时合并重发。
func (r *turnRun) accepts(action, policy string) bool {
	if action == policyQueue {
		return false
	}
	if r.phase == collecting {
		return true
	}
	return policy != policyQueue && (policy != policyInterrupt || r.phase == waiting)
}

// offer 在登记锁内接纳一次追补；撤销确认使用原工具的父调用，保留已开始的操作。
func (r *turnRun) offer(input messaging.TurnInput, policy string, arrived time.Time) error {
	if len(input.Images) > 0 && !r.vision && r.phase != collecting {
		return errcode.FailedPrecondition.New("current chat model does not accept images")
	}
	r.steers = append(r.steers, input)
	switch r.phase {
	case collecting:
		r.deadline = arrived.Add(r.quiet)
		select {
		case r.wake <- struct{}{}:
		default:
		}
	case waiting, streaming, planning:
		if r.cancelGeneration != nil && (r.phase != waiting || r.caller != "" || policy != policySteer) {
			r.cancelGeneration()
		}
	case executing, confirming:
		if r.cancelVoid == nil {
			ctx, cancel := context.WithCancel(r.toolContext)
			done := make(chan error, 1)
			r.cancelVoid, r.voidDone = cancel, done
			go func() {
				_, err := rpc.JSON[confirmationScope, confirmationScope](execution.VoidConfirmations).Call(ctx, confirmationScope{})
				if ctx.Err() != nil && (errors.Is(err, context.Canceled) || errcode.Of(err) == errcode.Cancelled) {
					err = nil
				}
				done <- err
			}()
		}
	}
	return nil
}

// collect 以首条的最长截止时间限制每次延长的安静窗口。
func (r *turnRun) collect(ctx context.Context) ([]messaging.TurnInput, error) {
	for {
		r.service.mutex.Lock()
		until := r.deadline
		if r.maximum.Before(until) {
			until = r.maximum
		}
		if time.Until(until) <= 0 {
			r.service.mutex.Unlock()
			release, err := r.service.Engine.sessions.acquireInput(ctx, r.target.sid, r.owner)
			if err != nil {
				return nil, err
			}
			r.service.mutex.Lock()
			release()
			if time.Now().Before(r.deadline) && time.Now().Before(r.maximum) {
				r.service.mutex.Unlock()
				continue
			}
			r.setPhase(queued)
			inputs := r.steers
			r.steers = nil
			r.service.mutex.Unlock()
			return inputs, nil
		}
		r.service.mutex.Unlock()
		timer := time.NewTimer(time.Until(until))
		select {
		case <-timer.C:
		case <-r.wake:
			timer.Stop()
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		}
	}
}

// beginModel 原子地取走追补并登记本次生成，收尾时同步关闭接纳窗口。
func (r *turnRun) beginModel(ctx context.Context, closing bool, request *provider.Request, catalog *tools.Catalog) bool {
	r.service.mutex.Lock()
	if closing && len(r.steers) == 0 {
		r.closing = true
		r.setPhase(finishing)
		r.service.mutex.Unlock()
		return false
	}
	inputs := r.steers
	r.steers = nil
	r.setPhase(waiting)
	r.generation, r.cancelGeneration = context.WithCancel(ctx)
	r.service.mutex.Unlock()
	if len(inputs) > 0 {
		r.regenerations++
		slog.Info("Agent is applying supplemental input to a model request", "run", r.id, "regeneration", r.regenerations, "inputs", len(inputs))
	}
	for _, input := range inputs {
		builtin.AddAttachments(r.round, catalog, input.Attachments)
		request.Messages = append(request.Messages, provider.Message{Role: provider.RoleUser, Content: input.Text, Images: input.Images})
		r.consumed = append(r.consumed, input)
	}
	return true
}

// output 让插件草稿在投递前保持可中断，普通对话从首个正文增量开始流式投递。
func (r *turnRun) output(event provider.Event) error {
	r.service.mutex.Lock()
	defer r.service.mutex.Unlock()
	if err := r.generation.Err(); err != nil {
		return err
	}
	if event.ToolCall != nil {
		r.setPhase(planning)
	} else if event.Text != "" && r.caller == "" && r.phase != planning {
		r.setPhase(streaming)
	}
	if len(r.steers) > 0 && r.phase == streaming {
		r.cancelGeneration()
	}
	return r.generation.Err()
}

// beginDelivery 在同一临界区检查追补并认领插件正文的下一段投递。
func (r *turnRun) beginDelivery() bool {
	r.service.mutex.Lock()
	defer r.service.mutex.Unlock()
	if len(r.steers) > 0 || !r.active() {
		return false
	}
	r.setPhase(streaming)
	return true
}

// pending 在投递边界检查是否已有新的用户要求。
func (r *turnRun) pending() bool {
	r.service.mutex.Lock()
	defer r.service.mutex.Unlock()
	return len(r.steers) > 0
}

// beginTool 将检查追补和认领工具合为一个临界区。
func (r *turnRun) beginTool(ctx context.Context, confirm bool) bool {
	r.service.mutex.Lock()
	defer r.service.mutex.Unlock()
	if len(r.steers) > 0 || ctx.Err() != nil {
		return false
	}
	r.setPhase(executing)
	if confirm {
		r.setPhase(confirming)
	}
	r.toolContext = ctx
	return true
}

// confirmation 记录本地发送工具强制确认的起止，作废范围贯穿整次工具调用。
func (r *turnRun) confirmation(wait bool) {
	r.service.mutex.Lock()
	defer r.service.mutex.Unlock()
	r.setPhase(executing)
	if wait {
		r.setPhase(confirming)
	}
}

// setVision 按本次请求实际选择的模型判断后续图片能否进入本轮。
func (r *turnRun) setVision(vision bool) {
	r.service.mutex.Lock()
	r.vision = vision
	r.service.mutex.Unlock()
}

// endTool 等待撤销确认的调用退出，避免影响同一父调用中的下一项授权。
func (r *turnRun) endTool() (bool, error) {
	r.service.mutex.Lock()
	cancel, done := r.cancelVoid, r.voidDone
	r.cancelVoid, r.voidDone, r.toolContext = nil, nil, nil
	r.setPhase(planning)
	r.service.mutex.Unlock()
	if cancel == nil {
		return false, nil
	}
	cancel()
	if err := <-done; err != nil {
		return false, fmt.Errorf("void pending confirmations: %w", err)
	}
	return true, nil
}

// retainInputs 把实际消费的补充要求及图片随本轮原始输入保存。
func (r *turnRun) retainInputs(user *memory.Entry, images *[]provider.Image) {
	for _, input := range r.consumed {
		user.Content += "\n" + input.Text
		user.References = append(user.References, input.References...)
		user.ImagePaths = append(user.ImagePaths, input.ImagePaths...)
		*images = append(*images, input.Images...)
	}
}

// confirmationScope 表示以父调用为范围的空请求与响应。
type confirmationScope struct{}
