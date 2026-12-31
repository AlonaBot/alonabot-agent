package ollama

import (
	"cmp"
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
)

const (
	ollamaEndpoint = "api/chat"
	ollamaAccept   = "application/x-ndjson"
)

// OllamaProvider 复用 Ollama 聊天与模型列表的连接。
type OllamaProvider struct {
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
	state := ollamaStream{emit: transport.CancelableEmit(ctx, emit), connection: c.connection}
	if c.connection.NonStreaming {
		body["stream"] = false
		var chunk ollamaChunk
		if err := c.connection.Complete(ctx, c.connection.Endpoint(ollamaEndpoint), body, &chunk); err != nil {
			return provider.Result{}, err
		}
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
	return state.read(stream)
}

// ShowModel 从已列出的模型详情读取架构对应的上下文长度。
func (c *OllamaProvider) ShowModel(ctx context.Context, id string) (int, error) {
	var details struct {
		Metadata map[string]json.RawMessage `json:"model_info"`
	}
	if err := c.connection.SingleJSON(ctx, "api/show", map[string]string{"model": id}, &details); err != nil {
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
		return transport.ListedModels(list.Models, "", func(entry transport.ModelEntry) string {
			return cmp.Or(entry.Model, entry.Name)
		})
	})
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
