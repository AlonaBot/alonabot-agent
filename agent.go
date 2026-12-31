// Package agent 提供官方组件的公开构造入口。
package agent

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/alonabot-agent/internal/app"
)

// New 创建已登记完整业务路由的官方 Agent 插件，可交给嵌入式 Core 或组件运行时。
func New() *sdk.Plugin {
	p := sdk.NewPlugin()
	app.Setup(p)
	return p
}
