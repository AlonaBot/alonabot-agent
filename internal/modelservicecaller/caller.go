// Package modelservicecaller 提供模型服务集成测试的独立调用方入口。
package modelservicecaller

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	_ "github.com/AlonaBot/AlonaBot/sdk/agent/hook" // 资源扫描只读取普通源码，显式携带测试钩子所需的 Schema。
	_ "github.com/AlonaBot/AlonaBot/sdk/llm"        // 资源扫描只读取普通源码，显式携带测试命令所需的模型服务 Schema。
)

// New 创建由集成测试登记命令的独立插件。
func New() *sdk.Plugin { return sdk.NewPlugin() }
