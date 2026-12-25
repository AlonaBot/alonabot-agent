package gemini

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// geminiBody 构造 Gemini 消息与函数声明，沿用当前轮次的工具调用签名。
func geminiBody(request provider.Request) (map[string]any, error) {
	// 1. 保持历史顺序，将工具结果关联到此前的调用。
	contents := []map[string]any{}
	systems := []string{}
	for i, message := range request.Messages {
		if message.Role == provider.RoleSystem {
			systems = append(systems, message.Content)
			continue
		}
		parts := []map[string]any{}
		for _, result := range message.ToolResults {
			name, err := provider.ToolCallName(request.Messages[:i], result.ToolCallID)
			if err != nil {
				return nil, err
			}
			parts = append(parts, map[string]any{"functionResponse": map[string]any{
				"id": result.ToolCallID, "name": name, "response": map[string]any{"output": result.Content},
			}})
		}
		for _, image := range message.Images {
			parts = append(parts, map[string]any{"inlineData": map[string]any{
				"mimeType": image.MediaType, "data": base64.StdEncoding.EncodeToString(image.Data),
			}})
		}
		for _, part := range message.Inline {
			parts = append(parts, map[string]any{"inlineData": map[string]any{
				"mimeType": part.MediaType, "data": base64.StdEncoding.EncodeToString(part.Bytes),
			}})
		}
		if message.Content != "" {
			parts = append(parts, map[string]any{"text": message.Content})
		}
		for _, call := range message.ToolCalls {
			part := map[string]any{"functionCall": map[string]any{"id": call.ID, "name": call.Name, "args": call.Arguments}}
			if call.ReplayProtocol == provider.GeminiGenerateContent {
				part["thoughtSignature"] = call.Replay
			}
			parts = append(parts, part)
		}
		role := message.Role
		if role == provider.RoleAssistant {
			role = "model"
		}
		if role == provider.RoleUser && len(contents) > 0 && contents[len(contents)-1]["role"] == role {
			previous := contents[len(contents)-1]
			previous["parts"] = append(previous["parts"].([]map[string]any), parts...)
			continue
		}
		contents = append(contents, map[string]any{"role": role, "parts": parts})
	}

	// 2. 加入独立的 system 指令、工具声明、调用方给出的输出上限与推理强度。
	generation := map[string]any{"maxOutputTokens": request.MaxTokens}
	if request.ReasoningLevel != "" {
		// 等级值由配置声明，按 Gemini 声明的等级名称原样传递。
		generation["thinkingConfig"] = map[string]any{"thinkingLevel": request.ReasoningLevel}
	}
	body := map[string]any{"contents": contents, "generationConfig": generation}
	if len(systems) > 0 {
		body["systemInstruction"] = map[string]any{"parts": []map[string]any{{"text": strings.Join(systems, "\n\n")}}}
	}
	if len(request.Tools) > 0 {
		declarations := []map[string]any{}
		for _, tool := range request.Tools {
			declarations = append(declarations, map[string]any{
				"name": tool.Name, "description": tool.Description, "parametersJsonSchema": tool.InputSchema,
			})
		}
		body["tools"] = []map[string]any{{"functionDeclarations": declarations}}
	}
	return body, nil
}

// geminiChunk 对应一个 GenerateContentResponse，只消费首个候选与累计用量。
type geminiChunk struct {
	Candidates []struct {
		Content struct {
			Parts []geminiPart `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	UsageMetadata *struct {
		CachedContentTokenCount *int `json:"cachedContentTokenCount"`
		PromptTokenCount        *int `json:"promptTokenCount"`
		CandidatesTokenCount    *int `json:"candidatesTokenCount"`
		ThoughtsTokenCount      *int `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	Error json.RawMessage `json:"error"`
}

// geminiPart 保存候选项里的文本、工具调用和协议签名。
type geminiPart struct {
	Text             string `json:"text"`
	Thought          bool   `json:"thought"`
	ThoughtSignature string `json:"thoughtSignature"`
	FunctionCall     *struct {
		ID   string          `json:"id"`
		Name string          `json:"name"`
		Args json.RawMessage `json:"args"`
	} `json:"functionCall"`
}
