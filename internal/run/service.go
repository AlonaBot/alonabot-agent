package run

import (
	"context"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	sdkconfig "github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// Service 只使用调用方授权的输入和 Core 工具，不持有会话存储。
type Service struct {
	Share          func(*sdk.RPCContext, provider.InlineAttachment) (ai.Part, error)
	ReadTokenImage func(context.Context, message.MediaSource, string) (provider.Image, error)
	Executor       flow.Executor
	Sanitize       func(string) string
	Generate       interface {
		Prepare(*sdk.RPCContext, llm.Request) (*models.Model, provider.Request, error)
		AttachMedia(context.Context, *sdk.RPCContext, *models.Model, []provider.Message, []llm.Message) error
	}
	Hooks interface {
		NewHookRun(context.Context, hook.Meta, []hook.TurnInput, bool, *records.Run) (*hooks.Run, error)
	}
	Operations interface {
		RunCatalog(*sdk.RPCContext) (tools.Catalog, error)
	}
	Approval interface {
		Review(sdkconfig.Config, string, string, func(context.Context) (provider.Message, error)) tools.Review
	}
}
