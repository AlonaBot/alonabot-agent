package models

import (
	"context"
	"fmt"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// Embed 用首个密钥一次提交全部输入，用量写入失败时仍返回已生成的向量。
func (m *Model) Embed(ctx context.Context, inputs []string) (llm.EmbedResponse, error) {
	// 1. 向量请求沿用供应商的首个密钥，不参与聊天轮询。
	embedder, ok := m.Provider.strategy.(provider.Embedder)
	if !ok {
		return llm.EmbedResponse{}, errcode.FailedPrecondition.New("configured model does not support embeddings")
	}

	vectors, usage, err := embedder.Embed(ctx, m.Model, inputs)
	if err != nil {
		return llm.EmbedResponse{}, fmt.Errorf("%w: %w", errcode.Unavailable.New("provider embedding failed"), err)
	}

	// 2. 区分未报告用量与明确报告零个令牌。
	response := llm.EmbedResponse{Vectors: vectors, Model: m.Name}

	if usage != nil {
		response.InputTokens = usage.InputTokens
		db, err := gormdb.Open(ctx)
		if err != nil {
			return response, fmt.Errorf("%w: %w", ErrModelUsage, err)
		}
		if err := RecordUsage(ctx, db, m.Name, time.Now(), usage); err != nil {
			return response, fmt.Errorf("%w: %w", ErrModelUsage, err)
		}
	}

	return response, nil
}
