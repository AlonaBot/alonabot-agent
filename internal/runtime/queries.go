package runtime

import (
	"strconv"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/permission"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"github.com/AlonaBot/alonabot-agent/internal/compression"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/turn"
)

// registerQueries 仅在目录查询时按本人任务过滤状态命令。
func (a *Engine) registerQueries(p *sdk.Plugin) {
	p.Command(turn.StatusCommand).Permission(permission.User).Description("Show your current task and context usage").Menu().AvailableWhen(func(c *sdk.CheckContext) (bool, error) {
		if c.Caller() == "" {
			return true, nil
		}
		state, _, _, err := a.Turns.OwnTask(c)
		return state.Task.RunID != "", err
	}).Handle(a.status)
	p.Command("usage").Permission(permission.User).Description("Show your model usage").Menu().AvailableWhen(func(c *sdk.CheckContext) (bool, error) { return config.UsageEnabled(c.Config()), nil }).Handle(usage)
}

// status 复核本人任务；尚未准备请求时按目标模型估算可重放历史。
func (a *Engine) status(c *sdk.CommandContext) error {
	c.StopPropagation()

	// 1. 只复制当前用户在本会话的任务。
	state, key, n, err := a.Turns.OwnTask(c)
	if err != nil {
		return err
	}
	task := state.Task
	if task.RunID == "" {
		return reply.Markdown(c, c.T("agent.status.none"))
	}

	// 2. 优先使用实际尝试的请求快照，排队期间单独读取历史。
	model := reply.InlineCode(state.ActualProvider + "/" + task.Model)
	contextLabel := "agent.status.input"
	levelText := thinkingLevelMarkdown(c, state.Level)
	if task.Model == "" {
		model = reply.Escape(c.T("agent.status.pending"))
		contextLabel = "agent.status.history"
		if target := a.Models.Model(task.TargetModel); target != nil {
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
			state.Window = target.ContextWindow
			state.Level = target.ReasoningLevel(settings.ReasoningLevels[target.Name])
			state.Estimated = a.Compression.Estimate(target, history.Build(target, nil, nil, provider.Request{}, target.ContextWindow == 0))
			levelText = thinkingLevelMarkdown(c, state.Level)
		} else {
			levelText = reply.Escape(c.T("agent.status.pending"))
			contextLabel = "agent.status.unavailable"
		}
	} else if task.Model != task.TargetModel || state.ActualProvider != task.TargetProvider {
		model = c.T("agent.status.changed", "actual", model, "target", reply.InlineCode(task.TargetProvider+"/"+task.TargetModel))
	}

	// 3. 缺少窗口上限时只显示已知的估算量。
	limit := c.T("agent.status.unknown")
	percentage := ""
	if state.Window > 0 {
		limit = compactTokens(c.T, state.Window)
		percentage = c.T("agent.status.percent", "value", strconv.FormatFloat(float64(state.Estimated)*100/float64(state.Window), 'f', 0, 64))
	}
	contextText := c.T(contextLabel, "used", compactTokens(c.T, state.Estimated), "limit", limit, "percentage", percentage)
	return reply.Markdown(c, c.T("agent.status.current",
		"run", reply.InlineCode(task.RunID), "phase", reply.Escape(c.T("agent.phase."+task.Stage)), "model", model,
		"count", strconv.Itoa(n), "level", levelText, "context", contextText))
}

// compactTokens 按当前翻译选择计数单位，百分比另用原始估算量计算。
func compactTokens(t func(string, ...any) string, value int) string {
	const thousand, tenThousand, million, hundredMillion = 1_000, 10_000, 1_000_000, 100_000_000
	small, large := thousand, million
	if t("agent.status.scale") == "myriad" {
		small, large = tenThousand, hundredMillion
	}
	unit := "agent.status.small"
	if value >= large {
		small, unit = large, "agent.status.large"
	} else if value < small {
		return strconv.Itoa(value)
	}
	return strings.TrimSuffix(strconv.FormatFloat(float64(value)/float64(small), 'f', 1, 64), ".0") + t(unit)
}

func groupedCount(value int64) string {
	text := strconv.FormatInt(value, 10)
	for i := len(text) - 3; i > 0; i -= 3 {
		text = text[:i] + "," + text[i:]
	}
	return text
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
		return reply.Markdown(c, c.T("agent.usage.disabled"))
	}

	// 1. 用自然日边界构造左闭右开区间。
	days := map[string]int{"today": 1, "7d": 7, "30d": 30}[args.Period]
	if days == 0 {
		return reply.Markdown(c, c.T("agent.usage.invalid"))
	}
	location, err := config.PromptTimezone(c.Config().String("timezone"))
	if err != nil {
		return err
	}
	now := time.Now().In(location)
	year, month, day := now.Date()
	start := dayStart(year, month, day+1-days, location)
	end := dayStart(year, month, day+1, location)

	// 2. 汇总和实际模型分组分别使用自己的上报覆盖数，以层级列表呈现避免多行错位。
	response, err := rpc.JSON[execution.UsageRequest, execution.UsageResponse](execution.UsageService).Call(c, execution.UsageRequest{
		FromMS: start.UnixMilli(), ToMS: end.UnixMilli(),
	})
	if err != nil {
		return err
	}
	if response.Requests == 0 {
		return reply.Markdown(c, c.T("agent.usage.empty"))
	}
	blocks := []string{
		"**" + reply.Escape(c.T("agent.usage.title", "days", strconv.Itoa(days))) + "**",
		usageTotals(c, response.Requests, response.Tokens, "- "),
	}
	if len(response.Models) > 0 {
		modelItems := make([]string, 0, len(response.Models))
		for _, m := range response.Models {
			item := "- " + reply.InlineCode(m.Provider+"/"+m.Model) + "\n" + usageTotals(c, m.Requests, m.Tokens, "  - ")
			modelItems = append(modelItems, item)
		}
		blocks = append(blocks, "**"+reply.Escape(c.T("agent.usage.by_model"))+"**", strings.Join(modelItems, "\n"))
	}
	return reply.Markdown(c, strings.Join(blocks, "\n\n"))
}

// usageTotals 逐项区分缺报、部分覆盖和实报零值，子项保留在所属总量内，按给定列表前缀逐行缩进。
func usageTotals(c *sdk.CommandContext, requests int64, t execution.TokenTotals, prefix string) string {
	count := groupedCount(requests)
	amount := func(value, reported int64) string {
		if reported == 0 {
			return c.T("agent.usage.missing")
		}
		text := groupedCount(value)
		if reported < requests {
			return c.T("agent.usage.partial", "value", text, "reported", groupedCount(reported), "count", count)
		}
		return text
	}
	raw := c.T("agent.usage.totals", "count", count,
		"input", amount(t.Input, t.InputReported), "output", amount(t.Output, t.OutputReported),
		"reasoning", amount(t.Reasoning, t.ReasoningReported),
		"read", amount(t.CacheRead, t.CacheReadReported), "write", amount(t.CacheWrite, t.CacheWriteReported))
	lines := strings.Split(raw, "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n")
}
