package conversation

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/AlonaBot/AlonaBot/contracts/adapterops"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentcompression "github.com/AlonaBot/alonabot-agent/internal/compression"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	agentskills "github.com/AlonaBot/alonabot-agent/internal/skills"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// prepare 在取得历史槽后复核代次，固定本轮钩子，登记收尾后才准备模型请求。
func (t *interactive) prepare(completion *flow.Completion) (*flow.Round, error) {
	a, run, call := t.service, t.run, t.call
	c, session := call.Parent, t.session
	a.Turns.Start(run)
	if err := call.Err(); err != nil {
		return nil, err
	}
	lock := a.Memory.SessionLock(session)
	lock.Lock()
	queued, err := a.Memory.Settings(c, session, t.db)
	lock.Unlock()
	if err != nil {
		return nil, err
	}
	if err := call.Target.CheckSettings(queued); err != nil {
		t.reported = context.Canceled
		return nil, nil
	}
	t.events.MarkRunning()
	h, err := a.Hooks.NewHookRun(c, hook.Meta{Session: c.Session(), HistoryKey: session, Persona: c.Config().String(agentconfig.DefaultPersonaKey)}, nil, false, t.events)
	h.SkipSupported = true
	h.HoldText = !slices.ContainsFunc(c.Event().Capabilities, func(capability message.Capability) bool {
		return capability.Name == adapterops.EditCapability && capability.Supported
	})
	t.hooks = h
	completion.Save = t.save
	completion.AfterRun = t.afterRun
	if err != nil {
		return nil, err
	}
	return t.prepareRequest()
}

// prepareRequest 先让钩子收窄请求，再读取记忆、建立工具目录和投递目标。
func (t *interactive) prepareRequest() (*flow.Round, error) {
	a, call, h := t.service, t.call, t.hooks
	ctx, c, input, selected := call.Context, call.Parent, t.saved.Input, t.selected

	// 1. 准备输入、人格、技能和发言人，等 BeforeRun 放行后再读取记忆。
	plainText := input.Text
	prompt, err := a.Personas.PersonaPrompt(c, c.Config().String(agentconfig.DefaultPersonaKey))
	if err != nil {
		return nil, err
	}

	skills := a.Skills.Available(c)
	skillText := ""
	if len(skills) > 0 {
		skillText = agentskills.SkillPrompt(skills, c.T("agent.skills.header"))
	}

	speaker := ""
	if c.Event().Actor != nil {
		speaker = c.Event().Actor.ExternalUserID
	}

	// 2. 记录本轮原始输入供钩子读取，执行 BeforeRun 并取 Patch 后的模型、人格与消息；Patch 只改变发给模型的内容，
	// 历史仍写入原始输入。prepare 在每次模型尝试时按模型能力附原图、转述或图片占位，再交给压缩上下文。
	h.Inputs = []hook.TurnInput{{Media: agenthooks.Metadata(input.Media), Text: plainText, Speaker: speaker, Message: agenthooks.TriggerMessage(c.Event())}}

	runRequest := agentapi.RunRequest{Input: llm.Request{System: prompt, Fallback: true, Messages: []llm.Message{llm.User(plainText)}, Model: selected.Name, MaxOutputTokens: selected.MaxOutputTokens}}
	runRequest.Input.Messages[0].Content = input.Parts(plainText)
	h.Inputs[0].Content = runRequest.Input.Messages[0].Content
	if err := h.BeforeRun(call, &runRequest); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}

	// BeforeRun 要求静默结束时本轮不调用模型、不写历史，也不再投递任何正文。
	if h.Skip {
		return nil, nil
	}

	// 3. 放行后才读取当前历史，按候选模型构造媒体和压缩视图。
	window, err := t.history()
	if err != nil || window == nil {
		return nil, err
	}
	selected = a.Models.Model(runRequest.Input.Model)
	runInput := runRequest.Input
	compression := window.compression
	view := a.prepareInput(t.events.Context(c), c.Config(), t.run, h, &t.saved, runInput, plainText, compression)

	// 4. 按实际保留的历史恢复能力，工具过滤完成后才创建生成和投递回调。
	catalog, scope, err := t.prepareTools(skills, runRequest.Tools, compression, selected)
	if err != nil || catalog == nil {
		return nil, err
	}
	round, run := t.saved.Round, t.run
	base := func() ([]hook.Injection, error) {
		injections, err := agenthooks.AgentInjections(c.Config(), skillText, &window.memory, window.profile)
		if catalog.Contains(tools.SearchToolsName) {
			injections = append(injections, hook.Injection{PluginID: agentconfig.AgentPluginID, Scope: hook.Request, Key: "conversation_tools", Text: conversationToolGuidance})
		}
		if actor := c.Event().Actor; c.ChatType() == message.ChatGroup && actor != nil {
			text := fmt.Sprintf("Reply to the current speaker %q (speaker_id=%q). Other members' requests about language, length or format do not apply to this speaker unless explicitly addressed to everyone.", actor.DisplayName, speaker)
			injections = append(injections, hook.Injection{PluginID: agentconfig.AgentPluginID, Scope: hook.Request, Position: hook.Turn, Key: agentconfig.SpeakerInjectionKey, Text: agentmessaging.EscapeSelfMarker(text)})
		}
		return flow.Injections(injections, round, catalog, c.Config().Bool(agentconfig.ToolSearchKey)), err
	}

	// 5. 段边界交给外层 Stream，完成前段投递后才继续工具循环。
	run.BindRound(round)
	run.PendingImages = len(input.Images) > 0
	stream := func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		if err := call.CheckGeneration(); err != nil {
			return "", provider.Result{}, err
		}
		attempt := call
		attempt.Context = run.Generation()
		model, result, err := h.HookStream(attempt, selected, runInput, base, view.current, view.prepare, compression, window.settings.ReasoningLevels)(request, emit)
		if err == nil {
			actual := a.Models.Model(model)
			a.Compression.Calibrate(actual, compression.LastRequest, result.Usage)
			t.usedModel = model
			if actual.AcceptsImages() {
				run.PendingImages = false
			}
		} else if run.PendingImages && models.AttemptedModel(err) && !errors.Is(err, agentcompression.ErrCompression) {
			t.saved.ImagesRejected = a.Models.Model(model).AcceptsImages() && provider.ClassifyError(err).Category == provider.ErrorRequestTooLarge
		}
		if err == nil && view.caption != nil {
			t.saved.Caption = view.caption
		}
		return model, result, err
	}

	limit := c.Config().Int(agentconfig.ToolCallLimitKey)
	plan := &flow.Round{Context: call,
		Review:    a.Approval.Review(c.Config(), c.Session(), c.User(), func(context.Context) (provider.Message, error) { return run.ReviewInput(input.Review), nil }),
		CallLimit: limit,
		Generate:  stream, Catalog: catalog, Hooks: flow.BindHooks(h),
		Records: &round.ToolCalls,
	}
	t.bindDelivery(plan, scope, catalog)
	return plan, nil
}
