package runtime

import (
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

// runtimeInjections 按当前目标格式和搜索模式追加基础指引与轻量工具目录。
func runtimeInjections(injections []hook.Injection, round *messaging.Round, catalog *tools.Catalog, search bool) []hook.Injection {
	injections = append(injections, hook.Injection{PluginID: config.AgentPluginID, Scope: hook.Request, Key: "formatting", Text: round.FormattingInstructions()})
	if definitions := round.RetainedFormatInstructions(); definitions != "" && catalog.Contains(builtin.MessageFormatOperation) {
		injections = append(injections, hook.Injection{PluginID: config.AgentPluginID, Scope: hook.Request, Position: hook.Turn, Key: "known_formats", Text: definitions})
	}
	if search {
		if directory := catalog.DeferredDirectory(); directory != "" {
			injections = append(injections, hook.Injection{PluginID: config.AgentPluginID, Scope: hook.Request, Key: "deferred_tools", Text: directory})
		}
	}
	return injections
}
