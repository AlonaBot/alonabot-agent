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
	if catalog.HasTool("EditMessage") || catalog.HasTool("DeleteMessage") {
		injections = append(injections, hook.Injection{PluginID: config.AgentPluginID, Scope: hook.Request, Key: "message_operations", Text: "Before editing or deleting, verify the full message_ref, chat and account from the incoming message, quote, delivery receipts or a successful chat action’s declared top-level alonabot_message_refs. Look up missing context and ask if the target remains ambiguous. Use EditMessage or DeleteMessage only when available and authorized. Check each result and report partial failures or unknown outcomes. Do not retry uncertain operations. Continue any remaining requested work. If the user requested only an in-place edit and it succeeded, you may finish with an empty final response. Do not send a separate acknowledgment in that case."})
	}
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
