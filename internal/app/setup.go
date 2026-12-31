// Package app 为每个 Agent 实例装配领域对象并注册 SDK 入口。
//
// # 包的组成
//
// wire.go 声明依赖图，providers.go 构造需要绑定方法或配置的服务，entries.go 连接各入口。
// [Setup] 用生成的装配函数创建实例，在 SDK 启动前连接通知并依次注册各入口。
package app

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/alonabot-agent/internal/api"
	"github.com/AlonaBot/alonabot-agent/internal/conversation"
	"github.com/AlonaBot/alonabot-agent/internal/event"
	"github.com/AlonaBot/alonabot-agent/internal/handler"
	"github.com/AlonaBot/alonabot-agent/internal/lifecycle"
	"github.com/AlonaBot/alonabot-agent/internal/migration"
	"github.com/AlonaBot/alonabot-agent/internal/tasks/scheduled"
)

// entrypoints 只在注册阶段使用，业务模块通过各自的接口调用服务。
type entrypoints struct {
	Lifecycle      lifecycle.Services
	Settings       handler.SettingsCommands
	Control        handler.ControlCommands
	History        handler.HistoryCommands
	Scheduled      *scheduled.Service
	Messages       *conversation.Service
	RPC            api.RPC
	Administration api.Administration
}

// Setup 为每个插件创建独立的实例，保留命令、定时任务、消息和 API 的注册顺序。
func Setup(p *sdk.Plugin) {
	entries := assemble(p)
	migration.Register(p)
	entries.Lifecycle.Register(p)
	handler.RegisterCommands(p, entries.Settings, entries.Control, entries.History)
	entries.Scheduled.Register(p)
	event.Register(p, entries.Messages)
	api.Register(p, entries.RPC, entries.Administration)
}
