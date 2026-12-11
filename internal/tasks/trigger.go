package tasks

import (
	"context"
	"strconv"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	taskapi "github.com/AlonaBot/AlonaBot/sdk/task"
)

// taskTrigger 保存已通过入口校验的单一调度规则。
type taskTrigger struct {
	at             time.Time
	interval       time.Duration
	cron, timezone string
}

// parseTrigger 校验互斥触发字段及间隔范围，工具与管理页共享同一规则。
func parseTrigger(at string, seconds int64, cron, timezone string) (taskTrigger, error) {
	trigger := taskTrigger{cron: cron, timezone: timezone}
	count := 0
	for _, present := range []bool{at != "", seconds != 0, cron != ""} {
		if present {
			count++
		}
	}
	if count != 1 || timezone != "" && cron == "" {
		return trigger, errcode.InvalidArgument.New("exactly one trigger is required; timezone is only valid with cron")
	}
	var err error
	if at != "" {
		trigger.at, err = time.Parse(time.RFC3339, at)
	}
	if seconds != 0 {
		trigger.interval, err = time.ParseDuration(strconv.FormatInt(seconds, 10) + "s")
		if err == nil && trigger.interval < minimumTaskInterval {
			err = errcode.InvalidArgument.New("interval_seconds must be at least 60")
		}
	}
	if err != nil {
		return trigger, errcode.InvalidArgument.New(err.Error())
	}
	return trigger, nil
}

// createTask 提交已经验证的调度规则并保留 Core 返回的错误。
func createTask(ctx context.Context, trigger taskTrigger, prompt ScheduledPrompt) (string, error) {
	switch {
	case !trigger.at.IsZero():
		return AgentTask.At(ctx, trigger.at, prompt)
	case trigger.interval != 0:
		return AgentTask.Every(ctx, trigger.interval, prompt)
	default:
		return AgentTask.Cron(ctx, trigger.cron, prompt, taskapi.Timezone(trigger.timezone))
	}
}
