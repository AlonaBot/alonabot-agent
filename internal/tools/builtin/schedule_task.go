package builtin

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

var scheduleTaskTool = declaration[taskBinding]{
	spec: toolapi.OperationSpec{Name: "agent/schedule_task", Description: "Create a scheduled task", DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Write},
	bind: bindScheduleTask,
}

func bindScheduleTask(spec toolapi.OperationSpec, binding taskBinding) tools.Tool {
	return tools.NewLocal(spec.Name, provider.Tool{
		Name:        "schedule_task",
		Description: fmt.Sprintf("Schedule a future agent turn for this chat. Requires an interactive Core Admin. Provide prompt and exactly one trigger: at (RFC 3339), interval_seconds (at least %d), or cron (five fields). Set timezone only with cron. Example: schedule_task({\"prompt\":\"Send the daily briefing\",\"cron\":\"0 9 * * *\",\"timezone\":\"Asia/Tokyo\"}).", tasks.MinimumIntervalSeconds),
		InputSchema: json.RawMessage(fmt.Sprintf(`{"type":"object","properties":{"name":{"type":"string","description":"Short title shown in the task list, in the user's language."},"prompt":{"type":"string"},"at":{"type":"string","description":"RFC 3339 time; omit or use an empty string when unused."},"interval_seconds":{"type":"integer","description":"At least %[1]d seconds when used; omit or use 0 when unused.","anyOf":[{"const":0},{"minimum":%[1]d}]},"cron":{"type":"string","description":"Five-field cron expression; omit or use an empty string when unused."},"timezone":{"type":"string","description":"IANA timezone for cron only; omit or use an empty string for the configured Agent timezone, or UTC when none is configured."}},"required":["prompt"],"additionalProperties":false}`, tasks.MinimumIntervalSeconds)),
	}, func(_ context.Context, approve tools.Approval, args json.RawMessage) (string, error) {
		return scheduleTask(approve, binding, spec.Effect, args)
	})
}

// scheduleTask 验证管理员身份和单一触发规则，授权后创建后台 Agent 任务。
// 未指定时区的 cron 使用 timezone，与提示词展示的当前时间一致。
func scheduleTask(approve tools.Approval, binding taskBinding, effect toolapi.Effect, arguments json.RawMessage) (string, error) {
	if !binding.admin {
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
		input.Timezone = binding.timezone()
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
	if err := approve(tools.ConfirmSummary(summary+"\nprompt: "+input.Prompt), effect, false); err != nil {
		return "", err
	}
	key, err := binding.service.Schedule(trigger, strings.TrimSpace(input.Name), input.Prompt)
	if err != nil {
		return "", err
	}
	result, err := json.Marshal(struct {
		ID string `json:"id"`
	}{key})
	return string(result), err
}
