package app

import (
	"github.com/AlonaBot/alonabot-agent/internal/api"
	"github.com/AlonaBot/alonabot-agent/internal/compression"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/conversation"
	"github.com/AlonaBot/alonabot-agent/internal/handler"
	"github.com/AlonaBot/alonabot-agent/internal/lifecycle"
	"github.com/AlonaBot/alonabot-agent/internal/mcp"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/personas"
	"github.com/AlonaBot/alonabot-agent/internal/service"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
)

func newLifecycle(configuration *config.Configuration, registry *models.Registry, personaStore *personas.Store, directory *skills.Directory, connections *mcp.Connections, operations *tools.Reporter, submissions turn.Submissions, coordinator *compression.Coordinator) lifecycle.Services {
	return lifecycle.Services{
		SweepWorkspace: memory.SweepWorkspace, Configuration: configuration, ResetEstimates: coordinator.Reset,
		Models: registry, Personas: personaStore, Skills: directory, Connections: connections, Operations: operations, Turns: submissions,
	}
}

func newSettings(scope *service.Scope, registry *models.Registry, store *memory.Store, personaStore *personas.Store) handler.SettingsCommands {
	return handler.SettingsCommands{
		SetAgent: personas.SetAgent, SelectProfile: personas.SelectProfile,
		Selections:  personas.Selections{Personas: personaStore, Models: registry},
		Preferences: conversation.Preferences{Services: scope, Levels: store},
	}
}

func newAdministration(registry *models.Registry, personaStore *personas.Store, connections *mcp.Connections, directory *skills.Directory, taskRuns *tasks.Runs, store *memory.Store, turns *turn.Service) api.Administration {
	return api.Administration{Models: registry, Personas: personaStore, Connections: connections, Skills: directory, Tasks: taskRuns, Memory: store, ResetRuns: turns.ResetRuns}
}
