package runtime

import (
	"math/rand/v2"

	"github.com/AlonaBot/AlonaBot/sdk"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// pickRandomIndex 在测试中可覆盖，默认从候选提示中均匀随机选取一条。
var pickRandomIndex = rand.IntN

// resetTips 按当前调用者的权限与生效配置筛选 /new 可展示的提示键，避免推荐不可用命令。
func (a *Engine) resetTips(c *sdk.CommandContext) []string {
	cfg := c.Config()
	tips := []string{
		"agent.tip.status",
		"agent.tip.controls",
		"agent.tip.queue",
	}

	selected := a.Models.Model(cfg.String("chat_model"))
	if selected != nil && selected.ModelType == agentconfig.ModelChat {
		if selected.ContextWindow > 0 {
			tips = append(tips, "agent.tip.compact")
			if cfg.String("compression_mode") != agentconfig.CompressionTruncate {
				tips = append(tips, "agent.tip.compact_focus")
			}
		}
		if len(selected.ReasoningLevels) > 0 && provider.AppliesReasoningLevel(selected.Provider.Protocol) {
			tips = append(tips, "agent.tip.think")
		}
	}

	if agentconfig.UsageEnabled(cfg) {
		tips = append(tips, "agent.tip.usage")
	}
	if cfg.Bool("advanced_controls") || c.Has(permissionapi.Admin) {
		tips = append(tips, "agent.tip.busy")
	}
	if c.Has(permissionapi.Admin) {
		tips = append(tips,
			"agent.tip.persona",
			"agent.tip.provider",
			"agent.tip.profile",
			"agent.tip.agent_toggle",
		)
	}
	return tips
}

// formatResetReply 组合会话清空确认与一条随机提示引用块。
func (a *Engine) formatResetReply(c *sdk.CommandContext) string {
	base := c.T("agent.reset")
	tips := a.resetTips(c)
	if len(tips) == 0 {
		return base
	}
	tip := c.T(tips[pickRandomIndex(len(tips))])
	return base + "\n\n> " + c.T("agent.reset_tip", "tip", tip)
}
