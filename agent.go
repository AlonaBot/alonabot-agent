// Package agent 提供官方组件的公开构造入口。
package agent

import (
	"embed"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/component"
	implementation "github.com/AlonaBot/alonabot-agent/internal/agent"
)

//go:embed plugin.yaml plugin_config_schema.json i18n assets
var projectFiles embed.FS

// New 创建官方 Agent 组件并登记其业务行为。
func New() *sdk.Plugin {
	p := sdk.NewPlugin(component.FromFS(projectFiles))
	implementation.Register(p)
	return p
}
