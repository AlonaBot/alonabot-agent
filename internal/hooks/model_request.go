package hooks

import (
	"context"
	"slices"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	aiapi "github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	agentcompression "github.com/AlonaBot/alonabot-agent/internal/compression"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

// HookStream 在模型重试之外应用请求钩子，全部模型尝试共享最终请求视图；reasoning 保存会话对各模型的思考等级选择。
func (h *Run) HookStream(ctx context.Context, selected *models.Model, input llm.Request, base func() ([]hook.Injection, error), currentMessages func(provider.Request) []provider.Message, prepare func(*models.Model, provider.Request, string) (provider.Request, error), compression *agentcompression.Context, reasoning map[string]string) models.ConversationStream {
	compression.Hooks = h
	return h.modelStream(ctx, selected, input, base, currentMessages, prepare, compression, reasoning)
}

// IndependentStream 保留独立输入的媒体位置和输出上限，每次尝试使用实际模型准备媒体。
func (h *Run) IndependentStream(ctx context.Context, input llm.Request, attach func(*models.Model, []provider.Message) error) models.ConversationStream {
	if input.MaxOutputTokens > 0 {
		h.runMaxTokens = &input.MaxOutputTokens
	}
	return h.modelStream(ctx, h.agent.Models.Model(input.Model), input, func() ([]hook.Injection, error) { return nil, nil }, func(request provider.Request) []provider.Message { return request.Messages }, func(model *models.Model, current provider.Request, _ string) (provider.Request, error) {
		current.Messages = slices.Clone(current.Messages)
		return current, attach(model, current.Messages)
	}, nil, nil)
}

// requestWindow 允许请求钩子读取原始历史并准备替换后的消息，候选视图归压缩包维护。
type requestWindow interface {
	FullHistory() []provider.Message
	SetInjections(turn, end string)
	PreparePatched(*models.Model, provider.Request, string) (provider.Request, error)
	DeferredTools() []string
}

// modelStream 在重试外固定请求视图，独立任务直接准备输入，对话轮次按容量压缩历史。
func (h *Run) modelStream(ctx context.Context, selected *models.Model, input llm.Request, base func() ([]hook.Injection, error), currentMessages func(provider.Request) []provider.Message, prepare func(*models.Model, provider.Request, string) (provider.Request, error), compression requestWindow, reasoning map[string]string) models.ConversationStream {
	return func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		// 1. 在尝试循环外应用一次请求钩子，冻结本次 system 和工具子集。
		started := time.Now()
		injections, err := base()
		if err != nil {
			h.contextEvent(started, "", nil, err)
			return "", provider.Result{}, err
		}
		initialTokens := selected.MaxOutputTokens
		if h.runMaxTokens != nil {
			initialTokens = *h.runMaxTokens
		}
		var originalMessages []provider.Message
		if compression != nil {
			originalMessages = compression.FullHistory()
		}
		history := hookMessages(originalMessages)
		turnIndex := len(history)
		currentTurn := currentMessages(request)
		originalMessages = append(originalMessages, currentTurn...)
		view := hook.RequestView{Persona: input.System, Model: selected.Name, MaxOutputTokens: initialTokens, Messages: append(history, hookMessages(currentTurn)...), Tools: hookTools(request.Tools)}
		hasTurnMedia := compression != nil && len(h.Inputs) > 0 && len(h.Inputs[0].Media) > 0
		if hasTurnMedia {
			view.Messages[turnIndex].Content = h.Inputs[0].Content
			view.Messages[turnIndex].Media = h.Inputs[0].Media
		} else if compression == nil {
			applyPublicMedia(view.Messages, input.Messages)
		}
		replaced, prompt, err := h.beforeRequest(ctx, &view, injections)
		system := prompt.System
		h.contextEvent(started, system, view.Messages, err)
		if err != nil {
			return "", provider.Result{}, err
		}
		if compression != nil {
			compression.SetInjections(prompt.Turn, prompt.RequestEnd)
		}
		request.Tools = providerTools(view.Tools, request.Tools)
		var content []aiapi.Part

		// 2. 各尝试模型按自身容量压缩；消息 Patch 只含文本，Replay 从原请求恢复。
		chat := h.agent.Models.Model(view.Model)
		var inputs []llm.Message
		if h.ImagesRequired && chat.AcceptsImages() {
			inputs = []llm.Message{llm.User([]aiapi.Part{aiapi.Image(aiapi.MediaPart{MIME: "image/*"})})}
		}
		stream := h.agent.Models.RetryStream(h.Records.Context(ctx), chat, input.Fallback, inputs, reasoning, func(model *models.Model, current provider.Request) (provider.Request, error) {
			// 回退模型可能缺少视觉能力，不向它提供查看入口。
			if !model.AcceptsImages() {
				current.Tools = slices.DeleteFunc(slices.Clone(current.Tools), func(t provider.Tool) bool { return t.Name == builtin.ViewImageToolName })
			}
			current.MaxTokens = model.MaxOutputTokens
			if h.requestMaxTokens != nil && *h.requestMaxTokens > 0 {
				current.MaxTokens = *h.requestMaxTokens
			}
			// 替换视图只携带描述，实际图片按原始消息位置恢复。
			if replaced {
				current.Messages = providerMessages(view.Messages)
				if hasTurnMedia {
					h.RestoreImages(model, &current.Messages[turnIndex])
				}
				restoreMessagePayloads(model, current.Messages, originalMessages)
				if compression == nil {
					applyContent(view.Messages, current.Messages)
				} else if hasTurnMedia && h.OrderInput != nil {
					h.OrderInput(&current.Messages[turnIndex], view.Messages[turnIndex].Content)
				}
			}
			var err error
			if replaced && compression != nil {
				current, err = compression.PreparePatched(model, current, system)
			} else {
				current, err = prepare(model, current, system)
			}
			if err != nil {
				return current, err
			}
			if compression == nil {
				current.Messages = prompt.appendStandalone(current.Messages)
			}
			current.Messages = slices.DeleteFunc(current.Messages, func(m provider.Message) bool { return m.Role == provider.RoleSystem })
			current.Messages = append([]provider.Message{{Role: provider.RoleSystem, Content: system}}, current.Messages...)
			names := make([]string, 0, len(current.Tools))
			for _, tool := range current.Tools {
				names = append(names, tool.Name)
			}
			if compression != nil {
				names = append(names, compression.DeferredTools()...)
			}
			h.RequestTools = &names
			if h.Prepared != nil {
				h.Prepared(model, current)
			}

			return current, nil
		})

		// 3. 仅对最终尝试结果运行观察者，已交付增量按原序汇总。
		model, result, err := h.RewriteStream(ctx, stream)(request, func(event provider.Event) error {
			if err := emit(event); err != nil {
				return err
			}
			if event.Media != nil {
				part, err := h.DeliverMedia(*event.Media)
				if err != nil {
					return err
				}
				content = append(content, part)
			} else if event.Text != "" {
				content = append(content, aiapi.Text(event.Text))
			}
			return nil
		})
		h.OnResponse(ctx, responseFrom(model, content, result), err)

		return model, result, err
	}
}

// GenerateHooks 为独立生成应用请求级钩子，返回最终模型及文本请求。
func (a *Dispatcher) GenerateHooks(c *sdk.RPCContext, run *records.Run, selected *models.Model, request provider.Request, messages []llm.Message) (*Run, *models.Model, provider.Request, error) {
	// 1. 建立独立生成的请求级钩子状态，以 system 消息构造人格视图，再调用 BeforeRequest 钩子。
	h, err := a.NewHookRun(c, hook.Meta{}, nil, true, run)
	if err != nil {
		return h, selected, request, err
	}
	persona := ""
	for _, m := range request.Messages {
		if m.Role == provider.RoleSystem {
			persona = m.Content
		}
	}
	view := hook.RequestView{Persona: persona, Messages: hookMessages(request.Messages), Model: selected.Name, MaxOutputTokens: request.MaxTokens}
	if view.MaxOutputTokens == 0 {
		view.MaxOutputTokens = selected.MaxOutputTokens
	}
	applyPublicMedia(view.Messages, messages)

	started := time.Now()
	_, prompt, err := h.beforeRequest(c, &view, nil)
	system := prompt.System
	h.contextEvent(started, system, view.Messages, err)
	if err != nil {
		return h, selected, request, err
	}

	// 2. 保留钩子指定的上限，未指定时由各候选模型决定。
	request.Messages = prompt.appendStandalone(providerMessages(view.Messages))
	applyContent(view.Messages, request.Messages)
	request.Messages = append([]provider.Message{{Role: provider.RoleSystem, Content: system}}, request.Messages...)
	selected = a.Models.Model(view.Model)
	request.Model = selected.Model
	if h.requestMaxTokens != nil {
		request.MaxTokens = *h.requestMaxTokens
	}

	return h, selected, request, nil
}
