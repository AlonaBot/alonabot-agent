package modelservice

import (
	"context"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/decide"
	embedapi "github.com/AlonaBot/AlonaBot/sdk/ai/embed"
	"github.com/AlonaBot/AlonaBot/sdk/ai/llm"
	"github.com/AlonaBot/AlonaBot/sdk/ai/rerank"
	"github.com/AlonaBot/AlonaBot/sdk/ai/speech"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// Service 选择通过准入检查的非生成模型，决策输入复用生成服务的媒体授权。
type Service struct {
	Configuration *config.Configuration
	Share         func(*sdk.RPCContext, provider.InlineAttachment) (ai.Part, error)
	Models        interface {
		Model(string) *models.Model
		Embed(context.Context, *models.Model, []string) (embedapi.Response, error)
		Transcribe(context.Context, *models.Model, []byte, ai.MediaPart) (speech.TranscribeResponse, error)
		Synthesize(context.Context, *models.Model, string, string) ([]byte, string, ai.Usage, error)
		Rerank(context.Context, *models.Model, string, []string) (rerank.Response, error)
		Decide(context.Context, *models.Model, provider.Message, map[string]decide.Question) (decide.Response, error)
	}
	Media interface {
		AttachMedia(context.Context, *sdk.RPCContext, *models.Model, []provider.Message, []llm.Message) error
	}
}
