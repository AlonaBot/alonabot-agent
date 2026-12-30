package conversation

import (
	"context"
	"sync"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent/hook"
	sdkconfig "github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	"github.com/AlonaBot/alonabot-agent/internal/compression"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/messaging"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
	"github.com/AlonaBot/alonabot-agent/internal/tasks"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
	"gorm.io/gorm"
)

// Service 接纳交互输入并用该实例的执行器处理会话。
type Service struct {
	*Responses
	Executor flow.Executor
	Inputs   interface {
		AcquireInput(context.Context, string, string) (func(), error)
	}
	Turns interface {
		Admit(*sdk.ContinuationContext, *gorm.DB, turn.Incoming, context.CancelFunc) (*turn.Admission, error)
		Start(*turn.Run)
	}
}

// Responses 为交互与插件轮次准备同一套模型请求、历史视图和工具范围。
type Responses struct {
	CheckSession    func(context.Context, string) error
	NewMessageRound func(messaging.BackgroundCall, messaging.Target, *sdk.ContinuationContext, map[string]message.MediaSource) (*messaging.Round, error)
	Models          interface {
		Model(string) *models.Model
		Sanitize(string) string
	}
	Memory interface {
		SessionLock(string) *sync.Mutex
		Settings(context.Context, string, *gorm.DB) (memory.Settings, error)
		ReadConversation(context.Context, string) ([]memory.Entry, error)
		ConversationMemory(memory.ReadContext, *gorm.DB, string, bool) ([]memory.Entry, string, string, error)
		StoredImages(context.Context, *gorm.DB, string, uint64) (map[uint64]memory.Image, error)
		RecordUsedModel(context.Context, *gorm.DB, string, string) error
	}
	Personas interface {
		PersonaPrompt(context.Context, string) (string, error)
	}
	Skills interface {
		Available(interface {
			context.Context
			Config() sdkconfig.Config
		}) []skills.Skill
	}
	Hooks interface {
		NewHookRun(context.Context, hook.Meta, []hook.TurnInput, bool, *records.Run) (*hooks.Run, error)
	}
	Window      func(context.Context, *gorm.DB, string, uint64, sdkconfig.Config, []memory.Entry, map[uint64]memory.Image) (*compression.Context, error)
	Compression interface {
		Calibrate(*models.Model, provider.Request, *provider.Usage)
	}
	ListTools func(tools.DiscoveryContext, string, tasks.Actor, []skills.Skill) (tools.Catalog, error)
	Approval  interface {
		Review(sdkconfig.Config, string, string, func(context.Context) (provider.Message, error)) tools.Review
	}
	Media interface {
		ImageRestorer(context.Context, *models.Model, string, []provider.Image, []string) func(*models.Model, *provider.Message) *string
	}
}
