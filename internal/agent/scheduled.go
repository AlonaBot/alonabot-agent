package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/conversation"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/provider"
)

// scheduled 处理定时 Agent 任务：以 task/<TaskKey> 为会话键执行 runScheduled，PermissionDenied 记 Warn，
// 其他失败记 Error，错误原样返回。
func (a *component) scheduled(c *sdk.TaskContext, task scheduledPrompt) error {
	key := c.Event().Payload.(*message.ScheduledPayload).TaskKey
	sid, needsChatType, err := task.Target.readSID()
	if err == nil && needsChatType {
		sid, err = resolveTelegramTaskSID(c, sid)
	}
	if err == nil {
		task.Target.SID = sid
		err = a.runScheduled(c, "task/"+key, task)
	}
	if err != nil {
		if errcode.Of(err) == errcode.PermissionDenied {
			c.Logger().Warn("scheduled agent task denied", "task_key", key, "error", err)
		} else {
			c.Logger().Error("scheduled agent task failed", "task_key", key, "error", err)
		}
	}
	return err
}

// runScheduled 以任务会话执行一次定时 Agent 任务并调度 AI 钩子；钩子快照建立后恰好触发一次 AfterRun。
// system 区只含人格、skills 段、时间段（datetime_prompt 开启时）与插件注入，不读取记忆与档案。
func (a *component) runScheduled(c *sdk.TaskContext, session string, task scheduledPrompt) (turnError error) {
	// 1. 固定本轮钩子快照，失败与取消也通过 defer 通知 AfterRun。
	h, err := a.newHookRun(c, c.Logger(), hook.Meta{Session: task.Target.SID, Persona: c.Config().String("default_persona")}, []hook.TurnInput{{Text: task.Prompt}}, false)
	if h != nil {
		defer func() { h.afterRun(c, turnError) }()
	}
	if err != nil {
		return err
	}

	// 2. 校验 chat 模型；持会话锁读取任务会话的设置和历史后解锁，建立压缩上下文，准备人格与技能。不读取记忆和档案。
	db, err := gormdb.Open(c)
	if err != nil {
		return err
	}

	selected := a.config.model(c.Config().String("chat_model"))
	if selected == nil || selected.modelType != modelChat {
		return fmt.Errorf("scheduled task has no configured chat model")
	}

	lock := a.sessionLock(session)
	lock.Lock()
	settings, err := a.settings(c, session, db)
	var history []conversationEntry
	if err == nil {
		history, err = readConversation(c, session)
	}
	lock.Unlock()
	if err != nil {
		return err
	}

	compression, err := newCompressionContext(a, c, c.Logger(), db, session, settings.ResetGeneration, c.Config(), history, nil)
	if err != nil {
		return err
	}

	prompt, err := a.personaPrompt(c, c.Config().String("default_persona"))
	if err != nil {
		return err
	}

	skills, _ := a.skillSnapshotFor(c)
	skillText := ""
	if len(skills) > 0 {
		skillText = skillPrompt(skills, c.T("agent.skills.header"))
	}

	// 3. 执行 BeforeRun 并应用 Patch；列出工具，建立发往任务目标的消息轮次并绑定发送工具，最后按 Patch 收窄工具。
	req := agentapi.RunRequest{Input: llm.Request{System: prompt, Messages: []llm.Message{{Role: llm.RoleUser, Text: task.Prompt}}, Model: selected.name, MaxOutputTokens: selected.maxTokens}}
	if err := h.beforeRun(c, &req); err != nil {
		return err
	}

	selected = a.config.model(req.Input.Model)
	prompt = req.Input.System

	var prefix []provider.Message
	var suffix []provider.Message
	for _, m := range req.Input.Messages {
		suffix = append(suffix, provider.Message{Role: string(m.Role), Content: m.Text})
	}

	catalog, err := a.listTools(c, c.Logger(), taskActor{}, skills)
	if err != nil {
		return err
	}

	round, err := newMessageRound(c, task.Target, nil, nil)
	if err != nil {
		return err
	}

	round.addTools(&catalog)
	h.bindSend(&catalog, round)

	if req.Tools != nil {
		if err := filterRunTools(&catalog, req.Tools.Names); err != nil {
			return err
		}
	}

	// 4. 运行工具循环。正文先累积在 assistant 中，在发送富消息前、以及循环正常结束或达到工具上限时，
	// 按目标会话的文本限额分块发送并记录回执；其他错误时不发送未发出的正文。
	var assistant strings.Builder
	flush := func() error {
		if assistant.Len() == 0 {
			return nil
		}

		var limit uint64
		var unit message.TextUnit
		if declared := round.textLimit(); declared != nil {
			limit, unit = declared.Max, declared.Unit
		}
		chunks, err := splitTaskText(assistant.String(), limit, unit)
		if err != nil {
			return err
		}

		for _, chunk := range chunks {
			result, err := c.SendTo(task.Target.SID, message.Text(chunk))

			// 在处理发送错误前保存该段已确认的投递事实。
			h.delivery(chunk, []messageReceipt{sendReceipt(result, err)})
			if result != nil {
				content := chunk
				if err != nil || result.Status != message.SendAccepted {
					content = "[body delivery incomplete]\n" + chunk + "\n" + messageJSON(sendReceipt(result, err))
				}
				round.history = append(round.history, conversationEntry{Role: roleAssistant, Content: content})
			}
			if err != nil {
				return err
			}
		}

		assistant.Reset()
		return nil
	}

	retry := h.hookStream(c, c.Logger(), selected, prompt, func() ([]hook.Injection, error) { return agentInjections(c.Config(), skillText, nil, "") }, func(request provider.Request) []provider.Message {
		var messages []provider.Message
		for _, entry := range compression.history {
			messages = append(messages, replayImages(entry, nil, false))
		}
		messages = append(messages, suffix...)
		return append(messages, request.Messages...)
	}, func(model *configuredModel, request provider.Request, system string) (provider.Request, error) {
		prefix = []provider.Message{{Role: roleSystem, Content: system}}
		return compression.prepare(model, prefix, suffix, request, false)
	}, compression)

	stream := func(request provider.Request, emit func(provider.Event) error) (string, provider.Result, error) {
		model, result, err := retry(request, emit)
		if err == nil {
			a.calibrate(a.config.model(model), compression.lastRequest, result.Usage)
		}
		return model, result, err
	}

	runError := runToolLoop(c, c.Logger(), db, provider.Request{}, catalog, c.Config().Bool("tool_search"), stream, func(delta conversationDelta) error {
		if delta.flush {
			return flush()
		}
		assistant.WriteString(delta.text)
		return nil
	}, h)
	if runError == nil || errors.Is(runError, errToolLimit) {
		runError = errors.Join(runError, flush())
	}

	if len(round.history) == 0 {
		return runError
	}

	// 5. 将已记录的正文和富消息按序写入任务会话，取消后仍保留发送事实。
	userJSON, err := json.Marshal(conversationEntry{Role: roleUser, Content: task.Prompt})
	if err != nil {
		return err
	}

	entries := []json.RawMessage{userJSON}
	for _, entry := range round.history {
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

	h.historyWritten = true
	return errors.Join(runError, db.WithContext(ctx).Save(&conversationRecord{Key: session}).Error)
}

// splitTaskText 沿用 Context.Stream 的计量方式，在码点边界分段；limit 为 0 时保留整段。
func splitTaskText(text string, limit uint64, unit message.TextUnit) ([]string, error) {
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
