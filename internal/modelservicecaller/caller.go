package modelservicecaller

import (
	"context"
	"embed"

	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/AlonaBot/sdk/tool"
)

//go:embed plugin.yaml
var projectFiles embed.FS

// New 创建供集成测试登记路由、钩子和工具的独立调用方插件。
func New() *sdk.Plugin { return sdk.NewPlugin(component.FromFS(projectFiles)) }

// RegisterHooks 在普通源码登记测试钩子，使 SDK 生成所需的 RPC Schema。
func RegisterHooks(p *sdk.Plugin, beforeRequest func(*sdk.AgentHookContext, hook.RequestInput) (hook.RequestPatch, error), afterRun func(*sdk.AgentHookContext, hook.RunOutcome) error) {
	p.AgentHook(hook.BeforeRequest, "semantic_memory").Handle(beforeRequest)
	p.AgentObserver(hook.AfterRun, "capture").Handle(afterRun)
}

// Embed 通过 SDK 向量服务转发请求并保留完整响应与错误。
func Embed(ctx context.Context, request llm.EmbedRequest) (llm.EmbedResponse, error) {
	return llm.Embed(ctx, request)
}

// GenerateStream 通过 SDK 流式生成服务转发请求，并把实际增量交给调用方。
func GenerateStream(ctx context.Context, request llm.Request, onDelta func(llm.Delta) error) (llm.Response, error) {
	return llm.GenerateStream(ctx, request, onDelta)
}

// Context 通过 SDK 会话上下文服务读取会话快照，保留完整响应与错误。
func Context(ctx context.Context, request agentapi.ContextRequest) (agentapi.Context, error) {
	return agentapi.GetContext(ctx, request)
}

// inspectRequest 声明集成测试检查工具的空请求结构，供 SDK 扫描生成参数 Schema。
type inspectRequest struct{}

// inspectResponse 声明集成测试检查工具的空响应结构，供 SDK 扫描生成结果 Schema。
type inspectResponse struct{}

// RegisterInspectionTool 为集成测试公开默认允许的检查工具，返回包含夹具失败原因的 FailedPrecondition。
func RegisterInspectionTool(p *sdk.Plugin) {
	p.Tool("inspect").Description("Inspect the current fixture state.").Access(tool.AccessPublic).DefaultPolicy(tool.DefaultAllow).Handle(func(_ *sdk.ToolContext, _ inspectRequest) (inspectResponse, error) {
		return inspectResponse{}, errcode.FailedPrecondition.New("fixture inspection failed")
	})
}
