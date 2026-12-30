package provider

import (
	"context"

	"github.com/AlonaBot/AlonaBot/sdk/ai/decide"
	"github.com/AlonaBot/AlonaBot/sdk/ai/rerank"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
)

// Connection 保存各协议共用的连接设置与当前密钥。
type Connection = transport.Settings

// ListedModel 是模型发现返回的标识和可选能力。
type ListedModel = transport.ListedModel

// Capabilities 保存上游或目录声明的模型能力。
type Capabilities = transport.Capabilities

// Provider 流式调用指定模型并发现当前连接可用的模型。
type Provider interface {
	Stream(ctx context.Context, request Request, emit func(Event) error) (Result, error)
	ListModels(ctx context.Context) (models []ListedModel, notice string, err error)
}

// Transcriber 将音频提交给指定模型进行转写，返回正文和可选用量。
type Transcriber interface {
	Transcribe(ctx context.Context, model string, audio []byte, mediaType, filename string) (string, *Usage, error)
}

// Synthesizer 用指定模型合成语音并返回音频、媒体类型和可选用量。
type Synthesizer interface {
	Synthesize(ctx context.Context, model, text, voice string) ([]byte, string, *Usage, error)
}

// Embedder 返回与输入同序的向量及可选用量。
type Embedder interface {
	Embed(ctx context.Context, model string, texts []string, dimensions int) ([][]float32, *Usage, error)
}

// Reranker 返回指定模型按相关性排序的输入序号与分数，以及可选用量。
type Reranker interface {
	Rerank(ctx context.Context, model, query string, texts []string) ([]rerank.RankedDocument, *Usage, error)
}

// Decider 按问题名返回同一段输入的答案与可选用量。
type Decider interface {
	Decide(ctx context.Context, model string, input Message, questions map[string]decide.Question) (map[string]decide.Answer, *Usage, error)
}
