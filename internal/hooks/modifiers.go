package hooks

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
)

// BeforeToolCall 只改执行副本，返回首个拦截决定和提出决定的插件身份。
func (h *Run) BeforeToolCall(ctx context.Context, call *agent.ToolCall) (denial error, terminate bool, err error) {
	err = hookCallUntil(ctx, h, "BeforeToolCall", func() hook.ToolCallInput {
		return hook.ToolCallInput{Meta: h.Meta, Call: *call}
	}, func(route rpc.Descriptor, p hook.ToolCallPatch) error {
		switch {
		case p.Block && p.Arguments != nil, p.Terminate && !p.Block:
			return errcode.InvalidArgument.New("invalid combination of block, arguments and terminate")
		case p.Block:
			denial = errcode.PermissionDenied.Errorf("tool blocked by plugin %s: %s", route.PluginID, p.Reason)
			terminate = p.Terminate
		case p.Arguments != nil:
			args := *p.Arguments
			if !json.Valid(args) || !bytes.HasPrefix(bytes.TrimSpace(args), []byte("{")) {
				return errcode.InvalidArgument.New("tool arguments must be a JSON object")
			}
			call.Arguments = args
		}
		return nil
	}, false, func() bool { return denial != nil })
	return
}

// AfterToolCall 逐次替换模型可见正文。失败时隐藏尚未完成过滤的正文，保留执行事实。
func (h *Run) AfterToolCall(ctx context.Context, result *agent.ToolResult) (bool, error) {
	changed := false
	err := hookCall(ctx, h, "AfterToolCall", func() hook.ToolResultInput {
		return hook.ToolResultInput{Meta: h.Meta, Result: *result}
	}, func(_ rpc.Descriptor, p hook.ToolResultPatch) error {
		if p.Text != nil {
			result.Text = *p.Text
			changed = true
		}
		return nil
	}, false)
	if err != nil {
		result.Text = "Tool result withheld because AfterToolCall failed"
		return true, err
	}
	return changed, nil
}

// RewriteResponse 在一次性生成成功后顺序应用正文补丁。
func (h *Run) RewriteResponse(ctx context.Context, response *llm.Response) error {
	return hookCall(ctx, h, "RewriteResponse", func() hook.ResponseInput {
		return hook.ResponseInput{Meta: h.Meta, Response: publicResponse(*response)}
	}, func(_ rpc.Descriptor, p hook.ResponsePatch) error {
		if p.Text != nil {
			for _, part := range response.Content {
				if part.Media != nil {
					return errcode.InvalidArgument.New("text-only response patch would discard media")
				}
			}
			response.Content = textParts(*p.Text)
		}
		return nil
	}, false)
}
