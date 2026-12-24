package runtime

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/generation"
)

// generation 复用对话的模型配置和钩子分发器。
func (a *Engine) generation() *generation.Service {
	return &generation.Service{Configuration: a.Configuration, Models: a.Models, Hooks: a.Hooks}
}

// Generate 处理插件的普通生成请求，保留失败前已生成的正文。
func (a *Engine) Generate(c *sdk.RPCContext, input llm.Request) (llm.Response, error) {
	return a.generation().Generate(c, input)
}

// GenerateStream 按生成顺序发送增量并返回完整响应或部分结果。
func (a *Engine) GenerateStream(c *sdk.RPCContext, input llm.Request, emit func(llm.Delta) error) (llm.Response, error) {
	return a.generation().GenerateStream(c, input, emit)
}
