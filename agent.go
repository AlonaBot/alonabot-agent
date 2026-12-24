// Package agent 提供官方组件的公开构造入口。
package agent

import (
	"embed"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/alonabot-agent/internal/handler"
)

//go:embed plugin.yaml plugin_config_schema.json i18n/*.json assets internal/pages/assets
var projectFiles embed.FS

// New 创建已登记完整业务路由的官方 Agent 插件，可交给嵌入式 Core 或组件运行时。
func New() *sdk.Plugin {
	p := sdk.NewPlugin(component.FromFS(projectFiles))
	handler.Register(p)
	return p
}
