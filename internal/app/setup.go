// Package app 为每个 Agent 实例装配领域对象并注册 SDK 入口。
package app

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	sdkconfig "github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/alonabot-agent/internal/api"
	"github.com/AlonaBot/alonabot-agent/internal/compression"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/conversation"
	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
	"github.com/AlonaBot/alonabot-agent/internal/event"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/generation"
	"github.com/AlonaBot/alonabot-agent/internal/handler"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/lifecycle"
	"github.com/AlonaBot/alonabot-agent/internal/mcp"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/migration"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/modelservice"
	"github.com/AlonaBot/alonabot-agent/internal/personas"
	runservice "github.com/AlonaBot/alonabot-agent/internal/run"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tasks/scheduled"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
	"github.com/AlonaBot/alonabot-agent/internal/tools/approval"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

// Setup 在插件启动前调用一次，让命令、事件和服务共享该实例的状态。
func Setup(p *sdk.Plugin) {
	// 1. 建立领域状态和单向依赖；MCP 目录变化由工具目录拥有者上报。
	configuration := &config.Configuration{}
	registry := &models.Registry{}
	store := &memory.Store{}
	directory := &skills.Directory{}
	personaStore := &personas.Store{PresetConfig: func(id string) sdkconfig.Config { return p.Config(id) }}
	connections := &mcp.Connections{}
	operations := &tools.Reporter{MCP: connections, Builtins: builtin.Operations, SanitizeModels: registry.Sanitize}
	connections.Changed = operations.Changed
	coordinator := &compression.Coordinator{Configuration: configuration, Models: registry, Memory: store}
	dispatcher := &hooks.Dispatcher{Models: registry}
	queues := &dispatch.Queues{}
	taskRuns := &tasks.Runs{}
	machine := flow.Machine{}
	inputs := messaging.InputReader{Images: store}
	turns := turn.New(configuration, registry, store, queues, coordinator.Estimate, inputs, builtin.ShellAvailable)
	generator := &generation.Service{Configuration: configuration, Models: registry, Hooks: dispatcher, ReadTokenImage: store.ReadTokenImage}
	policy := &approval.Policy{Models: registry, Caption: generator, Sanitize: operations.Sanitize}

	// 2. 在实例内绑定历史、工具和压缩依赖，调用方只接收各自需要的操作。
	discovery := builtin.Discovery{Reporter: operations, ForSession: taskRuns.ForSession}
	responses := &conversation.Responses{
		CheckSession:    turn.CheckSession,
		NewMessageRound: inputs.NewMessageRound,
		Models:          registry,
		Memory:          store,
		Personas:        personaStore,
		Skills:          directory,
		Hooks:           dispatcher,
		Compression:     coordinator,
		Window:          coordinator.NewContext,
		ListTools:       discovery.ListTools,
		Approval:        policy,
		Media:           generator,
	}
	chat := &conversation.Service{
		Responses: responses,
		Executor:  machine,
		Inputs:    queues,
		Turns:     turns,
	}
	submissions := turn.Submissions{Service: turns, Executor: machine, Rounds: responses}
	jobs := &scheduled.Service{
		ResolveTelegramTaskSID: messaging.ResolveTelegramTaskSID,
		CheckSession:           turn.CheckSession,
		NewMessageRound:        inputs.NewMessageRound,
		Executor:               machine,
		TaskRuns:               taskRuns,
		Acquire:                queues.Acquire,
		Memory:                 store,
		Models:                 registry,
		Personas:               personaStore,
		Skills:                 directory,
		Hooks:                  dispatcher,
		Compression:            coordinator,
		Window:                 coordinator.NewContext,
		ListTools:              discovery.ListTools,
	}
	runs := &runservice.Service{
		Share:          generation.Share,
		Executor:       machine,
		ReadTokenImage: store.ReadTokenImage,
		Sanitize:       registry.Sanitize,
		Generate:       generator,
		Hooks:          dispatcher,
		Operations:     operations,
		Approval:       policy,
	}

	// 3. 注册迁移和生命周期，加载时原位更新共享配置与模型目录。
	migration.Register(p)
	services := lifecycle.Services{
		SweepWorkspace: memory.SweepWorkspace,
		Models:         registry,
		Personas:       personaStore,
		Skills:         directory,
		Connections:    connections,
		Operations:     operations,
		Turns:          submissions,
		Configuration:  configuration,
		ResetEstimates: coordinator.Reset,
	}
	services.Register(p)

	// 4. 各入口共享同一轮次登记表，按命令、定时任务、消息和 API 的顺序注册。
	input := conversation.InteractiveInput{
		ContinueInput:  queues.ContinueInput,
		Converse:       chat.Converse,
		FollowUpTarget: turns.FollowUpTarget,
		FollowUpWindow: turns.FollowUpWindow,
	}
	history := conversation.HistoryCommands{
		Responses:         responses,
		MemoryText:        store.MemoryText,
		Estimate:          coordinator.Estimate,
		OwnTask:           turns.OwnTask,
		ResetConversation: store.ResetConversation,
		ResetRuns:         turns.ResetRuns,
	}
	preferences := conversation.Preferences{Model: registry.Model, Levels: store}
	selections := personas.Selections{Personas: personaStore, Models: registry}
	handler.RegisterCommands(p,
		handler.SettingsCommands{
			SetAgent: personas.SetAgent, SelectProfile: personas.SelectProfile,
			SelectPersona: selections.Persona, SelectModel: selections.ChatModel,
			ThinkingLevel: preferences.ThinkingLevel, ResetTips: preferences.ResetTips,
		},
		handler.ControlCommands{
			Ask:              input.Ask,
			SubmitFollowUp:   input.SubmitFollowUp,
			CommandAvailable: turns.CommandAvailable,
			QueueCount:       turns.QueueCount,
			StopCurrent:      turns.StopCurrent,
			BusyPolicy:       turns.BusyPolicy,
		},
		handler.HistoryCommands{
			Usage:   conversation.Usage,
			Status:  history.Status,
			Reset:   history.Reset,
			Compact: history.Compact,
		},
	)
	jobs.Register(p)
	event.Register(p, input, registry.Model)
	api.Register(p, api.RPC{
		Turns: turns, Submissions: submissions, Runs: runs, History: responses, Generate: generator,
		Models: &modelservice.Service{Configuration: configuration, Models: registry, Media: generator, Share: generation.Share},
	}, api.Administration{
		Models:      registry,
		Personas:    personaStore,
		Connections: connections,
		Skills:      directory,
		Tasks:       taskRuns,
		Memory:      store,
		ResetRuns:   turns.ResetRuns,
	})
}
