package handler

import (
	rand "math/rand/v2"

	"github.com/AlonaBot/AlonaBot/sdk"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
)

// resetTips 按当前调用者的权限与生效配置筛选 /new 可展示的提示键，避免推荐不可用命令。
func (a SettingsCommands) resetTips(c *sdk.CommandContext) []string {
	options := a.ResetTips(c)
	tips := []string{
		"agent.tip.status",
		"agent.tip.controls",
		"agent.tip.queue",
	}

	if options.Compact {
		tips = append(tips, "agent.tip.compact")
	}
	if options.Focus {
		tips = append(tips, "agent.tip.compact_focus")
	}
	if options.Think {
		tips = append(tips, "agent.tip.think")
	}

	tips = append(tips, "agent.tip.usage", "agent.tip.busy")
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

// formatResetReply 组合会话清空确认与一条随机提示。
func (a SettingsCommands) formatResetReply(c *sdk.CommandContext) string {
	base := c.T("agent.reset")
	tips := a.resetTips(c)
	tip := c.T(tips[rand.IntN(len(tips))])
	return base + "\n\n" + c.T("agent.reset_tip", "tip", tip)
}
