package anthropic

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	anthropic "github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/packages/param"
)

// anthropicParams 合并系统指令，按消息顺序构造 Anthropic 消息和工具参数。工具调用取编号、参数和名称。
func anthropicParams(model string, request provider.Request) anthropic.MessageNewParams {
	params := anthropic.MessageNewParams{CacheControl: anthropic.NewCacheControlEphemeralParam(), Model: anthropic.Model(model), MaxTokens: int64(request.MaxTokens)}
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
	extra := map[string]any{}
	if len(systems) > 0 {
		// SDK system 类型只提供 block 数组，保留协议现有的合并字符串。
		extra["system"] = strings.Join(systems, "\n\n")
	}
	params.SetExtraFields(extra)
	if request.ReasoningLevel != "" {
		// 按配置声明的等级原样传递，取值是否被接受由管理员负责。
		params.OutputConfig.Effort = anthropic.OutputConfigEffort(request.ReasoningLevel)
	}
	for _, tool := range request.Tools {
		params.Tools = append(params.Tools, anthropic.ToolUnionParam{OfTool: &anthropic.ToolParam{
			Name: tool.Name, Description: anthropic.String(tool.Description),
			InputSchema: param.Override[anthropic.ToolInputSchemaParam](json.RawMessage(tool.InputSchema)),
		}})
	}
	return params
}

// anthropicStopReason 将 Anthropic 停止标记映射为公开 Provider 停止原因。
func anthropicStopReason(reason anthropic.StopReason) provider.StopReason {
	switch reason {
	case anthropic.StopReasonEndTurn, anthropic.StopReasonStopSequence:
		return provider.StopEnd
	case anthropic.StopReasonMaxTokens:
		return provider.StopMaxTokens
	case anthropic.StopReasonToolUse:
		return provider.StopToolUse
	}
	return provider.StopReason(reason)
}
