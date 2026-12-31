package ollama

import (
	"encoding/base64"
	"encoding/json"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// ollamaBody 构造 Ollama 聊天消息、工具声明和输出上限。
func ollamaBody(request provider.Request) (map[string]any, error) {
	// 1. 保持消息顺序，将工具结果关联到此前的调用名称。
	request.Messages = request.JoinUserText()
	messages := []map[string]any{}
	for i, message := range request.Messages {
		for _, result := range message.ToolResults {
			name, err := provider.ToolCallName(request.Messages[:i], result.ToolCallID)
			if err != nil {
				return nil, err
			}
			messages = append(messages, map[string]any{"role": "tool", "content": result.Content, "tool_name": name})
		}
		if message.Role == provider.RoleUser && message.Content == "" && len(message.Images) == 0 {
			continue
		}
		if message.Ordered != nil && len(message.Images) > 0 {
			for _, b := range message.Blocks() {
				entry := map[string]any{"role": message.Role, "content": b.Text}
				if b.Media != nil {
					entry["images"] = []string{base64.StdEncoding.EncodeToString(b.Media.Bytes)}
				}
				messages = append(messages, entry)
			}
			continue
		}
		encoded := map[string]any{"role": message.Role, "content": message.Content}
		if len(message.Images) > 0 {
			var images []string
			for _, image := range message.Images {
				images = append(images, base64.StdEncoding.EncodeToString(image.Data))
			}
			encoded["images"] = images
		}
		if len(message.ToolCalls) > 0 {
			calls := []map[string]any{}
			for _, call := range message.ToolCalls {
				calls = append(calls, map[string]any{"function": map[string]any{"name": call.Name, "arguments": call.Arguments}})
			}
			encoded["tool_calls"] = calls
		}
		messages = append(messages, encoded)
	}

	// 2. 加入工具声明与调用方指定的输出上限。
	body := map[string]any{"model": request.Model, "stream": true, "options": map[string]any{"num_predict": request.MaxTokens}, "messages": messages}
	if len(request.Tools) > 0 {
		tools := []map[string]any{}
		for _, tool := range request.Tools {
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{
				"name": tool.Name, "description": tool.Description, "parameters": tool.InputSchema,
			}})
		}
		body["tools"] = tools
	}
	return body, nil
}

// ollamaChunk 对应一行流式响应，终止行携带结束原因与用量。
type ollamaChunk struct {
	Message struct {
		Thinking  string `json:"thinking"`
		Content   string `json:"content"`
		ToolCalls []struct {
			Function struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"function"`
		} `json:"tool_calls"`
	} `json:"message"`
	Done            bool            `json:"done"`
	DoneReason      string          `json:"done_reason"`
	PromptEvalCount *int            `json:"prompt_eval_count"`
	EvalCount       *int            `json:"eval_count"` // 显式 0 也表示 Provider 返回了用量。
	Error           json.RawMessage `json:"error"`
}
