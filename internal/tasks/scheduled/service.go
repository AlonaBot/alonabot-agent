package scheduled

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
	"gorm.io/gorm"
)

// History 保护目标代次与已确认投递的写回。
type History interface {
	SessionLock(string) *sync.Mutex
	Settings(context.Context, string, *gorm.DB) (memory.Settings, error)
	ReadConversation(context.Context, string) ([]memory.Entry, error)
	AppendImages(context.Context, *gorm.DB, string, uint64, memory.Entry, []memory.Entry, []provider.Image) (bool, error)
	RecordUsedModel(context.Context, *gorm.DB, string, string) error
}

// Service 为定时任务固定目标并按任务键排队。
type Service struct {
	ResolveTelegramTaskSID func(*sdk.TaskContext, string) (string, error)
	CheckSession           func(context.Context, string) error
	NewMessageRound        func(messaging.BackgroundCall, messaging.Target, *sdk.ContinuationContext, map[string]message.MediaSource) (*messaging.Round, error)
	Executor               flow.Executor
	TaskRuns               interface {
		Begin(string)
		End(string)
		UserCancelled(string) bool
	}
	Acquire func(context.Context, string) (func(), error)
	Memory  History
	Models  interface {
		Model(string) *models.Model
		Sanitize(string) string
	}
	Personas interface {
		PersonaPrompt(context.Context, string) (string, error)
	}
	Hooks interface {
		NewHookRun(context.Context, hook.Meta, []hook.TurnInput, bool, *records.Run) (*hooks.Run, error)
	}
	Compression interface {
		Calibrate(*models.Model, provider.Request, *provider.Usage)
	}
	Skills interface {
		Available(interface {
			context.Context
			Config() sdkconfig.Config
		}) []skills.Skill
	}
	ListTools func(tools.DiscoveryContext, string, tasks.Actor, []skills.Skill) (tools.Catalog, error)
	Window    func(context.Context, *gorm.DB, string, uint64, sdkconfig.Config, []memory.Entry, map[uint64]memory.Image) (*compression.Context, error)
}
