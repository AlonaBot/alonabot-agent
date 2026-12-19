package runtime

import (
	"context"
	"slices"
	"sync"
)

// sessionWaiter 的 ready 在成为队首时关闭；输入和定时任务只占槽，不参与轮次排名。
type sessionWaiter struct {
	run   *turnRun
	ready chan struct{}
}

// sessionQueues 每个历史键的队首持有执行槽，其余调用按入队顺序等待。
type sessionQueues struct {
	mutex  sync.Mutex
	queues map[string][]*sessionWaiter
}

// acquire 为输入或定时任务申请会话槽。
func (s *sessionQueues) acquire(ctx context.Context, key string) (func(), error) {
	return s.acquireTurn(ctx, key, nil)
}

// acquireTurn 在同一把锁下确定展示和唤醒顺序，取消等待时直接移除对应位置。
func (s *sessionQueues) acquireTurn(ctx context.Context, key string, run *turnRun) (func(), error) {
	// 1. 登记等待者，空队列的首个调用直接获得执行槽。
	w := &sessionWaiter{run: run, ready: make(chan struct{})}
	s.mutex.Lock()
	if s.queues == nil {
		s.queues = make(map[string][]*sessionWaiter)
	}
	s.queues[key] = append(s.queues[key], w)
	if len(s.queues[key]) == 1 {
		close(w.ready)
	}
	s.mutex.Unlock()

	// 2. 正常释放和取消共用出队路径，只有队首离开才唤醒下一位。
	drop := func() {
		s.mutex.Lock()
		defer s.mutex.Unlock()
		q := s.queues[key]
		if q[0] != w {
			i := slices.Index(q, w)
			s.queues[key] = slices.Delete(q, i, i+1)
			return
		}
		q[0] = nil
		q = q[1:]
		if len(q) == 0 {
			delete(s.queues, key)
			return
		}
		s.queues[key] = q
		close(q[0].ready)
	}
	select {
	case <-w.ready:
		return drop, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}

// waitOrder 复制已入槽队列的轮次顺序，调用方再按可见任务连续编号。
func (s *sessionQueues) waitOrder() map[*turnRun]int {
	s.mutex.Lock()
	defer s.mutex.Unlock()
	order := make(map[*turnRun]int)
	for _, q := range s.queues {
		for i, w := range q {
			if w.run != nil {
				order[w.run] = i + 1
			}
		}
	}
	return order
}

// acquireInput 在历史执行槽之外按发起人串行读取媒体，避免较晚的短文本越过先到的附件。
func (s *sessionQueues) acquireInput(ctx context.Context, sid, user string) (func(), error) {
	return s.acquire(ctx, "\x00"+sid+"\x00"+user)
}
