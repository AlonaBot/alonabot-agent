package modelservicecaller

import (
	"context"
	"embed"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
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
func Context(ctx context.Context, request agent.ContextRequest) (agent.Context, error) {
	return agent.GetContext(ctx, request)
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

// RegisterTurnHooks 在普通源码登记轮次钩子与观察者，使 SDK 生成所需的 RPC Schema。
func RegisterTurnHooks(p *sdk.Plugin, beforeRun func(*sdk.AgentHookContext, hook.RunInput) (hook.RunPatch, error), afterRun func(*sdk.AgentHookContext, hook.RunOutcome) error) {
	p.AgentHook(hook.BeforeRun, "turn").Handle(beforeRun)
	p.AgentObserver(hook.AfterRun, "turn_capture").Handle(afterRun)
}

// RunTurn 通过 SDK 提交一轮 Agent 对话并保留轮次句柄。
func RunTurn(ctx context.Context, request agent.TurnRequest) (agent.Turn, error) {
	return agent.RunTurn(ctx, request)
}

// RunAgent 通过 SDK 调用独立 Run 服务并保留结果与错误。
func RunAgent(ctx context.Context, request agent.RunRequest) (agent.RunResult, error) {
	return agent.Run(ctx, request)
}

// GetTurn 通过 SDK 重新关联已保留的轮次句柄。
func GetTurn(ctx context.Context, id string) (agent.Turn, error) { return agent.GetTurn(ctx, id) }

// 轮次句柄的方法调用不产生可扫描的构造器，这里声明本轮用到的服务，
// 使普通 Go 构建也能为调用方生成所需 Schema；实际调用仍走 SDK 句柄。
var (
	_ = rpc.JSON[agent.TurnReference, agent.TurnStatus]("@agent/agent.turn.status")
	_ = rpc.JSON[agent.TurnReference, agent.TurnResult]("@agent/agent.turn.result")
	_ = rpc.JSON[agent.TurnReference, agent.TurnStatus]("@agent/agent.turn.cancel")
	_ = rpc.StreamJSON[agent.TurnReference, agent.TurnEvent, agent.TurnStatus]("@agent/agent.turn.events")
	_ = rpc.JSON[agent.RunRequest, agent.RunResult]("@agent/agent.run")
	_ = rpc.JSON[agent.TurnAddition, agent.SteerReceipt]("@agent/agent.turn.steer")
)
