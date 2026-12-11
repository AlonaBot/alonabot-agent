package openai

import (
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"net/http"
	"slices"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
	openai "github.com/openai/openai-go/v3"
	openaioption "github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/shared"
)

// chatParams 为 OpenAI 官方或兼容端点构造消息与工具参数。
func chatParams(official bool, request provider.Request) openai.ChatCompletionNewParams {
	params := openai.ChatCompletionNewParams{Model: shared.ChatModel(request.Model)}
	for _, message := range request.Messages {
		for _, result := range message.ToolResults {
			params.Messages = append(params.Messages, openai.ToolMessage(result.Content, result.ToolCallID))
		}
		if len(message.ToolResults) > 0 && message.Content == "" && len(message.Images) == 0 {
			continue
		}
		var encoded openai.ChatCompletionMessageParamUnion
		switch message.Role {
		case provider.RoleSystem:
			encoded = openai.SystemMessage(message.Content)
		case provider.RoleUser:
			encoded = openai.UserMessage(message.Content)
			if len(message.Images) > 0 {
				var parts []openai.ChatCompletionContentPartUnionParam
				for _, image := range message.Images {
					parts = append(parts, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{
						URL: "data:" + image.MediaType + ";base64," + base64.StdEncoding.EncodeToString(image.Data),
					}))
				}
				if message.Content != "" {
					parts = append(parts, openai.TextContentPart(message.Content))
				}
				encoded = openai.UserMessage(parts)
			}
		case provider.RoleAssistant:
			assistant := openai.ChatCompletionAssistantMessageParam{
				Content: openai.ChatCompletionAssistantMessageParamContentUnion{OfString: openai.String(message.Content)},
			}
			for _, call := range message.ToolCalls {
				assistant.ToolCalls = append(assistant.ToolCalls, openai.ChatCompletionMessageToolCallUnionParam{
					OfFunction: &openai.ChatCompletionMessageFunctionToolCallParam{
						ID: call.ID,
						Function: openai.ChatCompletionMessageFunctionToolCallFunctionParam{
							Name: call.Name, Arguments: string(call.Arguments),
						},
					},
				})
			}
			encoded.OfAssistant = &assistant
		}
		params.Messages = append(params.Messages, encoded)
	}
	if official {
		params.MaxCompletionTokens = openai.Int(int64(request.MaxTokens))
		params.StreamOptions = openai.ChatCompletionStreamOptionsParam{IncludeUsage: openai.Bool(true)}
	} else {
		params.MaxTokens = openai.Int(int64(request.MaxTokens))
	}
	for _, tool := range request.Tools {
		function := shared.FunctionDefinitionParam{Name: tool.Name, Description: openai.String(tool.Description)}
		// Schema 已在请求入口验证为对象，按 RawMessage 保留所有字段及数字原文。
		function.SetExtraFields(map[string]any{"parameters": tool.InputSchema})
		params.Tools = append(params.Tools, openai.ChatCompletionToolUnionParam{
			OfFunction: &openai.ChatCompletionFunctionToolParam{Function: function},
		})
	}
	return params
}

// Stream 消费 Chat Completions 增量，按调用索引组装参数并验证完成原因。
func (c *ChatCompletions) Stream(ctx context.Context, request provider.Request, emit func(provider.Event) error) (provider.Result, error) {
	if err := provider.ValidateRequest(request); err != nil {
		return provider.Result{}, err
	}
	emit = transport.CancelableEmit(ctx, emit)

	// 1. 逐个读取 SDK chunk，自行按工具索引累积参数。
	var response *http.Response
	stream := c.service.NewStreaming(ctx, chatParams(c.official, request), openaioption.WithResponseInto(&response))
	defer func() { _ = stream.Close() }()
	if response != nil && (transport.FailedStatus(response.StatusCode)) {
		return provider.Result{}, sdkError(c.connection, stream.Err(), response)
	}
	calls := map[int64]*provider.ToolCall{}
	done := false
	var result provider.Result
	for stream.Next() {
		if err := ctx.Err(); err != nil {
			return provider.Result{}, err
		}
		chunk := stream.Current()
		if !transport.SDKFieldsValid[[]struct{}](chunk.JSON.Choices) || !transport.SDKFieldsValid[struct{}](chunk.JSON.Usage) {
			return provider.Result{}, errors.New("invalid field type in OpenAI-compatible stream")
		}

		if chunk.JSON.Usage.Valid() {
			if !transport.SDKFieldsValid[int64](chunk.Usage.JSON.PromptTokens, chunk.Usage.JSON.CompletionTokens) {
				return provider.Result{}, errors.New("invalid field type in OpenAI-compatible stream")
			}
			result.Usage = &provider.Usage{InputTokens: int(chunk.Usage.PromptTokens), OutputTokens: int(chunk.Usage.CompletionTokens)}
		}
		for _, choice := range chunk.Choices {
			if !transport.SDKFieldsValid[string](choice.JSON.FinishReason, choice.Delta.JSON.Content) || !transport.SDKFieldsValid[struct{}](choice.JSON.Delta) || !transport.SDKFieldsValid[[]struct{}](choice.Delta.JSON.ToolCalls) {
				return provider.Result{}, errors.New("invalid field type in OpenAI-compatible stream")
			}

			if choice.FinishReason != "" {
				done = true
				result.StopReason = openAIStopReason(choice.FinishReason)
			}
			if choice.Delta.Content != "" {
				if err := emit(provider.Event{Text: choice.Delta.Content}); err != nil {
					return provider.Result{}, err
				}
			}
			for _, part := range choice.Delta.ToolCalls {
				if !transport.SDKFieldsValid[int64](part.JSON.Index) || !transport.SDKFieldsValid[string](part.JSON.ID, part.Function.JSON.Name, part.Function.JSON.Arguments) || !transport.SDKFieldsValid[struct{}](part.JSON.Function) {
					return provider.Result{}, errors.New("invalid field type in OpenAI-compatible stream")
				}

				call := calls[part.Index]
				if call == nil {
					call = &provider.ToolCall{}
					calls[part.Index] = call
				}
				// id 与 name 按规范只在首个分段出现；有的兼容实现在每个分段重复它们，所以取值而不拼接。
				if part.ID != "" {
					call.ID = part.ID
				}
				if part.Function.Name != "" {
					call.Name = part.Function.Name
				}
				call.Arguments = append(call.Arguments, part.Function.Arguments...)
			}
		}
	}
	if err := stream.Err(); err != nil {
		return provider.Result{}, sdkError(c.connection, err, response)
	}
	if !done {
		return provider.Result{}, errors.New("openai-compatible stream ended without finish_reason")
	}

	// 2. 流无错误且收到 finish_reason 后，按索引交出完整工具调用。
	for _, index := range slices.Sorted(maps.Keys(calls)) {
		call := calls[index]
		if call.ID == "" || call.Name == "" || !transport.IsJSONObject(call.Arguments) {
			return provider.Result{}, errors.New("invalid tool call in OpenAI-compatible stream")
		}
		if err := emit(provider.Event{ToolCall: call}); err != nil {
			return provider.Result{}, err
		}
	}
	return result, nil
}

// openAIStopReason 将 Chat Completions 的完成标记映射为公开停止原因。
func openAIStopReason(reason string) provider.StopReason {
	switch reason {
	case "stop":
		return provider.StopEnd
	case "length":
		return provider.StopMaxTokens
	case "tool_calls", "function_call":
		return provider.StopToolUse
	}
	return provider.StopReason(reason)
}
