package runtime

import (
	"slices"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	embedapi "github.com/AlonaBot/AlonaBot/sdk/ai/embed"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/models"
	"github.com/AlonaBot/alonabot-agent/internal/runtime/generation"
)

// Embed 校验调用方与向量模型后批量生成同序向量。
func (a *Engine) Embed(c *sdk.RPCContext, request embedapi.Request) (embedapi.Response, error) {
	// 1. 在 Provider 请求前完成调用方、输入与模型来源校验。
	if err := generation.AllowModelService(c, a.Configuration); err != nil {
		return embedapi.Response{}, err
	}
	if len(request.Inputs) == 0 {
		return embedapi.Response{}, errcode.InvalidArgument.New("inputs must not be empty")
	}
	for _, text := range request.Inputs {
		if text == "" {
			return embedapi.Response{}, errcode.InvalidArgument.New("input text must not be empty")
		}
	}

	selected, err := a.serviceModel(request.Model, agentconfig.ModelEmbedding)
	if err != nil {
		return embedapi.Response{}, err
	}

	// 2. 由实际模型生成向量并记录用量。
	return a.Models.Embed(c, selected, request.Inputs)
}

// serviceModel 只为向量服务解析全局默认值，区分配置缺失与调用方传错模型。
func (a *Engine) serviceModel(name string, allowed ...string) (*models.Model, error) {
	code := errcode.InvalidArgument
	if name == "" && slices.Contains(allowed, agentconfig.ModelEmbedding) {
		name = a.Configuration.EmbeddingModel
		code = errcode.FailedPrecondition
		if name == "" {
			return nil, code.New("embedding model is not configured")
		}
	}
	if strings.TrimSpace(name) == "" {
		return nil, code.New("model is required")
	}
	selected := a.Models.Model(name)
	if selected == nil || !slices.Contains(allowed, selected.ModelType) {
		return nil, code.Errorf("unknown %s model", strings.Join(allowed, " or "))
	}
	return selected, nil
}
