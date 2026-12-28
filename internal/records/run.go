// Package records 在父调用存活期间同步上报执行事件，按实际请求汇总用量。
package records

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"regexp"
	"strings"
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

const privateNames = `authorization|proxy-authorization|x-api-key|x-goog-api-key|api[_-]?key|[a-z_]*token|[a-z_]*handle|(?:message|media|attachment)_?refs?|attachment|local_?path|platform_?file|inline_?base64|password|secret|cookie|set-cookie`

// 路径中的空格只连接以目录分隔符或文件扩展名结束的片段。
const (
	pathDelimiters = `/\\\s"'<>\x60,;()\[\]，。；、！？：（）`
	pathWord       = `[^` + pathDelimiters + `]+`
	spacedWords    = `(?:[^.` + pathDelimiters + `]+ +)`
	pathRoot       = `(?:/(?:Users|home|var|tmp|etc|opt|srv|mnt|root|private|Volumes|Library|System|Applications|proc|dev|usr|bin|sbin)/|\b[a-z]:[\\/]|\\\\` + pathWord + `\\)`
	pathDirectory  = `(?:` + spacedWords + `*` + pathWord + `[\\/])`
	pathFile       = `(?:` + spacedWords + `+?` + pathWord + `\.` + pathWord + `|` + pathWord + `)`
)

var (
	privateField  = regexp.MustCompile(`(?i)^(?:ref|` + privateNames + `)$`)
	privateText   = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^/\s@]+@|\b[\w.-]+:(?:private|group|channel):[^\s"/]+/[^\s"\]]+|\b(?:bearer|basic)\s+[^\s,"']+|\b(?:` + privateNames + `)["']?\s*[:=]\s*(?:(?:bearer|basic)\s+)?(?:"(?:\\.|[^"\\])*"|\[[^\]]*\]|[^\s,;}&]+)`)
	publicURL     = regexp.MustCompile(`(?i)https?://[^\s"'<>\x60),;\]，。；、！？：]+`)
	urlUser       = regexp.MustCompile(`(?i)^(https?://)[^/?#@]+@`)
	urlCredential = regexp.MustCompile(`(?i)([?&](?:key|api[_-]?key|token|secret|password|sig|signature|access_token|auth|authorization|(?:media|attachment)_(?:token|ref|handle))=)[^&#]*`)
	localPath     = regexp.MustCompile(`(?i)` + pathRoot + pathDirectory + `*` + pathFile + `?`)
)

// redact 逐层清理工具载荷和嵌套的 JSON 字符串，保留普通字段与数字精度。
func (r *Run) redact(text string) string {
	if text == "" {
		return text
	}
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
		var value any
		if json.Valid([]byte(trimmed)) {
			decoder := json.NewDecoder(strings.NewReader(trimmed))
			decoder.UseNumber()
			if err := decoder.Decode(&value); err != nil {
				return "[REDACTED]"
			}
			raw, err := json.Marshal(r.redactValue(value))
			if err != nil {
				return "[REDACTED]"
			}
			return r.sanitize(string(raw))
		}
	}
	return r.redactText(text, true)
}

// redactText 分开处理网址和普通文本，只有自由正文需要隐藏本地路径。
func (r *Run) redactText(text string, paths bool) string {
	var clean strings.Builder
	writeText := func(part string) {
		part = privateText.ReplaceAllString(part, "[REDACTED]")
		if paths {
			part = localPath.ReplaceAllString(part, "[REDACTED]")
		}
		clean.WriteString(part)
	}

	start := 0
	for _, span := range publicURL.FindAllStringIndex(text, -1) {
		writeText(text[start:span[0]])
		address := urlUser.ReplaceAllString(text[span[0]:span[1]], "${1}[REDACTED]@")
		clean.WriteString(urlCredential.ReplaceAllString(address, "${1}[REDACTED]"))
		start = span[1]
	}
	writeText(text[start:])
	return r.sanitize(clean.String())
}

// redactValue 移除含访问权限的字段，继续检查正文和嵌套对象。
func (r *Run) redactValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, child := range v {
			if privateField.MatchString(key) || r.redact(key) != key {
				delete(v, key)
			} else {
				v[key] = r.redactValue(child)
			}
		}
	case []any:
		for i := range v {
			v[i] = r.redactValue(v[i])
		}
	case string:
		return r.redact(v)
	}
	return value
}

// Send 原地脱敏报告引用的 Attempt 和 Body，累计用量并标记未完成的投递。上报时保留父调用身份并忽略取消，上报失败只记日志，保留本地状态。
func (r *Run) Send(start time.Time, e execution.Report) {
	e.RunID, e.TurnID, e.StartedAtMS = r.ID, r.turn, start.UnixMilli()
	if e.ID == "" {
		e.ID = rand.Text()
		e.DurationMS = time.Since(start).Milliseconds()
	}
	if e.Stage == "delivery" && e.Status != "succeeded" {
		r.incompleteDelivery = true
	}
	e.Name = r.redactText(e.Name, false)
	if a := e.Attempt; a != nil {
		a.TargetProvider = r.redactText(a.TargetProvider, false)
		a.TargetModel = r.redactText(a.TargetModel, false)
		a.Provider = r.redactText(a.Provider, false)
		a.Model = r.redactText(a.Model, false)
		r.Total.Add(a)
	}
	if b := e.Body; b != nil {
		for _, field := range []*string{&b.Context, &b.Request, &b.Response, &b.Reasoning, &b.Candidate, &b.Confirmed, &b.Arguments, &b.Result, &b.Delivery, &b.Error} {
			*field = r.redact(*field)
		}
	}
	if _, err := rpc.JSON[execution.Report, execution.Receipt](execution.Service).Call(context.WithoutCancel(r.parent), e); err != nil {
		slog.Warn("Agent failed to report an execution event", "stage", e.Stage, "error", r.redact(err.Error()))
	}
}

// Event 记录运行或排队状态变化。
func (r *Run) Event(stage, status string) {
	r.Send(time.Now(), execution.Report{Stage: stage, Status: status})
}

// Status 将取消和超过截止时间的错误归为 canceled，其他错误归为 failed，无错误时返回 succeeded。
func Status(err error) string {
	if err == nil {
		return "succeeded"
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errcode.Of(err) == errcode.Cancelled {
		return "canceled"
	}
	return "failed"
}

// Finish 写入最终交付候选和运行结论。
func (r *Run) Finish(text string, silent bool, err error) {
	e := execution.Report{Stage: "run", Status: Status(err), Body: &execution.Body{Candidate: text}}
	if err != nil {
		e.ErrorCode = errcode.Of(err).String()
		e.Body.Error = err.Error()
	} else if silent {
		e.Status = "silent"
	} else if r.incompleteDelivery {
		e.Status = "partial"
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
