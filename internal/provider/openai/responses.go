package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
	openai "github.com/openai/openai-go/v3"
	openaioption "github.com/openai/openai-go/v3/option"
	"github.com/openai/openai-go/v3/packages/param"
	"github.com/openai/openai-go/v3/responses"
	"github.com/openai/openai-go/v3/shared"
)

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
	for _, tool := range request.Tools {
		function := responses.FunctionToolParam{Name: tool.Name, Description: openai.String(tool.Description), Strict: openai.Bool(false)}
		function.SetExtraFields(map[string]any{"parameters": tool.InputSchema})
		params.Tools = append(params.Tools, responses.ToolUnionParam{OfFunction: &function})
	}
	return params, nil
}

// Stream 按 Responses 事件交付文本和工具调用，验证响应完成并汇总用量。
func (c *Responses) Stream(ctx context.Context, request provider.Request, emit func(provider.Event) error) (provider.Result, error) {
	if err := provider.ValidateRequest(request); err != nil {
		return provider.Result{}, err
	}
	emit = transport.CancelableEmit(ctx, emit)

	var result provider.Result
	var reasoning []json.RawMessage
	hasToolCall := false
	params, err := responsesParams(request.Model, request)
	if err != nil {
		return provider.Result{}, err
	}
	var response *http.Response
	stream := c.service.NewStreaming(ctx, params, openaioption.WithResponseInto(&response))
	defer func() { _ = stream.Close() }()
	if response != nil && (transport.FailedStatus(response.StatusCode)) {
		return provider.Result{}, sdkError(c.connection, stream.Err(), response)
	}
	for stream.Next() {
		if err := ctx.Err(); err != nil {
			return provider.Result{}, err
		}
		event := stream.Current()
		if !transport.SDKFieldsValid[string](event.JSON.Type) {
			return provider.Result{}, errors.New("invalid field type in Responses stream")
		}

		switch event.Type {
		case "response.output_text.delta":
			if !transport.SDKFieldsValid[string](event.JSON.Delta) {
				return provider.Result{}, errors.New("invalid field type in Responses stream")
			}

			if event.Delta != "" {
				if err := emit(provider.Event{Text: event.Delta}); err != nil {
					return provider.Result{}, err
				}
			}
		case "response.output_item.done":
			if !transport.SDKFieldsValid[struct{}](event.JSON.Item) || !transport.SDKFieldsValid[string](event.Item.JSON.Type) {
				return provider.Result{}, errors.New("invalid field type in Responses stream")
			}

			switch event.Item.Type {
			case "reasoning":
				var fields map[string]json.RawMessage
				if err := json.Unmarshal([]byte(event.Item.RawJSON()), &fields); err != nil {
					return provider.Result{}, fmt.Errorf("decode Responses reasoning item: %w", err)
				}
				delete(fields, "id")
				raw, err := json.Marshal(fields)
				if err != nil {
					return provider.Result{}, fmt.Errorf("encode Responses reasoning replay: %w", err)
				}
				reasoning = append(reasoning, raw)
			case "function_call":
				item := event.Item.AsFunctionCall()
				if !transport.SDKFieldsValid[string](item.JSON.CallID, item.JSON.Name, item.JSON.Arguments) {
					return provider.Result{}, errors.New("invalid field type in Responses stream")
				}
				call := &provider.ToolCall{ID: item.CallID, Name: item.Name, Arguments: json.RawMessage(item.Arguments)}
				if call.ID == "" || call.Name == "" || !transport.IsJSONObject(call.Arguments) {
					return provider.Result{}, errors.New("invalid tool call in Responses stream")
				}
				if len(reasoning) > 0 {
					var err error
					call.Replay, err = json.Marshal(reasoning)
					if err != nil {
						return provider.Result{}, fmt.Errorf("encode Responses tool replay: %w", err)
					}
					call.ReplayProtocol = provider.OpenAIResponses
					reasoning = nil
				}
				if err := emit(provider.Event{ToolCall: call}); err != nil {
					return provider.Result{}, err
				}
				hasToolCall = true
			}
		case "response.completed", "response.incomplete":
			if !transport.SDKFieldsValid[struct{}](event.JSON.Response, event.Response.JSON.Usage) {
				return provider.Result{}, errors.New("invalid field type in Responses stream")
			}

			result.StopReason = provider.StopEnd
			if hasToolCall {
				result.StopReason = provider.StopToolUse
			}
			if event.Type == "response.incomplete" {
				if !transport.SDKFieldsValid[struct{}](event.Response.JSON.IncompleteDetails) || !transport.SDKFieldsValid[string](event.Response.IncompleteDetails.JSON.Reason) {
					return provider.Result{}, errors.New("invalid field type in Responses stream")
				}
				result.StopReason = provider.StopReason(event.Response.IncompleteDetails.Reason)
				if result.StopReason == "max_output_tokens" {
					result.StopReason = provider.StopMaxTokens
				}
			}
			if usage := event.Response.Usage; event.Response.JSON.Usage.Valid() {
				if !transport.SDKFieldsValid[int64](usage.JSON.InputTokens, usage.JSON.OutputTokens) {
					return provider.Result{}, errors.New("invalid field type in Responses stream")
				}
				result.Usage = &provider.Usage{InputTokens: int(usage.InputTokens), OutputTokens: int(usage.OutputTokens)}
			}
			return result, nil
		case "response.failed":
			if !transport.SDKFieldsValid[struct{}](event.JSON.Response, event.Response.JSON.Error) || !transport.SDKFieldsValid[string](event.Response.Error.JSON.Message) {
				return provider.Result{}, errors.New("invalid field type in Responses stream")
			}

			return provider.Result{}, fmt.Errorf("responses provider reported a failure%s", c.connection.ErrorMessage(event.Response.Error.Message))
		case "error":
			if !transport.SDKFieldsValid[string](event.JSON.Message) {
				return provider.Result{}, errors.New("invalid field type in Responses stream")
			}

			return provider.Result{}, fmt.Errorf("responses provider reported an error%s", c.connection.ErrorMessage(event.Message))
		}
	}
	if err := stream.Err(); err != nil {
		return provider.Result{}, sdkError(c.connection, err, response)
	}
	return provider.Result{}, errors.New("responses stream ended without a terminal event")
}
