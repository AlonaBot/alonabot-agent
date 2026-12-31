package scheduled

import (
	"context"
	"sync"

	"github.com/AlonaBot/AlonaBot/sdk"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/service"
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

// Runs 登记本次触发并区分用户取消与实例中断。
type Runs interface {
	Begin(string)
	End(string)
	UserCancelled(string) bool
}

// Queue 按任务历史键分配执行槽。
type Queue interface {
	Acquire(context.Context, string) (func(), error)
}

// Service 为定时任务固定目标并按任务键排队。
type Service struct {
	Services               *service.Scope
	Executor               flow.Executor
	TaskRuns               Runs
	Queue                  Queue
	Memory                 History
	ResolveTelegramTaskSID func(*sdk.TaskContext, string) (string, error)
	CheckSession           func(context.Context, string) error
}
