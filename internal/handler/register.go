package handler

import (
	"context"

	"github.com/AlonaBot/AlonaBot/sdk"
	sdkconfig "github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/alonabot-agent/internal/api"
	"github.com/AlonaBot/alonabot-agent/internal/compression"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/conversation"
	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/generation"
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
	"gorm.io/gorm"
)

// Register 装配领域状态、持久化迁移和所有 SDK 生命周期及业务入口。
func Register(p *sdk.Plugin) {
	// 1. 建立领域状态和单向依赖；MCP 目录变化由工具目录拥有者上报。
	p.OnConfigLoad(config.MigrateModels)
	configuration := &config.Configuration{}
	registry := &models.Registry{}
	store := &memory.Store{}
	directory := &skills.Directory{}
	personaStore := &personas.Store{PresetPersona: func(id string) string {
		return p.Config(id).String("default_persona")
	}}
	connections := &mcp.Connections{}
	operations := &tools.Reporter{MCP: connections, Builtins: builtin.Operations}
	connections.Changed = operations.Changed
	operations.Sanitize = func(text string) string {
		text = registry.Sanitize(text)
		for _, peer := range connections.Snapshot() {
			text = peer.Config.Sanitize(text)
		}
		return text
	}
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
	window := func(ctx context.Context, db *gorm.DB, key string, generation uint64, values sdkconfig.Config, history []memory.Entry, images map[uint64]memory.Image) (*compression.Context, error) {
		return compression.NewCompressionContext(coordinator, ctx, db, key, generation, values, history, images)
	}
	listTools := func(c tools.DiscoveryContext, target string, actor tasks.Actor, available []skills.Skill) (tools.Catalog, error) {
		return builtin.ListTools(operations, c, target, actor, available, taskRuns.ForSession(c, actor))
	}
	responses := &conversation.Responses{
		CheckSession:    turn.CheckSession,
		NewMessageRound: inputs.NewMessageRound,
		Models:          registry,
		Memory:          store,
		Personas:        personaStore,
		Skills:          directory,
		Hooks:           dispatcher,
		Compression:     coordinator,
		Window:          window,
		ListTools:       listTools,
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
		Window:                 window,
		ListTools:              listTools,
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
		Load: func(ctx context.Context, parsed config.Configuration) error {
			loaded, err := models.New(ctx, parsed)
			if err != nil {
				return err
			}
			*configuration, *registry = parsed, loaded
			coordinator.Reset()
			return nil
		},
	}
	services.Register(p)

	// 4. 命令、事件、服务和管理页共用同一轮次登记表。
	routes := inputRoutes{ContinueInput: queues.ContinueInput, Converse: chat.Converse}
	registerCommands(p,
		settingsCommands{
			Models: registry, Memory: store, Personas: personaStore, ResetRuns: turns.ResetRuns,
			SetAgent: personas.SetAgent, SetProfile: personas.SetProfile, ProfileError: personas.ProfileError,
		},
		controls{inputRoutes: routes, Control: turns.Control, StopRun: turns.StopRun, BusyPolicy: turns.BusyPolicy},
		queries{OwnTask: turns.OwnTask, Models: registry, Memory: store, Window: window, Estimate: coordinator.Estimate},
		compaction{
			Models: registry, Memory: store, Hooks: dispatcher, Personas: personaStore, Skills: directory,
			Window: window, ListTools: listTools, Estimate: coordinator.Estimate, NewMessageRound: inputs.NewMessageRound,
		},
	)
	registerEvents(p, routes, registry.Model, turns.InWindow, jobs.Scheduled)
	api.RegisterTurns(p, turns, submissions)
	api.RegisterRuns(p, runs, responses)
	api.RegisterModels(p, generator, &modelservice.Service{Configuration: configuration, Models: registry, Media: generator, Share: generation.Share})
	api.RegisterModelHTTP(p, registry)
	p.ConfigOptions(models.ModelsServiceName, registry.Models)
	p.ConfigOptions("personas", personaStore.PersonaOptions)
	api.RegisterPersonaHTTP(p, personaStore)
	api.RegisterMCPHTTP(p, connections)
	api.RegisterSkillHTTP(p, directory)
	api.RegisterTaskHTTP(p, taskRuns)
	api.RegisterMemoryHTTP(p, store, turns.ResetRuns)
}
