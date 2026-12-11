package gemini

import (
	"context"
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

// Gemini GenerateContent 候选项的结束原因。
const (
	finishReasonStop      = "STOP"
	finishReasonMaxTokens = "MAX_TOKENS"
)

// GeminiProvider 复用 Gemini 流式生成与模型列表的连接。
type GeminiProvider struct {
	provider.Provider

	connection *transport.Connection
}

// NewGeminiProvider 构造 Gemini 策略，连接无效时返回校验错误。
func NewGeminiProvider(connection provider.Connection, httpClient *http.Client) (*GeminiProvider, error) {
	headers := http.Header{"X-Goog-Api-Key": {connection.APIKey}}
	httpConnection, err := transport.NewConnection(connection.BaseURL, connection.APIKey, true, headers, httpClient)
	if err != nil {
		return nil, err
	}

	return &GeminiProvider{connection: httpConnection}, nil
}

// Stream 提交 Gemini 生成请求，并按事件顺序交付正文与工具调用。
func (c *GeminiProvider) Stream(ctx context.Context, request provider.Request, emit func(provider.Event) error) (provider.Result, error) {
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
func (c *GeminiProvider) ListModels(ctx context.Context) ([]string, string, error) {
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

// geminiURL 在已校验的基础地址上构造 Gemini 流式请求地址。
func (c *GeminiProvider) geminiURL(model string) *url.URL {
	target := c.connection.Endpoint("models", url.PathEscape(model)+":streamGenerateContent")
	target.RawQuery = "alt=sse"
	return target
}

// streamGemini 解析 Gemini 流式块并交付文本及工具调用，保留部分用量和上游错误。
func (c *GeminiProvider) streamGemini(r io.Reader, emit func(provider.Event) error) (provider.Result, error) {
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
	case finishReasonStop:
		result.StopReason = provider.StopEnd
		if hasToolCall {
			result.StopReason = provider.StopToolUse
		}
	case finishReasonMaxTokens:
		result.StopReason = provider.StopMaxTokens
	default:
		result.StopReason = provider.StopReason(finishReason)
	}
	return result, nil
}
