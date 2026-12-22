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
	"strings"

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

// OllamaProvider 复用 Ollama 聊天与模型列表的连接。
type OllamaProvider struct {
	provider.Provider

	connection *transport.Connection
}

// NewOllamaProvider 构造 Ollama 策略，地址无效时返回校验错误。
func NewOllamaProvider(connection provider.Connection, httpClient *http.Client) (*OllamaProvider, error) {
	httpConnection, err := transport.NewConnection(connection, transport.BearerHeaders(connection.APIKey), httpClient)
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

	// 2. 完整响应直接作为终止块处理，流式响应按行读取。
	if c.connection.NonStreaming {
		body["stream"] = false
		var chunk ollamaChunk
		if err := c.connection.Complete(ctx, c.connection.Endpoint(ollamaEndpoint), body, &chunk); err != nil {
			return provider.Result{}, err
		}
		state := ollamaStream{emit: transport.CancelableEmit(ctx, emit), connection: c.connection}
		if err := state.consume(&chunk); err != nil {
			return state.result, err
		}
		return state.finish()
	}
	stream, err := c.connection.OpenStream(ctx, c.connection.Endpoint(ollamaEndpoint), ollamaAccept, body)
	if err != nil {
		return provider.Result{}, err
	}
	defer func() { _ = stream.Close() }()
	return c.streamOllama(stream, emit)
}

// ShowModel 从已列出的模型详情读取架构对应的上下文长度。
func (c *OllamaProvider) ShowModel(ctx context.Context, id string) (int, error) {
	body, err := json.Marshal(map[string]string{"model": id})
	if err != nil {
		return 0, err
	}
	res, err := c.connection.RequestOnce(ctx, http.MethodPost, c.connection.Endpoint("api/show"), "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	defer func() { _ = res.Body.Close() }()
	if transport.FailedStatus(res.StatusCode) {
		return 0, c.connection.SingleStatusError(res)
	}
	var details struct {
		Metadata map[string]json.RawMessage `json:"model_info"`
	}
	if err := c.connection.DecodeJSON(res.Body, &details); err != nil {
		return 0, err
	}
	var architecture string
	if raw := details.Metadata["general.architecture"]; raw != nil {
		if err := json.Unmarshal(raw, &architecture); err != nil {
			return 0, err
		}
	}
	for key, raw := range details.Metadata {
		if key == architecture+".context_length" || architecture == "" && strings.HasSuffix(key, ".context_length") {
			var n int
			err := json.Unmarshal(raw, &n)
			return n, err
		}
	}
	return 0, nil
}

// ListModels 读取 Ollama 模型，优先用 model 字段作为 ID。
func (c *OllamaProvider) ListModels(ctx context.Context) ([]provider.ListedModel, string, error) {
	return c.connection.ListModels(ctx, "api/tags", "", func(list transport.ModelPage) ([]provider.ListedModel, string, error) {
		if list.Models == nil {
			return nil, "", transport.ErrMissingModelList
		}

		ids := make([]provider.ListedModel, 0, len(list.Models))
		for _, model := range list.Models {
			id := model.Model
			if id == "" {
				id = model.Name
			}
			ids = append(ids, model.Listed(id))
		}
		return ids, "", nil
	})
}

// streamOllama 逐行读取 NDJSON，交付完整内容并要求收到终止标记。
func (c *OllamaProvider) streamOllama(r io.Reader, emit func(provider.Event) error) (provider.Result, error) {
	reader := bufio.NewReader(r)
	state := ollamaStream{emit: emit, connection: c.connection}
	for {
		// 1. 读取下一行，非 EOF 读取失败立即返回。
		line, readErr := reader.ReadBytes('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return state.result, fmt.Errorf("read Ollama stream: %w", readErr)
		}

		// 2. 末行即使没有换行也参与解析，先交付内容再判断是否结束。
		if len(bytes.TrimSpace(line)) > 0 {
			if err := state.chunk(line); err != nil {
				return state.result, err
			}
		}
		if state.done || errors.Is(readErr, io.EOF) {
			return state.finish()
		}
	}
}

// ollamaStream 保存一次 Ollama 流的工具状态和终止行结果。
type ollamaStream struct {
	emit       func(provider.Event) error
	connection *transport.Connection
	result     provider.Result
	toolUsed   bool
	done       bool
}

// chunk 解码一行 NDJSON，先交付内容再记录终止结果。
func (s *ollamaStream) chunk(line []byte) error {
	var chunk *ollamaChunk
	if err := json.Unmarshal(line, &chunk); err != nil {
		return fmt.Errorf("decode Ollama stream line: %w", err)
	}
	if chunk == nil {
		return errors.New("ollama stream line must be a JSON object")
	}
	return s.consume(chunk)
}

// consume 交付完整消息或增量，终止块同时携带用量。
func (s *ollamaStream) consume(chunk *ollamaChunk) error {
	// 1. 识别上游错误。
	if len(chunk.Error) > 0 {
		return fmt.Errorf("ollama provider reported an error%s", s.connection.DescribeError(chunk.Error))
	}

	// 2. 先交出本行内容，再处理终止标记，避免丢失终止行的输出。
	s.result.Reasoning += chunk.Message.Thinking
	if chunk.EvalCount != nil || chunk.PromptEvalCount != nil {
		if s.result.Usage == nil {
			s.result.Usage = &provider.Usage{}
		}
		if chunk.PromptEvalCount != nil {
			s.result.Usage.InputTokens = chunk.PromptEvalCount
		}
		if chunk.EvalCount != nil {
			s.result.Usage.OutputTokens = chunk.EvalCount
		}
	}
	if chunk.Message.Content != "" {
		if err := s.emit(provider.Event{Text: chunk.Message.Content}); err != nil {
			return err
		}
	}
	for _, item := range chunk.Message.ToolCalls {
		if err := s.toolCall(item.Function.Name, item.Function.Arguments); err != nil {
			return err
		}
	}
	if chunk.Done {
		s.complete(chunk)
	}
	return nil
}

// toolCall 校验并交付本行的一个完整工具调用。
func (s *ollamaStream) toolCall(name string, arguments json.RawMessage) error {
	if name == "" || !transport.IsJSONObject(arguments) {
		return errors.New("invalid tool call in Ollama stream")
	}

	call := &provider.ToolCall{ID: provider.NewToolCallID(), Name: name, Arguments: arguments}
	if err := s.emit(provider.Event{ToolCall: call}); err != nil {
		return err
	}
	s.toolUsed = true
	return nil
}

// complete 按工具状态映射终止行的结束原因，并保留上游返回的用量。
func (s *ollamaStream) complete(chunk *ollamaChunk) {
	s.result.StopReason = provider.StopReason(chunk.DoneReason)
	switch chunk.DoneReason {
	case doneReasonStop:
		s.result.StopReason = provider.StopEnd
		if s.toolUsed {
			s.result.StopReason = provider.StopToolUse
		}
	case doneReasonLength:
		s.result.StopReason = provider.StopMaxTokens
	}
	s.done = true
}

// finish 在收到终止行后返回结果，提前 EOF 时报告错误。
func (s *ollamaStream) finish() (provider.Result, error) {
	if !s.done {
		return s.result, errors.New("ollama stream ended without done")
	}

	return s.result, nil
}

// Embed 按输入顺序返回 Ollama 向量及可选的提示词用量。
func (c *OllamaProvider) Embed(ctx context.Context, model string, texts []string, dimensions int) ([][]float32, *provider.Usage, error) {
	request := map[string]any{"model": model, "input": texts}
	if dimensions != 0 {
		request["dimensions"] = dimensions
	}
	var result struct {
		Embeddings   [][]float32
		PromptTokens *int `json:"prompt_eval_count"`
	}
	if err := c.connection.SingleJSON(ctx, "api/embed", request, &result); err != nil {
		return nil, nil, err
	}
	return provider.OrderedEmbeddings(result.Embeddings, len(texts), result.PromptTokens)
}
