package runtime

import (
	"fmt"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// Embed 校验调用方与向量模型后批量生成同序向量，用量失败时同时保留已生成结果。
func (a *Engine) Embed(c *sdk.RPCContext, request llm.EmbedRequest) (llm.EmbedResponse, error) {
	// 1. 在 Provider 请求前完成调用方、输入与模型来源校验。
	if err := a.allowModelService(c); err != nil {
		return llm.EmbedResponse{}, err
	}
	if len(request.Inputs) == 0 {
		return llm.EmbedResponse{}, errcode.InvalidArgument.New("inputs must not be empty")
	}
	for _, text := range request.Inputs {
		if text == "" {
			return llm.EmbedResponse{}, errcode.InvalidArgument.New("input text must not be empty")
		}
	}

	name := request.Model
	code := errcode.InvalidArgument
	if name == "" {
		name = a.Configuration.EmbeddingModel
		code = errcode.FailedPrecondition
		if name == "" {
			return llm.EmbedResponse{}, code.New("embedding model is not configured")
		}
	}
	selected := a.Configuration.Model(name)
	if selected == nil || selected.ModelType != agentconfig.ModelEmbedding {
		return llm.EmbedResponse{}, code.New("unknown embedding model")
	}

	embedder, ok := selected.Provider.Strategy.(provider.Embedder)
	if !ok {
		return llm.EmbedResponse{}, errcode.FailedPrecondition.New("configured model does not support embeddings")
	}

	// 2. 一次调用为全部输入生成向量。Provider 返回用量时，InputTokens 如实填入响应（0 也保留）并写入用量记录；
	// 没有用量时 InputTokens 为 nil，不写记录。
	vectors, usage, err := embedder.Embed(c, selected.Model, request.Inputs)
	if err != nil {
		return llm.EmbedResponse{}, fmt.Errorf("%w: %w", errcode.Unavailable.New("provider embedding failed"), err)
	}

	response := llm.EmbedResponse{Vectors: vectors, Model: selected.Name}

	if usage != nil {
		response.InputTokens = &usage.InputTokens
		db, err := gormdb.Open(c)
		if err != nil {
			return response, fmt.Errorf("%w: %w", agentconfig.ErrModelUsage, err)
		}
		if err := agentconfig.RecordUsage(c, db, selected.Name, time.Now(), usage); err != nil {
			return response, fmt.Errorf("%w: %w", agentconfig.ErrModelUsage, err)
		}
	}

	return response, nil
}
