package run

import (
	"context"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/service"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// Generator 按调用方权限准备请求与媒体。
type Generator interface {
	Prepare(*sdk.RPCContext, llm.Request) (*models.Model, provider.Request, error)
	AttachMedia(context.Context, *sdk.RPCContext, *models.Model, []provider.Message, []llm.Message) error
}

// Operations 只列出独立执行可见的 Core 工具。
type Operations interface {
	RunCatalog(*sdk.RPCContext) (tools.Catalog, error)
}

// Service 只使用调用方授权的输入和 Core 工具，不持有会话存储。
type Service struct {
	Share      func(*sdk.RPCContext, provider.InlineAttachment) (ai.Part, error)
	Images     messaging.TokenImages
	Executor   flow.Executor
	Sanitize   func(string) string
	Generate   Generator
	Hooks      service.Hooks
	Operations Operations
	Approval   service.Approval
}
