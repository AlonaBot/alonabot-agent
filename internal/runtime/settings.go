package runtime

import (
	"errors"
	"slices"
	"sort"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	permissionapi "github.com/AlonaBot/AlonaBot/sdk/permission"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	agentpersonas "github.com/AlonaBot/alonabot-agent/internal/personas"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/turn"
	"gorm.io/gorm"
)

// thinkingLevelReset 是恢复模型默认思考等级的 /think 参数。
const thinkingLevelReset = "reset"

// selectionArgs 让选择命令在省略名称时展示可选项或当前配置。
type selectionArgs struct {
	Name *string `arg:"name"`
}

// commandText 将省略的可选参数按命令约定视为空字符串。
func commandText(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// canManageConversation 判断调用者能否重置或手动压缩当前会话，群共享会话仅允许机器人管理员操作。
func canManageConversation(c *sdk.CheckContext) (bool, error) {
	return turn.ManagesHistory(c), nil
}

// RegisterCommands 登记压缩、重置与 Profile 命令，并设置相应用户或管理员权限。
func (a *Engine) RegisterCommands(p *sdk.Plugin) {
	a.Turns.RegisterControls(p, a.converse)
	p.Command("compact").Permission(permissionapi.User).AvailableWhen(canManageConversation).Description("Compact this conversation, optionally specifying preservation priorities").Menu().Handle(a.compact)
	a.registerQueries(p)
	p.Command("agent", "on").Permission(permissionapi.Admin).Description("Enable free conversation in the current profile").Handle(func(c *sdk.CommandContext) error {
		c.StopPropagation()
		return agentpersonas.SetProfile(c, "triggers", []string{"mention", "wake_word", "private"})
	})
	p.Command("agent", "off").Permission(permissionapi.Admin).Description("Disable free conversation in the current profile").Handle(func(c *sdk.CommandContext) error {
		c.StopPropagation()
		return agentpersonas.SetProfile(c, "triggers", []string{})
	})
	p.Command("persona").Permission(permissionapi.Admin).Description("List personas or select one for the current profile").Menu().Handle(a.selectPersona)
	p.Command("provider").Permission(permissionapi.Admin).Description("List chat models or select one for the current profile").Menu().Handle(a.selectModel)
	p.Command("profile").Permission(permissionapi.Admin).Description("Show or select a configuration profile").Menu().Handle(a.selectProfile)
	p.Command("think").Permission(permissionapi.User).AvailableWhen(canManageConversation).Description("Show or set the thinking level of the current chat model").Menu().Handle(a.selectThinkingLevel)
	p.Command("new").Alias("reset").Permission(permissionapi.User).AvailableWhen(canManageConversation).Description("Clear this conversation").Menu().Handle(func(c *sdk.CommandContext) error {
		c.StopPropagation()
		if !turn.ManagesHistory(c) {
			return reply.Markdown(c, c.T("agent.missed"))
		}
		key, err := agentmemory.ConversationKey(c)
		if err != nil {
			return err
		}
		if err := a.Memory.ResetConversation(c, key, a.Turns.ResetRuns); err != nil {
			return err
		}
		return reply.Markdown(c, a.formatResetReply(c))
	})
}

// selectThinkingLevel 查看、切换或重置当前对话模型在本会话的思考等级。
func (a *Engine) selectThinkingLevel(c *sdk.CommandContext, args struct {
	Level *string `arg:"level"`
}) error {
	level := commandText(args.Level)
	c.StopPropagation()
	if !turn.ManagesHistory(c) {
		return reply.Markdown(c, c.T("agent.missed"))
	}

	// 1. 按 Profile 的对话模型回答；本轮模型可被钩子替换，实际请求使用被替换模型自己的等级与默认值。
	selected := a.Models.Model(c.Config().String("chat_model"))
	if selected == nil || selected.ModelType != agentconfig.ModelChat {
		return reply.Markdown(c, c.T("agent.no_model"))
	}
	if !provider.AppliesReasoningLevel(selected.Provider.Protocol) {
		return reply.Markdown(c, c.T("agent.think.unsupported_protocol", "protocol", reply.InlineCode(string(selected.Provider.Protocol))))
	}

	// 2. 读取本会话已保存的选择，用于显示失效选择和清除残留值。
	session, err := agentmemory.ConversationKey(c)
	if err != nil {
		return err
	}
	db, err := gormdb.Open(c)
	if err != nil {
		return err
	}
	settings, err := a.Memory.Settings(c, session, db)
	if err != nil {
		return err
	}
	stored := settings.ReasoningLevels[selected.Name]
	modelCode := reply.InlineCode(selected.Name)

	// 3. reset 无条件清除本模型的选择，模型不再声明等级时也能清理残留值。
	if strings.EqualFold(level, thinkingLevelReset) {
		if err := a.Memory.SetReasoningLevel(c, session, selected.Name, ""); err != nil {
			return err
		}
		return reply.Markdown(c, c.T("agent.think.reset", "model", modelCode, "level", thinkingLevelMarkdown(c, selected.ReasoningLevel(""))))
	}
	if len(selected.ReasoningLevels) == 0 {
		return reply.Markdown(c, c.T("agent.think.unsupported", "model", modelCode))
	}

	// 4. 无参数时报告当前等级与可选项，已保存但已不再声明的选择单独提示。
	levels := reply.JoinInlineCodes(selected.ReasoningLevels, ", ")
	if level == "" {
		text := c.T("agent.think.current", "model", modelCode, "level", thinkingLevelMarkdown(c, selected.ReasoningLevel(stored)), "levels", levels)
		if stored != "" && !slices.Contains(selected.ReasoningLevels, stored) {
			text += "\n\n> " + c.T("agent.think.stale", "level", reply.InlineCode(stored))
		}
		return reply.Markdown(c, text)
	}

	// 5. 其余参数必须是当前模型声明的等级。
	if !slices.Contains(selected.ReasoningLevels, level) {
		return reply.Markdown(c, c.T("agent.think.invalid", "level", reply.InlineCode(level), "levels", levels))
	}
	if err := a.Memory.SetReasoningLevel(c, session, selected.Name, level); err != nil {
		return err
	}
	return reply.Markdown(c, c.T("agent.think.selected", "model", modelCode, "level", thinkingLevelMarkdown(c, level)))
}

// thinkingLevelMarkdown 为显式思考等级加上行内代码，默认回退文案保持本地化文本。
func thinkingLevelMarkdown(c *sdk.CommandContext, level string) string {
	if level == "" {
		return reply.Escape(c.T("agent.think.provider_default"))
	}
	return reply.InlineCode(level)
}

// selectPersona 列出可用人格或校验并更新当前 Profile 的人格引用。
func (a *Engine) selectPersona(c *sdk.CommandContext, args selectionArgs) error {
	name := commandText(args.Name)
	c.StopPropagation()
	db, err := gormdb.Open(c)
	if err != nil {
		return err
	}
	if name == "" {
		var rows []agentpersonas.Persona
		if err := db.WithContext(c).Find(&rows).Error; err != nil {
			return err
		}
		names := make([]string, len(rows))
		for i, row := range rows {
			names[i] = row.Name
		}
		sort.Strings(names)
		if len(names) == 0 {
			return reply.Markdown(c, c.T("agent.personas.empty"))
		}
		return reply.Markdown(c, formatOptionList(c, "agent.personas.title", names, c.Config().String("default_persona")))
	}
	if _, err := a.Personas.ReadPersona(c, name); errors.Is(err, gorm.ErrRecordNotFound) {
		return reply.Markdown(c, c.T("agent.unknown_persona", "name", reply.InlineCode(name)))
	} else if err != nil {
		return err
	}
	return agentpersonas.SetProfile(c, "default_persona", name)
}

// selectModel 列出聊天模型或更新当前 Profile 的有效聊天模型。
func (a *Engine) selectModel(c *sdk.CommandContext, args selectionArgs) error {
	name := commandText(args.Name)
	c.StopPropagation()
	if name == "" {
		names := a.Models.ChatNames()
		if len(names) == 0 {
			return reply.Markdown(c, c.T("agent.models.empty"))
		}
		return reply.Markdown(c, formatOptionList(c, "agent.models.title", names, c.Config().String("chat_model")))
	}
	if selected := a.Models.Model(name); selected == nil || selected.ModelType != agentconfig.ModelChat {
		return reply.Markdown(c, c.T("agent.unknown_model", "name", reply.InlineCode(name)))
	}
	return agentpersonas.SetProfile(c, "chat_model", name)
}

// formatOptionList 构造带粗体标题的 Markdown 选项列表，并标注当前生效的选项。
func formatOptionList(c *sdk.CommandContext, titleKey string, items []string, current string) string {
	lines := make([]string, 0, len(items))
	for _, item := range items {
		line := "- " + reply.InlineCode(item)
		if current != "" && item == current {
			line += c.T("agent.current_badge")
		}
		lines = append(lines, line)
	}
	return "**" + reply.Escape(c.T(titleKey)) + "**\n\n" + strings.Join(lines, "\n")
}
