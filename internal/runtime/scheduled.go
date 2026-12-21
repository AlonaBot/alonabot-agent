package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/conversation"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agentcompression "github.com/AlonaBot/alonabot-agent/internal/compression"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agenthooks "github.com/AlonaBot/alonabot-agent/internal/hooks"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/toolloop"
	agentskills "github.com/AlonaBot/alonabot-agent/internal/skills"
	agenttasks "github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

// Scheduled 解析后台任务目标并运行一轮 Agent，对拒绝与其他失败分别记录日志。
func (a *Engine) Scheduled(c *sdk.TaskContext, task agenttasks.ScheduledPrompt) error {
	key := c.Event().Payload.(*message.ScheduledPayload).TaskKey
	sid, needsChatType, err := task.Target.ReadSID()
	if err == nil && needsChatType {
		sid, err = agentmessaging.ResolveTelegramTaskSID(c, sid)
	}
	if err == nil {
		task.Target.SID = sid
		err = a.runScheduled(c, "task/"+key, task)
	}
	if err != nil {
		if errcode.Of(err) == errcode.PermissionDenied {
			slog.Warn("scheduled agent task denied", "task_key", key, "error", err)
		} else {
			slog.Error("scheduled agent task failed", "task_key", key, "error", err)
		}
	}
	return err
}

// runScheduled 运行后台轮次的钩子、压缩和工具。每次调用工具前发送累计正文，
// 循环退出后统一保存投递记录和工具调用摘要。
func (a *Engine) runScheduled(c *sdk.TaskContext, session string, task agenttasks.ScheduledPrompt) (turnError error) {
	// 1. 固定本轮钩子快照，失败与取消也通过 defer 通知 AfterRun。
	events := records.New(c, "", "", a.Models.Sanitize)
	h, err := a.Hooks.NewHookRun(c, hook.Meta{Session: task.Target.SID, Persona: c.Config().String("default_persona")}, []hook.TurnInput{{Text: task.Prompt}}, false, events)
	if h != nil {
		h.SkipSupported = true
		defer func() { h.AfterRun(c, turnError); events.Finish(h.Result.Text, h.Skip, turnError) }()
	}
	if err != nil {
		return err
	}

	// 2. 按历史键与插件轮次共用串行队列。
	events.Event("queue", "queued")
	release, err := a.sessions.Acquire(c, session)
	if err != nil {
		return err
	}
	defer release()
	events.Event("run", "running")

	// 3. 校验 chat 模型；持会话锁读取任务会话的设置和历史后解锁，建立压缩上下文，准备人格与技能。不读取记忆和档案。
	db, err := gormdb.Open(c)
	if err != nil {
		return err
	}

	selected := a.Models.Model(c.Config().String("chat_model"))
	if selected == nil || selected.ModelType != agentconfig.ModelChat {
		return fmt.Errorf("scheduled task has no configured chat model")
	}

	lock := a.Memory.SessionLock(session)
	lock.Lock()
	settings, err := a.Memory.Settings(c, session, db)
	var history []agentmemory.Entry
	if err == nil {
		history, err = agentmemory.ReadConversation(c, session)
	}
	lock.Unlock()
	if err != nil {
		return err
	}

	compression, err := agentcompression.NewCompressionContext(a.Compression, events.Context(c), db, session, settings.ResetGeneration, c.Config(), history, nil)
	if err != nil {
		return err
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

	// 4. 执行 BeforeRun 并应用 Patch；列出工具，建立发往任务目标的消息轮次并绑定发送工具，最后按 Patch 收窄工具。
	request := agentapi.RunRequest{Input: llm.Request{System: prompt, Messages: []llm.Message{{Role: llm.RoleUser, Text: task.Prompt}}, Model: selected.Name, MaxOutputTokens: selected.MaxOutputTokens}}
	if err := h.BeforeRun(c, &request); err != nil {
		return err
	}

	selected = a.Models.Model(request.Input.Model)
	prompt = request.Input.System

	// BeforeRun 要求静默结束时后台轮次同样不调用模型、不投递也不写历史。
	if h.Skip {
		return nil
	}

	var prefix []provider.Message
	var suffix []provider.Message
	for _, m := range request.Input.Messages {
		suffix = append(suffix, provider.Message{Role: string(m.Role), Content: m.Text})
	}

	now := time.Now()
	catalog, err := a.listTools(c, agenttasks.Actor{Target: task.Target}, skills)
	if err != nil {
		return err
	}
	public, err := agentmessaging.ArchiveContext(c, task.Target.SID, catalog.AccountID, c.Config().Bool("group_context"), settings.ArchiveSince, now, "", history)
	if err != nil {
		return err
	}
	header := fmt.Sprintf("[Scheduled task session=%q time=%s]\n", task.Target.SID, now.Format(time.RFC3339))
	for i := range suffix {
		if suffix[i].Role == provider.RoleUser {
			suffix[i].Content = public + header + suffix[i].Content
			break
		}
	}

	round, err := agentmessaging.NewMessageRound(c, task.Target, nil, nil)
	if err != nil {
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
	// 循环正常结束或返回 ErrToolLimit 时发送剩余正文，其他错误退出时丢弃未发正文。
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
			result, err := c.SendTo(task.Target.SID, message.Text(chunk))

			// 在处理发送错误前保存该段已确认的投递事实。
			delivery := agentmessaging.SentDelivery(chunk, result, err)
			h.Delivery(delivery)
			round.RecordBody(delivery)
			if err != nil {
				return err
			}
		}

		assistant.Reset()
		return nil
	}

	retry := h.HookStream(c, selected, prompt, func() ([]hook.Injection, error) {
		injections, err := agenthooks.AgentInjections(c.Config(), skillText, nil, "")
		return runtimeInjections(injections, round, &catalog, c.Config().Bool("tool_search")), err
	}, func(request provider.Request) []provider.Message {
		var messages []provider.Message
		for _, entry := range compression.History {
			messages = append(messages, agentmemory.ReplayImages(entry, nil, false))
		}
		messages = append(messages, suffix...)
		return append(messages, request.Messages...)
	}, func(model *models.Model, request provider.Request, system string) (provider.Request, error) {
		prefix = []provider.Message{{Role: provider.RoleSystem, Content: system}}
		return compression.Prepare(model, prefix, suffix, request, false)
	}, compression, settings.ReasoningLevels)

	var usedModel string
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
		DB: db, Stream: stream, Catalog: &catalog, Hooks: h,
		Emit: emitDelta, Records: &round.ToolCalls, SearchTools: c.Config().Bool("tool_search"),
	}
	runError := loop.Run(c, provider.Request{})
	if runError == nil || errors.Is(runError, toolloop.ErrToolLimit) {
		runError = errors.Join(runError, flush())
	}

	round.RecordTools()
	round.RecordCapabilities(scope, catalog.RequestedTools())
	// 模型记录与是否写历史无关：只调用工具或没有正文的任务同样更新最近使用的模型；与 reset 共用会话锁。
	if usedModel != "" {
		lock.Lock()
		runError = errors.Join(runError, a.Memory.RecordUsedModel(context.WithoutCancel(c), db, session, usedModel))
		lock.Unlock()
	}
	if len(round.History) == 0 {
		return runError
	}

	// 6. 将已记录的正文和富消息按序写入任务会话，取消后仍保留发送事实。
	userJSON, err := json.Marshal(agentmemory.Entry{Role: provider.RoleUser, Content: task.Prompt, EventHeader: header})
	if err != nil {
		return err
	}

	entries := []json.RawMessage{userJSON}
	for _, entry := range round.History {
		encoded, err := json.Marshal(entry)
		if err != nil {
			return errors.Join(runError, err)
		}
		entries = append(entries, encoded)
	}

	// 正文与目录登记共用会话锁，避免页面把尚未完成的登记当作空会话清走。
	lock.Lock()
	defer lock.Unlock()
	ctx := context.WithoutCancel(c)
	if _, err := conversation.Append(ctx, session, entries...); err != nil {
		return errors.Join(runError, err)
	}

	h.HistoryWritten = true
	return errors.Join(runError, db.WithContext(ctx).Save(&agentmemory.Record{Key: session}).Error)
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
