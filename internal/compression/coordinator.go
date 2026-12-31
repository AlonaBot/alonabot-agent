package compression

import (
	"context"
	"sync"

	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"gorm.io/gorm"
)

// PolicySource 按会话配置解析压缩策略。
type PolicySource interface {
	Compression(config.Config) (agentconfig.CompressionPolicy, error)
}

// SummaryModels 提供摘要模型选择、请求重试与错误脱敏。
type SummaryModels interface {
	Model(string) *models.Model
	RetryStream(context.Context, *models.Model, bool, []llm.Message, map[string]string, func(*models.Model, provider.Request) (provider.Request, error)) models.ConversationStream
	Sanitize(string) string
}

// CheckpointStore 在会话锁内核对代次和覆盖范围，追加检查点并清理图片。
type CheckpointStore interface {
	PublishCheckpoint(context.Context, *gorm.DB, string, uint64, agentmemory.Checkpoint, string, map[uint64]agentmemory.Image) (bool, error)
}

// Coordinator 拥有每个模型的 EMA 校准状态，借用配置和会话存储完成预算管理。
type Coordinator struct {
	Configuration  PolicySource
	Models         SummaryModels
	Memory         CheckpointStore
	tokenEstimates sync.Map
}
