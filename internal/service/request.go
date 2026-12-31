package service

import (
	agentapi "github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	sdkconfig "github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/alonabot-agent/internal/compression"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// ChatRequest 建立钩子执行前的文本请求，交互和插件轮次再附上各自的媒体。
func ChatRequest(selected *models.Model, prompt, text string) agentapi.RunRequest {
	return agentapi.RunRequest{Input: llm.Request{
		System: prompt, Fallback: true, Messages: []llm.Message{llm.User(text)},
		Model: selected.Name, MaxOutputTokens: selected.MaxOutputTokens,
	}}
}

// RestoreCapabilities 按本次投递的身份和实际保留的历史恢复工具与格式。压缩后重新筛选工具。
func RestoreCapabilities(values sdkconfig.Config, window *compression.Context, selected *models.Model, scope memory.CapabilityScope, catalog *tools.Catalog, round *messaging.Round) {
	knownTools, knownFormats := memory.RetainedCapabilities(window.RetainedHistory(selected), scope)
	if values.Bool(config.ToolSearchKey) {
		catalog.RestoreTools(knownTools)
		window.RetainTools = func(history []memory.Entry, definitions []provider.Tool, working []provider.Message) ([]provider.Tool, []string, string) {
			retained, _ := memory.RetainedCapabilities(history, scope)
			return catalog.RequestTools(retained, definitions, working)
		}
	}
	round.RestoreFormats(knownFormats)
}
