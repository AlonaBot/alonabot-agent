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

// sessionQueues 按历史键分配执行队列，引用归零后删除条目。
type sessionQueues struct {
	mutex  sync.Mutex
	queues map[string]*sessionQueue
}

// acquire 等待会话空位并返回释放函数；ctx 结束放弃等待，引用归零时删除队列条目。
func (s *sessionQueues) acquire(ctx context.Context, key string) (func(), error) {
	s.mutex.Lock()
	if s.queues == nil {
		s.queues = make(map[string]*sessionQueue)
	}
	queue, ok := s.queues[key]
	if !ok {
		queue = &sessionQueue{slot: make(chan struct{}, 1)}
		s.queues[key] = queue
	}
	queue.refs++
	s.mutex.Unlock()

	drop := func() {
		s.mutex.Lock()
		defer s.mutex.Unlock()
		queue.refs--
		if queue.refs == 0 {
			delete(s.queues, key)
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

// acquireInput 在历史执行槽之外按发起人串行读取媒体，避免较晚的短文本越过先到的附件。
func (s *sessionQueues) acquireInput(ctx context.Context, sid, user string) (func(), error) {
	return s.acquire(ctx, "\x00"+sid+"\x00"+user)
}
