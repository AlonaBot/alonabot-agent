package turn

import (
	"context"

	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
)

// Reservation 在接纳时确定同一用户各轮次进入历史队列的先后次序。
type Reservation struct {
	queues interface {
		Register(string, string) *dispatch.Position
	}
	order       *dispatch.Position
	history, id string
}

// Reserve 立即占用入队次序，收集取消或入队后释放。
func Reserve(queues interface {
	Register(string, string) *dispatch.Position
}, history, owner, id string) *Reservation {
	return &Reservation{queues: queues, order: queues.Register("\x01"+history+"\x00"+owner, ""), history: history, id: id}
}

// Release 在收集期提前退出时让后继继续入队。
func (r *Reservation) Release() { r.order.Release() }

// Wait 先按接纳次序登记历史位置，再放行后继，成功后将执行槽交给执行器。
func (r *Reservation) Wait(ctx context.Context) (func(), error) {
	if _, err := r.order.Wait(ctx); err != nil {
		return nil, err
	}
	position := r.queues.Register(r.history, r.id)
	r.Release()
	return position.Wait(ctx)
}
