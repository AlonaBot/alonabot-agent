package runtime

import (
	"context"
	"sync"
)

// sessionQueue 用单槽令牌串行同一会话的执行，refs 记录持有与等待的调用数。
type sessionQueue struct {
	slot chan struct{}
	refs int
}

// sessionQueues 按目标会话 SID 分配执行队列，引用归零后删除条目。
type sessionQueues struct {
	mutex  sync.Mutex
	queues map[string]*sessionQueue
}

// acquire 等待会话空位并返回释放函数；ctx 结束放弃等待，引用归零时删除队列条目。
func (s *sessionQueues) acquire(ctx context.Context, sid string) (func(), error) {
	s.mutex.Lock()
	if s.queues == nil {
		s.queues = make(map[string]*sessionQueue)
	}
	queue, ok := s.queues[sid]
	if !ok {
		queue = &sessionQueue{slot: make(chan struct{}, 1)}
		s.queues[sid] = queue
	}
	queue.refs++
	s.mutex.Unlock()

	drop := func() {
		s.mutex.Lock()
		defer s.mutex.Unlock()
		queue.refs--
		if queue.refs == 0 {
			delete(s.queues, sid)
		}
	}
	select {
	case queue.slot <- struct{}{}:
		return func() {
			<-queue.slot
			drop()
		}, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}
