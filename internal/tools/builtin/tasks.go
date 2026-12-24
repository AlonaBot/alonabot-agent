package builtin

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// addTaskTools 绑定本轮可信身份与会话，创建和取消时单独核对管理员权限。
func addTaskTools(ctx tools.DiscoveryContext, actor tasks.Actor, catalog *tools.Catalog) {
	catalog.AddLocal(tools.NewLocal(scheduleTaskOperation, provider.Tool{
		Name:        "ScheduleTask",
		Description: "Schedule a future agent turn for this chat. Requires an interactive Core Admin. Provide prompt and exactly one trigger: at (RFC 3339), interval_seconds (at least 60), or cron (five fields). Set timezone only with cron.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"name":{"type":"string","description":"Short title shown in the task list, in the user's language."},"prompt":{"type":"string"},"at":{"type":"string","description":"RFC 3339 time; omit or use an empty string when unused."},"interval_seconds":{"type":"integer","description":"At least 60 seconds when used; omit or use 0 when unused.","anyOf":[{"const":0},{"minimum":60}]},"cron":{"type":"string","description":"Five-field cron expression; omit or use an empty string when unused."},"timezone":{"type":"string","description":"IANA timezone for cron only; omit or use an empty string for the configured Agent timezone, or UTC when none is configured."}},"required":["prompt"],"additionalProperties":false}`),
	}, func(_ context.Context, approve tools.Approval, args json.RawMessage) (string, error) {
		return scheduleTask(approve, ctx, actor, ctx.Config().String("timezone"), args)
	}))
	catalog.AddLocal(tools.NewLocal(listTasksOperation, provider.Tool{
		Name:        "ListTasks",
		Description: "List scheduled agent tasks for this chat, including their next run time and trigger.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{},"additionalProperties":false}`),
	}, func(_ context.Context, approve tools.Approval, args json.RawMessage) (string, error) {
		if err := approve(actor.Target.SID, toolapi.ReadOnly, false); err != nil {
			return "", err
		}
		return tasks.List(ctx, actor.Target)
	}))
	catalog.AddLocal(tools.NewLocal(cancelTaskOperation, provider.Tool{
		Name:        "CancelTask",
		Description: "Cancel a scheduled task in this chat by its id. Requires an interactive Core Admin; use ListTasks to find the id.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"id":{"type":"string"}},"required":["id"],"additionalProperties":false}`),
	}, func(_ context.Context, approve tools.Approval, args json.RawMessage) (string, error) {
		return cancelTask(approve, ctx, actor, args)
	}))
}

// scheduleTask 验证管理员身份和单一触发规则，授权后创建后台 Agent 任务。
// 未指定时区的 cron 使用 timezone，与提示词展示的当前时间一致。
func scheduleTask(approve tools.Approval, c context.Context, actor tasks.Actor, timezone string, arguments json.RawMessage) (string, error) {
	if !actor.Admin {
		return "", errcode.PermissionDenied.New("task scheduling requires Core Admin")
	}

	// 1. 在调用 Core 前验证输入组合与 Agent 的间隔下限。
	var input struct {
		Name     string `json:"name"`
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
	if input.Cron != "" && input.Timezone == "" {
		input.Timezone = timezone
	}
	trigger, err := tasks.ParseTrigger(input.At, input.Interval, input.Cron, input.Timezone)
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
	if err := approve(tools.ConfirmSummary(summary+"\nprompt: "+input.Prompt), toolapi.Write, false); err != nil {
		return "", err
	}
	key, err := tasks.Schedule(c, actor, trigger, strings.TrimSpace(input.Name), input.Prompt)
	if err != nil {
		return "", err
	}
	result, err := json.Marshal(struct {
		ID string `json:"id"`
	}{key})
	return string(result), err
}

// cancelTask 验证管理员身份及目标归属，授权后取消指定会话任务。
func cancelTask(approve tools.Approval, c context.Context, actor tasks.Actor, arguments json.RawMessage) (string, error) {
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
	if err := actor.Runs.Cancel(c, actor.Target, input.ID); err != nil {
		return "", err
	}
	return "{}", nil
}
