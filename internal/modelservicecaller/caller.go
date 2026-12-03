// Package modelservicecaller 提供模型服务集成测试的独立调用方入口。
package modelservicecaller

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	_ "github.com/AlonaBot/AlonaBot/sdk/agent/hook" // alonabot generate 只扫描非测试源码，看不到集成测试注册的钩子；空导入使生成的资源包含钩子 Schema。
	_ "github.com/AlonaBot/AlonaBot/sdk/llm"        // 同上，使生成的资源包含集成测试调用的模型服务 Schema。
)

// New 返回一个未登记任何路由的插件，集成测试在其上登记所需的命令与钩子。
func New() *sdk.Plugin { return sdk.NewPlugin() }
