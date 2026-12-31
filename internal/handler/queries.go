package handler

import (
	"strconv"
	"strings"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/conversation"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
)

// History 限定命令可执行的历史操作。
type History interface {
	Status(*sdk.CommandContext) (conversation.TaskStatus, error)
	Compact(*sdk.CommandContext, string, func(*sdk.ContinuationContext, conversation.Compaction) error) error
	Reset(*sdk.CommandContext) error
}

// HistoryCommands 只接收当前会话的操作与可显示的结果。
type HistoryCommands struct {
	History
	Usage func(*sdk.CommandContext, string) (execution.UsageResponse, int, error)
}

func replyCompaction(c *sdk.ContinuationContext, result conversation.Compaction) error {
	if result.Notice != "" {
		return reply.Markdown(c, c.T(result.Notice))
	}
	if result.After == result.Before {
		return reply.Markdown(c, c.T("agent.compact_unchanged"))
	}
	return reply.Markdown(c, c.T("agent.compacted", "mode", reply.Escape(c.T("agent.compression_"+result.Mode)), "before", result.Before, "after", result.After))
}

// status 展示本人任务，区分实际请求、历史估算和缺少模型三种情况。
func (a HistoryCommands) status(c *sdk.CommandContext) error {
	c.StopPropagation()

	// 1. 读取会话历史及本人任务快照。
	state, err := a.Status(c)
	if err != nil {
		return err
	}
	task := state.Task

	// 2. 标注用量来源和模型回退。
	model := reply.InlineCode(state.ActualProvider + "/" + task.Model)
	contextLabel := "agent.status.input"
	levelText := thinkingLevelMarkdown(c, state.Level)
	if task.Model == "" {
		model = reply.InlineCode(task.TargetProvider + "/" + task.TargetModel)
		contextLabel = "agent.status.history"
		if !state.HistoryEstimated {
			model = reply.Escape(c.T("agent.status.pending"))
			levelText = reply.Escape(c.T("agent.status.pending"))
			contextLabel = ""
		}
	} else if task.Model != task.TargetModel || state.ActualProvider != task.TargetProvider {
		model = c.T("agent.status.changed", "actual", model, "target", reply.InlineCode(task.TargetProvider+"/"+task.TargetModel))
	}

	// 3. 缺少窗口上限时只显示已知的估算量。
	limit := c.T("agent.status.unknown")
	percentage := ""
	if state.Window > 0 {
		limit = compactTokens(c.T, state.Window)
		percentage = c.T("agent.status.percent", "value", strconv.FormatFloat(float64(state.Estimated)*config.PercentWhole/float64(state.Window), 'f', 0, 64))
	}
	var contextText string
	if contextLabel == "" {
		contextText = c.T("agent.status.unavailable")
	} else {
		contextText = c.T(contextLabel, "used", compactTokens(c.T, state.Estimated), "limit", limit, "percentage", percentage)
	}
	phase := c.T("agent.status.idle")
	persona := c.Config().String(config.DefaultPersonaKey)
	if persona == "" {
		persona = c.T("agent.status.unset")
	}
	if task.RunID != "" {
		phase = c.T("agent.phase." + task.Stage)
	}
	overview := c.T("agent.status.current", "phase", reply.Escape(phase), "model", model, "persona", reply.InlineCode(persona), "messages", strconv.Itoa(state.Messages), "level", levelText, "context", contextText)
	if task.RunID != "" {
		overview += "\n\n" + c.T("agent.status.task", "run", reply.InlineCode(task.RunID), "count", strconv.Itoa(state.Queued))
	}
	return reply.Markdown(c, overview)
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
	const groupWidth = 3
	for i := len(text) - groupWidth; i > 0; i -= groupWidth {
		text = text[:i] + "," + text[i:]
	}
	return text
}

// usageArguments 由 SDK 绑定可选时间范围，默认值与配置模块的当日区间一致。
type usageArguments struct {
	Period string `default:"today"`
}

// usage 按上报覆盖数分别展示汇总用量和各模型的用量。
func (a HistoryCommands) usage(c *sdk.CommandContext, args usageArguments) error {
	c.StopPropagation()
	response, days, err := a.Usage(c, args.Period)
	if err != nil {
		return err
	}
	if days == 0 {
		return reply.Markdown(c, c.T("agent.usage.invalid"))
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
