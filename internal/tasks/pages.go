package tasks

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
)

// PageTasks 管理后台任务并显示完整触发规则、目标兼容状态与单条解码错误。
func (runs *Runs) PageTasks(r *http.Request) (any, int, error) {
	if r.Method == http.MethodDelete {
		key := r.URL.Query().Get("key")
		if key == "" {
			return nil, 0, errcode.InvalidArgument.New("key is required")
		}
		return struct{}{}, http.StatusOK, runs.cancel(r.Context(), key)
	}
	if r.Method == http.MethodPost || r.Method == http.MethodPut {
		var input struct {
			Key      string `json:"key,omitempty"`
			Name     string `json:"name"`
			Prompt   string `json:"prompt"`
			SID      string `json:"sid"`
			At       string `json:"at,omitempty"`
			Interval int64  `json:"interval_seconds,omitempty"`
			Cron     string `json:"cron,omitempty"`
			Timezone string `json:"timezone,omitempty"`
		}
		if err := agenthttpapi.DecodePageRequest(r, &input); err != nil {
			return nil, 0, err
		}
		input.Prompt = strings.TrimSpace(input.Prompt)
		input.SID = strings.TrimSpace(input.SID)
		input.At = strings.TrimSpace(input.At)
		input.Cron = strings.TrimSpace(input.Cron)
		input.Timezone = strings.TrimSpace(input.Timezone)
		if input.Prompt == "" || input.SID == "" {
			return nil, 0, errcode.InvalidArgument.New("prompt and sid are required")
		}
		instance, chatType, chatID, threadID, err := message.ParseSID(input.SID)
		if err != nil {
			return nil, 0, err
		}
		trigger, err := ParseTrigger(input.At, input.Interval, input.Cron, input.Timezone)
		if err != nil {
			return nil, 0, err
		}

		args := ScheduledPrompt{
			Name:      strings.TrimSpace(input.Name),
			Creator:   Creator{Instance: instance, User: "admin"},
			Target:    agentmessaging.Target{SID: message.SID(instance, chatType, chatID, threadID)},
			Prompt:    input.Prompt,
			CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
		}
		oldKey := strings.TrimSpace(input.Key)
		if r.Method == http.MethodPut {
			if oldKey == "" {
				return nil, 0, errcode.InvalidArgument.New("key is required")
			}
			instances, listErr := readAgentTasks(r.Context())
			if listErr != nil {
				return nil, 0, fmt.Errorf("list tasks: %w", listErr)
			}
			var found bool
			for _, inst := range instances {
				if inst.Key == oldKey {
					found = true
					args.Creator = inst.Creator
					args.CreatedAt = inst.CreatedAt
					if previous, needsChatType, err := inst.Target.ReadSID(); inst.decodeError == nil && err == nil {
						previousInstance, previousType, previousChat, _, _ := message.ParseSID(previous)
						if previousInstance == instance && previousChat == chatID && (needsChatType || previousType == chatType) {
							args.Target.TextLimit = inst.Target.TextLimit
							args.Target.TextUnit = inst.Target.TextUnit
						}
					}
					break
				}
			}
			if !found {
				return nil, 0, errcode.NotFound.New("unknown task")
			}
		}

		newKey, err := createTask(r.Context(), trigger, args)
		if err != nil {
			return nil, 0, err
		}
		if r.Method == http.MethodPut {
			if cancelErr := runs.cancel(r.Context(), oldKey); cancelErr != nil && errcode.Of(cancelErr) != errcode.NotFound {
				_ = runs.cancel(r.Context(), newKey)
				return nil, 0, cancelErr
			}
			return struct {
				Key string `json:"key"`
			}{newKey}, http.StatusOK, nil
		}
		return struct {
			Key string `json:"key"`
		}{newKey}, http.StatusCreated, nil
	}
	instances, err := readAgentTasks(r.Context())
	if err != nil {
		return nil, 0, fmt.Errorf("list tasks: %w", err)
	}
	type legacyTaskAddress struct {
		Instance string `json:"instance"`
		ChatID   string `json:"chat_id"`
		ThreadID string `json:"thread_id,omitempty"`
	}
	type listedTask struct {
		Key string `json:"key"`
		ScheduledPrompt
		At            *time.Time         `json:"at,omitempty"`
		Interval      int64              `json:"interval_seconds,omitempty"`
		Cron          string             `json:"cron,omitempty"`
		Timezone      string             `json:"timezone,omitempty"`
		NextAt        *time.Time         `json:"next_at"`
		TargetProblem string             `json:"target_problem,omitempty"`
		TargetError   string             `json:"target_error,omitempty"`
		LegacyTarget  *legacyTaskAddress `json:"legacy_target,omitempty"`
	}
	const (
		telegramTypeUnconfirmed = "task_telegram_type_unconfirmed"
		invalidTaskTarget       = "task_target_invalid"
	)
	tasks := []listedTask{}
	for _, instance := range instances {
		task := listedTask{Key: instance.Key, ScheduledPrompt: instance.ScheduledPrompt, Interval: int64(instance.Interval / time.Second), Cron: instance.Cron, Timezone: instance.Timezone, NextAt: instance.NextAt}
		sid, needsChatType, targetError := task.Target.ReadSID()
		task.Target = agentmessaging.Target{TextLimit: task.Target.TextLimit, TextUnit: task.Target.TextUnit}
		switch {
		case instance.decodeError != nil:
			task.TargetProblem = invalidTaskTarget
			task.TargetError = instance.decodeError.Error()
		case targetError != nil:
			task.TargetProblem = invalidTaskTarget
			task.TargetError = targetError.Error()
		case needsChatType:
			task.TargetProblem = telegramTypeUnconfirmed
			instance, _, chatID, threadID, _ := message.ParseSID(sid)
			task.LegacyTarget = &legacyTaskAddress{Instance: instance, ChatID: chatID, ThreadID: threadID}
		default:
			task.Target.SID = sid
		}
		if !instance.At.IsZero() {
			task.At = &instance.At
		}
		tasks = append(tasks, task)
	}
	return struct {
		Tasks []listedTask `json:"tasks"`
	}{tasks}, http.StatusOK, nil
}
