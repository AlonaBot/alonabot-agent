package models

import (
	"context"
	"fmt"

	embedapi "github.com/AlonaBot/AlonaBot/sdk/ai/embed"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// Embed 用首个连接生成同序向量。
func (s *Registry) Embed(ctx context.Context, m *Model, inputs []string) (embedapi.Response, error) {
	// 1. 向量请求沿用供应商的首个密钥，不参与聊天轮询。
	embedder, ok := m.Provider.strategy.(provider.Embedder)
	if !ok {
		return embedapi.Response{}, errcode.FailedPrecondition.New("configured model does not support embeddings")
	}

	call := m.startRequest(m, 0, "")
	vectors, usage, err := m.embed(call.wire.Context(ctx), embedder, inputs)
	s.finishRequest(ctx, &call, usage, err, "", "")
	if err != nil {
		return embedapi.Response{}, serviceError("embedding", err)
	}

	// 2. 区分未报告用量与明确报告零个令牌。
	response := embedapi.Response{Vectors: vectors, Model: m.Name}
	if usage != nil {
		response.InputTokens = usage.InputTokens
	}
	return response, nil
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
