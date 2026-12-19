package runtime

import (
	"strconv"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/permission"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"github.com/AlonaBot/alonabot-agent/internal/compression"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

const statusCommand = "status"

// registerQueries 目录查询隐藏不可用命令，直接派发向 Core 返回具体拒绝原因。
func (a *Engine) registerQueries(p *sdk.Plugin) {
	p.Command(statusCommand).Permission(permission.User).Description("Show your current task and context usage").Menu().AvailableWhen(func(c *sdk.AvailabilityContext) (bool, error) {
		state, _, _, err := a.Turns.ownTask(c)
		if err == nil && state.task.RunID == "" && c.Caller() == "" {
			return false, errcode.PermissionDenied.New(c.T("agent.status.none"))
		}
		return state.task.RunID != "", err
	}).Handle(a.status)
	p.Command("usage").Permission(permission.User).Description("Show your model usage").Menu().AvailableWhen(func(c *sdk.AvailabilityContext) (bool, error) { return config.UsageEnabled(c.Config()), nil }).Handle(usage)
}

// ownTask 在同一锁内选取本人执行者或最早的排队者，并只计其余本人队列。
func (s *TurnService) ownTask(c controlActor) (taskState, string, int, error) {
	key, err := memory.ConversationKey(c)
	if err != nil {
		return taskState{}, "", 0, err
	}
	s.mutex.Lock()
	defer s.mutex.Unlock()
	r, n := s.current(c, key, statusCommand)
	if r == nil {
		return taskState{}, "", 0, nil
	}
	if r.phase == queued {
		n--
	}
	snapshot := r.taskState
	snapshot.task.Stage = r.phase
	return snapshot, key, n, nil
}

// status 复核本人任务；尚未准备请求时按目标模型估算可重放历史。
func (a *Engine) status(c *sdk.CommandContext) error {
	c.StopPropagation()

	// 1. 只复制当前用户在本会话的任务。
	state, key, n, err := a.Turns.ownTask(c)
	if err != nil {
		return err
	}
	task := state.task
	if task.RunID == "" {
		return c.Reply(c.T("agent.status.none"))
	}

	// 2. 优先使用实际尝试的请求快照，排队期间单独读取历史。
	model := state.actualProvider + "/" + task.Model
	contextLabel := "agent.status.input"
	if task.Model == "" {
		model = c.T("agent.status.pending")
		contextLabel = "agent.status.history"
		if target := a.Configuration.Model(task.TargetModel); target != nil {
			db, err := gormdb.Open(c)
			if err != nil {
				return err
			}
			settings, err := a.Memory.Settings(c, key, db)
			if err != nil {
				return err
			}
			entries, err := memory.ReadConversation(c, key)
			if err != nil {
				return err
			}
			history, err := compression.NewCompressionContext(a.Compression, c, db, key, settings.ResetGeneration, c.Config(), entries, nil)
			if err != nil {
				return err
			}
			state.window = target.ContextWindow
			state.level = target.ReasoningLevel(settings.ReasoningLevels[target.Name])
			state.estimated = a.Compression.Estimate(target, history.Build(target, nil, nil, provider.Request{}, target.ContextWindow == 0))
		} else {
			state.level = c.T("agent.status.pending")
			contextLabel = "agent.status.unavailable"
		}
	} else if task.Model != task.TargetModel || state.actualProvider != task.TargetProvider {
		model = c.T("agent.status.changed", "actual", model, "target", task.TargetProvider+"/"+task.TargetModel)
	}

	// 3. 缺少窗口上限时只显示已知的估算量。
	limit := c.T("agent.status.unknown")
	if state.window > 0 {
		limit = strconv.Itoa(state.window)
	}
	contextText := c.T(contextLabel, "used", strconv.Itoa(state.estimated), "limit", limit)
	return c.Reply(c.T("agent.status.current",
		"run", task.RunID, "phase", c.T("agent.phase."+task.Stage), "model", model,
		"count", strconv.Itoa(n), "level", thinkingLevelLabel(c, state.level), "context", contextText))
}

// usageArguments 由 SDK 绑定可选时间范围。
type usageArguments struct {
	Period string `default:"today"`
}

// dayStart 先按日历归一化跨月日期，再定位当地首个有效时刻；午夜跳过时取时区切换点。
func dayStart(year int, month time.Month, day int, loc *time.Location) time.Time {
	year, month, day = time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Date()
	start := time.Date(year, month, day, 0, 0, 0, 0, loc)
	if start.Day() != day {
		_, next := start.ZoneBounds()
		return next
	}
	// 午夜回拨时，Date 可能选中第二个零点。
	prev := start.Add(-time.Nanosecond)
	if prev.Day() == day {
		_, before := prev.Zone()
		_, after := start.Zone()
		return start.Add(time.Duration(after-before) * time.Second)
	}
	return start
}

// usage 按配置时区选择含今天的自然日，用户和实例身份由 Core 父调用提供。
func usage(c *sdk.CommandContext, args usageArguments) error {
	c.StopPropagation()
	if !config.UsageEnabled(c.Config()) {
		return c.Reply(c.T("agent.usage.disabled"))
	}

	// 1. 用自然日边界构造左闭右开区间。
	days := map[string]int{"today": 1, "7d": 7, "30d": 30}[args.Period]
	if days == 0 {
		return c.Reply(c.T("agent.usage.invalid"))
	}
	location, err := config.PromptTimezone(c.Config().String("timezone"))
	if err != nil {
		return err
	}
	now := time.Now().In(location)
	year, month, day := now.Date()
	start := dayStart(year, month, day+1-days, location)
	end := dayStart(year, month, day+1, location)

	// 2. 汇总和实际模型分组分别使用自己的上报覆盖数。
	response, err := rpc.JSON[execution.UsageRequest, execution.UsageResponse](execution.UsageService).Call(c, execution.UsageRequest{
		FromMS: start.UnixMilli(), ToMS: end.UnixMilli(),
	})
	if err != nil {
		return err
	}
	if response.Requests == 0 {
		return c.Reply(c.T("agent.usage.empty"))
	}
	lines := []string{c.T("agent.usage.title", "days", strconv.Itoa(days)), usageTotals(c, response.Requests, response.Tokens)}
	for _, m := range response.Models {
		lines = append(lines, m.Provider+"/"+m.Model+" · "+usageTotals(c, m.Requests, m.Tokens))
	}
	return c.Reply(strings.Join(lines, "\n"))
}

// usageTotals 逐项区分缺报、部分覆盖和实报零值，子项保留在所属总量内。
func usageTotals(c *sdk.CommandContext, requests int64, t execution.TokenTotals) string {
	count := strconv.FormatInt(requests, 10)
	amount := func(value, reported int64) string {
		if reported == 0 {
			return c.T("agent.usage.missing")
		}
		text := strconv.FormatInt(value, 10)
		if reported < requests {
			return c.T("agent.usage.partial", "value", text, "reported", strconv.FormatInt(reported, 10), "count", count)
		}
		return text
	}
	return c.T("agent.usage.totals", "count", count,
		"input", amount(t.Input, t.InputReported), "output", amount(t.Output, t.OutputReported),
		"reasoning", amount(t.Reasoning, t.ReasoningReported),
		"read", amount(t.CacheRead, t.CacheReadReported), "write", amount(t.CacheWrite, t.CacheWriteReported))
}
