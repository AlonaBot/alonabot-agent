package gemini

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
)

// Gemini GenerateContent 候选项的结束原因。
const (
	finishReasonStop      = "STOP"
	finishReasonMaxTokens = "MAX_TOKENS"
)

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
		s.candidates = cmp.Or(usage.CandidatesTokenCount, s.candidates)
		s.result.UpdateUsage(provider.Usage{InputTokens: usage.PromptTokenCount, CacheReadTokens: usage.CachedContentTokenCount, ReasoningTokens: usage.ThoughtsTokenCount})
		s.result.Usage.OutputTokens = transport.TokenTotal(s.candidates, s.result.Usage.ReasoningTokens)
	}
	if len(chunk.Candidates) == 0 {
		if reason := chunk.PromptFeedback.BlockReason; reason != "" {
			return fmt.Errorf("gemini provider blocked the prompt%s", s.connection.ErrorMessage(reason))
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
	if call.ID == "" {
		call.ID = provider.NewToolCallID()
	}
	if !call.Complete() {
		return errors.New("invalid tool call in Gemini stream")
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
