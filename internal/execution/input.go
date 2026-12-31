package execution

import (
	"context"
	"errors"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// Merge 在登记锁内为普通消息开启有限收集窗口。
func (r *State) Merge(arrived time.Time, quiet, maximum time.Duration) {
	r.transition(collectInputs)
	r.wake = make(chan struct{}, 1)
	r.quiet = quiet
	r.deadline = arrived.Add(quiet)
	r.maximum = arrived.Add(maximum)
}

// Active 在登记锁内检查任务是否仍接收控制。
func (r *State) Active() bool { return r.Live() && r.Stage() != Finishing }

// Accepts 让显式排队独立成轮；中断仅在模型尚未输出时合并重发。
func (r *State) Accepts(action, policy string) bool {
	if action == PolicyQueue {
		return false
	}
	if r.phase == Collecting {
		return true
	}
	return policy != PolicyQueue && (policy != PolicyInterrupt || r.phase == Waiting)
}

// Offer 在登记锁内接纳一次追补；撤销确认使用原工具的父调用，保留已开始的操作。
func (r *State) Offer(input messaging.TurnInput, policy string, arrived time.Time) error {
	if len(input.Images) > 0 && !r.vision && r.phase != Collecting {
		return errcode.FailedPrecondition.New("current chat model does not accept images")
	}
	r.steers = append(r.steers, input)
	switch r.Stage() {
	case Collecting:
		r.deadline = arrived.Add(r.quiet)
		select {
		case r.wake <- struct{}{}:
		default:
		}
	case Waiting, Streaming, Planning:
		if r.cancelGeneration != nil && (r.phase != Waiting || r.plugin || policy != PolicySteer) {
			r.cancelGeneration()
		}
	case Executing, Confirming:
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

// Collect 在安静窗口到期后等候已到达的媒体输入，再在登记锁下确认收集结束。
func (r *State) Collect(ctx context.Context, acquire func(context.Context) (func(), error)) ([]messaging.TurnInput, error) {
	if r.wake == nil {
		return nil, nil
	}
	for {
		r.mutex.Lock()
		until := r.deadline
		if r.maximum.Before(until) {
			until = r.maximum
		}
		if time.Until(until) <= 0 {
			r.mutex.Unlock()
			release, err := acquire(ctx)
			if err != nil {
				return nil, err
			}
			r.mutex.Lock()
			release()
			if time.Now().Before(r.deadline) && time.Now().Before(r.maximum) {
				r.mutex.Unlock()
				continue
			}
			r.transition(enqueue)
			inputs := r.steers
			r.steers = nil
			r.mutex.Unlock()
			return inputs, nil
		}
		r.mutex.Unlock()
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

// ReviewInput 在执行协程中合并已接纳的追补，不包含仍在等待的输入或历史轮次。
func (r *State) ReviewInput(review *provider.Message) provider.Message {
	if review == nil {
		return provider.Message{}
	}
	input := *review
	input.Role = provider.RoleUser
	input.Images = input.Images[:len(input.Images):len(input.Images)]
	for _, extra := range r.historyInputs {
		if extra.Review == nil {
			return provider.Message{}
		}
		input.Content += "\n" + extra.Review.Content
		input.Images = append(input.Images, extra.Review.Images...)
	}
	return input
}

// RetainInputs 把收尾时保留的补充要求及图片随本轮原始输入保存。
func (r *State) RetainInputs(user *memory.Entry, images *[]provider.Image) {
	for _, input := range r.historyInputs {
		user.Content += "\n" + input.Text
		if input.MessageAccount == user.MessageAccount {
			user.MessageRefs = append(user.MessageRefs, input.MessageRefs...)
		}
		user.ImagePaths = append(user.ImagePaths, input.ImagePaths...)
		*images = append(*images, input.Images...)
	}
}

// confirmationScope 表示以父调用为范围的空请求与响应。
type confirmationScope struct{}

// Expired 在登记锁内按消息原始到达时间检查收集窗口。
func (r *State) Expired(arrived time.Time) bool {
	return r.phase == Collecting && (!arrived.Before(r.deadline) || !arrived.Before(r.maximum))
}
