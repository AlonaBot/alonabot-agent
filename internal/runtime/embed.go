package runtime

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
)

// Embed 校验调用方与向量模型后批量生成同序向量，用量失败时同时保留已生成结果。
func (a *Engine) Embed(c *sdk.RPCContext, request llm.EmbedRequest) (llm.EmbedResponse, error) {
	// 1. 在 Provider 请求前完成调用方、输入与模型来源校验。
	if err := a.generation().AllowModelService(c); err != nil {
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
	selected := a.Models.Model(name)
	if selected == nil || selected.ModelType != agentconfig.ModelEmbedding {
		return llm.EmbedResponse{}, code.New("unknown embedding model")
	}

	// 2. 由实际模型生成向量并记录用量。
	return selected.Embed(c, request.Inputs)
}
