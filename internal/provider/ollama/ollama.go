package ollama

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
)

// Ollama Chat 终止块的结束原因。
const (
	doneReasonStop   = "stop"
	doneReasonLength = "length"
)

const (
	ollamaEndpoint = "api/chat"
	ollamaAccept   = "application/x-ndjson"
)

// OllamaProvider 复用 Ollama 聊天与模型列表的连接，认证密钥可省略。
type OllamaProvider struct {
	provider.Provider

	connection *transport.Connection
}

// NewOllamaProvider 构造 Ollama 策略，地址无效时返回校验错误。
func NewOllamaProvider(connection provider.Connection, httpClient *http.Client) (*OllamaProvider, error) {
	httpConnection, err := transport.NewConnection(connection.BaseURL, connection.APIKey, false, transport.BearerHeaders(connection.APIKey), httpClient)
	if err != nil {
		return nil, err
	}

	return &OllamaProvider{connection: httpConnection}, nil
}

// Stream 提交 Ollama 聊天请求，逐行交付正文与完整工具调用。
func (c *OllamaProvider) Stream(ctx context.Context, request provider.Request, emit func(provider.Event) error) (provider.Result, error) {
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
func (c *OllamaProvider) ListModels(ctx context.Context) ([]string, string, error) {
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

// streamOllama 逐行读取 NDJSON，交付完整内容并要求收到终止标记。
func (c *OllamaProvider) streamOllama(r io.Reader, emit func(provider.Event) error) (provider.Result, error) {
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
				case doneReasonStop:
					result.StopReason = provider.StopEnd
					if toolUsed {
						result.StopReason = provider.StopToolUse
					}
				case doneReasonLength:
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
