package tasks

import (
	"context"
	"encoding/json"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	taskapi "github.com/AlonaBot/AlonaBot/sdk/task"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
)

const (
	minimumTaskInterval = 60 * time.Second
	agentTaskName       = "agent"
)

var (
	// AgentTask 固定后台 Agent 任务的声明与业务载荷。
	AgentTask    = taskapi.Task[ScheduledPrompt](agentTaskName)
	rawAgentTask = taskapi.Task[taskPayload](agentTaskName)
)

type taskPayload map[string]json.RawMessage

// Creator 保存创建任务时可信的实例和用户身份。
type Creator struct {
	Instance string `json:"instance"`
	User     string `json:"user"`
}

// ScheduledPrompt 保存后台轮次的原始提示词、创建者、目标和创建时间。
type ScheduledPrompt struct {
	Creator   Creator               `json:"creator"`
	Target    agentmessaging.Target `json:"target"`
	Prompt    string                `json:"prompt"`
	CreatedAt string                `json:"created_at"` // RFC 3339 纳秒时间。
}

// taskListing 保留任务调度信息与可解码的业务字段，单条载荷错误随该任务返回。
type taskListing struct {
	taskapi.Instance[taskPayload]
	ScheduledPrompt
	decodeError error
}

// Actor 固定本轮任务工具使用的可信用户、管理员身份及目标能力。
type Actor struct {
	Creator      Creator
	Target       agentmessaging.Target
	Admin        bool
	Capabilities []message.Capability
}

// readAgentTasks 保留完整任务列表及逐条业务解码错误，使损坏任务仍可管理。
func readAgentTasks(ctx context.Context) ([]taskListing, error) {
	instances, err := rawAgentTask.List(ctx)
	if err != nil {
		return nil, err
	}
	tasks := make([]taskListing, len(instances))
	for i, instance := range instances {
		tasks[i].Instance = instance
		payload, err := json.Marshal(instance.Args)
		if err == nil {
			err = json.Unmarshal(payload, &tasks[i].ScheduledPrompt)
		}
		tasks[i].decodeError = err
	}
	return tasks, nil
}

// Schedule 将可信创建者和目标能力写入任务载荷，返回 Core 分配的任务键。
func Schedule(c context.Context, actor Actor, trigger Trigger, prompt string) (string, error) {
	args := ScheduledPrompt{Creator: actor.Creator, Target: actor.Target, Prompt: prompt, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	for _, capability := range actor.Capabilities {
		if capability.Name == "message.send" && capability.Supported && capability.TextLimit != nil {
			args.Target.TextLimit = capability.TextLimit.Max
			args.Target.TextUnit = capability.TextLimit.Unit
		}
	}
	return createTask(c, trigger, args)
}

// List 列出目标会话的可解码任务及下一次执行时间。
func List(c context.Context, target agentmessaging.Target) (string, error) {
	instances, err := readAgentTasks(c)
	if err != nil {
		return "", err
	}
	type listedTask struct {
		ID       string     `json:"id"`
		Prompt   string     `json:"prompt"`
		At       *time.Time `json:"at,omitempty"`
		Interval int64      `json:"interval_seconds,omitempty"`
		Cron     string     `json:"cron,omitempty"`
		Timezone string     `json:"timezone,omitempty"`
		NextAt   *time.Time `json:"next_at"`
	}
	tasks := []listedTask{}
	for _, instance := range instances {
		if instance.decodeError != nil || !instance.Target.MatchesSession(target.SID) {
			continue
		}
		task := listedTask{ID: instance.Key, Prompt: instance.Prompt, Interval: int64(instance.Interval / time.Second), Cron: instance.Cron, Timezone: instance.Timezone, NextAt: instance.NextAt}
		if !instance.At.IsZero() {
			task.At = &instance.At
		}
		tasks = append(tasks, task)
	}
	encoded, err := json.Marshal(tasks)
	return string(encoded), err
}

// Cancel 仅取消可解码且属于目标会话的任务，其他任务按未找到处理。
func Cancel(c context.Context, target agentmessaging.Target, id string) error {
	instances, err := readAgentTasks(c)
	if err != nil {
		return err
	}
	for _, instance := range instances {
		if instance.Key == id && instance.decodeError == nil && instance.Target.MatchesSession(target.SID) {
			err := AgentTask.Cancel(c, id)
			if errcode.Of(err) == errcode.NotFound {
				return errcode.NotFound.New("task not found")
			}
			return err
		}
	}
	return errcode.NotFound.New("task not found")
}
