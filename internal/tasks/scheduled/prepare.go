package scheduled

import (
	"errors"
	"fmt"
	"slices"

	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	agentskills "github.com/AlonaBot/alonabot-agent/internal/skills"
	agenttasks "github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

// prepare 在任务约定的会话中构造模型请求，历史仅包含本任务以往的触发。
func (t *attempt) prepare(history []agentmemory.Entry) (*flow.Round, error) {
	c, task, h, a := t.TaskContext, t.task, t.hooks, t.service

	// 1. 校验模型并建立压缩上下文，准备人格与技能。不读取记忆和档案。
	selected := a.Models.Model(c.Config().String(agentconfig.ChatModelKey))
	if selected == nil || selected.ModelType != agentconfig.ModelChat {
		return nil, fmt.Errorf("scheduled task has no configured chat model")
	}
	compression, err := a.Window(t.events.Context(c), t.db, t.session, t.settings.ResetGeneration, c.Config(), history, nil)
	if err != nil {
		return nil, err
	}

	prompt, err := a.Personas.PersonaPrompt(c, c.Config().String(agentconfig.DefaultPersonaKey))
	if err != nil {
		return nil, err
	}

	skills := a.Skills.Available(c)
	skillText := ""
	if len(skills) > 0 {
		skillText = agentskills.SkillPrompt(skills, c.T("agent.skills.header"))
	}

	// 2. 执行 BeforeRun 并应用 Patch；列出工具，建立发往任务目标的消息轮次并绑定发送工具，最后按 Patch 收窄工具。
	request := agentapi.RunRequest{Input: llm.Request{System: prompt, Fallback: true, Messages: []llm.Message{llm.User(task.Prompt)}, Model: selected.Name, MaxOutputTokens: selected.MaxOutputTokens}}
	if err := h.BeforeRun(c, &request); err != nil {
		return nil, err
	}

	selected = a.Models.Model(request.Input.Model)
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

	catalog, err := a.ListTools(c, task.Target.SID, agenttasks.Actor{Target: task.Target}, skills)
	if err != nil {
		t.missingTarget = errcode.Of(err) == errcode.NotFound
		return nil, err
	}
	for i := range suffix {
		if suffix[i].Role == provider.RoleUser {
			suffix[i].Content = t.header + suffix[i].Content
			break
		}
	}

	round, err := a.NewMessageRound(t.scheduledCall, task.Target, nil, nil)
	if err != nil {
		t.missingTarget = errcode.Of(err) == errcode.NotFound
		return nil, err
	}

	t.round = round
	scope := agentmemory.CapabilityScope{Target: task.Target.SID, Profile: c.ProfileID(), Account: catalog.AccountID}
	knownTools, knownFormats := agentmemory.RetainedCapabilities(compression.RetainedHistory(selected), scope)
	if c.Config().Bool(agentconfig.ToolSearchKey) {
		catalog.RestoreTools(knownTools)
		compression.RetainTools = func(history []agentmemory.Entry, definitions []provider.Tool, working []provider.Message) ([]provider.Tool, []string, string) {
			retained, _ := agentmemory.RetainedCapabilities(history, scope)
			return catalog.RequestTools(retained, definitions, working)
		}
	}
	round.RestoreFormats(knownFormats)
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
			a.Compression.Calibrate(a.Models.Model(model), compression.LastRequest, result.Usage)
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
