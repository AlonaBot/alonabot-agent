package conversation

import (
	"context"
	"slices"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// Preferences 按当前 Profile 的聊天模型读取和保存本会话的思考等级。
type Preferences struct {
	Model  func(string) *models.Model
	Levels interface {
		ReasoningLevel(context.Context, string, string) (string, error)
		SetReasoningLevel(context.Context, string, string, string) error
	}
}

// ThinkingOutcome 标识会话思考等级的查询、修改或拒绝结果。
type ThinkingOutcome uint8

// 思考等级操作的结果决定命令回复所需的字段。
const (
	ThinkingCurrent ThinkingOutcome = iota
	ThinkingSelected
	ThinkingReset
	ThinkingInvalid
	ThinkingUnsupported
	ThinkingUnsupportedProtocol
	ThinkingNoModel
	ThinkingDenied
)

// ThinkingSelection 区分生效等级、可选等级与已失效的历史选择。
type ThinkingSelection struct {
	Outcome                       ThinkingOutcome
	Model, Protocol, Level, Stale string
	Levels                        []string
}

// ThinkingLevel 仅在执行时有管理权限且协议支持时访问会话设置。
func (a Preferences) ThinkingLevel(c *sdk.CommandContext, level string) (ThinkingSelection, error) {
	// 1. 按配置的模型核对权限和协议，钩子改选的模型有独立的选择。
	if !turn.ManagesHistory(c) {
		return ThinkingSelection{Outcome: ThinkingDenied}, nil
	}
	model := a.Model(c.Config().String(config.ChatModelKey))
	if model == nil || model.ModelType != config.ModelChat {
		return ThinkingSelection{Outcome: ThinkingNoModel}, nil
	}
	if !provider.AppliesReasoningLevel(model.Provider.Protocol) {
		return ThinkingSelection{Outcome: ThinkingUnsupportedProtocol, Protocol: string(model.Provider.Protocol)}, nil
	}
	key, err := memory.ConversationKey(c)
	if err != nil {
		return ThinkingSelection{}, err
	}
	stored, err := a.Levels.ReasoningLevel(c, key, model.Name)
	if err != nil {
		return ThinkingSelection{}, err
	}

	// 2. 即使模型已移除所有等级，也允许清除原来的选择。
	result := ThinkingSelection{Model: model.Name, Levels: model.ReasoningLevels}
	switch {
	case strings.EqualFold(level, config.ResetSelection):
		result.Outcome, result.Level = ThinkingReset, model.ReasoningLevel("")
		return result, a.Levels.SetReasoningLevel(c, key, model.Name, "")
	case len(result.Levels) == 0:
		result.Outcome = ThinkingUnsupported
	case level == "":
		result.Outcome, result.Level = ThinkingCurrent, model.ReasoningLevel(stored)
		if stored != "" && !slices.Contains(result.Levels, stored) {
			result.Stale = stored
		}
	case !slices.Contains(result.Levels, level):
		result.Outcome, result.Level = ThinkingInvalid, level
	default:
		result.Outcome, result.Level = ThinkingSelected, level
		return result, a.Levels.SetReasoningLevel(c, key, model.Name, level)
	}
	return result, nil
}

// TipOptions 限定重置成功后可以推荐的模型能力。
type TipOptions struct {
	Compact, Focus, Think bool
}

// ResetTips 根据生效的模型和压缩模式筛选可用操作。
func (a Preferences) ResetTips(c *sdk.CommandContext) TipOptions {
	model := a.Model(c.Config().String(config.ChatModelKey))
	if model == nil || model.ModelType != config.ModelChat {
		return TipOptions{}
	}
	return TipOptions{
		Compact: model.ContextWindow > 0,
		Focus:   model.ContextWindow > 0 && c.Config().String(config.CompressionModeKey) != config.CompressionTruncate,
		Think:   len(model.ReasoningLevels) > 0 && provider.AppliesReasoningLevel(model.Provider.Protocol),
	}
}
