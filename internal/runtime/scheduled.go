package runtime

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	sendapi "github.com/AlonaBot/AlonaBot/sdk/send"
	agentcompression "github.com/AlonaBot/alonabot-agent/internal/compression"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/toolloop"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/turn"
	agentskills "github.com/AlonaBot/alonabot-agent/internal/skills"
	agenttasks "github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
	"gorm.io/gorm"
)

// Scheduled 解析后台任务目标并运行一轮 Agent，对拒绝与其他失败分别记录日志。
func (a *Engine) Scheduled(c *sdk.TaskContext, task agenttasks.ScheduledPrompt) error {
	key := c.Event().Payload.(*message.ScheduledPayload).TaskKey
	a.TaskRuns.Begin(key)
	defer a.TaskRuns.End(key)
	sid, needsChatType, err := task.Target.ReadSID()
	if err == nil && needsChatType {
		sid, err = agentmessaging.ResolveTelegramTaskSID(c, sid)
	}
	if err == nil {
		err = turn.CheckSession(c, sid)
	}
	if err == nil {
		task.Target.SID = sid
		err = a.runScheduled(c, key, task)
	}
	if err != nil {
		if errcode.Of(err) == errcode.PermissionDenied {
			reason := provider.SanitizeErrorSummary(a.Models.Sanitize(err.Error()))
			slog.Warn(fmt.Sprintf("Scheduled Agent task %q (%s) from %s denied: %s", task.Name, key, task.Creator.Instance, reason), "task_key", key, "error", reason)
		} else {
			reason := provider.SanitizeErrorSummary(a.Models.Sanitize(err.Error()))
			slog.Error(fmt.Sprintf("Scheduled Agent task %q (%s) from %s failed: %s", task.Name, key, task.Creator.Instance, reason), "task_key", key, "error", reason)
		}
	}
	return err
}

// scheduledCall 将本次触发的所有投递绑定到运行开始时的会话代次。
type scheduledCall struct {
	*sdk.TaskContext
	memory   *agentmemory.Store
	db       *gorm.DB
	settings agentmemory.Settings
}

// SendTo 在同一把会话锁下核对代次并投递正文、富消息或失败通知。
func (c scheduledCall) SendTo(sid string, content message.Content, options ...sendapi.Options) (*message.SendResult, error) {
	lock := c.memory.SessionLock(c.settings.Session)
	lock.Lock()
	defer lock.Unlock()
	current, err := c.memory.Settings(c, c.settings.Session, c.db)
	if err != nil {
		return nil, err
	}
	if current.ResetGeneration != c.settings.ResetGeneration {
		return nil, agentmemory.ErrConversationReset
	}
	return c.TaskContext.SendTo(sid, content, options...)
}

// runScheduled 运行后台轮次的钩子、压缩和工具。每次调用工具前发送累计正文，
// 循环退出后统一保存投递记录和工具调用摘要。
func (a *Engine) runScheduled(c *sdk.TaskContext, key string, task agenttasks.ScheduledPrompt) (turnError error) {
	session := "task/" + key
	ctx := context.WithoutCancel(c)
	db, err := gormdb.Open(ctx)
	if err != nil {
		return err
	}
	lock := a.Memory.SessionLock(session)
	lock.Lock()
	initial, err := a.Memory.Settings(ctx, session, db)
	lock.Unlock()
	if err != nil {
		return err
	}
	call := scheduledCall{TaskContext: c, memory: a.Memory, db: db, settings: initial}
	round := &agentmessaging.Round{}

	var missingTarget bool
	defer func() {
		if turnError == nil || errors.Is(turnError, agentmemory.ErrConversationReset) || c.Err() != nil || missingTarget || errcode.Of(turnError) == errcode.PermissionDenied {
			return
		}
		// SendMessage 通过工具回执返回失败，保留原始错误码以免向失效目标再次发送。
		if code := errcode.Of(round.SendError); code == errcode.NotFound || code == errcode.PermissionDenied {
			return
		}
		text := toolStopNotice(c, turnError, c.Config().Int("tool_call_limit"))
		if text == "" {
			text = c.T("agent.scheduled_failed", "task", key)
		}
		text = agentmessaging.FailureNotice(c, text, round.RanTools())
		if _, notifyErr := call.SendTo(task.Target.SID, message.Text(text)); notifyErr != nil && !errors.Is(notifyErr, agentmemory.ErrConversationReset) {
			turnError = errors.Join(turnError, fmt.Errorf("send scheduled failure notice: %w", notifyErr))
		}
	}()

	// 1. 固定本轮钩子快照，失败与取消也通过 defer 通知 AfterRun。
	events := records.New(c, "", "", a.Models.Sanitize)
	h, err := a.Hooks.NewHookRun(c, hook.Meta{Session: task.Target.SID, Persona: c.Config().String("default_persona")}, []hook.TurnInput{{Text: task.Prompt}}, false, events)
	h.SkipSupported, h.HoldText = true, true
	defer func() {
		h.AfterRun(c, turnError)
		events.Finish(h.Result.Text(), h.Skip || h.EndReason == agenthooks.Filtered, turnError)
	}()

	// 2. 出队后复核代次，再读取同一代次的最新历史与设置。
	if err == nil {
		events.Event("queue", "queued")
		var release func()
		release, err = a.sessions.Acquire(c, session)
		if err == nil {
			defer release()
			events.Event("run", "running")
		}
	}
	if err != nil && c.Err() != context.Canceled {
		return err
	}
	lock.Lock()
	settings, settingsErr := a.Memory.Settings(ctx, session, db)
	if settingsErr == nil && settings.ResetGeneration != initial.ResetGeneration {
		settingsErr = agentmemory.ErrConversationReset
	}
	var history []agentmemory.Entry
	if settingsErr == nil && err == nil {
		history, err = agentmemory.ReadConversation(c, session)
	}
	lock.Unlock()
	if settingsErr != nil {
		return errors.Join(err, settingsErr)
	}
	if err != nil && c.Err() != context.Canceled {
		return err
	}

	now := time.Now()
	scheduledAt := c.Event().Payload.(*message.ScheduledPayload).ScheduledAt.In(now.Location())
	header := fmt.Sprintf("[Scheduled task session=%q time=%s scheduled_at=%s]\n", task.Target.SID, now.Format(time.RFC3339), scheduledAt.Format(time.RFC3339))
	var usedModel string
	defer func() {
		if h.Skip {
			return
		}
		cancelled := c.Err() == context.Canceled
		if cancelled && turnError == nil {
			turnError = context.Canceled
		}
		delivered, note, runErr := finishRound(h, round, turnError)
		if delivered && round.SendError != nil {
			runErr = errors.Join(runErr, round.SendError)
			if note == "" {
				note = failedTurnNote
			}
		}
		if errors.Is(runErr, agentmemory.ErrConversationReset) {
			turnError = runErr
			return
		}
		user := agentmemory.Entry{Role: provider.RoleUser, Content: task.Prompt, EventHeader: header}
		if cancelled && a.TaskRuns.UserCancelled(key) {
			note = "The user cancelled the scheduled task"
		} else if cancelled {
			instance, _, _, _, _ := message.ParseSID(task.Target.SID)
			pending := turn.Interruption{RunID: events.ID, Session: session, SID: task.Target.SID, Instance: instance, Generation: settings.ResetGeneration, Input: user, Delivered: delivered}
			turnError = errors.Join(runErr, pending.Store(ctx, round))
			return
		}
		if note != "" {
			round.RecordOutcome(note, delivered)
		}
		lock.Lock()
		defer lock.Unlock()
		h.HistoryWritten, err = a.Memory.AppendImages(ctx, db, session, settings.ResetGeneration, user, round.History, nil)
		turnError = errors.Join(runErr, err)
		if usedModel != "" && !errors.Is(err, agentmemory.ErrConversationReset) {
			turnError = errors.Join(turnError, a.Memory.RecordUsedModel(ctx, db, session, usedModel))
		}
	}()

	if err != nil {
		return err
	}

	// 3. 校验模型并建立压缩上下文，准备人格与技能。不读取记忆和档案。
	selected := a.Models.Model(c.Config().String("chat_model"))
	if selected == nil || selected.ModelType != agentconfig.ModelChat {
		return fmt.Errorf("scheduled task has no configured chat model")
	}
	compression, err := agentcompression.NewCompressionContext(a.Compression, events.Context(c), db, session, settings.ResetGeneration, c.Config(), history, nil)
	if err != nil {
		return err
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

	// 4. 执行 BeforeRun 并应用 Patch；列出工具，建立发往任务目标的消息轮次并绑定发送工具，最后按 Patch 收窄工具。
	request := agentapi.RunRequest{Input: llm.Request{System: prompt, Fallback: true, Messages: []llm.Message{llm.User(task.Prompt)}, Model: selected.Name, MaxOutputTokens: selected.MaxOutputTokens}}
	if err := h.BeforeRun(c, &request); err != nil {
		return err
	}

	selected = a.Models.Model(request.Input.Model)
	runInput := request.Input

	// BeforeRun 要求静默结束时后台轮次同样不调用模型、不投递也不写历史。
	if h.Skip {
		return nil
	}

	var prefix []provider.Message
	var suffix []provider.Message
	for _, m := range request.Input.Messages {
		suffix = append(suffix, provider.Message{Role: string(m.Role), Content: m.Text()})
	}

	catalog, err := a.listTools(c, agenttasks.Actor{Target: task.Target}, skills)
	if err != nil {
		missingTarget = errcode.Of(err) == errcode.NotFound
		return err
	}
	for i := range suffix {
		if suffix[i].Role == provider.RoleUser {
			suffix[i].Content = header + suffix[i].Content
			break
		}
	}

	round, err = agentmessaging.NewMessageRound(call, task.Target, nil, nil)
	if err != nil {
		missingTarget = errcode.Of(err) == errcode.NotFound
		return err
	}

	scope := agentmemory.CapabilityScope{Target: task.Target.SID, Profile: c.ProfileID(), Account: catalog.AccountID}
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

	if request.Tools != nil {
		if err := agenthooks.FilterRunTools(&catalog, request.Tools.Names); err != nil {
			return err
		}
	}

	// 5. 每次调用工具前按目标文本限额分块发送累计正文并记录回执。
	// 循环正常结束或工具限制触发总结时发送剩余正文，其他错误退出时丢弃未发正文。
	var assistant strings.Builder
	flush := func() error {
		if assistant.Len() == 0 {
			return nil
		}

		var limit uint64
		var unit message.TextUnit
		if declared := round.TextLimit(); declared != nil {
			limit, unit = declared.Max, declared.Unit
		}
		chunks, err := splitDeliveryText(assistant.String(), limit, unit)
		if err != nil {
			return err
		}

		for _, chunk := range chunks {
			result, err := call.SendTo(task.Target.SID, message.Text(chunk))

			// 在处理发送错误前保存该段已确认的投递事实。
			delivery := agentmessaging.SentDelivery(chunk, result, err)
			h.Delivery(delivery)
			round.RecordBody(delivery)
			if err != nil {
				missingTarget = errcode.Of(err) == errcode.NotFound
				return err
			}
		}

		assistant.Reset()
		return nil
	}

	h.DeliverMedia = func(data provider.InlineAttachment) (ai.Part, error) {
		if err := flush(); err != nil {
			return ai.Part{}, err
		}
		return round.DeliverMedia(data, "", nil)
	}
	retry := h.HookStream(c, selected, runInput, func() ([]hook.Injection, error) {
		injections, err := agenthooks.AgentInjections(c.Config(), skillText, nil, "")
		return runtimeInjections(injections, round, &catalog, c.Config().Bool("tool_search")), err
	}, func(request provider.Request) []provider.Message {
		return append(slices.Clone(suffix), request.Messages...)
	}, func(model *models.Model, request provider.Request, system string) (provider.Request, error) {
		prefix = []provider.Message{{Role: provider.RoleSystem, Content: system}}
		return compression.Prepare(model, prefix, suffix, request, false)
	}, compression, settings.ReasoningLevels)

	stream := func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		model, result, err := retry(request, emit)
		if err == nil {
			a.Compression.Calibrate(a.Models.Model(model), compression.LastRequest, result.Usage)
			usedModel = model
		}
		return model, result, err
	}

	emitDelta := func(delta agentmessaging.Delta) error {
		if delta.Flush {
			return flush()
		}
		assistant.WriteString(delta.Text)
		return nil
	}
	loop := toolloop.Loop{
		CallLimit: c.Config().Int("tool_call_limit"),
		Stream:    stream, Catalog: &catalog, Hooks: h,
		Emit: emitDelta, Records: &round.ToolCalls, SearchTools: c.Config().Bool("tool_search"),
	}
	runError := loop.Run(c, provider.Request{})
	if runError == nil || errors.Is(runError, toolloop.ErrToolLimit) || errors.Is(runError, toolloop.ErrToolFailures) {
		runError = errors.Join(runError, flush())
	}

	round.RecordCapabilities(scope, catalog.RequestedTools())
	return runError
}

// splitDeliveryText 按目标声明的计量单位在码点边界分段，未声明限额时保留完整正文。
func splitDeliveryText(text string, limit uint64, unit message.TextUnit) ([]string, error) {
	if limit == 0 {
		return []string{text}, nil
	}
	var chunks []string
	start := 0
	var used uint64
	for offset, r := range text {
		units := uint64(1)
		switch unit {
		case message.TextUTF16CodeUnits:
			if r > 0xffff {
				units = 2
			}
		case message.TextBytes:
			_, width := utf8.DecodeRuneInString(text[offset:])
			units = uint64(width)
		}
		if units > limit {
			return nil, errcode.InvalidArgument.New("a code point exceeds the text limit")
		}
		if units > limit-used {
			chunks = append(chunks, text[start:offset])
			start, used = offset, 0
		}
		used += units
	}
	return append(chunks, text[start:]), nil
}
