// Package dispatch 按发起人串行接收输入，按历史键分配执行槽。
package dispatch

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
)

// Position 在成为队首时关闭 ready，所属队列的锁保护领取和出队。
type Position struct {
	owner    *Queues
	key      string
	runID    string
	ready    chan struct{}
	claimed  bool
	released bool
}

// Queues 每个历史键的队首持有执行槽，其余调用按入队顺序等待。
type Queues struct {
	mutex  sync.Mutex
	queues map[string][]*Position
}

// register 在调用方持锁期间确定展示和唤醒顺序。
func (s *Queues) register(key, runID string) *Position {
	w := &Position{owner: s, key: key, runID: runID, ready: make(chan struct{})}
	if s.queues == nil {
		s.queues = make(map[string][]*Position)
	}
	s.queues[key] = append(s.queues[key], w)
	if len(s.queues[key]) == 1 {
		close(w.ready)
	}
	return w
}

// drop 由持锁方出队，只有队首离开才唤醒下一位。
func (w *Position) drop() {
	if w.released {
		return
	}
	w.released = true
	queues := w.owner.queues
	q := queues[w.key]
	i := slices.Index(q, w)
	if i != 0 {
		queues[w.key] = slices.Delete(q, i, i+1)
		return
	}
	q[0] = nil
	q = q[1:]
	if len(q) == 0 {
		delete(queues, w.key)
		return
	}
	queues[w.key] = q
	close(q[0].ready)
}

// Release 允许接纳完成和延续退出共用同一释放路径。
func (w *Position) Release() {
	w.owner.mutex.Lock()
	defer w.owner.mutex.Unlock()
	w.drop()
}

// Wait 等待已登记的位置，取消时出队，成功后由调用方释放。
func (w *Position) Wait(ctx context.Context) (func(), error) {
	select {
	case <-w.ready:
		return w.Release, nil
	case <-ctx.Done():
		w.Release()
		return nil, ctx.Err()
	}
}

// Register 立即登记位置而不等待，成功后调用方负责释放。
func (s *Queues) Register(key, runID string) *Position {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	return s.register(key, runID)
}

// Acquire 为输入或定时任务申请会话槽，成功后调用方负责释放。
func (s *Queues) Acquire(ctx context.Context, key string) (func(), error) {
	return s.AcquireTurn(ctx, key, "")
}

// AcquireTurn 按登记顺序等待历史执行槽，成功后调用方负责释放。
func (s *Queues) AcquireTurn(ctx context.Context, key, runID string) (func(), error) {
	return s.Register(key, runID).Wait(ctx)
}

// InputHandler 提供可信会话和 SDK 延续登记能力。
type InputHandler interface {
	Session() string
	User() string
	Deadline() (time.Time, bool)
	Continue(func(*sdk.ContinuationContext) error) error
}

func inputKey(sid, user string) string { return "\x00" + sid + "\x00" + user }

// ReserveInput 在原始事件到达时确定接纳次序，延续启动后由 Claim 领取。
func (s *Queues) ReserveInput(sid, user string) *Position { return s.Register(inputKey(sid, user), "") }

// Claim 与原调用过期回收互斥。迟到的延续重新入队。
func (w *Position) Claim() *Position {
	s := w.owner
	s.mutex.Lock()
	defer s.mutex.Unlock()
	if w.released {
		return s.register(w.key, "")
	}
	w.claimed = true
	return w
}

// ContinueInput 按原调用顺序登记，延续领取后持有位置至接纳完成或提前退出。
func (s *Queues) ContinueInput(c InputHandler, run func(*sdk.ContinuationContext, *Position) error) error {
	w := s.ReserveInput(c.Session(), c.User())

	// Core 仅在原调用于期限内成功时启动延续，失败时 Agent 收不到通知。
	var timer *time.Timer
	if deadline, ok := c.Deadline(); ok {
		timer = time.AfterFunc(time.Until(deadline), func() {
			s.mutex.Lock()
			defer s.mutex.Unlock()
			if !w.claimed {
				w.drop()
			}
		})
	}
	err := c.Continue(func(parent *sdk.ContinuationContext) error {
		if timer != nil {
			timer.Stop()
		}
		position := w.Claim()
		defer position.Release()
		return run(parent, position)
	})
	if err != nil {
		if timer != nil {
			timer.Stop()
		}
		w.Release()
	}
	return err
}

// WaitOrder 复制已入槽队列的轮次顺序，调用方再按可见任务连续编号。
func (s *Queues) WaitOrder() map[string]int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	order := make(map[string]int)
	for _, q := range s.queues {
		for i, w := range q {
			if w.runID != "" {
				order[w.runID] = i + 1
			}
		}
	}
	return order
}

// AcquireInput 在历史执行槽之外按发起人串行读取媒体，避免较晚的短文本越过先到的附件。成功后调用方须释放一次。
func (s *Queues) AcquireInput(ctx context.Context, sid, user string) (func(), error) {
	return s.Acquire(ctx, inputKey(sid, user))
}
