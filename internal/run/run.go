package run

import (
	"context"
	"slices"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// Run 执行独立任务，返回已完成步骤和最终错误。
func (a *Service) Run(c *sdk.RPCContext, input agent.RunRequest) (agent.RunResult, error) {
	return a.RunStream(c, input, func(agent.RunEvent) error { return nil })
}

// RunStream 按执行顺序发布独立任务的正文和工具事件，不加载或写入对话。
func (a *Service) RunStream(c *sdk.RPCContext, input agent.RunRequest, emit func(agent.RunEvent) error) (agent.RunResult, error) {
	// 1. 复用模型服务准入与默认模型，记录原始用户输入的公开描述。
	events := records.New(c, "", "", a.Sanitize)
	events.MarkRunning()
	var filtered bool
	return a.Executor.Execute(c, flow.Request{
		Publish: func(result agent.RunResult, err error) {
			events.Finish(result.Text(), filtered && len(result.Content) == 0, err)
		},
		Prepare: func(completion *flow.Completion) (*flow.Round, error) {
			if err := config.ValidateToolLimits(c.Config()); err != nil {
				return nil, err
			}
			generator := a.Generate
			selected, _, err := generator.Prepare(c, input.Input)
			if err != nil {
				return nil, err
			}
			input.Input.Fallback = input.Input.Model == "" || input.Input.Fallback
			input.Input.Model = selected.Name
			var inputs []hook.TurnInput
			for _, m := range input.Input.Messages {
				if m.Role == llm.RoleUser {
					inputs = append(inputs, hook.TurnInput{Content: hooks.PublicParts(m.Content), Text: m.Text(), Media: hooks.Metadata(m.Media())})
				}
			}
			h, err := a.Hooks.NewHookRun(c, hook.Meta{}, inputs, false, events)
			if h != nil {
				completion.AfterRun = func(err error) agent.RunResult {
					filtered = h.EndReason == hooks.Filtered
					completion.Silent = filtered && len(h.Result.Content) == 0
					h.AfterRun(c, err)
					return h.Result
				}
			}
			if err != nil {
				return nil, err
			}

			// 2. 先固定调用方选择的上界，轮次钩子只能继续收窄。
			var catalog tools.Catalog
			if input.Tools == nil || len(input.Tools.Names) > 0 {
				catalog, err = a.Operations.RunCatalog(c)
				if err != nil {
					return nil, err
				}
				if err := selectRunTools(&catalog, input.Tools); err != nil {
					return nil, err
				}
			}
			originalMessages := input.Input.Messages
			initialTools := input.Tools
			if err := h.BeforeRun(c, &input); err != nil {
				return nil, err
			}
			if input.Tools != initialTools {
				if err := selectRunTools(&catalog, input.Tools); err != nil {
					return nil, err
				}
			}

			// 3. 每次模型请求沿用独立输入和本轮工具结果，序号由本轮唯一出口分配。
			var request provider.Request
			for _, m := range input.Input.Messages {
				request.Messages = append(request.Messages, provider.Message{Role: string(m.Role), Content: m.Text()})
			}
			stream := h.IndependentStream(c, input.Input, func(model *models.Model, targets []provider.Message) error {
				return generator.AttachMedia(events.Context(c), c, model, targets, input.Input.Messages)
			})
			var sequence uint64
			publish := func(event agent.RunEvent) error {
				event.RunID, event.RequestID, event.Sequence = h.Meta.RunID, h.Meta.RequestID, sequence
				sequence++
				return emit(event)
			}
			h.DeliverMedia = func(media provider.InlineAttachment) (ai.Part, error) {
				part, err := a.Share(c, media)
				if err != nil {
					return ai.Part{}, err
				}
				return part, publish(agent.RunEvent{Kind: agent.ContentDelta, Part: &part})
			}
			var records []memory.ToolCallRecord
			emitDelta := func(delta messaging.Delta) error {
				if delta.Flush {
					return nil
				}
				return publish(agent.RunEvent{Kind: agent.ContentDelta, Part: new(ai.Text(delta.Text))})
			}
			return &flow.Round{Context: c, Input: request,
				Review:    a.Approval.Review(c.Config(), c.Session(), c.User(), a.reviewInput(originalMessages)),
				CallLimit: c.Config().Int(config.ToolCallLimitKey),
				Generate:  stream, Catalog: &catalog, Hooks: flow.BindHooks(h),
				Emit: emitDelta, Records: &records, Publish: publish,
			}, nil
		},
	})
}

// selectRunTools 将 SDK 完整名称映射到本轮模型目录，拒绝目录外的选择。
func selectRunTools(catalog *tools.Catalog, selection *agent.ToolSelection) error {
	if selection == nil {
		return nil
	}
	names := make(map[string]string, len(catalog.ByName))
	for name, tool := range catalog.ByName {
		names[tool.FullName()] = name
	}
	var selected []string
	for _, full := range selection.Names {
		name, ok := names[full]
		if !ok {
			return errcode.InvalidArgument.Errorf("unknown run tool %q", full)
		}
		selected = append(selected, name)
		delete(names, full)
	}
	return hooks.FilterRunTools(catalog, selected)
}

// reviewInput 仅以最后一条用户消息中未引用的内容作为授权依据。
func (a *Service) reviewInput(originalMessages []llm.Message) func(context.Context) (provider.Message, error) {
	return func(ctx context.Context) (provider.Message, error) {
		var current provider.Message
		for _, m := range slices.Backward(originalMessages) {
			if m.Role != llm.RoleUser {
				continue
			}
			for _, p := range m.Content {
				if p.Quoted {
					continue
				}
				if p.Media == nil {
					current.Content += p.Text
					continue
				}
				if p.Media.Modality() != "image" {
					return provider.Message{}, errcode.FailedPrecondition.New("approval requires human review for this attachment")
				}
				image, err := a.Images.ReadTokenImage(ctx, message.MediaSource{MediaRef: p.Media.Token}, p.Media.MIME)
				if err != nil {
					return provider.Message{}, err
				}
				current.Images = append(current.Images, image)
			}
			break
		}
		if len(current.Images) == 0 && current.Content == "" {
			return current, errcode.FailedPrecondition.New("missing current user request")
		}
		return current, nil
	}
}
