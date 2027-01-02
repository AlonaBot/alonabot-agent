// Package service 定义当前 Agent 向对话和定时任务提供的能力。
//
// # 包的组成
//
// [Scope] 只保存实例内共享的接口。[Context] 关联本次调用与所属实例，
// [Models] 读取模型目录，[ChatModel] 按本次调用的配置选择聊天模型。
// [ChatRequest] 准备钩子输入，[RestoreCapabilities] 只复用本轮可见的历史能力。
package service

import (
	"context"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	sdkconfig "github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/compression"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
	"gorm.io/gorm"
)

// ModelLookup 按配置名查找模型。
type ModelLookup interface {
	Model(string) *models.Model
}

// Catalog 只提供已发布模型的查询和脱敏，重载由生命周期入口负责。
type Catalog interface {
	ModelLookup
	Sanitize(string) string
}

// Personas 读取指定人格的提示词。
type Personas interface {
	PersonaPrompt(context.Context, string) (string, error)
}

// Skills 同时返回当前可用的技能和对应的模型提示。
type Skills interface {
	Available(config.Call, string, string) ([]skills.Skill, string, error)
}

// Hooks 为本轮固定钩子快照。
type Hooks interface {
	NewHookRun(context.Context, hook.Meta, []hook.TurnInput, bool, *records.Run) (*hooks.Run, error)
}

// Compression 根据入口提供的历史建立窗口，并用实际用量校准估算。
type Compression interface {
	NewContext(context.Context, *gorm.DB, string, uint64, sdkconfig.Config, []memory.Entry, map[uint64]memory.Image) (*compression.Context, error)
	Calibrate(*models.Model, provider.Request, *provider.Usage)
	Estimate(*models.Model, provider.Request) int
}

// Discovery 按调用身份和投递目标筛选工具。
type Discovery interface {
	ListTools(tools.DiscoveryContext, string, tasks.Actor, []skills.Skill) (tools.Catalog, error)
}

// Messages 为本次投递绑定目标和附件。
type Messages interface {
	NewMessageRound(messaging.BackgroundCall, messaging.Target, *sdk.ContinuationContext, map[string]message.MediaSource) (*messaging.Round, error)
}

// Approval 按本轮实际输入创建审批操作。
type Approval interface {
	Review(sdkconfig.Config, string, string, func(context.Context) (provider.Message, error)) tools.Review
}

// Scope 在同一实例的入口间共享，历史访问权限由各入口单独声明。
type Scope struct {
	Catalog     Catalog
	Personas    Personas
	Skills      Skills
	Hooks       Hooks
	Compression Compression
	Tools       Discovery
	Messages    Messages
}
