package agent

import (
	"fmt"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
)

func (a *component) embed(c *sdk.ServiceContext, req llm.EmbedRequest) (llm.EmbedResponse, error) {
	// 1. 在 Provider 请求前完成调用方、输入与模型来源校验。
	if err := a.allowModelService(c); err != nil {
		return llm.EmbedResponse{}, err
	}
	if len(req.Inputs) == 0 {
		return llm.EmbedResponse{}, errcode.InvalidArgument.New("inputs must not be empty")
	}
	for _, text := range req.Inputs {
		if text == "" {
			return llm.EmbedResponse{}, errcode.InvalidArgument.New("input text must not be empty")
		}
	}
	name := req.Model
	code := errcode.InvalidArgument
	if name == "" {
		name = a.config.embeddingModel
		code = errcode.FailedPrecondition
		if name == "" {
			return llm.EmbedResponse{}, code.New("embedding model is not configured")
		}
	}
	selected := a.config.model(name)
	if selected == nil || selected.modelType != modelEmbedding {
		return llm.EmbedResponse{}, code.New("unknown embedding model")
	}

	// 2. 单次批量调用；有用量才写入记录并保留实际零值。
	vectors, usage, err := selected.client.Embed(c, req.Inputs)
	if err != nil {
		return llm.EmbedResponse{}, fmt.Errorf("%w: %w", errcode.Unavailable.New("provider embedding failed"), err)
	}
	response := llm.EmbedResponse{Vectors: vectors, Model: selected.name}
	if usage != nil {
		response.InputTokens = &usage.InputTokens
		db, err := gormdb.Open(c)
		if err != nil {
			return response, fmt.Errorf("%w: %w", errModelUsage, err)
		}
		if err := recordUsage(c, db, selected.name, time.Now(), usage); err != nil {
			return response, fmt.Errorf("%w: %w", errModelUsage, err)
		}
	}
	return response, nil
}
