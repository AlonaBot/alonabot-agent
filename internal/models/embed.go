package models

import (
	"context"
	"fmt"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// Embed 用首个连接生成同序向量，用量写入失败时仍返回已生成的向量。
func (m *Model) Embed(ctx context.Context, inputs []string) (llm.EmbedResponse, error) {
	// 1. 向量请求沿用供应商的首个密钥，不参与聊天轮询。
	embedder, ok := m.Provider.strategy.(provider.Embedder)
	if !ok {
		return llm.EmbedResponse{}, errcode.FailedPrecondition.New("configured model does not support embeddings")
	}

	vectors, usage, err := m.embed(ctx, embedder, inputs)
	if err != nil {
		return llm.EmbedResponse{}, m.finishRequest(ctx, "embedding", usage, err)
	}

	// 2. 区分未报告用量与明确报告零个令牌。
	response := llm.EmbedResponse{Vectors: vectors, Model: m.Name}
	if usage != nil {
		response.InputTokens = usage.InputTokens
	}
	return response, m.finishRequest(ctx, "embedding", usage, nil)
}

// embed 让模型测试和插件请求核对同一维度，避免上游忽略参数后写入错误的向量索引。
func (m *Model) embed(ctx context.Context, embedder provider.Embedder, inputs []string) ([][]float32, *provider.Usage, error) {
	vectors, usage, err := embedder.Embed(ctx, m.Model, inputs, m.Dimensions)
	if err == nil && m.Dimensions != 0 {
		for _, vector := range vectors {
			if len(vector) != m.Dimensions {
				return nil, usage, fmt.Errorf("provider returned %d dimensions, expected %d", len(vector), m.Dimensions)
			}
		}
	}
	return vectors, usage, err
}
