package conversation

import (
	"context"
	"sync"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/alonabot-agent/internal/dispatch"
	flow "github.com/AlonaBot/alonabot-agent/internal/execution"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/service"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
	"gorm.io/gorm"
)

// Inputs 在按钮延续中按发起人取得接纳槽，其他输入在原调用内预留。
type Inputs interface {
	AcquireInput(context.Context, string, string) (func(), error)
	ContinueInput(dispatch.InputHandler, func(*sdk.ContinuationContext, *dispatch.Position) error) error
}

// Turns 在原调用内选择追补目标，在延续内复核并接纳输入。
type Turns interface {
	Admit(*sdk.ContinuationContext, *gorm.DB, turn.Incoming, context.CancelFunc) (*turn.Admission, error)
	Start(*turn.Run)
	FollowUpTarget(*sdk.CommandContext, string) (*turn.Run, error)
	FollowUpWindow(*sdk.MessageContext) (*turn.Run, error)
}

// History 在同一会话锁内读取对话和图片，定时任务使用独立的历史接口。
type History interface {
	SessionLock(string) *sync.Mutex
	Settings(context.Context, string, *gorm.DB) (memory.Settings, error)
	ReadConversation(context.Context, string) ([]memory.Entry, error)
	StoredImages(context.Context, *gorm.DB, string, uint64) (map[uint64]memory.Image, error)
}

// ConversationMemory 只对会话轮次开放记忆与发起人档案。
type ConversationMemory interface {
	History
	ConversationMemory(memory.ReadContext, *gorm.DB, string, bool) ([]memory.Entry, string, string, error)
	RecordUsedModel(context.Context, *gorm.DB, string, string) error
}

// Media 按候选模型能力恢复图片或转述。
type Media interface {
	ImageRestorer(context.Context, *models.Model, string, []provider.Image, []string) func(*models.Model, *provider.Message) *string
}

// Service 接纳消息和按钮输入，并与插件轮次共享响应准备。
type Service struct {
	*Responses
	Executor flow.Executor
	Inputs   Inputs
	Turns    Turns
}

// Responses 处理需要会话历史的交互请求、插件轮次和只读查询。
type Responses struct {
	Services     *service.Scope
	Memory       ConversationMemory
	Approval     service.Approval
	Media        Media
	CheckSession func(context.Context, string) error
}
