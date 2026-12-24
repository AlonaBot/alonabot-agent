package turn

import (
	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk"
	turnapi "github.com/AlonaBot/AlonaBot/sdk/agent/turn"
	"github.com/AlonaBot/AlonaBot/sdk/permission/caller"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/dispatch"
)

// submission 将执行函数限定在提交与追加入口，轮次登记表只保存状态。
type submission struct {
	*Service
	executeTurn func(*Execution, *Outcome)
}

// Register 为已注册的命令和轮次 RPC 绑定同一份状态，所有入口在插件启动后才可调用。
func (s *Service) Register(p *sdk.Plugin, configuration *agentconfig.Configuration, registry *models.Registry, store *memory.Store, queues *dispatch.Queues, estimate func(*models.Model, provider.Request) int, execute func(*Execution, *Outcome)) {
	s.configuration, s.models, s.memory, s.sessions, s.estimate = configuration, registry, store, queues, estimate
	s.runs = make(map[string]*Run)
	s.endedIDs = make(map[string]struct{})
	submissions := submission{s, execute}
	p.RPC(rpc.JSON[execution.LiveTasksRequest, execution.LiveTasksResponse]("/" + execution.LiveTasksService)).Permission(caller.Self).Handle(s.liveTasks)
	p.RPC(rpc.JSON[execution.CancelTaskRequest, execution.CancelTaskResponse]("/" + execution.CancelTaskService)).Permission(caller.Self).Handle(s.cancelTask)
	p.RPC(turnapi.RunService).Permission(caller.Any).Reentrant().Handle(submissions.Run)
	p.RPC(turnapi.GetService).Permission(caller.Any).Reentrant().Handle(s.Get)
	p.RPC(turnapi.StatusService).Permission(caller.Any).Reentrant().Handle(s.Status)
	p.RPC(turnapi.ResultService).Permission(caller.Any).Reentrant().Handle(s.Result)
	p.RPCStream(turnapi.EventsService).Permission(caller.Any).Reentrant().Handle(s.Events)
	p.RPC(turnapi.CancelService).Permission(caller.Any).Reentrant().Handle(s.Cancel)
	p.RPC(turnapi.FollowUpService).Permission(caller.Any).Reentrant().Handle(submissions.FollowUp)
	p.RPC(turnapi.SteerService).Permission(caller.Any).Reentrant().Handle(s.Steer)
}
