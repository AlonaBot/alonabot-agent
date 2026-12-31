package api

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/permission/caller"
)

// Runs 接收独立执行和流式事件请求。
type Runs interface {
	Run(*sdk.RPCContext, agent.RunRequest) (agent.RunResult, error)
	RunStream(*sdk.RPCContext, agent.RunRequest, func(agent.RunEvent) error) (agent.RunResult, error)
}

// ContextReader 只读取调用方有权访问的会话上下文。
type ContextReader interface {
	Context(*sdk.RPCContext, agent.ContextRequest) (agent.Context, error)
}

// RegisterRuns 绑定独立任务及只读上下文查询。
func RegisterRuns(p *sdk.Plugin, runs Runs, history ContextReader) {
	p.RPC(agent.RunService).Permission(caller.Any).Reentrant().Handle(runs.Run)
	p.RPCStream(agent.RunStreamService).Permission(caller.Any).Reentrant().Handle(runs.RunStream)
	p.RPC(agent.ContextService).Permission(caller.Any).Reentrant().Handle(history.Context)
}
