package agent

import (
	"fmt"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
)

// embed 处理 @agent/llm.embed：准入校验后用指定或全局默认的 embedding 模型批量生成向量。显式指定的模型无效时返回
// InvalidArgument，默认模型未配置或无效时返回 FailedPrecondition；用量记录失败时与已生成的响应一起返回错误。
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

	// 2. 一次调用为全部输入生成向量。Provider 返回用量时，InputTokens 如实填入响应（0 也保留）并写入用量记录；
	// 没有用量时 InputTokens 为 nil，不写记录。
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
