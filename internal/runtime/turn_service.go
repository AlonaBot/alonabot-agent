package runtime

import (
	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk"
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
)

// RegisterTurns 登记轮次提交、查询、事件、取消与追加入口，全部复用同一对话执行路径。
func (a *Engine) RegisterTurns(p *sdk.Plugin) {
	a.Turns = &TurnService{Engine: a, runs: make(map[string]*turnRun), endedIDs: make(map[string]struct{})}
	p.RPC(rpc.JSON[execution.LiveTasksRequest, execution.LiveTasksResponse]("/" + execution.LiveTasksService)).Access(rpc.AccessPrivate).Handle(a.Turns.liveTasks)
	p.RPC(rpc.JSON[execution.CancelTaskRequest, execution.CancelTaskResponse]("/" + execution.CancelTaskService)).Access(rpc.AccessPrivate).Handle(a.Turns.cancelTask)
	p.RPC(agentapi.RunTurnService).Access(rpc.AccessPublic).Reentrant().Handle(a.Turns.Run)
	p.RPC(agentapi.GetTurnService).Access(rpc.AccessPublic).Reentrant().Handle(a.Turns.GetTurn)
	p.RPC(agentapi.TurnStatusService).Access(rpc.AccessPublic).Reentrant().Handle(a.Turns.Status)
	p.RPC(agentapi.TurnResultService).Access(rpc.AccessPublic).Reentrant().Handle(a.Turns.Result)
	p.RPCStream(agentapi.TurnEventsService).Access(rpc.AccessPublic).Reentrant().Handle(a.Turns.Events)
	p.RPC(agentapi.TurnCancelService).Access(rpc.AccessPublic).Reentrant().Handle(a.Turns.Cancel)
	p.RPC(agentapi.TurnFollowUpService).Access(rpc.AccessPublic).Reentrant().Handle(a.Turns.FollowUp)
	p.RPC(agentapi.TurnSteerService).Access(rpc.AccessPublic).Reentrant().Handle(a.Turns.Steer)
}
