package runtime

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	eventapi "github.com/AlonaBot/AlonaBot/sdk/event"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	ruleapi "github.com/AlonaBot/AlonaBot/sdk/rule"
	agentcompression "github.com/AlonaBot/alonabot-agent/internal/compression"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	agentskills "github.com/AlonaBot/alonabot-agent/internal/skills"
	agenttasks "github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

// RegisterConversation 登记按钮、ask 命令与自由对话入口，统一进入完整轮次编排。
func (a *Engine) RegisterConversation(p *sdk.Plugin) {
	p.OnButton(agentmessaging.AgentChoice).Permission(permissionapi.User).Continue().Handle(func(c *sdk.ContinuationContext, label string) error {
		return a.converse(c, message.Chain{message.Text(label)}, true, "", nil)
	})
	p.Command("ask").Permission(permissionapi.User).Description("Ask the agent").Menu().Handle(func(c *sdk.CommandContext, args struct {
		Text message.Chain `arg:"text"`
	}) error {
		c.StopPropagation()
		return c.Continue(func(c *sdk.ContinuationContext) error { return a.converse(c, args.Text, true, "", nil) })
	})
	var missingChatModel sync.Once // 同一 Agent 实例只提示一次，避免未配置模型时逐条刷屏。
	p.OnMessage().Filter(eventapi.MessageFilter{TriggersConfig: "triggers", WakeWordsConfig: "wake_words"}).Rule(ruleapi.NotCommand()).Handle(func(c *sdk.MessageContext) error {
		if !agentmessaging.AcceptMessage(c.Event(), c.Config().Bool("respond_to_bare_mention") || c.Config().Bool("merge_messages")) {
			return nil
		}
		selected := a.Configuration.Model(c.Config().String("chat_model"))
		if selected == nil || selected.ModelType != agentconfig.ModelChat {
			missingChatModel.Do(func() {
				slog.Warn("Agent skipped a triggered conversation because no default chat model is available; set a default chat model on the WebUI Models page")
			})
			return nil
		}
		if err := c.Continue(func(c *sdk.ContinuationContext) error { return a.converse(c, nil, false, "", nil) }); err != nil {
			return err
		}
		c.StopPropagation()
		return nil
	})
	// 未点名的消息只旁听本人的有效窗口，其他路由仍可处理。
	p.OnMessage().ID("follow-up").Filter(eventapi.MessageFilter{ChatTypes: []message.ChatType{message.ChatGroup}}).Rule(ruleapi.NotCommand()).Handle(func(c *sdk.MessageContext) error {
		if !agentmessaging.AcceptMessage(c.Event(), false) {
			return nil
		}
		r, err := a.inWindow(c)
		if err != nil || r == nil {
			return err
		}
		return c.Continue(func(parent *sdk.ContinuationContext) error { return a.converse(parent, nil, false, "", r) })
	})
}

// converse 运行交互轮次的钩子、压缩、工具与流式投递，按 reset 代次保存正文和安全调用记录。
func (a *Engine) converse(c *sdk.ContinuationContext, chain message.Chain, explicit bool, action string, expected *turnRun) (turnError error) {
	arrived := time.Now()

	// 1. 先检查对话模型；自由对话在未配置模型时静默忽略，显式触发再按身份提示。
	selected := a.Configuration.Model(c.Config().String("chat_model"))
	if selected == nil || selected.ModelType != agentconfig.ModelChat {
		if !explicit {
			slog.Debug("Skipping free chat because no chat model is configured")
			return nil
		}
		if c.Has(permissionapi.Admin) {
			return c.Reply(c.T("agent.no_model.admin"))
		}
		return c.Reply(c.T("agent.no_model"))
	}

	// 2. 排队前绑定历史代次，等待历史执行槽时释放分片锁。
	session, err := agentmemory.ConversationKey(c)
	if err != nil {
		return agentmemory.MemoryError(c, err)
	}
	admit, err := a.sessions.acquireInput(c, c.Session(), c.User())
	if err != nil {
		return err
	}
	defer func() {
		if admit != nil {
			admit()
		}
	}()
	db, err := gormdb.Open(c)
	if err != nil {
		return agentmemory.MemoryError(c, err)
	}
	lock := a.Memory.SessionLock(session)
	lock.Lock()
	settings, err := a.Memory.Settings(c, session, db)
	lock.Unlock()
	if err != nil {
		return err
	}

	id, err := newTurnID()
	if err != nil {
		return err
	}
	policy := action
	if action == policySteer {
		policy = policyAuto
	}
	if policy == "" {
		policy, err = busyPolicy(c, db)
		if err != nil {
			return err
		}
	}
	service := a.Turns
	service.mutex.Lock()
	active, _ := service.current(c, session, action)
	path := "message"
	if active != nil && action != policyQueue {
		path += "." + id
	}
	service.mutex.Unlock()
	input, err := agentmessaging.ReadConversationInput(c, chain, explicit, path)
	if err != nil {
		return c.Reply(agentconfig.FormatErrorSummary(c, "agent.input_error", err))
	}
	ctx, cancel := context.WithCancel(c)
	defer cancel()
	run := &turnRun{
		id: id, cancel: cancel, done: make(chan struct{}), status: agentapi.TurnQueued,
		target:   turnTarget{sid: c.Session(), instance: c.Instance(), adapterID: c.AdapterID(), historyKey: session, generation: settings.ResetGeneration},
		dispatch: dispatch{service: service, owner: c.User(), admitted: arrived, phase: queued, vision: selected.AcceptsImages()},
	}
	run.initializeTask(c.ProfileID(), selected)
	// 媒体读取期间允许重置；再次核对代次并在放开历史锁前取得登记锁。
	lock.Lock()
	latest, err := a.Memory.Settings(c, session, db)
	if err != nil || latest.ResetGeneration != settings.ResetGeneration {
		lock.Unlock()
		return err
	}
	service.mutex.Lock()
	lock.Unlock()
	active, _ = service.current(c, session, action)
	missed := expected != nil && (expected.target.generation != settings.ResetGeneration || expected.target.historyKey != session || action != policyQueue && expected != active)
	if action == "" && active != nil && active.phase == collecting && (!arrived.Before(active.deadline) || !arrived.Before(active.maximum)) {
		active = nil
		missed = expected != nil
	}
	if missed || action == policyInterrupt && (active == nil || active.phase != waiting) {
		service.mutex.Unlock()
		if action == "" {
			return nil
		}
		return c.Reply(c.T("agent.missed"))
	}
	if active != nil && active.target.generation == settings.ResetGeneration && active.accepts(action, policy) {
		err = active.offer(*input, policy, arrived)
		service.mutex.Unlock()
		if err != nil {
			return c.Reply(c.T("agent.no_vision"))
		}
		if action != "" {
			return c.Reply(c.T("agent.adjusted"))
		}
		return nil
	}
	if action == policySteer || action == policyInterrupt {
		service.mutex.Unlock()
		return c.Reply(c.T("agent.missed"))
	}
	if action == "" && !explicit && c.Config().Bool("merge_messages") {
		run.setPhase(collecting)
		run.wake = make(chan struct{}, 1)
		run.quiet = time.Duration(c.Config().Float("merge_quiet_seconds") * float64(time.Second))
		run.deadline = arrived.Add(run.quiet)
		run.maximum = arrived.Add(time.Duration(c.Config().Float("merge_max_seconds") * float64(time.Second)))
	}
	// 收集中的前驱尚未占用历史槽，显式排队须等它完成再入槽。
	waitForOwner := action == policyQueue && (expected.phase == collecting || expected.phase == queued)
	service.runs[id] = run
	service.mutex.Unlock()
	admit()
	admit = nil
	defer func() {
		service.mutex.Lock()
		run.finished = true
		service.forget(id)
		close(run.done)
		service.mutex.Unlock()
		if ctx.Err() != nil && c.Err() == nil && turnError == context.Canceled {
			turnError = nil
		}
	}()
	if run.wake != nil {
		additions, err := run.collect(ctx)
		if err != nil {
			return err
		}
		for _, part := range additions {
			input.Text += "\n" + part.Text
			input.Images = append(input.Images, part.Images...)
			input.Media = append(input.Media, part.Media...)
			input.ImagePaths = append(input.ImagePaths, part.ImagePaths...)
			input.References = append(input.References, part.References...)
			maps.Copy(input.Attachments, part.Attachments)
		}
	}
	if !explicit && strings.TrimSpace(input.Text) == "" {
		if !agentmessaging.MentionOnly(c.Event()) || !c.Config().Bool("respond_to_bare_mention") {
			return nil
		}
		input.Text = c.T("agent.mention_only")
	}
	if waitForOwner {
		select {
		case <-expected.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	events := records.New(c, id, id, a.Configuration.Sanitize)
	events.Event("queue", "queued")
	var reported error
	var candidate string
	var silent bool
	defer func() { events.Finish(candidate, silent, errors.Join(reported, turnError)) }()
	release, err := a.sessions.acquireTurn(ctx, session, run)
	if err != nil {
		return err
	}
	defer release()
	service.start(run)
	call := turnCall{Context: ctx, parent: c, target: run.target, memory: a.Memory}
	if err := ctx.Err(); err != nil {
		return err
	}

	lock.Lock()
	queued, err := a.Memory.Settings(c, session, db)
	lock.Unlock()
	if err == nil && queued.ResetGeneration != settings.ResetGeneration {
		reported = context.Canceled
		return nil
	}
	if err != nil {
		return err
	}

	events.Event("run", "running")
	h, err := a.Hooks.NewHookRun(c, hook.Meta{Session: c.Session(), HistoryKey: session, Persona: c.Config().String("default_persona")}, nil, false, events)
	if h != nil {
		h.Meta.RunID, h.Result.RunID = id, id
		h.SkipSupported = true
		defer func() { h.AfterRun(c, errors.Join(reported, turnError)); candidate, silent = h.Result.Text, h.Skip }()
	}
	if err != nil {
		return errors.Join(err, c.Reply(agentconfig.FormatServiceError(c, "agent.hook_error", err)))
	}

	// 3. 准备输入、人格、技能和发言人，等 BeforeRun 放行后再冻结记忆。
	incoming := input.Images
	imagesToSave := incoming
	plainText := input.Text
	attached := make([]bool, len(incoming))
	for index := range attached {
		attached[index] = true
	}

	prompt, err := a.Personas.PersonaPrompt(c, c.Config().String("default_persona"))
	if err != nil {
		return err
	}

	skills, _ := a.Skills.SkillSnapshotFor(c)
	skillText := ""
	if len(skills) > 0 {
		skillText = agentskills.SkillPrompt(skills, c.T("agent.skills.header"))
	}

	speaker := ""
	if c.Event().Actor != nil {
		speaker = c.Event().Actor.ExternalUserID
	}

	// 4. 记录本轮原始输入供钩子读取，执行 BeforeRun 并取 Patch 后的模型、人格与消息；Patch 只改变发给模型的内容，
	// 历史仍写入原始输入。prepare 在每次模型尝试时按模型能力附原图、转述或图片占位，再交给压缩上下文。
	h.Inputs = []hook.TurnInput{{Media: agenthooks.Metadata(input.Media), Text: plainText, Speaker: speaker, Message: agenthooks.TriggerMessage(c.Event())}}

	// 后登记的 defer 先核对代次，再让外层 AfterRun 读取最终取消与写入结果。
	defer func() {
		lock.Lock()
		current, readError := a.Memory.Settings(context.WithoutCancel(c), session, db)
		lock.Unlock()
		if readError != nil {
			turnError = errors.Join(turnError, readError)
		} else if current.ResetGeneration != settings.ResetGeneration {
			h.HistoryWritten = false
			turnError = errors.Join(agentmemory.ErrConversationReset, turnError)
		}
	}()

	runRequest := agentapi.RunRequest{Input: llm.Request{System: prompt, Messages: []llm.Message{{Role: llm.RoleUser, Text: plainText}}, Model: selected.Name, MaxOutputTokens: selected.MaxOutputTokens}}
	runRequest.Input.Messages[0].Media = input.Media
	if err := h.BeforeRun(call, &runRequest); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.Join(err, c.Reply(agentconfig.FormatServiceError(c, "agent.hook_error", err)))
	}

	// BeforeRun 要求静默结束时本轮不调用模型、不写历史，也不再投递任何正文。
	if h.Skip {
		return nil
	}

	// 在同一把锁内复核代次并初始化快照，避免钩子执行期间的重置被旧消息覆盖。
	lock.Lock()
	current, err := a.Memory.Settings(c, session, db)
	if err != nil || current.ResetGeneration != settings.ResetGeneration {
		lock.Unlock()
		return err
	}
	settings = current
	history, profile, err := a.Memory.ConversationMemory(c, db, session, true)
	if err != nil {
		lock.Unlock()
		reported = err
		return agentmemory.MemoryError(c, err)
	}

	images, err := agentmemory.StoredImages(c, db, session, settings.ImageCount)
	lock.Unlock()
	if err != nil {
		return err
	}

	compression, err := agentcompression.NewCompressionContext(a.Compression, events.Context(c), db, session, settings.ResetGeneration, c.Config(), history, images)
	if err != nil {
		reported = err
		return compressionFailure(c, err)
	}

	memory := ""
	if compression.Snapshot != nil {
		memory = compression.Snapshot.Content
	}

	base := func() ([]hook.Injection, error) {
		return agenthooks.AgentInjections(c.Config(), skillText, &memory, profile)
	}

	selected = a.Configuration.Model(runRequest.Input.Model)
	prompt = runRequest.Input.System
	var turnMessages []provider.Message
	for _, m := range runRequest.Input.Messages {
		turnMessages = append(turnMessages, provider.Message{Role: string(m.Role), Content: m.Text})
	}

	originalText := plainText
	header := agentmessaging.EventHeader(c.Event(), c.Config().Bool("show_group_name"))
	public, err := agentmessaging.ArchiveContext(c, c.Session(), c.Event().AccountID, c.Config().Bool("group_context"), settings.ArchiveSince, c.Event().OccurredAt, c.Event().Ref(), history)
	if err != nil {
		return err
	}
	userIndex := -1
	for i := range turnMessages {
		if turnMessages[i].Role != provider.RoleUser {
			continue
		}
		userIndex = i
		turnMessages[i].Content = public + header + turnMessages[i].Content
		plainText = public + header + plainText
		if h.RunRequestPatched && len(incoming) > 0 {
			plainText = turnMessages[i].Content
		}
		break
	}
	var prefix []provider.Message
	captionName := c.Config().String("image_caption_model")
	captionModel := a.Configuration.Model(captionName)

	restore := a.imageRestorer(events.Context(c), db, captionModel, incoming, input.ImagePaths)
	var attemptCaption *string
	h.Prepared = run.prepared
	h.RestoreImages = func(model *agentconfig.Model, current *provider.Message) {
		run.setVision(model.AcceptsImages())
		attemptCaption = restore(model, current)
	}
	prepare := func(model *agentconfig.Model, request provider.Request, system string) (provider.Request, error) {
		var suffix []provider.Message
		current := provider.Message{Role: provider.RoleUser, Content: plainText}
		h.RestoreImages(model, &current)
		if model.AcceptsImages() {
			current.Content = agentmemory.ImageLegend(plainText, input.ImagePaths, attached)
		} else if attemptCaption == nil {
			current.Content = agentmemory.ImageLegend(agentmemory.PrependImages(plainText, len(imagesToSave)), input.ImagePaths, make([]bool, len(incoming)))
		}
		suffix = append(suffix, turnMessages...)
		if userIndex >= 0 && (!h.RunRequestPatched || len(incoming) > 0) {
			suffix[userIndex] = current
		}
		prefix = []provider.Message{{Role: provider.RoleSystem, Content: system}}
		return compression.Prepare(model, prefix, suffix, request, false)
	}

	// 5. 建立本轮工具目录与消息轮次，绑定发送工具，并按 RunPatch 收窄工具。
	catalog, err := a.listTools(call, agenttasks.Actor{Creator: agenttasks.Creator{Instance: c.Instance(), User: c.User()}, Target: agentmessaging.Target{SID: c.Session()}, Admin: c.Has(permissionapi.Admin), Capabilities: c.Event().Capabilities}, skills)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		slog.Error("tool directory failed", "error", err)
		reported = err
		return c.Reply(agentconfig.FormatServiceError(c, "agent.tools_error", err))
	}

	round, err := agentmessaging.NewMessageRound(call, agentmessaging.Target{SID: c.Session()}, c, input.Attachments)
	if err != nil {
		return err
	}

	scope := agentmemory.CapabilityScope{Target: c.Session(), Profile: c.ProfileID(), Account: c.Event().AccountID}
	knownTools, knownFormats := agentmemory.RetainedCapabilities(compression.RetainedHistory(selected), scope)
	if c.Config().Bool("tool_search") {
		catalog.RestoreTools(knownTools)
		compression.RetainTools = func(history []agentmemory.Entry, definitions []provider.Tool, working []provider.Message) ([]provider.Tool, []string, string) {
			retained, _ := agentmemory.RetainedCapabilities(history, scope)
			return catalog.RequestTools(retained, definitions, working)
		}
	}
	round.RestoreFormats(knownFormats)
	builtin.AddMessageTools(round, &catalog)
	round.OnDelivery = h.Delivery

	if runRequest.Tools != nil {
		if err := agenthooks.FilterRunTools(&catalog, runRequest.Tools.Names); err != nil {
			return errors.Join(err, c.Reply(agentconfig.FormatServiceError(c, "agent.hook_error", err)))
		}
	}

	originalBase := base
	base = func() ([]hook.Injection, error) {
		injections, err := originalBase()
		return runtimeInjections(injections, round, &catalog, c.Config().Bool("tool_search")), err
	}

	// 6. 段边界交给外层 Stream，完成前段投递后才继续工具循环。
	var usedCaption *string
	run.round = round
	round.OnConfirmation = run.confirmation
	full := func(request provider.Request) []provider.Message {
		var messages []provider.Message
		for _, entry := range compression.History {
			messages = append(messages, agentmemory.ReplayImages(entry, images, true))
		}
		// 钩子看到的是图片占位文本；消息未被钩子替换时，各模型尝试再经 prepare 附原图或转述。
		viewTurn := agentcompression.CloneMessages(turnMessages)
		if !h.RunRequestPatched {
			viewTurn[0].Content = agentmemory.ImageLegend(agentmemory.PrependImages(plainText, len(incoming)), input.ImagePaths, make([]bool, len(incoming)))
		}
		messages = append(messages, viewTurn...)
		return append(messages, request.Messages...)
	}

	var usedModel string
	stream := func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		if err := call.CheckGeneration(); err != nil {
			return "", provider.Result{}, err
		}
		attempt := call
		attempt.Context = run.generation
		model, result, err := h.HookStream(attempt, selected, prompt, base, full, prepare, compression, settings.ReasoningLevels)(request, emit)
		if err == nil {
			a.Compression.Calibrate(a.Configuration.Model(model), compression.LastRequest, result.Usage)
			usedModel = model
		}
		if err == nil && attemptCaption != nil {
			usedCaption = attemptCaption
		}
		return model, result, err
	}

	providerError := round.StreamConversation(func(emit func(agentmessaging.Delta) error) error {
		return runToolLoop(call, db, provider.Request{}, &catalog, c.Config().Bool("tool_search"), stream, emit, h, &round.ToolCalls, nil, run)
	}, h.Delivery)
	round.RecordTools()
	round.RecordCapabilities(scope, catalog.RequestedTools())
	toolLimitReached := errors.Is(providerError, ErrToolLimit)

	// 7. 已投递条目按原序追加；reset 代次保护旧轮次，后续错误也保留发送事实。
	user := agentmemory.Entry{Role: provider.RoleUser, Content: originalText, ImagePaths: input.ImagePaths}
	user.EventHeader = header
	user.References = input.References
	if usedCaption != nil {
		user.Content = *usedCaption + originalText
		imagesToSave = nil
		user.ImagePaths = nil
	}
	if c.ChatType() == message.ChatGroup && c.Event().Actor != nil {
		user.Speaker = c.Event().Actor.ExternalUserID
	}

	run.retainInputs(&user, &imagesToSave)
	if len(round.History) > 0 {
		lock.Lock()
		h.HistoryWritten, err = a.Memory.AppendImages(c, db, session, settings.ResetGeneration, user, round.History, imagesToSave)
		lock.Unlock()
		if err != nil {
			return errors.Join(providerError, err)
		}
	}

	// 模型记录与是否写历史无关：只调用工具或没有正文的轮次同样更新最近使用的模型。
	if usedModel != "" && ctx.Err() == nil {
		lock.Lock()
		if err = call.CheckGeneration(); err == nil {
			err = a.Memory.RecordUsedModel(context.WithoutCancel(c), db, session, usedModel)
		}
		lock.Unlock()
		if err != nil {
			return errors.Join(providerError, err)
		}
	}

	// 8. 按失败类型回复用户：工具上限、钩子失败、压缩失败和用量记录失败各自处理，其余记录日志并回复 Provider 错误。
	if toolLimitReached {
		reported = providerError
		return c.Reply(c.T("agent.tool_limit", "limit", strconv.Itoa(toolStepLimit)))
	}
	if providerError != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var hookFailure *agenthooks.Failure
		if errors.As(providerError, &hookFailure) {
			return errors.Join(providerError, c.Reply(agentconfig.FormatServiceError(c, "agent.hook_error", providerError)))
		}
		if errors.Is(providerError, agentcompression.ErrCompression) {
			reported = providerError
			return compressionFailure(c, providerError)
		}
		if errors.Is(providerError, agentconfig.ErrModelUsage) {
			return providerError
		}

		slog.Error("provider conversation failed", "error", providerError)
		reported = providerError
		return c.Reply(agentconfig.FormatProviderError(c, providerError))
	}
	return nil
}
