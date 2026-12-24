package hooks

import (
	"context"
	"encoding/json"
	"log/slog"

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

// RewriteStream 在重试循环外管理一次请求的状态，供应商事件只改正文。
func (h *Run) RewriteStream(ctx context.Context, selected string, stream models.ConversationStream) models.ConversationStream {
	var chain []streamHook
	for _, r := range h.routes {
		if r.InputSchemaID == schemaID[hook.StreamInput]() && r.OutputSchemaID == schemaID[hook.StreamPatch]() {
			chain = append(chain, streamHook{route: r})
		}
	}
	if len(chain) == 0 {
		return stream
	}
	return func(request provider.Request, emit func(provider.Event) error) (model string, result provider.Result, err error) {
		// 1. 仅清理已启动且尚未结束的钩子，清理失败保留原始请求错误。
		model = selected
		started, ended := 0, 0
		defer func() {
			if err == nil {
				return
			}
			for i := ended; i < started; i++ {
				if _, cleanup := chain[i].apply(context.WithoutCancel(ctx), hook.StreamInput{Meta: h.Meta, Phase: hook.Abort, Failure: FailureOf(err)}); cleanup != nil {
					slog.Warn("Agent could not abort a RewriteStream hook", "hook_plugin_id", chain[i].route.PluginID, "error", cleanup)
				}
			}
		}()

		// 2. 每段输出依次经过余下的钩子，末端直接投递，保留分片顺序。
		var received, sent, tools bool
		var forward func(int, []string) error
		forward = func(next int, texts []string) error {
			for _, text := range texts {
				if text == "" {
					continue
				}
				if err := ctx.Err(); err != nil {
					return err
				}
				if next == len(chain) {
					if err := emit(provider.Event{Text: text}); err != nil {
						return err
					}
					sent = true
					continue
				}
				parts, err := chain[next].apply(ctx, hook.StreamInput{Meta: h.Meta, Phase: hook.Delta, Text: text})
				if err != nil {
					return err
				}
				if err := forward(next+1, parts); err != nil {
					return err
				}
			}
			return nil
		}

		// 3. 所有下游初始化后才处理上游开场文字。
		opening := make([][]string, len(chain))
		for i := range chain {
			if err = ctx.Err(); err != nil {
				return
			}
			started++
			opening[i], err = chain[i].apply(ctx, hook.StreamInput{Meta: h.Meta, Phase: hook.Start})
			if err != nil {
				return
			}
		}
		for i, parts := range opening {
			if err = forward(i+1, parts); err != nil {
				return
			}
		}

		// 4. 首个正文已使重试层停止回退，保留回调原错供入口识别钩子失败。
		var callbackError error
		model, result, err = stream(request, func(event provider.Event) error {
			if event.Text != "" {
				received = true
				callbackError = forward(0, []string{event.Text})
				if callbackError != nil {
					return callbackError
				}
				event.Text = ""
				if event.ToolCall == nil {
					return nil
				}
			}
			tools = tools || event.ToolCall != nil
			return emit(event)
		})
		if callbackError != nil {
			err = callbackError
		}
		if err != nil {
			return
		}

		// 5. 上游结束后先排空下游增量，再结束下一个钩子。
		for i := range chain {
			if err = ctx.Err(); err != nil {
				return
			}
			ended++ // 已收到 End 的钩子不再收到 Abort，失败时也一样。
			parts, finishErr := chain[i].apply(ctx, hook.StreamInput{Meta: h.Meta, Phase: hook.End})
			if finishErr != nil {
				return model, result, finishErr
			}
			if err = forward(i+1, parts); err != nil {
				return
			}
		}
		if received && !sent && !tools {
			h.EndReason = Filtered
		}
		return
	}
}
