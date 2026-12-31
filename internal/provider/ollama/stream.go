package ollama

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
)

// Ollama Chat 终止块的结束原因。
const (
	doneReasonStop   = "stop"
	doneReasonLength = "length"
)

// ollamaStream 保存一次 Ollama 流的工具状态和终止行结果。
type ollamaStream struct {
	emit       func(provider.Event) error
	connection *transport.Connection
	result     provider.Result
	toolUsed   bool
	done       bool
}

// read 逐行读取 NDJSON，交付完整内容并要求收到终止标记。
func (s *ollamaStream) read(r io.Reader) (provider.Result, error) {
	reader := bufio.NewReader(r)
	for {
		// 1. 读取下一行，非 EOF 读取失败立即返回。
		line, readErr := reader.ReadBytes('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			return s.result, fmt.Errorf("read Ollama stream: %w", readErr)
		}

		// 2. 末行即使没有换行也参与解析，先交付内容再判断是否结束。
		if len(bytes.TrimSpace(line)) > 0 {
			if err := s.chunk(line); err != nil {
				return s.result, err
			}
		}
		if s.done || errors.Is(readErr, io.EOF) {
			return s.finish()
		}
	}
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
		s.result.UpdateUsage(provider.Usage{InputTokens: chunk.PromptEvalCount, OutputTokens: chunk.EvalCount})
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
	call := &provider.ToolCall{ID: provider.NewToolCallID(), Name: name, Arguments: arguments}
	if !call.Complete() {
		return errors.New("invalid tool call in Ollama stream")
	}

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
