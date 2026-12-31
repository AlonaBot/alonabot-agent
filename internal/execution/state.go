package execution

import (
	"context"
	"sync"
	"time"

	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
)

// 阶段名称供任务查询和控制入口在同一登记锁内读取。
const (
	Collecting      = "collecting"
	Queued          = "queued"
	Waiting         = "waiting"
	Planning        = "planning"
	Confirming      = "confirming"
	Executing       = "executing"
	Streaming       = "streaming"
	Finishing       = "finishing"
	PolicyAuto      = "auto"
	PolicyQueue     = "queue"
	PolicySteer     = "steer"
	PolicyInterrupt = "interrupt"
)

// State 在轮次登记锁下接纳输入、认领外部操作和关闭本轮。只有执行协程修改重放内容。
type State struct {
	mutex            *sync.Mutex
	id               string
	plugin           bool
	phase            string
	updated          int64
	stop             event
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
	historyInputs    []messaging.TurnInput
	PendingImages    bool // 仅执行协程记录本轮尚未成功送达模型的用户图片。
	Unknown          bool
	historyStart     int // historyStart 固定本次生成前的回执边界，仅执行协程读写。
	round            *messaging.Round
}

// NewState 将阶段和取消信号绑定到登记表的锁，供控制入口与执行协程共同使用。
func NewState(mutex *sync.Mutex, id string, plugin, vision bool) *State {
	return &State{mutex: mutex, id: id, plugin: plugin, vision: vision, phase: Queued}
}

// Stage 由持登记锁的调用方读取。
func (r *State) Stage() string {
	if r.Ended() {
		return Finishing
	}
	switch r.phase {
	case preparing, nextModel, batch, summarizing:
		return Planning
	case admitted:
		return Queued
	case restoring, saving, notifying, releasing, publishing:
		return Finishing
	default:
		return r.phase
	}
}

// Updated 在登记锁内返回最近阶段切换时间。
func (r *State) Updated() int64 { return r.updated }

// setPhase 只在外部可见阶段变化时更新查询时间。
func (r *State) setPhase(phase string) {
	if phase != r.phase {
		previous := r.Stage()
		r.phase = phase
		if previous != r.Stage() {
			r.updated = time.Now().UnixMilli()
		}
	}
}

// Close 在登记锁内关闭接纳。未处理的追补只进入本轮历史，重置时丢弃旧代次的输入。
func (r *State) Close() {
	r.transition(finish)
	if !r.Resetting() {
		r.historyInputs = append(r.historyInputs, r.steers...)
	}
	r.steers = nil
}

// Live 在登记锁内排除取消、中断和已经结束的轮次。
func (r *State) Live() bool { return !r.Ended() && r.stop == 0 }

// Cancel 在登记锁内记录明确的取消请求。
func (r *State) Cancel() { r.transition(cancel) }

// Interrupt 在登记锁内记录延续丢失或组件重载。
func (r *State) Interrupt() { r.transition(interrupt) }

// Cancelled 在登记锁内区分主动取消和重载。
func (r *State) Cancelled() bool { return r.stop == cancel || r.stop == reset }

// Ended 在登记锁内检查终态是否已经发布。
func (r *State) Ended() bool {
	switch turnapi.Status(r.phase) {
	case turnapi.Cancelled, turnapi.Interrupted, turnapi.Silent, turnapi.Failed, turnapi.Completed:
		return true
	default:
		return false
	}
}

// End 与结果发布共用登记锁，释放保留期内无需再读取的输入和上下文。
func (r *State) End(cause error, skipped, failed bool) turnapi.Status {
	status := r.status(cause, skipped, failed)
	r.setPhase(string(status))
	r.steers, r.historyInputs, r.round = nil, nil, nil
	r.generation, r.cancelGeneration = nil, nil
	return status
}

// status 在登记锁内按终止来源、静默和部分失败的优先级决定插件终态。
func (r *State) status(cause error, skipped, failed bool) turnapi.Status {
	switch {
	case r.Cancelled():
		return turnapi.Cancelled
	case r.stop == interrupt || cause != nil:
		return turnapi.Interrupted
	case skipped:
		return turnapi.Silent
	case failed:
		return turnapi.Failed
	default:
		return turnapi.Completed
	}
}

// Reset 在登记锁内关闭旧代次的接纳并阻止旧输入写回。
func (r *State) Reset() { r.transition(reset) }

// Resetting 在登记锁内指示本轮的历史已经失效。
func (r *State) Resetting() bool { return r.stop == reset }
