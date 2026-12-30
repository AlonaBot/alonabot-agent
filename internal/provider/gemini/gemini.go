package gemini

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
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

// defaultAPIVersion 是地址未写版本号时使用的 Gemini API 版本，与官方 SDK 的默认值一致。
const defaultAPIVersion = "v1beta"

// apiVersion 匹配地址路径中的版本段，例如 v1、v1beta。
var apiVersion = regexp.MustCompile(`/v\d+(?:alpha|beta)?\d*(?:/|$)`)

// NewGeminiProvider 构造 Gemini 策略，地址缺少版本号时补上默认版本，连接无效时返回校验错误。
func NewGeminiProvider(connection provider.Connection, httpClient *http.Client) (*GeminiProvider, error) {
	if address, err := url.Parse(connection.BaseURL); err == nil && !apiVersion.MatchString(address.Path) {
		connection.BaseURL = address.JoinPath(defaultAPIVersion).String()
	}
	headers := http.Header{}
	if connection.APIKey != "" {
		headers.Set("X-Goog-Api-Key", connection.APIKey)
	}
	httpConnection, err := transport.NewConnection(connection, headers, httpClient)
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

	// 2. 完整响应与 SSE 数据块共用候选项和签名解析。
	if c.connection.NonStreaming {
		var chunk geminiChunk
		if err := c.connection.Complete(ctx, c.connection.Endpoint("models", url.PathEscape(request.Model)+":generateContent"), body, &chunk); err != nil {
			return provider.Result{}, err
		}
		state := geminiStream{emit: transport.CancelableEmit(ctx, emit), connection: c.connection}
		if err := state.consume(chunk); err != nil {
			return state.result, err
		}
		return state.finish()
	}
	stream, err := c.connection.OpenStream(ctx, c.geminiURL(request.Model), transport.SSE, body)
	if err != nil {
		return provider.Result{}, err
	}
	defer func() { _ = stream.Close() }()
	return c.streamGemini(stream, emit)
}

// ListModels 逐页读取 Gemini 模型 ID，并移除资源名称的 models/ 前缀。
func (c *GeminiProvider) ListModels(ctx context.Context) ([]provider.ListedModel, string, error) {
	return c.connection.ListModels(ctx, "models", "pageToken", func(list transport.ModelPage) ([]provider.ListedModel, string, error) {
		if list.Models == nil {
			return nil, "", transport.ErrMissingModelList
		}

		ids := make([]provider.ListedModel, 0, len(list.Models))
		for _, model := range list.Models {
			ids = append(ids, model.Listed(strings.TrimPrefix(model.Name, "models/")))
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

// streamGemini 逐个读取 SSE 数据块，完整读取流后核对候选项的结束原因。
func (c *GeminiProvider) streamGemini(r io.Reader, emit func(provider.Event) error) (provider.Result, error) {
	state := geminiStream{emit: emit, connection: c.connection}
	if err := transport.ReadSSE(r, state.chunk); err != nil {
		return state.result, err
	}

	return state.finish()
}

// geminiStream 保存一次 Gemini 流的累计用量、候选项结束原因和工具状态。
type geminiStream struct {
	candidates   *int
	emit         func(provider.Event) error
	connection   *transport.Connection
	result       provider.Result
	finishReason string
	hasToolCall  bool
}

// chunk 处理一个 SSE 数据块，按顺序记录错误、用量及首个候选项。
func (s *geminiStream) chunk(_, data string) error {
	var chunk geminiChunk
	if err := json.Unmarshal([]byte(data), &chunk); err != nil {
		return fmt.Errorf("decode Gemini stream event: %w", err)
	}
	return s.consume(chunk)
}

// consume 处理完整响应或一次增量，保留结束原因之后的最终用量。
func (s *geminiStream) consume(chunk geminiChunk) error {
	// 1. 读取事件级错误与用量。
	if len(chunk.Error) > 0 {
		return fmt.Errorf("gemini provider reported an error%s", s.connection.DescribeError(chunk.Error))
	}
	if usage := chunk.UsageMetadata; usage != nil {
		if s.result.Usage == nil {
			s.result.Usage = &provider.Usage{}
		}
		u := s.result.Usage
		if usage.PromptTokenCount != nil {
			u.InputTokens = usage.PromptTokenCount
		}
		if usage.CachedContentTokenCount != nil {
			u.CacheReadTokens = usage.CachedContentTokenCount
		}
		if usage.ThoughtsTokenCount != nil {
			u.ReasoningTokens = usage.ThoughtsTokenCount
		}
		if usage.CandidatesTokenCount != nil {
			s.candidates = usage.CandidatesTokenCount
		}
		if s.candidates != nil {
			u.OutputTokens = new(*s.candidates)
			if u.ReasoningTokens != nil {
				*u.OutputTokens += *u.ReasoningTokens
			}
		}
	}
	if len(chunk.Candidates) == 0 {
		if reason := chunk.PromptFeedback.BlockReason; reason != "" {
			raw, _ := json.Marshal(reason) // 字符串编码不会失败。
			return fmt.Errorf("gemini provider blocked the prompt%s", s.connection.DescribeError(raw))
		}
		return nil
	}

	// 2. 按首个候选的 part 顺序交付内容，再保存本次结束原因。
	candidate := chunk.Candidates[0]
	for _, part := range candidate.Content.Parts {
		if err := s.part(part); err != nil {
			return err
		}
	}
	if candidate.FinishReason != "" {
		s.finishReason = candidate.FinishReason
	}
	return nil
}

// part 将思考片段的文本累积到 Result.Reasoning，其他片段依次回调正文和工具调用。
func (s *geminiStream) part(part geminiPart) error {
	if part.Thought {
		s.result.Reasoning += part.Text
		return nil
	}

	if data := part.InlineData; data != nil {
		if data.MIME == "" || len(data.Data) == 0 || part.Text != "" || part.FunctionCall != nil {
			return errors.New("invalid Gemini inline media")
		}
		return s.emit(provider.Event{Media: &provider.InlineAttachment{MediaType: data.MIME, Bytes: data.Data}})
	}
	if part.Text != "" {
		if err := s.emit(provider.Event{Text: part.Text}); err != nil {
			return err
		}
	}
	if part.FunctionCall != nil {
		return s.toolCall(part)
	}
	return nil
}

// toolCall 校验并交付完整工具调用，附上同协议重放签名。
func (s *geminiStream) toolCall(part geminiPart) error {
	// 1. 校验工具参数并生成缺失的调用编号。
	function := part.FunctionCall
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

	// 2. 签名随对应调用交付，回调成功后记录工具状态。
	if part.ThoughtSignature != "" {
		call.Replay, _ = json.Marshal(part.ThoughtSignature) // 字符串编码不会失败。
		call.ReplayProtocol = provider.GeminiGenerateContent
	}
	if err := s.emit(provider.Event{ToolCall: call}); err != nil {
		return err
	}
	s.hasToolCall = true
	return nil
}

// finish 在完整读取 SSE 后映射结束原因，缺少结束原因时报告错误。
func (s *geminiStream) finish() (provider.Result, error) {
	if s.finishReason == "" {
		return s.result, errors.New("gemini stream ended without finishReason")
	}

	switch s.finishReason {
	case finishReasonStop:
		s.result.StopReason = provider.StopEnd
		if s.hasToolCall {
			s.result.StopReason = provider.StopToolUse
		}
	case finishReasonMaxTokens:
		s.result.StopReason = provider.StopMaxTokens
	default:
		s.result.StopReason = provider.StopReason(s.finishReason)
	}
	return s.result, nil
}
