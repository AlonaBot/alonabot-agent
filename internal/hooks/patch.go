package hooks

import (
	"slices"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	agenttools "github.com/AlonaBot/alonabot-agent/internal/tools"
)

// applyRequestPatch 校验插件的可写请求字段，再应用模型、消息、工具与注入变更。
func (h *Run) applyRequestPatch(r rpc.Descriptor, p hook.RequestPatch, view *hook.RequestView, replaced *bool) error {
	// 1. 校验并应用模型、输出上限、人格和文本消息。
	if p.Model != nil {
		if err := h.validateModel(*p.Model); err != nil {
			return err
		}
		view.Model = *p.Model
	}
	if p.MaxOutputTokens != nil {
		if *p.MaxOutputTokens < 0 {
			return errcode.InvalidArgument.New("max_output_tokens must be non-negative")
		}
		view.MaxOutputTokens = *p.MaxOutputTokens
		h.requestMaxTokens = p.MaxOutputTokens
	}
	if p.Persona != nil {
		view.Persona = *p.Persona
	}
	if p.Messages != nil {
		if err := preserveMessageMedia(view.Messages, *p.Messages); err != nil {
			return err
		}
		view.Messages = *p.Messages
		*replaced = true
	}

	// 2. 工具只保留当前视图的子集，描述仍取可信目录。
	if p.Tools != nil {
		if h.Meta.RunID == "" && len(*p.Tools) > 0 {
			return errcode.InvalidArgument.New("standalone generation does not support tools")
		}
		var selected []hook.Tool
		for _, tool := range *p.Tools {
			index := slices.IndexFunc(view.Tools, func(v hook.Tool) bool { return v.Name == agenttools.HookName(tool.Name) })
			if index < 0 {
				return errcode.InvalidArgument.New("unknown hook tool")
			}
			selected = append(selected, view.Tools[index])
		}
		view.Tools = selected
	}

	// 3. 注入继续按服务身份绑定所有者及作用域。
	return h.changes(r, p.Injections)
}

// applyRunPatch 校验并应用 BeforeRun 的请求字段补丁及轮次注入变更。
func (h *Run) applyRunPatch(r rpc.Descriptor, p hook.RunPatch, request *agentapi.RunRequest) error {
	// 1. Skip 仅在支持跳过的入口生效：本轮直接静默结束，同一 Patch 的请求替换与注入不再校验或应用。
	if p.Skip && h.SkipSupported {
		h.Skip = true
		return nil
	}

	// 2. 先合并再校验，保留前序钩子未被覆盖的字段和原有媒体授权。
	if patch := p.Request; patch != nil {
		next := *request
		if patch.Model != nil {
			if err := h.validateModel(*patch.Model); err != nil {
				return err
			}
			next.Input.Model = *patch.Model
		}
		if patch.System != nil {
			next.Input.System = *patch.System
		}
		if patch.MaxOutputTokens != nil {
			next.Input.MaxOutputTokens = *patch.MaxOutputTokens
		}
		if patch.Fallback != nil {
			next.Input.Fallback = *patch.Fallback
		}
		if patch.Tools != nil {
			next.Tools = patch.Tools
		}
		if patch.Messages != nil {
			messages := slices.Clone(*patch.Messages)
			for i, m := range messages {
				for _, part := range m.Content {
					if part.Media != nil && (i >= len(request.Input.Messages) || len(request.Input.Messages[i].Media()) == 0) {
						return errcode.InvalidArgument.New("hook cannot add media")
					}
				}
			}
			for i, m := range request.Input.Messages {
				if len(m.Media()) == 0 {
					continue
				}
				if i >= len(messages) || messages[i].Role != m.Role || len(messages[i].Content) != len(m.Content) {
					return errcode.InvalidArgument.New("hook must preserve media positions and roles")
				}
				messages[i].Content = slices.Clone(messages[i].Content)
				for j, p := range m.Content {
					if (p.Media == nil) != (messages[i].Content[j].Media == nil) {
						return errcode.InvalidArgument.New("hook must preserve media positions")
					}
					messages[i].Content[j].Media = p.Media
					messages[i].Content[j].Quoted = p.Quoted
				}
			}
			next.Input.Messages = messages
		}
		if err := llm.Validate(next.Input); err != nil {
			return err
		}
		*request = next
		h.MessagesPatched = h.MessagesPatched || patch.Messages != nil
		if patch.MaxOutputTokens != nil {
			h.runMaxTokens = patch.MaxOutputTokens
		}
	}

	// 3. 请求注入留至第一次模型请求，Run 注入留至整轮结束。
	return h.changes(r, p.Injections)
}
