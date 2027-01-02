package scheduled

import (
	"errors"
	"fmt"
	"slices"

	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/service"
	agenttasks "github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

// prepare 在任务约定的会话中构造模型请求，历史仅包含本任务以往的触发。
func (t *attempt) prepare(history []agentmemory.Entry) (*flow.Round, error) {
	c, task, h := t.TaskContext, t.task, t.hooks
	ctx := t.service.Services.Bind(c)

	// 1. 校验模型并建立压缩上下文，准备人格与技能。不读取记忆和档案。
	selected := service.ChatModel(ctx)
	if selected == nil {
		return nil, fmt.Errorf("scheduled task has no configured chat model")
	}
	compression, err := ctx.Compression.NewContext(t.events.Context(c), t.db, t.session, t.settings.ResetGeneration, c.Config(), history, nil)
	if err != nil {
		return nil, err
	}

	prompt, err := ctx.Personas.PersonaPrompt(c, c.Config().String(agentconfig.DefaultPersonaKey))
	if err != nil {
		return nil, err
	}

	// 2. 执行 BeforeRun 并应用 Patch；列出工具，建立发往任务目标的消息轮次并绑定发送工具，最后按 Patch 收窄工具。
	request := service.ChatRequest(selected, prompt, task.Prompt)
	if err := h.BeforeRun(c, &request); err != nil {
		return nil, err
	}

	selected = service.Models(ctx).Model(request.Input.Model)
	runInput := request.Input

	// BeforeRun 要求静默结束时后台轮次同样不调用模型、不投递也不写历史。
	if h.Skip {
		return nil, nil
	}

	var prefix []provider.Message
	var suffix []provider.Message
	for _, m := range request.Input.Messages {
		suffix = append(suffix, provider.Message{Role: string(m.Role), Content: m.Text()})
	}

	catalog, err := ctx.Tools.ListTools(c, task.Target.SID, agenttasks.Actor{Target: task.Target}, nil)
	if err != nil {
		t.missingTarget = errcode.Of(err) == errcode.NotFound
		return nil, err
	}
	skills, skillText, err := ctx.Skills.Available(ctx, c.ProfileID(), catalog.AdapterID)
	if err != nil {
		return nil, err
	}

	builtin.AddSkillTool(&catalog, skills, false, c.Config().Int(agentconfig.CommandTimeoutSecondsKey))
	for i := range suffix {
		if suffix[i].Role == provider.RoleUser {
			suffix[i].Content = t.header + suffix[i].Content
			break
		}
	}

	round, err := ctx.Messages.NewMessageRound(t.scheduledCall, task.Target, nil, nil)
	if err != nil {
		t.missingTarget = errcode.Of(err) == errcode.NotFound
		return nil, err
	}

	t.round = round
	scope := agentmemory.CapabilityScope{Target: task.Target.SID, Profile: c.ProfileID(), Account: catalog.AccountID}
	service.RestoreCapabilities(c.Config(), compression, selected, scope, &catalog, round)
	builtin.AddMessageTools(round, &catalog)
	round.OnDelivery = h.Delivery

	if request.Tools != nil {
		if err := agenthooks.FilterRunTools(&catalog, request.Tools.Names); err != nil {
			return nil, err
		}
	}

	flush, emitDelta := t.delivery()
	retry := h.HookStream(c, selected, runInput, func() ([]hook.Injection, error) {
		injections, err := agenthooks.AgentInjections(c.Config(), skillText, nil, "")
		return flow.Injections(injections, round, &catalog, c.Config().Bool(agentconfig.ToolSearchKey)), err
	}, func(request provider.Request) []provider.Message {
		return append(slices.Clone(suffix), request.Messages...)
	}, func(model *models.Model, request provider.Request, system string) (provider.Request, error) {
		prefix = []provider.Message{{Role: provider.RoleSystem, Content: system}}
		return compression.Prepare(model, prefix, suffix, request, false)
	}, compression, t.settings.ReasoningLevels)

	stream := func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		model, result, err := retry(request, emit)
		if err == nil {
			ctx.Compression.Calibrate(service.Models(ctx).Model(model), compression.LastRequest, result.Usage)
			t.usedModel = model
		}
		return model, result, err
	}

	if c.Config().Bool(agentconfig.ToolSearchKey) {
		builtin.EnableSearch(&catalog)
	}
	return &flow.Round{Context: c,
		CallLimit: c.Config().Int(agentconfig.ToolCallLimitKey),
		Generate:  stream, Catalog: &catalog, Hooks: flow.BindHooks(h),
		Emit: emitDelta, Records: &round.ToolCalls,
		Finish: func(runError error) error {
			if runError == nil || errors.Is(runError, flow.ErrToolLimit) || errors.Is(runError, flow.ErrToolFailures) {
				runError = errors.Join(runError, flush())
			}

			round.RecordCapabilities(scope, catalog.RequestedTools())
			return runError
		}}, nil
}
