package tasks

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	taskapi "github.com/AlonaBot/AlonaBot/sdk/task"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	agentmessaging "github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	agenttools "github.com/AlonaBot/alonabot-agent/internal/tools"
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

// AddTaskTools 为当前会话登记 ScheduleTask、ListTasks 和 CancelTask 常驻工具。
func AddTaskTools(ctx context.Context, actor Actor, catalog *agenttools.Catalog) {
	catalog.AddLocal(agenttools.ScheduleTaskOperation, agenttools.Tool{Local: func(approve agenttools.Approval, args json.RawMessage) (string, error) {
		return scheduleTask(approve, ctx, actor, args)
	}, Definition: provider.Tool{Name: "ScheduleTask", Description: "Schedule a future agent turn for this chat. Requires an interactive Core Admin. Provide prompt and exactly one trigger: at (RFC 3339), interval_seconds (at least 60), or cron (five fields). Set timezone only with cron.", InputSchema: json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string"},"at":{"type":"string","description":"RFC 3339 time; omit or use an empty string when unused."},"interval_seconds":{"type":"integer","description":"At least 60 seconds when used; omit or use 0 when unused.","anyOf":[{"const":0},{"minimum":60}]},"cron":{"type":"string","description":"Five-field cron expression; omit or use an empty string when unused."},"timezone":{"type":"string","description":"IANA timezone for cron only; omit or use an empty string for the default."}},"required":["prompt"],"additionalProperties":false}`)}})
	catalog.AddLocal(agenttools.ListTasksOperation, agenttools.Tool{Local: func(approve agenttools.Approval, args json.RawMessage) (string, error) {
		return listTasks(approve, ctx, actor.Target)
	}, Definition: provider.Tool{Name: "ListTasks", Description: "List scheduled agent tasks for this chat, including their next run time and trigger.", InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}})
	catalog.AddLocal(agenttools.CancelTaskOperation, agenttools.Tool{Local: func(approve agenttools.Approval, args json.RawMessage) (string, error) {
		return cancelTask(approve, ctx, actor, args)
	}, Definition: provider.Tool{Name: "CancelTask", Description: "Cancel a scheduled task in this chat by its id. Requires an interactive Core Admin; use ListTasks to find the id.", InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`)}})
}

// scheduleTask 验证管理员身份和单一触发规则，授权后创建后台 Agent 任务。
func scheduleTask(approve agenttools.Approval, c context.Context, actor Actor, arguments json.RawMessage) (string, error) {
	if !actor.Admin {
		return "", errcode.PermissionDenied.New("task scheduling requires Core Admin")
	}

	// 1. 在调用 Core 前验证输入组合与 Agent 的间隔下限。
	var input struct {
		Prompt   string `json:"prompt"`
		At       string `json:"at"`
		Interval int64  `json:"interval_seconds"`
		Cron     string `json:"cron"`
		Timezone string `json:"timezone"`
	}
	if err := json.Unmarshal(arguments, &input); err != nil {
		return "", errcode.InvalidArgument.New(err.Error())
	}
	if strings.TrimSpace(input.Prompt) == "" {
		return "", errcode.InvalidArgument.New("prompt is required")
	}
	trigger, err := parseTrigger(input.At, input.Interval, input.Cron, input.Timezone)
	if err != nil {
		return "", err
	}

	// 2. 摘要优先展示触发规则，完整提示词仍作为任务参数保存。
	var summary string
	switch {
	case input.At != "":
		summary = "at: " + input.At
	case input.Interval != 0:
		summary = "interval_seconds: " + strconv.FormatInt(input.Interval, 10)
	case input.Cron != "":
		summary = "cron: " + input.Cron
		if input.Timezone != "" {
			summary += "\ntimezone: " + input.Timezone
		}
	}
	if err := approve(agenttools.ConfirmSummary(summary+"\nprompt: "+input.Prompt), toolapi.Write, false); err != nil {
		return "", err
	}
	args := ScheduledPrompt{Creator: actor.Creator, Target: actor.Target, Prompt: input.Prompt, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	for _, capability := range actor.Capabilities {
		if capability.Name == "message.send" && capability.Supported && capability.TextLimit != nil {
			args.Target.TextLimit = capability.TextLimit.Max
			args.Target.TextUnit = capability.TextLimit.Unit
		}
	}
	key, err := createTask(c, trigger, args)
	if err != nil {
		return "", err
	}
	return taskJSON(struct {
		ID string `json:"id"`
	}{key})
}

// listTasks 授权后列出目标会话的可解码任务及下一次执行时间。
func listTasks(approve agenttools.Approval, c context.Context, target agentmessaging.Target) (string, error) {
	if err := approve(target.SID, toolapi.ReadOnly, false); err != nil {
		return "", err
	}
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
	return taskJSON(tasks)
}

// cancelTask 验证管理员身份及目标归属，授权后取消指定会话任务。
func cancelTask(approve agenttools.Approval, c context.Context, actor Actor, arguments json.RawMessage) (string, error) {
	if !actor.Admin {
		return "", errcode.PermissionDenied.New("task cancellation requires Core Admin")
	}
	var input struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(arguments, &input); err != nil {
		return "", errcode.InvalidArgument.New(err.Error())
	}
	if input.ID == "" {
		return "", errcode.InvalidArgument.New("id is required")
	}
	if err := approve(string(arguments), toolapi.Write, false); err != nil {
		return "", err
	}
	instances, err := readAgentTasks(c)
	if err != nil {
		return "", err
	}
	for _, instance := range instances {
		if instance.Key == input.ID && instance.decodeError == nil && instance.Target.MatchesSession(actor.Target.SID) {
			err := AgentTask.Cancel(c, input.ID)
			if errcode.Of(err) == errcode.NotFound {
				return "", errcode.NotFound.New("task not found")
			}
			if err != nil {
				return "", err
			}
			return "{}", nil
		}
	}
	return "", errcode.NotFound.New("task not found")
}

// taskJSON 编码完整任务工具结果，失败时将编码原因交给调用方。
func taskJSON(value any) (string, error) {
	encoded, err := json.Marshal(value)
	return string(encoded), err
}
