package handler

import (
	"context"
	"strconv"
	"strings"

	pb "github.com/AlonaBot/AlonaBot/contracts/pb/alonabotv1"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/conversation"
	"github.com/AlonaBot/alonabot-agent/internal/personas"
	"github.com/AlonaBot/alonabot-agent/internal/reply"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// Selections 查询或切换当前配置方案的人格与模型。
type Selections interface {
	Persona(*sdk.CommandContext, string) (personas.Choices, error)
	ChatModel(*sdk.CommandContext, string) (personas.Choices, error)
}

// Preferences 提供当前会话的思考等级与重置提示。
type Preferences interface {
	ThinkingLevel(*sdk.CommandContext, string) (conversation.ThinkingSelection, error)
	ResetTips(*sdk.CommandContext) conversation.TipOptions
}

// SettingsCommands 按命令暴露配置选择和会话偏好操作。
type SettingsCommands struct {
	Selections
	Preferences
	SetAgent      func(context.Context, bool) (*pb.ProfileSummary, error)
	SelectProfile func(context.Context, string) (personas.Choices, error)
}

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

// selectThinkingLevel 查看、切换或重置当前对话模型在本会话的思考等级。
func (a SettingsCommands) selectThinkingLevel(c *sdk.CommandContext, args struct {
	Level *string `arg:"level"`
}) error {
	c.StopPropagation()
	result, err := a.ThinkingLevel(c, commandText(args.Level))
	if err != nil {
		return err
	}
	model := reply.InlineCode(result.Model)
	switch result.Outcome {
	case conversation.ThinkingDenied:
		return reply.Markdown(c, c.T("agent.missed"))
	case conversation.ThinkingNoModel:
		return reply.Markdown(c, c.T("agent.no_model"))
	case conversation.ThinkingUnsupportedProtocol:
		return reply.Markdown(c, c.T("agent.think.unsupported_protocol", "protocol", reply.InlineCode(result.Protocol)))
	case conversation.ThinkingUnsupported:
		return reply.Markdown(c, c.T("agent.think.unsupported", "model", model))
	case conversation.ThinkingInvalid:
		return reply.Markdown(c, c.T("agent.think.invalid", "level", reply.InlineCode(result.Level), "levels", reply.JoinInlineCodes(result.Levels, ", ")))
	case conversation.ThinkingReset:
		return reply.Markdown(c, c.T("agent.think.reset", "model", model, "level", thinkingLevelMarkdown(c, result.Level)))
	case conversation.ThinkingSelected:
		return reply.Markdown(c, c.T("agent.think.selected", "model", model, "level", thinkingLevelMarkdown(c, result.Level)))
	}
	text := c.T("agent.think.current", "model", model, "level", thinkingLevelMarkdown(c, result.Level), "levels", reply.JoinInlineCodes(result.Levels, ", "))
	if result.Stale != "" {
		text += "\n\n" + c.T("agent.think.stale", "level", reply.InlineCode(result.Stale))
	}
	return reply.Markdown(c, text)
}

// thinkingLevelMarkdown 为显式思考等级加上行内代码，默认回退文案保持本地化文本。
func thinkingLevelMarkdown(c *sdk.CommandContext, level string) string {
	if level == "" {
		return reply.Escape(c.T("agent.think.provider_default"))
	}
	return reply.InlineCode(level)
}

// selectPersona 展示当前人格和可选项，写入后展示生效方式和影响范围。
func (a SettingsCommands) selectPersona(c *sdk.CommandContext, args selectionArgs) error {
	c.StopPropagation()
	name := commandText(args.Name)
	result, err := a.Persona(c, name)
	if err != nil {
		return profileError(c, err)
	}
	if result.Unknown {
		return reply.Markdown(c, c.T("agent.unknown_persona", "name", reply.InlineCode(name)))
	}
	if result.Update != nil {
		return replyProfileUpdate(c, config.DefaultPersonaKey, name, result.Update)
	}
	if len(result.Names) == 0 {
		return reply.Markdown(c, c.T("agent.personas.empty"))
	}
	return reply.Markdown(c, formatOptionList(c, "agent.personas.title", result.Names, result.Current))
}

// selectModel 展示聊天模型和当前选择，写入后展示生效方式和影响范围。
func (a SettingsCommands) selectModel(c *sdk.CommandContext, args struct {
	Name *string `arg:"name,raw"`
}) error {
	c.StopPropagation()
	name := commandText(args.Name)
	result, err := a.ChatModel(c, name)
	if err != nil {
		return profileError(c, err)
	}
	if result.Unknown {
		return reply.Markdown(c, c.T("agent.unknown_model", "name", reply.InlineCode(name)))
	}
	if result.Update != nil {
		return replyProfileUpdate(c, config.ChatModelKey, result.Current, result.Update)
	}
	if len(result.Names) == 0 {
		return reply.Markdown(c, c.T("agent.models.empty"))
	}
	return reply.Markdown(c, formatOptionList(c, "agent.models.title", result.Names, result.Current))
}

// formatOptionList 构造带粗体标题的 Markdown 选项列表，并标注当前生效的选项。
func formatOptionList(c *sdk.CommandContext, titleKey string, items []string, current string) string {
	lines := make([]string, 0, len(items))
	for i, item := range items {
		prefix := "- "
		if titleKey == "agent.models.title" {
			prefix = strconv.Itoa(i+1) + ". "
		}
		line := prefix + reply.InlineCode(item)
		if current != "" && item == current {
			line += c.T("agent.current_badge")
		}
		lines = append(lines, line)
	}
	return "**" + reply.Escape(c.T(titleKey)) + "**\n\n" + strings.Join(lines, "\n")
}
