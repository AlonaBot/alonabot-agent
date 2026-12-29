package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/ai/decide"
	embedapi "github.com/AlonaBot/AlonaBot/sdk/ai/embed"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/ai/rerank"
	"github.com/AlonaBot/AlonaBot/sdk/ai/speech"
	"github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/permission/caller"
	"github.com/AlonaBot/AlonaBot/sdk/permission/request"
	"github.com/AlonaBot/alonabot-agent/internal/compression"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/mcp"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/pages"
	"github.com/AlonaBot/alonabot-agent/internal/personas"
	"github.com/AlonaBot/alonabot-agent/internal/runtime"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/turn"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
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
	engine := &runtime.Engine{Configuration: configuration, Models: registry, Memory: store, Skills: directory, Personas: personaStore, Hooks: dispatcher, Compression: coordinator, Operations: operations}
	router := &pages.Router{ResetRuns: engine.Turns.ResetRuns, TaskRuns: &engine.TaskRuns, Memory: store, Skills: directory, Personas: personaStore, MCP: connections}

	// 2. 保留已发布迁移编号与数据库表名。
	gormdb.Migrations(p, []gormdb.Migration{
		{ID: 1, Up: func(ctx context.Context, tx *gorm.DB) error {
			return tx.WithContext(ctx).AutoMigrate(&memory.Settings{}, &memory.Image{}, &personas.Persona{})
		}},
		{ID: 2, Up: func(ctx context.Context, tx *gorm.DB) error {
			return tx.WithContext(ctx).AutoMigrate(&memory.MemoryRecord{})
		}},
		{ID: 3, Up: func(ctx context.Context, tx *gorm.DB) error {
			return tx.WithContext(ctx).AutoMigrate(&mcp.ManagedMCPServer{})
		}},
		{ID: 4, Up: func(ctx context.Context, tx *gorm.DB) error {
			return tx.WithContext(ctx).AutoMigrate(&models.ModelCapability{})
		}},
		{ID: 5, Up: func(ctx context.Context, tx *gorm.DB) error {
			return tx.WithContext(ctx).AutoMigrate(&memory.Settings{})
		}},
		// 6 在已有 chat_settings 表上补加最近使用的模型列，旧行取空字符串。
		{ID: 6, Up: func(ctx context.Context, tx *gorm.DB) error {
			return tx.WithContext(ctx).AutoMigrate(&memory.Settings{})
		}},
		// 7 为已完成迁移 6 的会话补加按模型保存的思考等级。
		{ID: 7, Up: func(ctx context.Context, tx *gorm.DB) error {
			return tx.WithContext(ctx).AutoMigrate(&memory.Settings{})
		}},
		{ID: 8, Up: func(ctx context.Context, tx *gorm.DB) error {
			if err := tx.WithContext(ctx).AutoMigrate(&memory.BusyPreference{}, &memory.MemoryRecord{}, &turn.Interruption{}); err != nil {
				return err
			}
			if err := tx.WithContext(ctx).Exec("DROP TABLE IF EXISTS model_usage").Error; err != nil {
				return err
			}
			return tx.WithContext(ctx).Exec("DROP TABLE IF EXISTS conversation_record").Error
		}},
	})
	p.OnStart(func(ctx context.Context) error {
		parsed, err := config.ReadConfiguration(p.Config())
		if err != nil {
			return err
		}
		loaded, err := models.New(ctx, parsed)
		if err != nil {
			return err
		}
		*configuration, *registry = parsed, loaded
		coordinator.Reset()
		personaStore.SetBasePersona(p.Config().String("default_persona"))
		if name := personaStore.GetBasePersona(); name != "" {
			if _, err := personaStore.PersonaPrompt(ctx, name); err != nil {
				return fmt.Errorf("default_persona: %w", err)
			}
		}
		directory.Start(p.Config().Dict(skills.EnabledConfigKey))
		connections.Reset(configuration.MCPServers)
		operations.Reset()
		return nil
	})
	stopSweep := func() {}
	p.OnActivated(func(ctx context.Context) {
		var sweep context.Context
		sweep, stopSweep = context.WithCancel(context.Background())
		go memory.SweepWorkspace(sweep, component.DataDir(ctx))
		registry.Activate(ctx)
		engine.Turns.Recover(ctx)
		operations.PublishOperations(ctx)
	})
	p.OnStop(func(ctx context.Context) error {
		stopSweep()
		registry.Stop()
		return errors.Join(engine.Turns.Stop(ctx), connections.CloseMCP(ctx))
	})

	// 3. 登记交互与后台入口，全部复用相同领域对象。
	engine.RegisterCommands(p)
	engine.RegisterConversation(p)
	engine.RegisterTurns(p)
	p.HTTP(http.MethodPost, "/models/discover").Permission(request.WebUI).Handle(http.HandlerFunc(registry.DiscoverModels))
	p.HTTP(http.MethodGet, "/models/capabilities").Permission(request.WebUI).Handle(http.HandlerFunc(registry.Capabilities))
	p.HTTP(http.MethodPost, "/models/capabilities/sync").Permission(request.WebUI).Handle(http.HandlerFunc(registry.SyncCapabilities))
	p.HTTP(http.MethodGet, "/models/catalog/search").Permission(request.WebUI).Handle(http.HandlerFunc(registry.SearchCatalog))
	p.HTTP(http.MethodPost, "/models/test").Permission(request.WebUI).Handle(http.HandlerFunc(registry.TestModel))
	p.HTTP(http.MethodPost, "/providers/keys/test").Permission(request.WebUI).Handle(http.HandlerFunc(registry.TestProviderKeys))
	p.OnTask(tasks.AgentTask).Handle(engine.Scheduled)
	// 记忆系统完善中，暂时移除记忆工具声明，保留底层实现以便后续恢复。
	// builtin.RegisterMemory(p)
	p.RPC(agent.RunService).Permission(caller.Any).Reentrant().Handle(engine.Run)
	p.RPCStream(agent.RunStreamService).Permission(caller.Any).Reentrant().Handle(engine.RunStream)
	p.RPC(agent.ContextService).Permission(caller.Any).Reentrant().Handle(engine.Context)
	p.RPC(llm.GenerateService).Permission(caller.Any).Reentrant().Handle(engine.Generate)
	p.RPCStream(llm.GenerateStreamService).Permission(caller.Any).Reentrant().Handle(engine.GenerateStream)
	p.RPC(embedapi.Service).Permission(caller.Any).Reentrant().Handle(engine.Embed)
	p.RPC(speech.TranscribeService).Permission(caller.Any).Reentrant().Handle(engine.Transcribe)
	p.RPC(speech.SynthesizeService).Permission(caller.Any).Reentrant().Handle(engine.Synthesize)
	p.RPC(rerank.Service).Permission(caller.Any).Reentrant().Handle(engine.Rerank)
	p.RPC(decide.Service).Permission(caller.Any).Reentrant().Handle(engine.Decide)
	p.ConfigOptions(models.ModelsServiceName, registry.Models)
	p.ConfigOptions("personas", personaStore.PersonaOptions)
	router.RegisterPages(p)
}
