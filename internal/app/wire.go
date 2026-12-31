//go:build wireinject

package app

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/alonabot-agent/internal/api"
	"github.com/AlonaBot/alonabot-agent/internal/compression"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/conversation"
	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/generation"
	"github.com/AlonaBot/alonabot-agent/internal/handler"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/mcp"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/modelservice"
	"github.com/AlonaBot/alonabot-agent/internal/personas"
	"github.com/AlonaBot/alonabot-agent/internal/run"
	"github.com/AlonaBot/alonabot-agent/internal/service"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tasks/scheduled"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
	"github.com/AlonaBot/alonabot-agent/internal/tools/approval"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
	"github.com/goforj/wire"
)

// assemble 将同一轮次登记表交给交互、控制、插件提交与停止入口。
func assemble(p *sdk.Plugin) entrypoints {
	wire.Build(
		// 1. 创建实例私有的状态，配置和模型目录在启动时原位更新。
		wire.Struct(new(config.Configuration)), wire.Struct(new(models.Registry)),
		wire.Struct(new(memory.Store)), wire.Struct(new(skills.Directory)), newPersonas,
		wire.Struct(new(mcp.Connections)), wire.Struct(new(dispatch.Queues)), wire.Struct(new(tasks.Runs)),
		wire.Struct(new(flow.Machine)), wire.Bind(new(flow.Executor), new(flow.Machine)),

		// 2. 对话和任务共享服务，历史读写按入口分别绑定。
		newInputs, newReporter, newDiscovery, newGeneration, newApproval,
		wire.Struct(new(hooks.Dispatcher), "*"), wire.Bind(new(hooks.ChatModels), new(*models.Registry)),
		wire.Struct(new(compression.Coordinator), "Configuration", "Models", "Memory"),
		wire.Bind(new(compression.PolicySource), new(*config.Configuration)),
		wire.Bind(new(compression.SummaryModels), new(*models.Registry)),
		wire.Bind(new(compression.CheckpointStore), new(*memory.Store)),
		wire.Struct(new(service.Scope), "*"),
		wire.Bind(new(service.Catalog), new(*models.Registry)),
		wire.Bind(new(service.Personas), new(*personas.Store)),
		wire.Bind(new(service.Skills), new(*skills.Directory)),
		wire.Bind(new(service.Hooks), new(*hooks.Dispatcher)),
		wire.Bind(new(service.Compression), new(*compression.Coordinator)),
		wire.Bind(new(service.Discovery), new(builtin.Discovery)),
		wire.Bind(new(service.Messages), new(messaging.InputReader)),
		wire.Bind(new(service.Approval), new(*approval.Policy)),

		// 3. 各入口复用同一份队列、轮次登记表和工具上报器。
		newTurns, newSubmissions, newModelService,
		wire.Struct(new(run.Service), "*"), wire.Value(generation.Share), modelSanitizer,
		wire.Bind(new(messaging.TokenImages), new(*memory.Store)),
		wire.Bind(new(run.Generator), new(*generation.Service)),
		wire.Bind(new(run.Operations), new(*tools.Reporter)),
		wire.Struct(new(api.RPC), "*"),
		wire.Bind(new(api.Turns), new(*turn.Service)),
		wire.Bind(new(api.TurnSubmissions), new(turn.Submissions)),
		wire.Bind(new(api.Runs), new(*run.Service)),
		wire.Bind(new(api.ContextReader), new(*conversation.Responses)),
		wire.Bind(new(api.Generation), new(*generation.Service)),
		wire.Bind(new(api.ModelServices), new(*modelservice.Service)),
		wire.Struct(new(conversation.Responses), "*"), wire.Struct(new(conversation.Service), "*"),
		wire.Struct(new(conversation.HistoryCommands), "*"),
		wire.Bind(new(conversation.Inputs), new(*dispatch.Queues)),
		wire.Bind(new(conversation.Turns), new(*turn.Service)),
		wire.Bind(new(conversation.TaskControl), new(*turn.Service)),
		wire.Bind(new(conversation.ConversationMemory), new(*memory.Store)),
		wire.Bind(new(conversation.HistoryStore), new(*memory.Store)),
		wire.Bind(new(conversation.Media), new(*generation.Service)),
		wire.Value(turn.CheckSession), wire.Value(messaging.ResolveTelegramTaskSID),
		wire.Struct(new(scheduled.Service), "*"),
		wire.Bind(new(scheduled.Runs), new(*tasks.Runs)), wire.Bind(new(scheduled.Queue), new(*dispatch.Queues)),
		wire.Bind(new(scheduled.History), new(*memory.Store)),
		wire.Struct(new(handler.ControlCommands), "*"), wire.Struct(new(handler.HistoryCommands), "*"),
		wire.Bind(new(handler.Input), new(*conversation.Service)), wire.Bind(new(handler.Control), new(*turn.Service)),
		wire.Bind(new(handler.History), new(conversation.HistoryCommands)), wire.Value(conversation.Usage),
		newSettings, newLifecycle, newAdministration, wire.Struct(new(entrypoints), "*"),
	)
	return entrypoints{}
}
