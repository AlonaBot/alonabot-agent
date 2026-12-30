package modelservicecaller

import (
	"context"
	"embed"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/ai/decide"
	embedapi "github.com/AlonaBot/AlonaBot/sdk/ai/embed"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/permission/caller"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"github.com/AlonaBot/AlonaBot/sdk/tool"
)

//go:embed plugin.yaml
var projectFiles embed.FS

// New 创建供集成测试登记路由、钩子和工具的独立调用方插件。
func New() *sdk.Plugin { return sdk.NewPlugin(component.FromFS(projectFiles)) }

// RegisterHooks 在普通源码登记测试钩子，使 SDK 生成所需的 RPC Schema。
func RegisterHooks(p *sdk.Plugin, beforeRequest func(*sdk.AgentHookContext, hook.RequestInput) (hook.RequestPatch, error), afterRun func(*sdk.AgentHookContext, hook.RunOutcome) error) {
	p.BeforeAgentRequest().Handle(beforeRequest)
	p.AfterAgentRun().Handle(afterRun)
}

// Embed 通过 SDK 向量服务转发请求并保留完整响应与错误。
func Embed(ctx context.Context, request embedapi.Request) (embedapi.Response, error) {
	return embedapi.Text(ctx, request)
}

// GenerateStream 通过 SDK 流式生成服务转发请求，并把实际增量交给调用方。
func GenerateStream(ctx context.Context, request llm.Request, onDelta func(llm.Delta) error) (llm.Response, error) {
	return llm.GenerateStream(ctx, request, onDelta)
}

// Context 通过 SDK 会话上下文服务读取会话快照，保留完整响应与错误。
func Context(ctx context.Context, request agent.ContextRequest) (agent.Context, error) {
	return agent.GetContext(ctx, request)
}

// inspectRequest 声明集成测试检查工具的空请求结构，供 SDK 扫描生成参数 Schema。
type inspectRequest struct{}

// inspectResponse 声明集成测试检查工具的空响应结构，供 SDK 扫描生成结果 Schema。
type inspectResponse struct{}

// RegisterInspectionTool 为集成测试公开默认允许的检查工具，返回包含夹具失败原因的 FailedPrecondition。
func RegisterInspectionTool(p *sdk.Plugin) {
	p.Tool("inspect").Description("Inspect the current fixture state.").Permission(caller.Any).DefaultPolicy(tool.DefaultAllow).Handle(func(_ *sdk.ToolContext, _ inspectRequest) (inspectResponse, error) {
		return inspectResponse{}, errcode.FailedPrecondition.New("fixture inspection failed")
	})
}

// RegisterBeforeRun 在普通源码登记轮次钩子，供 SDK 生成请求和补丁 Schema。
func RegisterBeforeRun(p *sdk.Plugin, beforeRun func(*sdk.AgentHookContext, hook.RunInput) (hook.RunPatch, error)) {
	p.BeforeAgentRun().Handle(beforeRun)
}

// Run 通过 SDK 提交一轮 Agent 对话并保留轮次句柄。
func Run(ctx context.Context, request turnapi.Request) (turnapi.Handle, error) {
	return turnapi.Run(ctx, request)
}

// Get 通过 SDK 重新关联已保留的轮次句柄。
func Get(ctx context.Context, id string) (turnapi.Handle, error) { return turnapi.Get(ctx, id) }

// 轮次句柄的方法调用不产生可扫描的构造器，这里声明本轮用到的服务，
// 使普通 Go 构建也能为调用方生成所需 Schema；实际调用仍走 SDK 句柄。
var (
	_ = rpc.JSON[turnapi.Reference, turnapi.Result]("@agent/agent.turn.result.v2")
	_ = rpc.JSON[turnapi.Reference, turnapi.Status]("@agent/agent.turn.cancel")
	_ = rpc.StreamJSON[turnapi.Reference, turnapi.Event, turnapi.Status]("@agent/agent.turn.events.v2")
)

// Decide 通过 SDK 授权图片并提交具名问题。
func Decide(ctx context.Context, request decide.Request) (decide.Response, error) {
	return decide.Ask(ctx, request)
}

// RegisterConfirmedTool 在实际派发时记录一次执行。
func RegisterConfirmedTool(p *sdk.Plugin, executed func()) {
	p.Tool("review").Description("Review this fixture.").Permission(caller.Any).DefaultPolicy(tool.DefaultConfirm).Handle(func(_ *sdk.ToolContext, _ inspectRequest) (inspectResponse, error) {
		executed()
		return inspectResponse{}, nil
	})
}

// RunModel 在调用方清单中登记独立工具循环的 RPC 类型。
func RunModel(ctx context.Context, input agent.RunRequest) (agent.RunResult, error) {
	return agent.Run(ctx, input)
}

// Generate 在调用方清单中登记一次性生成的 RPC 类型。
func Generate(ctx context.Context, input llm.Request) (llm.Response, error) {
	return llm.Generate(ctx, input)
}
