package agent

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	taskapi "github.com/AlonaBot/AlonaBot/sdk/task"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/provider"
)

const minimumTaskInterval = 60 * time.Second

var agentTask = taskapi.Define[scheduledPrompt]("agent")

type taskCreator struct {
	Instance string `json:"instance"`
	User     string `json:"user"`
}

type taskTarget struct {
	Instance  string           `json:"instance"`
	Chat      string           `json:"chat"` // 不含话题的会话地址。
	Thread    string           `json:"thread"`
	TextLimit uint64           `json:"text_limit"` // 创建时的文本上限快照；0 表示无已知上限。
	TextUnit  message.TextUnit `json:"text_unit"`  // TextLimit 的计量单位。
}

// scheduledPrompt 保存创建者、显式发送目标和后台一轮的提示词。
type scheduledPrompt struct {
	Creator   taskCreator `json:"creator"`
	Target    taskTarget  `json:"target"`
	Prompt    string      `json:"prompt"`
	CreatedAt string      `json:"created_at"` // RFC 3339 纳秒时间。
}

// taskActor 保存本轮工具可用的身份快照；后台任务使用缺省身份。
type taskActor struct {
	Creator      taskCreator
	Target       taskTarget
	Admin        bool
	Capabilities []message.Capability
}

func currentTaskTarget(session, instance string) taskTarget {
	adapter, chat, thread, _ := message.ParseSID(session)
	return taskTarget{Instance: instance, Chat: message.SID(adapter, chat, ""), Thread: thread}
}

func (t taskTarget) session() string {
	adapter, chat, _, _ := message.ParseSID(t.Chat)
	return message.SID(adapter, chat, t.Thread)
}

func (t taskTarget) sameChat(other taskTarget) bool {
	return t.Instance == other.Instance && t.Chat == other.Chat && t.Thread == other.Thread
}

func (a *component) addTaskTools(ctx context.Context, actor taskActor, catalog *toolCatalog) {
	catalog.addLocal(scheduleTaskOperation, roundTool{local: func(args json.RawMessage) (string, error) { return scheduleTask(ctx, actor, args) }, definition: provider.Tool{Name: "schedule_task", Description: "Schedule an agent prompt for this chat (Core Admin only). Set exactly one non-empty trigger; unused optional fields may be omitted.", InputSchema: json.RawMessage(`{"type":"object","properties":{"prompt":{"type":"string"},"at":{"type":"string","description":"RFC 3339 time; omit or use an empty string when unused."},"interval_seconds":{"type":"integer","description":"At least 60 seconds when used; omit or use 0 when unused.","anyOf":[{"const":0},{"minimum":60}]},"cron":{"type":"string","description":"Five-field cron expression; omit or use an empty string when unused."},"timezone":{"type":"string","description":"IANA timezone for cron only; omit or use an empty string for the default."}},"required":["prompt"],"additionalProperties":false}`)}})
	catalog.addLocal(listTasksOperation, roundTool{local: func(args json.RawMessage) (string, error) { return listTasks(ctx, actor.Target) }, definition: provider.Tool{Name: "list_tasks", Description: "List scheduled agent tasks in this chat", InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`)}})
	catalog.addLocal(cancelTaskOperation, roundTool{local: func(args json.RawMessage) (string, error) { return cancelTask(ctx, actor, args) }, definition: provider.Tool{Name: "cancel_task", Description: "Cancel a scheduled agent task in this chat (Core Admin only)", InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`)}})
}

func scheduleTask(c context.Context, actor taskActor, arguments json.RawMessage) (string, error) {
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
	triggers := 0
	for _, present := range []bool{input.At != "", input.Interval != 0, input.Cron != ""} {
		if present {
			triggers++
		}
	}
	if strings.TrimSpace(input.Prompt) == "" || triggers != 1 || input.Timezone != "" && input.Cron == "" {
		return "", errcode.InvalidArgument.New("prompt and exactly one trigger are required; timezone is only valid with cron")
	}
	var at time.Time
	var interval time.Duration
	var err error
	if input.At != "" {
		at, err = time.Parse(time.RFC3339, input.At)
	}
	if input.Interval != 0 {
		interval, err = time.ParseDuration(strconv.FormatInt(input.Interval, 10) + "s")
		if err == nil && interval < minimumTaskInterval {
			err = errcode.InvalidArgument.New("interval_seconds must be at least 60")
		}
	}
	if err != nil {
		return "", errcode.InvalidArgument.New(err.Error())
	}

	// 2. 摘要优先展示触发规则，完整提示词仍作为任务参数保存。
	var trigger string
	switch {
	case input.At != "":
		trigger = "at: " + input.At
	case input.Interval != 0:
		trigger = "interval_seconds: " + strconv.FormatInt(input.Interval, 10)
	case input.Cron != "":
		trigger = "cron: " + input.Cron
		if input.Timezone != "" {
			trigger += "\ntimezone: " + input.Timezone
		}
	}
	if err := toolapi.Confirm(c, scheduleTaskOperation, confirmSummary(trigger+"\nprompt: "+input.Prompt), toolapi.Write); err != nil {
		return "", err
	}
	args := scheduledPrompt{Creator: actor.Creator, Target: actor.Target, Prompt: input.Prompt, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	for _, capability := range actor.Capabilities {
		if capability.Name == "message.send" && capability.Supported && capability.TextLimit != nil {
			args.Target.TextLimit = capability.TextLimit.Max
			args.Target.TextUnit = capability.TextLimit.Unit
		}
	}
	var key string
	switch {
	case input.At != "":
		key, err = agentTask.At(c, at, args)
	case input.Interval != 0:
		key, err = agentTask.Every(c, interval, args)
	case input.Cron != "":
		var options []taskapi.Option
		if input.Timezone != "" {
			options = append(options, taskapi.Timezone(input.Timezone))
		}
		key, err = agentTask.Cron(c, input.Cron, args, options...)
	}
	if err != nil {
		return "", err
	}
	return taskJSON(struct {
		ID string `json:"id"`
	}{key})
}

// confirmSummary 将确认摘要截到 Core 的字节上限，截断处以省略号标明。
func confirmSummary(summary string) string {
	if len(summary) <= toolSummaryBytes {
		return summary
	}
	const omitted = "…"
	end := toolSummaryBytes - len(omitted)
	for !utf8.RuneStart(summary[end]) {
		end--
	}
	return summary[:end] + omitted
}

func listTasks(c context.Context, target taskTarget) (string, error) {
	if err := toolapi.Confirm(c, listTasksOperation, target.session(), toolapi.ReadOnly); err != nil {
		return "", err
	}
	instances, err := agentTask.List(c)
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
		if !instance.Args.Target.sameChat(target) {
			continue
		}
		task := listedTask{ID: instance.Key, Prompt: instance.Args.Prompt, Interval: int64(instance.Interval / time.Second), Cron: instance.Cron, Timezone: instance.Timezone, NextAt: instance.NextAt}
		if !instance.At.IsZero() {
			task.At = &instance.At
		}
		tasks = append(tasks, task)
	}
	return taskJSON(tasks)
}

func cancelTask(c context.Context, actor taskActor, arguments json.RawMessage) (string, error) {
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
	if err := toolapi.Confirm(c, cancelTaskOperation, string(arguments), toolapi.Write); err != nil {
		return "", err
	}
	instances, err := agentTask.List(c)
	if err != nil {
		return "", err
	}
	for _, instance := range instances {
		if instance.Key == input.ID && instance.Args.Target.sameChat(actor.Target) {
			err := agentTask.Cancel(c, input.ID)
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

func taskJSON(value any) (string, error) {
	encoded, err := json.Marshal(value)
	return string(encoded), err
}
