package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/conversation"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/provider"
)

func (a *component) scheduled(c *sdk.TaskContext, task scheduledPrompt) error {
	key := c.Event().Payload.(*message.ScheduledPayload).TaskKey
	err := a.runScheduled(c, "task/"+key, task)
	if err != nil {
		if errcode.Of(err) == errcode.PermissionDenied {
			c.Logger().WarnContext(c, "scheduled agent task denied", "task_key", key, "error", err)
		} else {
			c.Logger().ErrorContext(c, "scheduled agent task failed", "task_key", key, "error", err)
		}
	}
	return err
}

func (a *component) runScheduled(c *sdk.TaskContext, session string, task scheduledPrompt) error {
	// 1. 使用调度调用的配置视图，历史仅使用独立的任务会话；不读取记忆服务。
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
	compression, err := newCompressionContext(a, c, db, session, settings.ResetGeneration, c.Config(), history, nil)
	if err != nil {
		return err
	}
	var request provider.Request
	prompt, err := a.personaPrompt(c, c.Config().String("default_persona"))
	if err != nil {
		return err
	}
	request.Messages = append(request.Messages, provider.Message{Role: roleSystem, Content: prompt})
	skills, _ := a.skillSnapshotFor(c)
	if len(skills) > 0 {
		request.Messages = append(request.Messages, provider.Message{Role: roleSystem, Content: skillPrompt(skills, c.T("agent.skills.header"))})
	}
	prefix := request.Messages
	suffix := []provider.Message{{Role: roleUser, Content: task.Prompt}}
	catalog, err := a.listTools(c, c.Logger(), taskActor{Target: currentTaskTarget("", "")}, skills)
	if err != nil {
		return err
	}
	round, err := newMessageRound(c, task.Target, nil, nil)
	if err != nil {
		return err
	}
	round.addTools(&catalog)
	// 2. 在富消息前和本轮结束时刷新正文，按本轮查询的限额分块并保留回执。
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
			result, err := c.SendTo(task.Target.session(), message.Text(chunk), sdk.Via(task.Target.Instance))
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
	retry := a.config.retryStream(c, c.Logger(), selected, func(model *configuredModel, request provider.Request) (provider.Request, error) {
		return compression.prepare(model, prefix, suffix, request, false)
	})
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
	})
	if runError == nil || errors.Is(runError, errToolLimit) {
		runError = errors.Join(runError, flush())
	}
	if len(round.history) == 0 {
		return runError
	}
	// 3. 将已记录的正文和富消息按序写入任务会话，取消后仍保留发送事实。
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
