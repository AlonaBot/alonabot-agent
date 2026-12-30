package models

import (
	"context"
	"fmt"

	aiapi "github.com/AlonaBot/AlonaBot/sdk/ai"
	"github.com/AlonaBot/AlonaBot/sdk/ai/rerank"
	"github.com/AlonaBot/AlonaBot/sdk/ai/speech"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// finishRequest 单次服务只上报进入 HTTP 客户端的调用。对话决策由 RetryStream 上报。
func (s *Registry) finishRequest(ctx context.Context, call *requestRecord, usage *provider.Usage, err error, request, response string) {
	if !call.wire.Sent {
		return
	}
	report := call.report(usage, err)
	report.Body.Request, report.Body.Response = request, response
	s.requestRun(ctx).Send(call.start, report)
}

func serviceError(operation string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", errcode.Unavailable.Errorf("provider %s failed", operation), err)
}

// Transcribe 保留原始文件名和媒体类型，仅记录转写文本。
func (s *Registry) Transcribe(ctx context.Context, m *Model, audio []byte, part aiapi.MediaPart) (speech.TranscribeResponse, error) {
	call := m.startRequest(m, 0, "")
	text, usage, err := m.Provider.strategy.(provider.Transcriber).Transcribe(call.wire.Context(ctx), m.Model, audio, part.MIME, part.Filename)
	s.finishRequest(ctx, &call, usage, err, "", text)
	return speech.TranscribeResponse{Usage: reportedUsage(usage), Text: text, Model: m.Name}, serviceError("transcription", err)
}

// Synthesize 优先使用请求声音，仅记录待合成文本。
func (s *Registry) Synthesize(ctx context.Context, m *Model, text, voice string) ([]byte, string, aiapi.Usage, error) {
	if voice == "" {
		voice = m.Voice
	}
	call := m.startRequest(m, 0, "")
	audio, mime, usage, err := m.Provider.strategy.(provider.Synthesizer).Synthesize(call.wire.Context(ctx), m.Model, text, voice)
	s.finishRequest(ctx, &call, usage, err, text, "")
	return audio, mime, reportedUsage(usage), serviceError("speech synthesis", err)
}

// Rerank 保留供应商策略校验并按分数排好序的文档下标。
func (s *Registry) Rerank(ctx context.Context, m *Model, query string, documents []string) (rerank.Response, error) {
	call := m.startRequest(m, 0, "")
	results, usage, err := m.Provider.strategy.(provider.Reranker).Rerank(call.wire.Context(ctx), m.Model, query, documents)
	s.finishRequest(ctx, &call, usage, err, query, snapshotJSON(results))
	return rerank.Response{Usage: reportedUsage(usage), Results: results, Model: m.Name}, serviceError("reranking", err)
}

// reportedUsage 保留供应商缺报与明确零值的区别。
func reportedUsage(u *provider.Usage) aiapi.Usage {
	if u == nil {
		return aiapi.Usage{}
	}
	return aiapi.Usage(*u)
}
