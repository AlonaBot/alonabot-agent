// Package modelservicecaller 提供模型服务集成测试的独立调用方入口。
package modelservicecaller

import (
	"context"
	"embed"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
)

//go:embed plugin.yaml
var projectFiles embed.FS

// New 返回一个未登记任何路由的插件，集成测试在其上登记所需的命令与钩子。
func New() *sdk.Plugin { return sdk.NewPlugin(component.FromFS(projectFiles)) }

// RegisterHooks 在普通源码登记测试钩子，使 SDK 生成所需的 RPC Schema。
func RegisterHooks(p *sdk.Plugin, beforeRequest func(*sdk.RPCContext, hook.RequestInput) (hook.RequestPatch, error), afterRun func(*sdk.RPCContext, hook.RunOutcome) error) {
	p.AgentHook(hook.BeforeRequest, "semantic_memory").Handle(beforeRequest)
	p.AgentObserver(hook.AfterRun, "capture").Handle(afterRun)
}

// Embed 在夹具源码中引用向量 RPC，使 SDK 生成调用所需的 Schema。
func Embed(ctx context.Context, request llm.EmbedRequest) (llm.EmbedResponse, error) {
	return llm.Embed(ctx, request)
}

// GenerateStream 在夹具源码中引用流式 RPC，使 SDK 生成调用所需的 Schema。
func GenerateStream(ctx context.Context, request llm.Request, onDelta func(llm.Delta) error) (llm.Response, error) {
	return llm.GenerateStream(ctx, request, onDelta)
}
