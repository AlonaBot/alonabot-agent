package turn

import (
	"context"
	"slices"

	"github.com/AlonaBot/AlonaBot/sdk"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
)

// turnSubscriber 是一次事件订阅；events 由轮次顺序写入，done 关闭后丢弃后续事件。
type turnSubscriber struct {
	events chan turnapi.Event
	done   chan struct{}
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

// subscribe 登记事件订阅；已结束的轮次直接返回终态且不建立订阅。
func (s *Service) subscribe(run *Run) (*turnSubscriber, turnapi.Status, bool) {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if run.Ended() {
		return nil, run.result.Status, true
	}
	subscriber := &turnSubscriber{events: make(chan turnapi.Event), done: make(chan struct{})}
	run.subs = append(run.subs, subscriber)
	return subscriber, run.result.Status, false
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
