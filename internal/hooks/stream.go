package hooks

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// streamHook 由单次请求独占，状态只在成功应用补丁时更新。
type streamHook struct {
	route rpc.Descriptor
	state json.RawMessage
}

// apply 跳过可选失败时保留原段和上一次状态。
func (s *streamHook) apply(ctx context.Context, in hook.StreamInput) ([]string, error) {
	in.State = s.state
	patch, err := rpc.JSON[hook.StreamInput, hook.StreamPatch](s.route.Target).Call(ctx, in)
	if err != nil {
		if skipHookFailure(s.route.Optional, false, errcode.Of(err)) {
			slog.Warn("Agent skipped an optional RewriteStream hook", "hook_plugin_id", s.route.PluginID, "phase", in.Phase, "error", err)
			return []string{in.Text}, nil
		}
		return nil, &Failure{err}
	}
	s.state = patch.State
	return patch.Texts, nil
}

// rewriteInterval 是同一请求两批增量改写的最小间隔，取值与 SDK Stream 编辑同一目标的间隔一致。
const rewriteInterval = time.Second

// rewriter 合并一次模型请求的正文并依次交给各钩子。mu 使供应商回调与定时处理互斥。
type rewriter struct {
	ctx  context.Context
	h    *Run
	emit func(provider.Event) error

	mu             sync.Mutex
	chain          []streamHook
	started, ended int // 前 started 个钩子已收到 Start，前 ended 个已收到 End。
	pending        strings.Builder
	timer          *time.Timer // 非 nil 表示已安排处理 pending。
	last           time.Time   // 上一批处理完成的时间。
	closed         bool
	received       bool
	sent           bool
	tools          bool
	failed         error
}

// process 将合并的正文整批交给每个钩子，上一个的输出作为下一个的输入，最后投递一次。
func (w *rewriter) process(final bool) error {
	if w.timer != nil {
		w.timer.Stop()
		w.timer = nil
	}
	text := w.pending.String()
	w.pending.Reset()
	for i := range w.chain {
		var output strings.Builder
		apply := func(phase hook.StreamPhase, text string) error {
			if err := w.ctx.Err(); err != nil {
				return err
			}
			// 即将实际调用时才计数；已收到 End 的钩子不再收到 Abort，失败时也一样。
			switch phase {
			case hook.Start:
				w.started++
			case hook.End:
				w.ended++
			}
			parts, err := w.chain[i].apply(w.ctx, hook.StreamInput{Meta: w.h.Meta, Phase: phase, Text: text})
			output.WriteString(strings.Join(parts, ""))
			return err
		}
		if i == w.started {
			if err := apply(hook.Start, ""); err != nil {
				return err
			}
		}
		if text != "" {
			if err := apply(hook.Delta, text); err != nil {
				return err
			}
		}
		if final {
			if err := apply(hook.End, ""); err != nil {
				return err
			}
		}
		text = output.String()
	}
	w.last = time.Now()
	if text == "" {
		return nil
	}
	if err := w.ctx.Err(); err != nil {
		return err
	}
	w.sent = true
	return w.emit(provider.Event{Text: text})
}

// event 合并正文，按间隔处理或安排定时处理；工具调用前先处理已到达的正文。
func (w *rewriter) event(event provider.Event) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failed != nil {
		return w.failed
	}
	if event.Text != "" {
		w.pending.WriteString(event.Text)
		if !w.received {
			w.received = true
			// 正文尚未投递时也要登记输出已开始，补充要求才能及时打断生成。
			if w.failed = w.emit(provider.Event{Buffered: true}); w.failed != nil {
				return w.failed
			}
		}
		event.Text = ""
	}
	if (!w.h.HoldText || event.Media != nil) && w.pending.Len() > 0 {
		remaining := time.Until(w.last.Add(rewriteInterval))
		if remaining <= 0 || event.ToolCall != nil || event.Media != nil {
			w.failed = w.process(false)
		} else if w.timer == nil {
			w.timer = time.AfterFunc(remaining, w.flush)
		}
	}
	if w.failed == nil && event.Media != nil {
		w.sent = true
		w.failed = w.emit(event)
	}
	if w.failed == nil && event.ToolCall != nil {
		w.tools = true
		w.failed = w.emit(event)
	}
	return w.failed
}

// flush 在模型暂停输出时处理已合并的正文，失败由下一次回调或收尾返回。
func (w *rewriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	// 等锁期间正文可能已被处理，剩余间隔未到时留给新的定时任务。
	if !w.closed && w.failed == nil && w.pending.Len() > 0 && time.Until(w.last.Add(rewriteInterval)) <= 0 {
		w.failed = w.process(false)
	}
}

// finish 等待进行中的处理，成功时以 End 收尾，失败时丢弃未处理的正文并清理已启动的钩子。
func (w *rewriter) finish(err error) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = true
	if w.timer != nil {
		w.timer.Stop()
	}
	if w.failed != nil {
		err = w.failed // 重试层会包装回调错误，恢复原错供入口识别钩子失败。
	}
	if err == nil && w.received {
		err = w.process(true)
	}
	if err != nil {
		for i := w.ended; i < w.started; i++ {
			if _, cleanup := w.chain[i].apply(context.WithoutCancel(w.ctx), hook.StreamInput{Meta: w.h.Meta, Phase: hook.Abort, Failure: FailureOf(err)}); cleanup != nil {
				slog.Warn("Agent could not abort a RewriteStream hook", "hook_plugin_id", w.chain[i].route.PluginID, "error", cleanup)
			}
		}
		return err
	}
	if w.received && !w.sent && !w.tools {
		w.h.EndReason = Filtered
	}
	return nil
}

// RewriteStream 在重试循环外合并并改写一次请求的正文，没有登记钩子时原样返回 stream。
// 没有正文的请求不调用钩子。
func (h *Run) RewriteStream(ctx context.Context, stream models.ConversationStream) models.ConversationStream {
	var chain []streamHook
	for _, r := range h.routes {
		if r.InputSchemaID == schemaID[hook.StreamInput]() && r.OutputSchemaID == schemaID[hook.StreamPatch]() {
			chain = append(chain, streamHook{route: r})
		}
	}
	if len(chain) == 0 {
		return stream
	}
	return func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		w := &rewriter{ctx: ctx, h: h, emit: emit, chain: slices.Clone(chain)}
		model, result, err := stream(request, w.event)
		return model, result, w.finish(err)
	}
}
