package anthropic

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
	anthropic "github.com/anthropics/anthropic-sdk-go/v2"
	anthropicoption "github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"
)

// anthropicParams 构造 Anthropic 消息与工具参数，保留当前轮次的协议重放信息。
func anthropicParams(model string, request provider.Request) anthropic.MessageNewParams {
	params := anthropic.MessageNewParams{Model: anthropic.Model(model), MaxTokens: int64(request.MaxTokens)}
	var systems []string
	for _, message := range request.Messages {
		if message.Role == provider.RoleSystem {
			systems = append(systems, message.Content)
			continue
		}
		var blocks []anthropic.ContentBlockParamUnion
		for _, result := range message.ToolResults {
			block := anthropic.NewToolResultBlock(result.ToolCallID, result.Content, false)
			// 保留已有 tool_result 请求体，不额外发送 is_error。
			block.OfToolResult.IsError = param.Opt[bool]{}
			blocks = append(blocks, block)
		}
		for _, image := range message.Images {
			blocks = append(blocks, anthropic.NewImageBlockBase64(image.MediaType, base64.StdEncoding.EncodeToString(image.Data)))
		}
		if message.Content != "" || (len(message.ToolCalls) == 0 && len(message.ToolResults) == 0 && len(message.Images) == 0) {
			blocks = append(blocks, anthropic.NewTextBlock(message.Content))
		}
		for _, call := range message.ToolCalls {
			blocks = append(blocks, anthropic.NewToolUseBlock(call.ID, call.Arguments, call.Name))
		}
		encoded := anthropic.NewUserMessage(blocks...)
		if message.Role == provider.RoleAssistant {
			encoded = anthropic.NewAssistantMessage(blocks...)
		}
		if len(message.ToolCalls) == 0 && len(message.ToolResults) == 0 && len(message.Images) == 0 {
			// 纯文本历史沿用字符串 content；SDK 类型只提供 block 数组。
			if encoded.OfUser != nil {
				encoded.OfUser.SetExtraFields(map[string]any{"content": message.Content})
			} else {
				encoded.OfAssistant.SetExtraFields(map[string]any{"content": message.Content})
			}
		}
		params.Messages = append(params.Messages, encoded)
	}
	if len(systems) > 0 {
		// SDK system 类型只提供 block 数组，保留协议现有的合并字符串。
		params.SetExtraFields(map[string]any{"system": strings.Join(systems, "\n\n")})
	}
	for _, tool := range request.Tools {
		params.Tools = append(params.Tools, anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
			Name: tool.Name, Description: anthropic.String(tool.Description),
			InputSchema: param.Override[anthropic.ToolInputSchemaParam](json.RawMessage(tool.InputSchema)),
		}})
	}
	return params
}

// Stream 按 Anthropic 事件顺序交付文本与完整工具调用，核对终止原因并汇总用量。
func (c *Messages) Stream(ctx context.Context, request provider.Request, emit func(provider.Event) error) (provider.Result, error) {
	if err := provider.ValidateRequest(request); err != nil {
		return provider.Result{}, err
	}
	emit = transport.CancelableEmit(ctx, emit)

	// 1. 按 content block 索引累积工具参数，结束 block 时交出。
	var response *http.Response
	stream := c.service.NewStreaming(ctx, anthropicParams(request.Model, request), anthropicoption.WithResponseInto(&response))
	defer func() { _ = stream.Close() }()
	if response != nil && (transport.FailedStatus(response.StatusCode)) {
		return provider.Result{}, c.sdkError(stream.Err(), response)
	}
	toolUses := map[int64]*provider.ToolCall{} // 未结束的 tool_use block，按 block 序号索引
	stopped := false
	var result provider.Result
	for stream.Next() {
		if err := ctx.Err(); err != nil {
			return provider.Result{}, err
		}
		event := stream.Current()
		if !transport.SDKFieldsValid[string](event.JSON.Type) {
			return provider.Result{}, errors.New("invalid field type in Anthropic stream")
		}

		switch event.Type {
		case "message_start":
			if !transport.SDKFieldsValid[struct{}](event.JSON.Message, event.Message.JSON.Usage) {
				return provider.Result{}, errors.New("invalid field type in Anthropic stream")
			}

			if usage := event.Message.Usage; event.Message.JSON.Usage.Valid() {
				if !transport.SDKFieldsValid[int64](usage.JSON.InputTokens, usage.JSON.CacheCreationInputTokens, usage.JSON.CacheReadInputTokens, usage.JSON.OutputTokens) {
					return provider.Result{}, errors.New("invalid field type in Anthropic stream")
				}
				result.Usage = &provider.Usage{
					InputTokens:  int(usage.InputTokens + usage.CacheCreationInputTokens + usage.CacheReadInputTokens),
					OutputTokens: int(usage.OutputTokens),
				}
			}
		case "message_delta":
			if !transport.SDKFieldsValid[struct{}](event.JSON.Delta, event.JSON.Usage) || !transport.SDKFieldsValid[string](event.Delta.JSON.StopReason) {
				return provider.Result{}, errors.New("invalid field type in Anthropic stream")
			}

			if event.Delta.StopReason != "" {
				result.StopReason = anthropicStopReason(string(event.Delta.StopReason))
			}
			if event.JSON.Usage.Valid() {
				if !transport.SDKFieldsValid[int64](event.Usage.JSON.OutputTokens) {
					return provider.Result{}, errors.New("invalid field type in Anthropic stream")
				}

				if result.Usage == nil {
					result.Usage = &provider.Usage{}
				}
				result.Usage.OutputTokens = int(event.Usage.OutputTokens)
			}
		case "content_block_start":
			if !transport.SDKFieldsValid[struct{}](event.JSON.ContentBlock) || !transport.SDKFieldsValid[string](event.ContentBlock.JSON.Type) {
				return provider.Result{}, errors.New("invalid field type in Anthropic stream")
			}

			if event.ContentBlock.Type == "tool_use" {
				if !transport.SDKFieldsValid[int64](event.JSON.Index) || !transport.SDKFieldsValid[string](event.ContentBlock.JSON.ID, event.ContentBlock.JSON.Name) {
					return provider.Result{}, errors.New("invalid field type in Anthropic stream")
				}

				toolUses[event.Index] = &provider.ToolCall{ID: event.ContentBlock.ID, Name: event.ContentBlock.Name}
			}
		case "content_block_delta":
			if !transport.SDKFieldsValid[struct{}](event.JSON.Delta) || !transport.SDKFieldsValid[string](event.Delta.JSON.Type) {
				return provider.Result{}, errors.New("invalid field type in Anthropic stream")
			}

			switch event.Delta.Type {
			case "text_delta":
				if !transport.SDKFieldsValid[string](event.Delta.JSON.Text) {
					return provider.Result{}, errors.New("invalid field type in Anthropic stream")
				}

				if event.Delta.Text != "" {
					if err := emit(provider.Event{Text: event.Delta.Text}); err != nil {
						return provider.Result{}, err
					}
				}
			case "input_json_delta":
				if !transport.SDKFieldsValid[int64](event.JSON.Index) || !transport.SDKFieldsValid[string](event.Delta.JSON.PartialJSON) {
					return provider.Result{}, errors.New("invalid field type in Anthropic stream")
				}

				call := toolUses[event.Index]
				if call == nil {
					return provider.Result{}, errors.New("anthropic tool input delta has no matching tool_use block")
				}
				call.Arguments = append(call.Arguments, event.Delta.PartialJSON...)
			}
		case "content_block_stop":
			if !transport.SDKFieldsValid[int64](event.JSON.Index) {
				return provider.Result{}, errors.New("invalid field type in Anthropic stream")
			}

			call := toolUses[event.Index]
			if call == nil {
				continue
			}
			delete(toolUses, event.Index)
			if call.ID == "" || call.Name == "" || !transport.IsJSONObject(call.Arguments) {
				return provider.Result{}, errors.New("invalid tool call in Anthropic stream")
			}
			if err := emit(provider.Event{ToolCall: call}); err != nil {
				return provider.Result{}, err
			}
		case "message_stop":
			stopped = true
		}
		if stopped {
			break
		}
	}
	if err := stream.Err(); err != nil {
		return provider.Result{}, c.sdkError(err, response)
	}
	if !stopped {
		return provider.Result{}, errors.New("anthropic stream ended without message_stop")
	}
	if len(toolUses) > 0 {
		return provider.Result{}, errors.New("anthropic stream has unfinished tool_use blocks")
	}
	return result, nil
}

// anthropicStopReason 将 Anthropic 停止标记映射为公开 Provider 停止原因。
func anthropicStopReason(reason string) provider.StopReason {
	switch reason {
	case "end_turn", "stop_sequence":
		return provider.StopEnd
	case "max_tokens":
		return provider.StopMaxTokens
	case "tool_use":
		return provider.StopToolUse
	}
	return provider.StopReason(reason)
}

// anthropicVersion 固定 Messages 与模型列表使用的 API 版本。
const anthropicVersion = "2023-06-01"

// Messages 复用 Anthropic Messages 连接。
type Messages struct {
	connection *transport.Connection
	service    anthropic.MessageService
}

// NewMessages 构造 Messages 策略，连接无效时返回校验错误。
func NewMessages(connection provider.Connection, httpClient *http.Client) (*Messages, error) {
	headers := http.Header{"X-Api-Key": {connection.APIKey}, "Anthropic-Version": {anthropicVersion}}
	httpConnection, err := transport.NewConnection(connection.BaseURL, connection.APIKey, true, headers, httpClient)
	if err != nil {
		return nil, err
	}

	service := anthropic.NewClient(
		anthropicoption.WithoutEnvironmentDefaults(),
		anthropicoption.WithHTTPClient(httpClient), anthropicoption.WithBaseURL(connection.BaseURL),
		anthropicoption.WithAPIKey(connection.APIKey), anthropicoption.WithMaxRetries(0),
		anthropicoption.WithHeaderDel("Authorization"),
		anthropicoption.WithHeader("x-api-key", connection.APIKey),
		anthropicoption.WithHeader("anthropic-version", anthropicVersion),
		anthropicoption.WithHeader("Accept", transport.SSE),
	).Messages
	return &Messages{connection: httpConnection, service: service}, nil
}

// ListModels 读取 Anthropic 模型并用上一页最后一个 ID 继续分页。
func (c *Messages) ListModels(ctx context.Context) ([]string, string, error) {
	return c.connection.ListModels(ctx, "v1/models", "after_id", func(list transport.ModelPage) ([]string, string, error) {
		if list.Entries == nil {
			return nil, "", transport.ErrMissingModelList
		}

		ids := make([]string, 0, len(list.Entries))
		for _, entry := range list.Entries {
			ids = append(ids, entry.ID)
		}
		if list.HasMore {
			if list.LastID == "" {
				return nil, "", errors.New("provider response is missing a model list cursor")
			}
			return ids, list.LastID, nil
		}
		return ids, "", nil
	})
}

// sdkError 保留 Anthropic SDK 的状态和事件错误，并为可读说明清除凭据。
func (c *Messages) sdkError(err error, response *http.Response) error {
	var apiError *anthropic.Error
	if errors.As(err, &apiError) {
		var envelope struct {
			Error json.RawMessage `json:"error"`
		}
		_ = json.Unmarshal([]byte(apiError.RawJSON()), &envelope)
		description := c.connection.DescribeError(envelope.Error)
		if transport.FailedStatus(apiError.StatusCode) {
			return transport.StatusError(apiError.StatusCode, description, err)
		}
		return transport.StreamFailure("Anthropic provider reported an error"+description, err)
	}

	return c.connection.SDKRequestError(err, response)
}
