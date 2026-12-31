package app

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	sdkconfig "github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/alonabot-agent/internal/compression"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/conversation"
	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/generation"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/mcp"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/modelservice"
	"github.com/AlonaBot/alonabot-agent/internal/personas"
	"github.com/AlonaBot/alonabot-agent/internal/service"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
	"github.com/AlonaBot/alonabot-agent/internal/tools/approval"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

func newPersonas(p *sdk.Plugin) *personas.Store {
	return &personas.Store{PresetConfig: func(id string) sdkconfig.Config { return p.Config(id) }}
}

// newReporter 先建立上报方向的依赖，再绑定反向通知。启动前不会触发目录变更。
func newReporter(connections *mcp.Connections, catalog service.Catalog) *tools.Reporter {
	reporter := &tools.Reporter{MCP: connections, Builtins: builtin.Operations(), SanitizeModels: catalog.Sanitize}
	connections.Changed = reporter.Changed
	return reporter
}

func newDiscovery(reporter *tools.Reporter, runs *tasks.Runs) builtin.Discovery {
	return builtin.Discovery{Reporter: reporter, ForSession: runs.ForSession}
}

func newInputs(store *memory.Store) messaging.InputReader {
	return messaging.InputReader{Images: store}
}

func newTurns(configuration *config.Configuration, registry *models.Registry, store *memory.Store, queues *dispatch.Queues, coordinator *compression.Coordinator, inputs messaging.InputReader) *turn.Service {
	return turn.New(configuration, registry, store, queues, coordinator.Estimate, inputs, builtin.ShellAvailable)
}

func newGeneration(configuration *config.Configuration, registry *models.Registry, dispatcher *hooks.Dispatcher, images messaging.TokenImages) *generation.Service {
	return &generation.Service{Configuration: configuration, Models: registry, Hooks: dispatcher, Images: images}
}

func newApproval(registry *models.Registry, generator *generation.Service, reporter *tools.Reporter) *approval.Policy {
	return &approval.Policy{Models: registry, Caption: generator, Sanitize: reporter.Sanitize}
}

func newSubmissions(turns *turn.Service, executor flow.Executor, responses *conversation.Responses) turn.Submissions {
	return turn.Submissions{Service: turns, Executor: executor, Rounds: responses}
}

// modelSanitizer 只清理模型凭据，工具输出另由 Reporter 清理 MCP 凭据。
func modelSanitizer(catalog service.Catalog) func(string) string { return catalog.Sanitize }

func newModelService(configuration *config.Configuration, registry *models.Registry, generator *generation.Service) *modelservice.Service {
	return &modelservice.Service{Configuration: configuration, Models: registry, Media: generator, Share: generation.Share}
}
