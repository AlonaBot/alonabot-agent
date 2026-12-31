package api

import (
	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/permission/caller"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
)

// Turns 仅提供已有轮次的控制、查询和订阅。
type Turns interface {
	LiveTasks(*sdk.RPCContext, execution.LiveTasksRequest) (execution.LiveTasksResponse, error)
	CancelTask(*sdk.RPCContext, execution.CancelTaskRequest) (execution.CancelTaskResponse, error)
	Get(*sdk.RPCContext, turnapi.Reference) (turnapi.Reference, error)
	Status(*sdk.RPCContext, turnapi.Reference) (turnapi.Status, error)
	Result(*sdk.RPCContext, turnapi.Reference) (turnapi.Result, error)
	Events(*sdk.RPCContext, turnapi.Reference, func(turnapi.Event) error) (turnapi.Status, error)
	Cancel(*sdk.RPCContext, turnapi.Reference) (turnapi.Status, error)
	Steer(*sdk.RPCContext, turnapi.Addition) (turnapi.SteerReceipt, error)
}

// TurnSubmissions 接收新轮次和追加请求。
type TurnSubmissions interface {
	Run(*sdk.RPCContext, turnapi.Submission) (turnapi.Reference, error)
	FollowUp(*sdk.RPCContext, turnapi.Addition) (turnapi.Reference, error)
}

// RegisterTurns 仅允许内部调用管理任务，插件查询与提交沿用可重入权限。
func RegisterTurns(p *sdk.Plugin, s Turns, submissions TurnSubmissions) {
	p.RPC(rpc.JSON[execution.LiveTasksRequest, execution.LiveTasksResponse]("/" + execution.LiveTasksService)).Permission(caller.Self).Handle(s.LiveTasks)
	p.RPC(rpc.JSON[execution.CancelTaskRequest, execution.CancelTaskResponse]("/" + execution.CancelTaskService)).Permission(caller.Self).Handle(s.CancelTask)
	p.RPC(turnapi.RunService).Permission(caller.Any).Reentrant().Handle(submissions.Run)
	p.RPC(turnapi.GetService).Permission(caller.Any).Reentrant().Handle(s.Get)
	p.RPC(turnapi.StatusService).Permission(caller.Any).Reentrant().Handle(s.Status)
	p.RPC(turnapi.ResultService).Permission(caller.Any).Reentrant().Handle(s.Result)
	p.RPCStream(turnapi.EventsService).Permission(caller.Any).Reentrant().Handle(s.Events)
	p.RPC(turnapi.CancelService).Permission(caller.Any).Reentrant().Handle(s.Cancel)
	p.RPC(turnapi.FollowUpService).Permission(caller.Any).Reentrant().Handle(submissions.FollowUp)
	p.RPC(turnapi.SteerService).Permission(caller.Any).Reentrant().Handle(s.Steer)
}
