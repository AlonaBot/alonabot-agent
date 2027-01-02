// Package skillcaller 提供带有自定义技能目录的测试插件。
package skillcaller

import "github.com/AlonaBot/AlonaBot/sdk"

// New 创建没有额外路由的技能来源。
func New() *sdk.Plugin { return sdk.NewPlugin() }
