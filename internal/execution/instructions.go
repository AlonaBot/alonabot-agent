package execution

import (
	"slices"

	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/tools/builtin"
)

// Injections 按当前目标格式和搜索模式追加基础指引与轻量工具目录。
func Injections(injections []hook.Injection, round *messaging.Round, catalog interface {
	Contains(string) bool
	DeferredDirectory() string
}, search bool) []hook.Injection {
	if !catalog.Contains(builtin.SkillOperation) {
		injections = slices.DeleteFunc(injections, func(i hook.Injection) bool {
			return i.PluginID == config.AgentPluginID && i.Key == config.SkillsInjectionKey
		})
	}
	injections = append(injections, hook.Injection{PluginID: config.AgentPluginID, Scope: hook.Request, Key: "formatting", Text: round.FormattingInstructions(catalog.Contains(builtin.SendOperation))})
	if builtin.NeedsMessageInstructions(catalog) {
		injections = append(injections, hook.Injection{PluginID: config.AgentPluginID, Scope: hook.Request, Key: "message_operations", Text: "Before editing or deleting, verify the full message_ref, chat and account from the incoming message, quote, delivery receipts or a successful chat action’s declared top-level alonabot_message_refs. Look up missing context and ask if the target remains ambiguous. Use only the authorized operation available for this request. Check each result and report partial failures or unknown outcomes. Do not retry uncertain operations. Continue any remaining requested work. If the user requested only an in-place edit and it succeeded, you may finish with an empty final response. Do not send a separate acknowledgment in that case."})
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
