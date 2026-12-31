// Package records 在父调用存活期间同步上报执行事件，按实际请求汇总用量。
//
// # 包的组成
//
// [Run.MarkQueued] 和 [Run.MarkRunning] 分别上报排队与开始执行，[Run.Finish] 上报运行结论。
// [Run.Send] 脱敏后上报事件，[Totals] 汇总用量，[HTTP] 跟踪单次传输。
package records

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
)

// Run 由轮次串行持有，所有请求共用父调用和脱敏配置。
type Run struct {
	parent             context.Context
	ID, turn           string
	started            time.Time
	sanitize           func(string) string
	Total              Totals
	incompleteDelivery bool
}

type runKey struct{}

// New 给独立调用分配标识，插件轮次沿用提交时的标识。
func New(ctx context.Context, id, turn string, sanitize func(string) string) *Run {
	if id == "" {
		var raw [16]byte
		rand.Read(raw[:])
		id = hex.EncodeToString(raw[:])
	}
	return &Run{parent: ctx, ID: id, turn: turn, started: time.Now(), sanitize: sanitize}
}

// LogSource 以调用插件或账号标识运行来源，独立后台调用沿用运行编号。
func (r *Run) LogSource() string {
	if caller, ok := r.parent.(interface{ Caller() string }); ok && caller.Caller() != "" {
		return caller.Caller()
	}
	if account, ok := r.parent.(interface{ Instance() string }); ok && account.Instance() != "" {
		return account.Instance()
	}
	return r.ID
}

// Context 传递当前运行并保留插件轮次的代次检查。
func (r *Run) Context(ctx context.Context) context.Context {
	bound := context.WithValue(ctx, runKey{}, r)
	if check, ok := ctx.(generation); ok {
		return struct {
			context.Context
			generation
		}{bound, check}
	}
	return bound
}

type generation interface{ CheckGeneration() error }

// From 读取当前运行，手动压缩等独立请求由请求入口分配标识。
func From(ctx context.Context) *Run { r, _ := ctx.Value(runKey{}).(*Run); return r }

// Totals 仅保留每次请求均报告的计数。
type Totals struct {
	execution.Attempt
	seen bool
}

// Add 逐项合并请求用量，缺报后该项持续未知。
func (t *Totals) Add(a *execution.Attempt) {
	sum := func(old, next *int) *int {
		if !t.seen {
			return next
		}
		if old == nil || next == nil {
			return nil
		}
		return new(*old + *next)
	}
	t.InputTokens = sum(t.InputTokens, a.InputTokens)
	t.OutputTokens = sum(t.OutputTokens, a.OutputTokens)
	t.ReasoningTokens = sum(t.ReasoningTokens, a.ReasoningTokens)
	t.CacheReadTokens = sum(t.CacheReadTokens, a.CacheReadTokens)
	t.CacheWriteTokens = sum(t.CacheWriteTokens, a.CacheWriteTokens)
	t.seen = true
}

// Send 原地脱敏报告引用的 Attempt 和 Body，累计用量并标记未完成的投递。上报时保留父调用身份并忽略取消，上报失败只记日志，保留本地状态。
func (r *Run) Send(start time.Time, e execution.Report) {
	e.RunID, e.TurnID, e.StartedAtMS = r.ID, r.turn, start.UnixMilli()
	if e.ID == "" {
		e.ID = rand.Text()
		e.DurationMS = time.Since(start).Milliseconds()
	}
	if e.Stage == StageDelivery && e.Status != StatusSucceeded {
		r.incompleteDelivery = true
	}
	r.redactReport(&e)
	if e.Attempt != nil {
		r.Total.Add(e.Attempt)
	}
	if _, err := rpc.JSON[execution.Report, execution.Receipt](execution.Service).Call(context.WithoutCancel(r.parent), e); err != nil {
		slog.Warn("Agent failed to report an execution event", "stage", e.Stage, "error", r.redact(err.Error()))
	}
}

// MarkRunning 在本轮开始实际处理时上报运行状态。
func (r *Run) MarkRunning() {
	r.Send(time.Now(), execution.Report{Stage: stageRun, Status: StatusRunning})
}

// MarkQueued 在接纳后、取得执行槽前记录排队状态。
func (r *Run) MarkQueued() {
	r.Send(time.Now(), execution.Report{Stage: stageQueue, Status: statusQueued})
}

// Status 将取消和超过截止时间的错误归为 canceled，其他错误归为 failed，无错误时返回 succeeded。
func Status(err error) string {
	if err == nil {
		return StatusSucceeded
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errcode.Of(err) == errcode.Cancelled {
		return StatusCanceled
	}
	return StatusFailed
}

// Finish 写入最终交付候选和运行结论。
func (r *Run) Finish(text string, silent bool, err error) {
	e := execution.Report{Stage: stageRun, Status: Status(err), Body: &execution.Body{Candidate: text}}
	if err != nil {
		e.ErrorCode = errcode.Of(err).String()
		e.Body.Error = err.Error()
	} else if silent {
		e.Status = statusSilent
	} else if r.incompleteDelivery {
		e.Status = StatusPartial
	}
	r.Send(r.started, e)
}

// HTTP 在实际进入 HTTP 客户端时标记请求，校验失败不计入用量。
type HTTP struct {
	Sent   bool
	Status int
}

type httpKey struct{}

// Context 仅为本次请求关联传输状态。
func (h *HTTP) Context(ctx context.Context) context.Context {
	return context.WithValue(ctx, httpKey{}, h)
}

// Sent 保存上游实际状态码，连接失败时保持零值。
func Sent(ctx context.Context, status int) {
	if h, ok := ctx.Value(httpKey{}).(*HTTP); ok {
		h.Sent = true
		h.Status = status
	}
}
