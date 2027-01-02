package conversation

import (
	"context"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/service"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
	"gorm.io/gorm"
)

// HistoryStore 供命令估算上下文、读取笔记或持久化重置代次。
type HistoryStore interface {
	History
	MemoryText(agentmemory.ReadContext, *gorm.DB, string) (string, error)
	ResetConversation(context.Context, string, func(context.Context, string, uint64)) error
}

// TaskControl 只允许查询本人任务和取消旧代次轮次。
type TaskControl interface {
	OwnTask(turn.ControlActor) (turn.TaskState, string, int, error)
	ResetRuns(context.Context, string, uint64)
}

// HistoryCommands 在同一历史键上处理手动压缩、重置和用量估算。
type HistoryCommands struct {
	Services *service.Scope
	Memory   HistoryStore
	Tasks    TaskControl
}

// Reset 在调用时复核共享会话权限，持久化新代次后取消旧轮次并清空历史。
func (a HistoryCommands) Reset(c *sdk.CommandContext) error {
	if !turn.ManagesHistory(c) {
		return turn.ErrControlDenied
	}
	key, err := agentmemory.ConversationKey(c)
	if err != nil {
		return err
	}
	return a.Memory.ResetConversation(c, key, a.Tasks.ResetRuns)
}

// TaskStatus 补充本人任务的等待数量与历史估算来源。
type TaskStatus struct {
	turn.TaskState
	Messages         int
	Queued           int
	HistoryEstimated bool
}

// Status 优先返回本人请求快照，首个请求就绪前按目标模型估算历史。
func (a HistoryCommands) Status(c *sdk.CommandContext) (TaskStatus, error) {
	state, key, count, err := a.Tasks.OwnTask(c)
	result := TaskStatus{TaskState: state, Queued: count}
	if err != nil {
		return result, err
	}
	entries, err := a.Memory.ReadConversation(c, key)
	if err != nil {
		return result, err
	}
	for _, entry := range entries {
		if entry.Compression == nil && (entry.Role == provider.RoleUser || entry.Role == provider.RoleAssistant) {
			result.Messages++
		}
	}
	if state.Task.Model != "" {
		return result, nil
	}
	ctx := a.Services.Bind(c)
	var target *models.Model
	if state.Task.RunID == "" {
		target = service.ChatModel(ctx)
	} else {
		target = service.Models(ctx).Model(state.Task.TargetModel)
	}
	if target == nil {
		return result, nil
	}
	result.Task.TargetProvider, result.Task.TargetModel = target.Provider.Name, target.Name
	result.Estimated, result.Level, err = a.estimateHistory(c, key, target, entries)
	result.Window = target.ContextWindow
	result.HistoryEstimated = err == nil
	return result, err
}

// estimateHistory 在首个模型请求就绪前按目标模型估算历史用量，并返回生效的思考等级。
func (a HistoryCommands) estimateHistory(c *sdk.CommandContext, key string, target *models.Model, entries []agentmemory.Entry) (int, string, error) {
	db, err := gormdb.Open(c)
	if err != nil {
		return 0, "", err
	}
	settings, err := a.Memory.Settings(c, key, db)
	if err != nil {
		return 0, "", err
	}
	history, err := a.Services.Compression.NewContext(c, db, key, settings.ResetGeneration, c.Config(), entries, nil)
	if err != nil {
		return 0, "", err
	}
	level := target.ReasoningLevel(settings.ReasoningLevels[target.Name])
	request := history.Build(target, nil, nil, provider.Request{}, target.ContextWindow == 0)
	return a.Services.Compression.Estimate(target, request), level, nil
}
