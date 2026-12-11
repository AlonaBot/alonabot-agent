package ollama

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
)

const (
	ollamaEndpoint = "api/chat"
	ollamaAccept   = "application/x-ndjson"
)

// ollamaBody 构造 Ollama 聊天消息、工具声明和输出上限。
func ollamaBody(request provider.Request) (map[string]any, error) {
	// 1. 保持消息顺序，将工具结果关联到此前的调用名称。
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
	PromptEvalCount int             `json:"prompt_eval_count"`
	EvalCount       *int            `json:"eval_count"` // 显式 0 也表示 Provider 返回了用量。
	Error           json.RawMessage `json:"error"`
}

// streamOllama 逐行读取 NDJSON，交付完整内容并要求收到终止标记。
func (c *Chat) streamOllama(r io.Reader, emit func(provider.Event) error) (provider.Result, error) {
	reader := bufio.NewReader(r)
	toolUsed := false
	for {
		// 1. 按行读取；末行即使没有换行也参与解析。
		line, readErr := reader.ReadBytes('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return provider.Result{}, fmt.Errorf("read Ollama stream: %w", readErr)
		}
		if len(bytes.TrimSpace(line)) > 0 {
			var chunk *ollamaChunk
			if err := json.Unmarshal(line, &chunk); err != nil {
				return provider.Result{}, fmt.Errorf("decode Ollama stream line: %w", err)
			}
			if chunk == nil {
				return provider.Result{}, errors.New("ollama stream line must be a JSON object")
			}
			if len(chunk.Error) > 0 {
				return provider.Result{}, fmt.Errorf("ollama provider reported an error%s", c.connection.DescribeError(chunk.Error))
			}

			// 2. 先交出本行内容，再处理终止标记，避免丢失终止行的输出。
			if chunk.Message.Content != "" {
				if err := emit(provider.Event{Text: chunk.Message.Content}); err != nil {
					return provider.Result{}, err
				}
			}
			for _, item := range chunk.Message.ToolCalls {
				function := item.Function
				if function.Name == "" || !transport.IsJSONObject(function.Arguments) {
					return provider.Result{}, errors.New("invalid tool call in Ollama stream")
				}
				call := &provider.ToolCall{ID: provider.NewToolCallID(), Name: function.Name, Arguments: function.Arguments}
				if err := emit(provider.Event{ToolCall: call}); err != nil {
					return provider.Result{}, err
				}
				toolUsed = true
			}
			if chunk.Done {
				result := provider.Result{StopReason: provider.StopReason(chunk.DoneReason)}
				switch chunk.DoneReason {
				case "stop":
					result.StopReason = provider.StopEnd
					if toolUsed {
						result.StopReason = provider.StopToolUse
					}
				case "length":
					result.StopReason = provider.StopMaxTokens
				}
				if chunk.EvalCount != nil {
					result.Usage = &provider.Usage{InputTokens: chunk.PromptEvalCount, OutputTokens: *chunk.EvalCount}
				}
				return result, nil
			}
		}
		if errors.Is(readErr, io.EOF) {
			return provider.Result{}, errors.New("ollama stream ended without done")
		}
	}
}

// Chat 复用 Ollama 聊天与模型列表的连接，认证密钥可省略。
type Chat struct {
	connection *transport.Connection
}

// NewChat 构造 Ollama 策略，地址无效时返回校验错误。
func NewChat(connection provider.Connection, httpClient *http.Client) (*Chat, error) {
	httpConnection, err := transport.NewConnection(connection.BaseURL, connection.APIKey, false, transport.BearerHeaders(connection.APIKey), httpClient)
	if err != nil {
		return nil, err
	}

	return &Chat{connection: httpConnection}, nil
}

// Stream 提交 Ollama 聊天请求，逐行交付正文与完整工具调用。
func (c *Chat) Stream(ctx context.Context, request provider.Request, emit func(provider.Event) error) (provider.Result, error) {
	// 1. 校验消息并编码 Ollama 请求。
	if err := provider.ValidateRequest(request); err != nil {
		return provider.Result{}, err
	}
	body, err := ollamaBody(request)
	if err != nil {
		return provider.Result{}, err
	}

	// 2. 发起 NDJSON 请求并按行读取，收到终止标记后结束。
	stream, err := c.connection.OpenStream(ctx, c.connection.Endpoint(ollamaEndpoint), ollamaAccept, body)
	if err != nil {
		return provider.Result{}, err
	}
	defer func() { _ = stream.Close() }()
	return c.streamOllama(stream, emit)
}

// ListModels 读取 Ollama 模型，优先用 model 字段作为 ID。
func (c *Chat) ListModels(ctx context.Context) ([]string, string, error) {
	return c.connection.ListModels(ctx, "api/tags", "", func(list transport.ModelPage) ([]string, string, error) {
		if list.Models == nil {
			return nil, "", transport.ErrMissingModelList
		}

		ids := make([]string, 0, len(list.Models))
		for _, model := range list.Models {
			id := model.Model
			if id == "" {
				id = model.Name
			}
			ids = append(ids, id)
		}
		return ids, "", nil
	})
}
