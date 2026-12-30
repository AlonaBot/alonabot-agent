package conversation

import (
	"context"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/turn"
	"gorm.io/gorm"
)

// HistoryCommands 在同一历史键上处理手动压缩、重置和用量估算。
type HistoryCommands struct {
	*Responses
	MemoryText        func(agentmemory.ReadContext, *gorm.DB, string) (string, error)
	Estimate          func(*models.Model, provider.Request) int
	OwnTask           func(turn.ControlActor) (turn.TaskState, string, int, error)
	ResetConversation func(context.Context, string, func(context.Context, string, uint64)) error
	ResetRuns         func(context.Context, string, uint64)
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
	return a.ResetConversation(c, key, a.ResetRuns)
}

// TaskStatus 补充本人任务的等待数量与历史估算来源。
type TaskStatus struct {
	turn.TaskState
	Queued           int
	HistoryEstimated bool
}

// Status 优先返回本人请求快照，首个请求就绪前按目标模型估算历史。
func (a HistoryCommands) Status(c *sdk.CommandContext) (TaskStatus, error) {
	state, key, count, err := a.OwnTask(c)
	result := TaskStatus{TaskState: state, Queued: count}
	if err != nil || state.Task.RunID == "" || state.Task.Model != "" {
		return result, err
	}
	target := a.Models.Model(state.Task.TargetModel)
	if target == nil {
		return result, nil
	}
	result.Estimated, result.Level, err = a.estimateHistory(c, key, target)
	result.Window = target.ContextWindow
	result.HistoryEstimated = err == nil
	return result, err
}

// estimateHistory 在首个模型请求就绪前按目标模型估算历史用量，并返回生效的思考等级。
func (a HistoryCommands) estimateHistory(c *sdk.CommandContext, key string, target *models.Model) (int, string, error) {
	db, err := gormdb.Open(c)
	if err != nil {
		return 0, "", err
	}
	settings, err := a.Memory.Settings(c, key, db)
	if err != nil {
		return 0, "", err
	}
	entries, err := a.Memory.ReadConversation(c, key)
	if err != nil {
		return 0, "", err
	}
	history, err := a.Window(c, db, key, settings.ResetGeneration, c.Config(), entries, nil)
	if err != nil {
		return 0, "", err
	}
	level := target.ReasoningLevel(settings.ReasoningLevels[target.Name])
	request := history.Build(target, nil, nil, provider.Request{}, target.ContextWindow == 0)
	return a.Estimate(target, request), level, nil
}
