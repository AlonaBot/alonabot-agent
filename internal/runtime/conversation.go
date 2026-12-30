package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/adapterops"
	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	eventapi "github.com/AlonaBot/AlonaBot/sdk/event"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	ruleapi "github.com/AlonaBot/AlonaBot/sdk/rule"
	agentcompression "github.com/AlonaBot/alonabot-agent/internal/compression"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	agentreply "github.com/AlonaBot/alonabot-agent/internal/reply"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/dispatch"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/toolloop"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/turn"
	agentskills "github.com/AlonaBot/alonabot-agent/internal/skills"
	agenttasks "github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

const conversationServiceEnabled = "conversation_service_enabled"
const conversationToolGuidance = `When someone mentions an uncertain recent claim, verify it with a relevant read-only lookup before agreeing or speculating, even in casual conversation. Share the useful finding naturally. Answer greetings and self-contained remarks directly.
Only take actions the speaker requested. Resolve “me” and “my” to the current speaker. Check the conversation, quotes and tool results first. Use relevant read-only tools such as chat history to find missing inputs before asking. Match the sender, target and identifier type. If several targets fit, ask which one before acting.`

// RegisterConversation 登记按钮、ask 命令与自由对话入口，统一进入完整轮次编排。
func (a *Engine) RegisterConversation(p *sdk.Plugin) {
	p.OnButton(agentmessaging.AgentChoice).Permission(permissionapi.User).Continue().Handle(func(c *sdk.ContinuationContext, label string) error {
		return a.converse(c, nil, message.Chain{message.Text(label)}, true, "", nil)
	})
	p.Command("ask").Permission(permissionapi.User).Description("Ask the agent").Menu().Handle(func(c *sdk.CommandContext, args struct {
		Text message.Chain `arg:"text"`
	}) error {
		c.StopPropagation()
		return a.sessions.ContinueInput(c, func(c *sdk.ContinuationContext, position *dispatch.Position) error {
			return a.converse(c, position, args.Text, true, "", nil)
		})
	})
	var missingChatModel sync.Once // 同一 Agent 实例只提示一次，避免未配置模型时逐条刷屏。
	p.OnMessage().Filter(eventapi.MessageFilter{TriggersConfig: "triggers", WakeWordsConfig: "wake_words"}).Rule(ruleapi.NotCommand()).Handle(func(c *sdk.MessageContext) error {
		if !c.Config().Bool(conversationServiceEnabled) {
			return nil
		}
		if !agentmessaging.AcceptMessage(c.Event(), c.Config().Bool("respond_to_bare_mention") || c.Config().Bool("merge_messages")) {
			return nil
		}
		selected := a.Models.Model(c.Config().String("chat_model"))
		if selected == nil || selected.ModelType != agentconfig.ModelChat {
			missingChatModel.Do(func() {
				slog.Warn("Agent skipped a triggered conversation because no default chat model is available; set a default chat model on the WebUI Models page")
			})
			return nil
		}
		if err := a.sessions.ContinueInput(c, func(c *sdk.ContinuationContext, position *dispatch.Position) error {
			return a.converse(c, position, nil, false, "", nil)
		}); err != nil {
			return err
		}
		c.StopPropagation()
		return nil
	})
	// 未点名的消息只旁听本人的有效窗口，其他路由仍可处理。
	p.OnMessage().ID("follow-up").Filter(eventapi.MessageFilter{ChatTypes: []message.ChatType{message.ChatGroup}}).Rule(ruleapi.NotCommand()).Handle(func(c *sdk.MessageContext) error {
		if !c.Config().Bool(conversationServiceEnabled) {
			return nil
		}
		if !agentmessaging.AcceptMessage(c.Event(), false) {
			return nil
		}
		r, err := a.Turns.InWindow(c)
		if err != nil || r == nil {
			return err
		}
		return a.sessions.ContinueInput(c, func(parent *sdk.ContinuationContext, position *dispatch.Position) error {
			return a.converse(parent, position, nil, false, "", r)
		})
	})
}

// converse 运行交互轮次的钩子、压缩、工具与流式投递，按 reset 代次保存正文和安全调用记录。
func (a *Engine) converse(c *sdk.ContinuationContext, position *dispatch.Position, chain message.Chain, explicit bool, action string, expected *turn.Run) (turnError error) {
	arrived := time.Now()

	// 1. 按钮、ask 和任务控制命令统一检查发言开关，自由消息在接管事件前检查。
	if explicit && !c.Config().Bool(conversationServiceEnabled) {
		return agentreply.Markdown(c, c.T("agent.conversation_disabled"))
	}
	selected := a.Models.Model(c.Config().String("chat_model"))
	if selected == nil || selected.ModelType != agentconfig.ModelChat {
		if !explicit {
			slog.Debug("Skipping free chat because no chat model is configured")
			return nil
		}
		if c.Has(permissionapi.Admin) {
			return agentreply.Markdown(c, c.T("agent.no_model.admin"))
		}
		return agentreply.Markdown(c, c.T("agent.no_model"))
	}

	// 2. 按发起人顺序接纳输入，释放输入槽后再收集追补、等待历史执行槽。
	var replied, cancelled bool
	round := &agentmessaging.Round{}
	reply := func(text string) error {
		replied = true
		return agentreply.Markdown(c, agentmessaging.FailureNotice(c, text, round.RanTools()))
	}
	defer func() {
		if turnError == nil || cancelled || c.Err() != nil || errors.Is(turnError, agentmemory.ErrConversationReset) {
			return
		}
		reason := provider.SanitizeErrorSummary(a.Models.Sanitize(turnError.Error()))
		slog.Error(fmt.Sprintf("Agent [%s] conversation %q failed: %s", c.Instance(), c.Session(), reason), "error", reason)
		if replied {
			return
		}
		text := c.T("agent.internal_error")
		var hookFailure *agenthooks.Failure
		if errors.As(turnError, &hookFailure) {
			text = models.FormatServiceError(c, "agent.hook_error", turnError)
		}
		turnError = errors.Join(turnError, reply(text))
	}()
	session, err := agentmemory.ConversationKey(c)
	if err != nil {
		return err
	}
	var admit func()
	if position == nil {
		// 按钮由 SDK 直接启动延续，进入对话时才有机会排队。
		admit, err = a.sessions.AcquireInput(c, c.Session(), c.User())
	} else {
		admit, err = position.Wait(c)
	}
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
		return err
	}
	lock := a.Memory.SessionLock(session)
	lock.Lock()
	settings, err := a.Memory.Settings(c, session, db)
	lock.Unlock()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(c)
	defer cancel()
	admission, err := a.Turns.Admit(c, db, turn.Incoming{
		Session: session, ResetGeneration: settings.ResetGeneration, Model: selected,
		Chain: chain, Explicit: explicit, Action: action, Expected: expected, Arrived: arrived,
	}, cancel)
	if err != nil || admission == nil {
		return err
	}
	admit()
	admit = nil
	run, input := admission.Run, admission.Input
	header := agentmessaging.EventHeader(c.Event(), c.Config().Bool("show_group_name"))
	saved := turn.History{Input: input, Header: header, Round: round}
	if c.ChatType() == message.ChatGroup && c.Event().Actor != nil {
		saved.Speaker = c.Event().Actor.ExternalUserID
	}
	started := false
	defer func() {
		cancelled = ctx.Err() != nil
		if !started && cancelled {
			_, saveErr := run.Save(c, saved)
			if saveErr != nil {
				turnError = errors.Join(turnError, saveErr)
			}
		}
		admission.Close()
		if ctx.Err() != nil && c.Err() == nil && turnError == context.Canceled {
			turnError = nil
		}
	}()
	ready, err := admission.Collect(ctx, c, explicit)
	if err != nil || !ready {
		return err
	}
	id := run.ID()
	events := records.New(c, id, id, a.Models.Sanitize)
	events.Event("queue", "queued")
	var reported error
	var candidate string
	var silent bool
	defer func() { events.Finish(candidate, silent, errors.Join(reported, turnError)) }()
	release, err := admission.Enter(ctx)
	if err != nil {
		return err
	}
	defer release()
	a.Turns.Start(run)
	call := run.InteractiveCall(ctx, c)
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
	h.SkipSupported = true
	h.HoldText = !slices.ContainsFunc(c.Event().Capabilities, func(capability message.Capability) bool {
		return capability.Name == adapterops.EditCapability && capability.Supported
	})
	defer func() {
		h.AfterRun(c, errors.Join(reported, turnError))
		candidate, silent = h.Result.Text(), h.Skip || h.EndReason == agenthooks.Filtered
	}()
	started = true
	var usedModel string
	defer func() {
		if h.Skip {
			replied = true
			return
		}
		saved.Round = round
		if saved.Note == "" && (turnError != nil || reported != nil) {
			saved.Note = failedTurnNote
		}
		var saveErr error
		h.HistoryWritten, saveErr = run.Save(c, saved)
		if usedModel != "" && ctx.Err() == nil && !errors.Is(saveErr, agentmemory.ErrConversationReset) {
			lock.Lock()
			modelErr := call.CheckGeneration()
			if modelErr == nil {
				modelErr = a.Memory.RecordUsedModel(context.WithoutCancel(c), db, session, usedModel)
			}
			lock.Unlock()
			saveErr = errors.Join(saveErr, modelErr)
		}
		if saveErr != nil {
			turnError = errors.Join(turnError, saveErr)
		}
	}()
	if err != nil {
		return err
	}

	// 3. 准备输入、人格、技能和发言人，等 BeforeRun 放行后再读取记忆。
	incoming := input.Images
	plainText := input.Text
	attached := make([]bool, len(incoming))
	for index := range attached {
		attached[index] = true
	}

	prompt, err := a.Personas.PersonaPrompt(c, c.Config().String("default_persona"))
	if err != nil {
		return err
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

	// 4. 记录本轮原始输入供钩子读取，执行 BeforeRun 并取 Patch 后的模型、人格与消息；Patch 只改变发给模型的内容，
	// 历史仍写入原始输入。prepare 在每次模型尝试时按模型能力附原图、转述或图片占位，再交给压缩上下文。
	h.Inputs = []hook.TurnInput{{Media: agenthooks.Metadata(input.Media), Text: plainText, Speaker: speaker, Message: agenthooks.TriggerMessage(c.Event())}}

	runRequest := agentapi.RunRequest{Input: llm.Request{System: prompt, Fallback: true, Messages: []llm.Message{llm.User(plainText)}, Model: selected.Name, MaxOutputTokens: selected.MaxOutputTokens}}
	runRequest.Input.Messages[0].Content = input.Parts(plainText)
	h.Inputs[0].Content = runRequest.Input.Messages[0].Content
	if err := h.BeforeRun(call, &runRequest); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}

	// BeforeRun 要求静默结束时本轮不调用模型、不写历史，也不再投递任何正文。
	if h.Skip {
		return nil
	}

	// 在同一把锁内复核代次并读取历史与记忆，避免钩子执行期间的重置被旧消息覆盖。
	lock.Lock()
	current, err := a.Memory.Settings(c, session, db)
	if err != nil || current.ResetGeneration != settings.ResetGeneration {
		lock.Unlock()
		if err == nil {
			return agentmemory.ErrConversationReset
		}
		return err
	}
	settings = current
	history, memory, profile, err := a.Memory.ConversationMemory(c, db, session, true)
	if err != nil {
		lock.Unlock()
		reported, replied = err, true
		return agentmemory.MemoryError(c, err)
	}

	images, err := agentmemory.StoredImages(c, db, session, settings.ImageCount)
	lock.Unlock()
	if err != nil {
		return err
	}

	compression, err := agentcompression.NewCompressionContext(a.Compression, events.Context(ctx), db, session, settings.ResetGeneration, c.Config(), history, images)
	if err != nil {
		reported, replied = err, true
		return compressionFailure(c, err)
	}

	selected = a.Models.Model(runRequest.Input.Model)
	runInput := runRequest.Input
	var turnMessages []provider.Message
	for _, m := range runRequest.Input.Messages {
		turnMessages = append(turnMessages, provider.Message{Role: string(m.Role), Content: m.Text()})
	}

	userIndex := -1
	for i := range turnMessages {
		if turnMessages[i].Role != provider.RoleUser {
			continue
		}
		userIndex = i
		h.Inputs[0].Content = runInput.Messages[i].Content
		turnMessages[i].Inline = input.Inline
		turnMessages[i].Content = header + turnMessages[i].Content
		plainText = header + plainText
		if h.MessagesPatched && (len(incoming) > 0 || len(input.Inline) > 0) {
			plainText = turnMessages[i].Content
		}
		break
	}
	var prefix []provider.Message
	captionName := c.Config().String("image_caption_model")
	captionModel := a.Models.Model(captionName)
	h.ImagesRequired = len(incoming) > 0 && captionModel == nil

	restore := a.imageRestorer(events.Context(c), captionModel, c.Config().String("image_caption_prompt"), incoming, input.ImagePaths)
	var attemptCaption *string
	compression.Compressing = run.Compressing
	h.Prepared = run.Prepared
	h.OrderInput = input.Order
	h.RestoreImages = func(model *models.Model, current *provider.Message) {
		run.SetVision(model.AcceptsImages())
		attemptCaption = restore(model, current)
	}
	prepare := func(model *models.Model, request provider.Request, system string) (provider.Request, error) {
		var suffix []provider.Message
		current := provider.Message{Role: provider.RoleUser, Content: plainText, Inline: input.Inline}
		h.RestoreImages(model, &current)
		if model.AcceptsImages() {
			current.Content = agentmemory.ImageLegend(plainText, input.ImagePaths, attached)
		} else if attemptCaption == nil {
			current.Content = agentmemory.ImageLegend(agentmemory.PrependImages(plainText, len(incoming)), input.ImagePaths, make([]bool, len(incoming)))
		}
		suffix = append(suffix, turnMessages...)
		if userIndex >= 0 && (!h.MessagesPatched || len(incoming) > 0 || len(input.Inline) > 0) {
			input.Order(&current, runRequest.Input.Messages[userIndex].Content)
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
		reason := provider.SanitizeErrorSummary(a.Models.Sanitize(err.Error()))
		slog.Error(fmt.Sprintf("Agent [%s] run %s could not load the tool catalog: %s", c.Instance(), id, reason), "error", reason)
		reported = err
		return reply(models.FormatServiceError(c, "agent.tools_error", err))
	}

	round, err = agentmessaging.NewMessageRound(call, agentmessaging.Target{SID: c.Session()}, c, input.Attachments)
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
	round.RestoreMessages(compression.RetainedHistory(selected))
	round.RememberMessages(input.MessageAccount, input.MessageRefs)
	builtin.AddMessageTools(round, &catalog)
	round.OnDelivery = h.Delivery

	if runRequest.Tools != nil {
		if err := agenthooks.FilterRunTools(&catalog, runRequest.Tools.Names); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return errors.Join(err, reply(models.FormatServiceError(c, "agent.hook_error", err)))
		}
	}

	base := func() ([]hook.Injection, error) {
		injections, err := agenthooks.AgentInjections(c.Config(), skillText, &memory, profile)
		if catalog.HasTool(tools.SearchToolsName) {
			injections = append(injections, hook.Injection{PluginID: agentconfig.AgentPluginID, Scope: hook.Request, Key: "conversation_tools", Text: conversationToolGuidance})
		}
		if actor := c.Event().Actor; c.ChatType() == message.ChatGroup && actor != nil {
			text := fmt.Sprintf("Reply to the current speaker %q (speaker_id=%q). Other members' requests about language, length or format do not apply to this speaker unless explicitly addressed to everyone.", actor.DisplayName, speaker)
			injections = append(injections, hook.Injection{PluginID: agentconfig.AgentPluginID, Scope: hook.Request, Position: hook.Turn, Key: agentconfig.SpeakerInjectionKey, Text: agentmessaging.EscapeSelfMarker(text)})
		}
		return runtimeInjections(injections, round, &catalog, c.Config().Bool("tool_search")), err
	}

	// 6. 段边界交给外层 Stream，完成前段投递后才继续工具循环。
	run.BindRound(round)
	currentMessages := func(request provider.Request) []provider.Message {
		return append(agentcompression.CloneMessages(turnMessages), request.Messages...)
	}

	run.PendingImages = len(incoming) > 0
	stream := func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		if err := call.CheckGeneration(); err != nil {
			return "", provider.Result{}, err
		}
		attempt := call
		attempt.Context = run.Generation()
		model, result, err := h.HookStream(attempt, selected, runInput, base, currentMessages, prepare, compression, settings.ReasoningLevels)(request, emit)
		if err == nil {
			actual := a.Models.Model(model)
			a.Compression.Calibrate(actual, compression.LastRequest, result.Usage)
			usedModel = model
			if actual.AcceptsImages() {
				run.PendingImages = false
			}
		} else if run.PendingImages && models.AttemptedModel(err) && !errors.Is(err, agentcompression.ErrCompression) {
			saved.ImagesRejected = a.Models.Model(model).AcceptsImages() && provider.ClassifyError(err).Category == provider.ErrorRequestTooLarge
		}
		if err == nil && attemptCaption != nil {
			saved.Caption = attemptCaption
		}
		return model, result, err
	}

	limit := c.Config().Int("tool_call_limit")
	providerError := round.StreamConversation(func(emit func(agentmessaging.Delta) error) error {
		h.DeliverMedia = func(data provider.InlineAttachment) (ai.Part, error) {
			if err := emit(agentmessaging.Delta{Flush: true}); err != nil {
				return ai.Part{}, err
			}
			if !run.BeginDelivery() {
				return ai.Part{}, context.Canceled
			}
			return round.DeliverMedia(data, "", nil)
		}
		loop := toolloop.Loop{
			Review:    a.toolReview(c.Config(), c.Session(), c.User(), func(context.Context) (provider.Message, error) { return run.ReviewInput(input.Review), nil }),
			CallLimit: limit,
			Stream:    stream, Catalog: &catalog, Hooks: h,
			Emit: emit, Records: &round.ToolCalls, SearchTools: c.Config().Bool("tool_search"), Turn: run,
		}
		return loop.Run(call, provider.Request{})
	}, h.Delivery)

	// 7. 在写历史和模型记录之前发出具体提示，收尾失败仍由调用方记录。
	if ctx.Err() != nil && providerError == nil {
		providerError = ctx.Err()
	}
	saved.Delivered, saved.Note, providerError = finishRound(h, round, providerError)
	replied = saved.Delivered
	round.RecordCapabilities(scope, catalog.RequestedTools())
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if providerError == nil {
		return nil
	}

	switch {
	case errors.Is(providerError, errEmptyReply):
		reported = providerError
		return reply(c.T("agent.empty_reply"))
	case errors.Is(providerError, toolloop.ErrToolFailures), errors.Is(providerError, toolloop.ErrToolLimit):
		reported = providerError
		return reply(toolStopNotice(c, providerError, limit))
	case errors.Is(providerError, agentcompression.ErrCompression):
		reported = providerError
		reason := provider.SanitizeErrorSummary(a.Models.Sanitize(providerError.Error()))
		slog.Error(fmt.Sprintf("Agent [%s] run %s could not compress the conversation: %s", c.Instance(), id, reason), "error", reason)
		return reply(models.FormatErrorSummary(c, "agent.compression_error", providerError))
	case models.AttemptedModel(providerError):
		reported = providerError
		slog.Debug(fmt.Sprintf("Agent [%s] run %s exhausted its model attempts", c.Instance(), id), "reason", models.ProviderErrorCategory(providerError))
		return reply(models.FormatProviderError(c, providerError, saved.ImagesRejected))
	default:
		return providerError
	}
}
