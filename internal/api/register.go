package api

import (
	"context"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/options"
	"github.com/AlonaBot/alonabot-agent/internal/models"
)

// RPC 限定插件与 Core 服务可调用的操作。
type RPC struct {
	Turns       Turns
	Submissions TurnSubmissions
	Runs        Runs
	History     ContextReader
	Generate    Generation
	Models      ModelServices
}

// Administration 仅提供管理页及对应配置选项需要的能力。
type Administration struct {
	Models interface {
		modelAdministration
		ProviderOptions(context.Context, options.Query) (options.Page, error)
		Models(context.Context, options.Query) (options.Page, error)
	}
	Personas interface {
		personaAdministration
		PersonaOptions(context.Context, options.Query) (options.Page, error)
	}
	Connections mcpAdministration
	Skills      skillAdministration
	Tasks       taskAdministration
	Memory      memoryAdministration
	ResetRuns   func(context.Context, string, uint64)
}

// Register 按服务、模型与人格选项、管理页的顺序登记当前实例的 API。
func Register(p *sdk.Plugin, services RPC, pages Administration) {
	RegisterTurns(p, services.Turns, services.Submissions)
	RegisterRuns(p, services.Runs, services.History)
	RegisterModels(p, services.Generate, services.Models)
	RegisterModelHTTP(p, pages.Models)
	p.ConfigOptions(models.ProvidersServiceName, pages.Models.ProviderOptions)
	p.ConfigOptions(models.ModelsServiceName, pages.Models.Models)
	const personaOptions = "personas"
	p.ConfigOptions(personaOptions, pages.Personas.PersonaOptions)
	RegisterPersonaHTTP(p, pages.Personas)
	RegisterMCPHTTP(p, pages.Connections)
	RegisterSkillHTTP(p, pages.Skills)
	RegisterTaskHTTP(p, pages.Tasks)
	RegisterMemoryHTTP(p, pages.Memory, pages.ResetRuns)
}
