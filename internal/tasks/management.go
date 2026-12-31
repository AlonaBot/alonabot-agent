package tasks

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"

	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
)

// ScheduleInput 是管理员可以指定的调度字段，创建者与发送能力由任务模块确定。
type ScheduleInput struct {
	Key      string `json:"key,omitempty"`
	Name     string `json:"name"`
	Prompt   string `json:"prompt"`
	SID      string `json:"sid"`
	At       string `json:"at,omitempty"`
	Interval int64  `json:"interval_seconds,omitempty"`
	Cron     string `json:"cron,omitempty"`
	Timezone string `json:"timezone,omitempty"`
}

// parse 先校验目标与调度规则，再为新任务构造默认身份。
func (input ScheduleInput) parse() (ScheduledPrompt, Trigger, error) {
	input.Prompt = strings.TrimSpace(input.Prompt)
	input.SID = strings.TrimSpace(input.SID)
	input.At = strings.TrimSpace(input.At)
	input.Cron = strings.TrimSpace(input.Cron)
	input.Timezone = strings.TrimSpace(input.Timezone)
	if input.Prompt == "" || input.SID == "" {
		return ScheduledPrompt{}, Trigger{}, errcode.InvalidArgument.New("prompt and sid are required")
	}
	instance, chatType, chatID, threadID, err := message.ParseSID(input.SID)
	if err != nil {
		return ScheduledPrompt{}, Trigger{}, err
	}
	trigger, err := ParseTrigger(input.At, input.Interval, input.Cron, input.Timezone)
	if err != nil {
		return ScheduledPrompt{}, Trigger{}, err
	}

	args := ScheduledPrompt{
		Name:      strings.TrimSpace(input.Name),
		Creator:   Creator{Instance: instance, User: "admin"},
		Target:    agentmessaging.Target{SID: message.SID(instance, chatType, chatID, threadID)},
		Prompt:    input.Prompt,
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	return args, trigger, nil
}

// Create 为后台新增任务，忽略输入中已有的任务键。
func (*Runs) Create(ctx context.Context, input ScheduleInput) (string, error) {
	args, trigger, err := input.parse()
	if err != nil {
		return "", err
	}
	return createTask(ctx, trigger, args)
}

// inherit 保留原创建者和时间，仅同一会话可以沿用平台的文本限制。
func (old taskListing) inherit(args *ScheduledPrompt) {
	args.Creator, args.CreatedAt = old.Creator, old.CreatedAt
	previous, needsChatType, err := old.Target.ReadSID()
	if old.decodeError != nil || err != nil {
		return
	}
	previousInstance, previousType, previousChat, _, _ := message.ParseSID(previous)
	instance, chatType, chatID, _, _ := message.ParseSID(args.Target.SID)
	if previousInstance == instance && previousChat == chatID && (needsChatType || previousType == chatType) {
		args.Target.TextLimit, args.Target.TextUnit = old.Target.TextLimit, old.Target.TextUnit
	}
}

// Replace 先创建替代任务，撤销旧任务失败时再撤销新任务。
func (runs *Runs) Replace(ctx context.Context, input ScheduleInput) (string, error) {
	// 1. 根据旧键查找任务，保留身份和同一目标的能力。
	args, trigger, err := input.parse()
	if err != nil {
		return "", err
	}
	key := strings.TrimSpace(input.Key)
	if key == "" {
		return "", errcode.InvalidArgument.New("key is required")
	}
	instances, err := readAgentTasks(ctx)
	if err != nil {
		return "", fmt.Errorf("list tasks: %w", err)
	}
	for _, old := range instances {
		if old.Key != key {
			continue
		}
		old.inherit(&args)

		// 2. 旧任务已不存在时替换完成，否则保留撤销失败的任务键及两次错误。
		newKey, err := createTask(ctx, trigger, args)
		if err != nil {
			return "", err
		}
		return replaceTasks(ctx, runs.CancelByKey, key, newKey)
	}
	return "", errcode.NotFound.New("unknown task")
}

// replaceTasks 对已创建的替代任务执行旧任务撤销与补偿，保留两次撤销的原始原因。
func replaceTasks(ctx context.Context, cancel func(context.Context, string) error, key, newKey string) (string, error) {
	err := cancel(ctx, key)
	if err == nil || errcode.Of(err) == errcode.NotFound {
		return newKey, nil
	}
	if rollbackErr := cancel(ctx, newKey); rollbackErr != nil && errcode.Of(rollbackErr) != errcode.NotFound {
		return newKey, errors.Join(err, fmt.Errorf("cancel replacement task %q: %w", newKey, rollbackErr))
	}
	return "", err
}

type legacyTaskAddress struct {
	Instance string `json:"instance"`
	ChatID   string `json:"chat_id"`
	ThreadID string `json:"thread_id,omitempty"`
}

// ListedTask 保留触发规则及单个目标的兼容状态。
type ListedTask struct {
	Key string `json:"key"`
	ScheduledPrompt
	listedSchedule
	TargetProblem string             `json:"target_problem,omitempty"`
	TargetError   string             `json:"target_error,omitempty"`
	LegacyTarget  *legacyTaskAddress `json:"legacy_target,omitempty"`
}

// ListAll 返回管理页需要的全部任务，包括载荷损坏的任务。
func (*Runs) ListAll(ctx context.Context) ([]ListedTask, error) {
	instances, err := readAgentTasks(ctx)
	if err != nil {
		return nil, fmt.Errorf("list tasks: %w", err)
	}
	tasks := make([]ListedTask, len(instances))
	for i, instance := range instances {
		tasks[i] = instance.listed()
	}
	return tasks, nil
}

// listed 只公开已确认的 SID，保留待确认的旧地址和损坏条目的错误详情。
func (instance taskListing) listed() ListedTask {
	const (
		telegramTypeUnconfirmed = "task_telegram_type_unconfirmed"
		invalidTaskTarget       = "task_target_invalid"
	)
	task := ListedTask{Key: instance.Key, ScheduledPrompt: instance.ScheduledPrompt, listedSchedule: instance.schedule()}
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
		name, _, chatID, threadID, _ := message.ParseSID(sid)
		task.LegacyTarget = &legacyTaskAddress{Instance: name, ChatID: chatID, ThreadID: threadID}
	default:
		task.Target.SID = sid
	}
	return task
}
