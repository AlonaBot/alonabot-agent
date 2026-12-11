package gemini

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
)

// geminiURL 在已校验的基础地址上构造 Gemini 流式请求地址。
func (c *GenerateContent) geminiURL(model string) *url.URL {
	target := c.connection.Endpoint("models", url.PathEscape(model)+":streamGenerateContent")
	target.RawQuery = "alt=sse"
	return target
}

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
		contents = append(contents, map[string]any{"role": role, "parts": parts})
	}

	// 2. 加入独立的 system 指令、工具声明与调用方给出的输出上限。
	body := map[string]any{"contents": contents, "generationConfig": map[string]any{"maxOutputTokens": request.MaxTokens}}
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
			Parts []struct {
				Text             string `json:"text"`
				Thought          bool   `json:"thought"`
				ThoughtSignature string `json:"thoughtSignature"`
				FunctionCall     *struct {
					ID   string          `json:"id"`
					Name string          `json:"name"`
					Args json.RawMessage `json:"args"`
				} `json:"functionCall"`
			} `json:"parts"`
		} `json:"content"`
		FinishReason string `json:"finishReason"`
	} `json:"candidates"`
	UsageMetadata *struct {
		PromptTokenCount     int `json:"promptTokenCount"`
		CandidatesTokenCount int `json:"candidatesTokenCount"`
		ThoughtsTokenCount   int `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
	PromptFeedback struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	Error json.RawMessage `json:"error"`
}

// streamGemini 解析 Gemini 流式块并交付文本及工具调用，保留部分用量和上游错误。
func (c *GenerateContent) streamGemini(r io.Reader, emit func(provider.Event) error) (provider.Result, error) {
	var result provider.Result
	var finishReason string
	hasToolCall := false
	err := transport.ReadSSE(r, func(_, data string) error {
		// 1. 读取事件级错误与用量；结束原因之后仍可能收到最终用量。
		var chunk geminiChunk
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return fmt.Errorf("decode Gemini stream event: %w", err)
		}
		if len(chunk.Error) > 0 {
			return fmt.Errorf("gemini provider reported an error%s", c.connection.DescribeError(chunk.Error))
		}
		if usage := chunk.UsageMetadata; usage != nil {
			result.Usage = &provider.Usage{InputTokens: usage.PromptTokenCount, OutputTokens: usage.CandidatesTokenCount + usage.ThoughtsTokenCount}
		}
		if len(chunk.Candidates) == 0 {
			if reason := chunk.PromptFeedback.BlockReason; reason != "" {
				raw, _ := json.Marshal(reason) // 字符串编码不会失败。
				return fmt.Errorf("gemini provider blocked the prompt%s", c.connection.DescribeError(raw))
			}
			return nil
		}

		// 2. 按首个候选的 part 顺序交出文本和完整调用，签名随对应调用一起保存。
		candidate := chunk.Candidates[0]
		for _, part := range candidate.Content.Parts {
			if part.Thought {
				continue
			}
			if part.Text != "" {
				if err := emit(provider.Event{Text: part.Text}); err != nil {
					return err
				}
			}
			if function := part.FunctionCall; function != nil {
				call := &provider.ToolCall{ID: function.ID, Name: function.Name, Arguments: function.Args}
				if len(call.Arguments) == 0 {
					call.Arguments = json.RawMessage(`{}`)
				}
				if call.Name == "" || !transport.IsJSONObject(call.Arguments) {
					return errors.New("invalid tool call in Gemini stream")
				}
				if call.ID == "" {
					call.ID = provider.NewToolCallID()
				}
				if part.ThoughtSignature != "" {
					call.Replay, _ = json.Marshal(part.ThoughtSignature) // 字符串编码不会失败。
					call.ReplayProtocol = provider.GeminiGenerateContent
				}
				if err := emit(provider.Event{ToolCall: call}); err != nil {
					return err
				}
				hasToolCall = true
			}
		}
		if candidate.FinishReason != "" {
			finishReason = candidate.FinishReason
		}
		return nil
	})
	if err != nil {
		return provider.Result{}, err
	}
	if finishReason == "" {
		return provider.Result{}, errors.New("gemini stream ended without finishReason")
	}

	// 3. 正常 EOF 后统一结束原因，只有完整读完流才算成功。
	switch finishReason {
	case "STOP":
		result.StopReason = provider.StopEnd
		if hasToolCall {
			result.StopReason = provider.StopToolUse
		}
	case "MAX_TOKENS":
		result.StopReason = provider.StopMaxTokens
	default:
		result.StopReason = provider.StopReason(finishReason)
	}
	return result, nil
}

// GenerateContent 复用 Gemini 流式生成与模型列表的连接。
type GenerateContent struct {
	connection *transport.Connection
}

// NewGenerateContent 构造 Gemini 策略，连接无效时返回校验错误。
func NewGenerateContent(connection provider.Connection, httpClient *http.Client) (*GenerateContent, error) {
	headers := http.Header{"X-Goog-Api-Key": {connection.APIKey}}
	httpConnection, err := transport.NewConnection(connection.BaseURL, connection.APIKey, true, headers, httpClient)
	if err != nil {
		return nil, err
	}

	return &GenerateContent{connection: httpConnection}, nil
}

// Stream 提交 Gemini 生成请求，并按事件顺序交付正文与工具调用。
func (c *GenerateContent) Stream(ctx context.Context, request provider.Request, emit func(provider.Event) error) (provider.Result, error) {
	// 1. 校验消息并编码 Gemini 请求，模型 ID 写入请求地址。
	if err := provider.ValidateRequest(request); err != nil {
		return provider.Result{}, err
	}
	body, err := geminiBody(request)
	if err != nil {
		return provider.Result{}, err
	}

	// 2. 发起 SSE 请求，响应成功后逐事件交付内容。
	stream, err := c.connection.OpenStream(ctx, c.geminiURL(request.Model), transport.SSE, body)
	if err != nil {
		return provider.Result{}, err
	}
	defer func() { _ = stream.Close() }()
	return c.streamGemini(stream, emit)
}

// ListModels 逐页读取 Gemini 模型 ID，并移除资源名称的 models/ 前缀。
func (c *GenerateContent) ListModels(ctx context.Context) ([]string, string, error) {
	return c.connection.ListModels(ctx, "models", "pageToken", func(list transport.ModelPage) ([]string, string, error) {
		if list.Models == nil {
			return nil, "", transport.ErrMissingModelList
		}

		ids := make([]string, 0, len(list.Models))
		for _, model := range list.Models {
			ids = append(ids, strings.TrimPrefix(model.Name, "models/"))
		}
		return ids, list.NextPageToken, nil
	})
}
