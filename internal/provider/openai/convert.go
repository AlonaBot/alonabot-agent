package openai

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	openai "github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"
)

// OpenAI Chat Completions 的结束原因。
const (
	finishReasonStop      = "stop"
	finishReasonLength    = "length"
	finishReasonToolCalls = "tool_calls"
)

// chatParams 为 OpenAI 官方或兼容端点构造消息与工具参数。
func chatParams(official bool, request provider.Request) openai.ChatCompletionNewParams {
	if !official {
		request.Messages = request.JoinUserText()
	}
	params := openai.ChatCompletionNewParams{Model: shared.ChatModel(request.Model)}
	for _, message := range request.Messages {
		for _, result := range message.ToolResults {
			params.Messages = append(params.Messages, openai.ToolMessage(result.Content, result.ToolCallID))
		}
		if len(message.ToolResults) > 0 && message.Content == "" && len(message.Images) == 0 && len(message.Inline) == 0 {
			continue
		}
		var encoded openai.ChatCompletionMessageParamUnion
		switch message.Role {
		case provider.RoleSystem:
			encoded = openai.SystemMessage(message.Content)
		case provider.RoleUser:
			encoded = openai.UserMessage(message.Content)
			if len(message.Images) > 0 || len(message.Inline) > 0 {
				var parts []openai.ChatCompletionContentPartUnionParam
				for _, image := range message.Images {
					parts = append(parts, openai.ImageContentPart(openai.ChatCompletionContentPartImageImageURLParam{
						URL: "data:" + image.MediaType + ";base64," + base64.StdEncoding.EncodeToString(image.Data),
					}))
				}
				for _, part := range message.Inline {
					parts = append(parts, openai.InputAudioContentPart(openai.ChatCompletionContentPartInputAudioInputAudioParam{
						Data: base64.StdEncoding.EncodeToString(part.Bytes), Format: part.ChatAudioFormat(),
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
	if request.ReasoningLevel != "" {
		// 等级值由配置声明，兼容端点可能使用上游自定义名称，原样传递。
		params.ReasoningEffort = shared.ReasoningEffort(request.ReasoningLevel)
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

// openAIStopReason 将 Chat Completions 的完成标记映射为公开停止原因。
func openAIStopReason(reason string) provider.StopReason {
	switch reason {
	case finishReasonStop:
		return provider.StopEnd
	case finishReasonLength:
		return provider.StopMaxTokens
	case finishReasonToolCalls, functionCall:
		return provider.StopToolUse
	}
	return provider.StopReason(reason)
}

// responsesParams 构造 Responses 输入、工具声明及本轮协议重放载荷。
func responsesParams(model string, request provider.Request) (responses.ResponseNewParams, error) {
	// 1. 完整历史中，推理项紧邻它所属的工具调用。
	input := responses.ResponseInputParam{}
	var systems []string
	for _, message := range request.Messages {
		if message.Role == provider.RoleSystem {
			systems = append(systems, message.Content)
			continue
		}
		for _, result := range message.ToolResults {
			input = append(input, responses.ResponseInputItemUnionParam{
				OfFunctionCallOutput: &responses.ResponseInputItemFunctionCallOutputParam{
					CallID: openai.String(result.ToolCallID),
					Output: responses.ResponseInputItemFunctionCallOutputOutputUnionParam{OfString: openai.String(result.Content)},
				},
			})
		}
		if len(message.Images) > 0 {
			var parts []responses.ResponseInputContentUnionParam
			for _, image := range message.Images {
				parts = append(parts, responses.ResponseInputContentUnionParam{OfInputImage: &responses.ResponseInputImageParam{
					ImageURL: openai.String("data:" + image.MediaType + ";base64," + base64.StdEncoding.EncodeToString(image.Data)),
				}})
			}
			if message.Content != "" {
				parts = append(parts, responses.ResponseInputContentUnionParam{OfInputText: &responses.ResponseInputTextParam{Text: message.Content}})
			}
			input = append(input, responses.ResponseInputItemUnionParam{OfMessage: &responses.EasyInputMessageParam{
				Role:    responses.EasyInputMessageRole(message.Role),
				Content: responses.EasyInputMessageContentUnionParam{OfInputItemContentList: parts},
			}})
		} else if message.Content != "" {
			input = append(input, responses.ResponseInputItemUnionParam{OfMessage: &responses.EasyInputMessageParam{
				Role:    responses.EasyInputMessageRole(message.Role),
				Content: responses.EasyInputMessageContentUnionParam{OfString: openai.String(message.Content)},
			}})
		}
		for _, call := range message.ToolCalls {
			if call.ReplayProtocol == provider.OpenAIResponses {
				var items []json.RawMessage
				if bytes.HasPrefix(bytes.TrimSpace(call.Replay), []byte("[")) {
					if err := json.Unmarshal(call.Replay, &items); err != nil {
						return responses.ResponseNewParams{}, fmt.Errorf("decode Responses replay: %w", err)
					}
				} else {
					items = []json.RawMessage{call.Replay}
				}
				for _, item := range items {
					input = append(input, param.Override[responses.ResponseInputItemUnionParam](item))
				}
			}
			input = append(input, responses.ResponseInputItemUnionParam{OfFunctionCall: &responses.ResponseFunctionToolCallParam{
				CallID: call.ID, Name: call.Name, Arguments: string(call.Arguments),
			}})
		}
	}

	// 2. 明确禁用服务端存储和工具严格模式，原样发送 Schema。
	params := responses.ResponseNewParams{
		Model: shared.ResponsesModel(model), Store: openai.Bool(false),
		MaxOutputTokens: openai.Int(int64(request.MaxTokens)),
		Include:         []responses.ResponseIncludable{"reasoning.encrypted_content"},
		Input:           responses.ResponseNewParamsInputUnion{OfInputItemList: input},
	}
	if len(systems) > 0 {
		params.Instructions = openai.String(strings.Join(systems, "\n\n"))
	}
	if request.ReasoningLevel != "" {
		params.Reasoning = shared.ReasoningParam{Effort: shared.ReasoningEffort(request.ReasoningLevel)}
	}
	for _, tool := range request.Tools {
		function := responses.FunctionToolParam{Name: tool.Name, Description: openai.String(tool.Description), Strict: openai.Bool(false)}
		function.SetExtraFields(map[string]any{"parameters": tool.InputSchema})
		params.Tools = append(params.Tools, responses.ToolUnionParam{OfFunction: &function})
	}
	return params, nil
}
