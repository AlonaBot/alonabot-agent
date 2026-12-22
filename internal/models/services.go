package models

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// finishRequest 记录供应商实际报告的用量，即使响应内容未通过校验也保留两种错误。
func (m *Model) finishRequest(ctx context.Context, operation string, usage *provider.Usage, err error) error {
	if err != nil {
		err = fmt.Errorf("%w: %w", errcode.Unavailable.Errorf("provider %s failed", operation), err)
	}
	if usage == nil {
		return err
	}
	db, recordErr := gormdb.Open(ctx)
	if recordErr == nil {
		recordErr = RecordUsage(ctx, db, m.Name, time.Now(), usage)
	}
	if recordErr != nil {
		return errors.Join(err, fmt.Errorf("%w: %w", ErrModelUsage, recordErr))
	}
	return err
}

// Transcribe 保留原始文件名和媒体类型，用量写入失败时仍返回转写正文。
func (m *Model) Transcribe(ctx context.Context, audio []byte, part llm.MediaPart) (llm.TranscribeResponse, error) {
	text, usage, err := m.Provider.strategy.(provider.Transcriber).Transcribe(ctx, m.Model, audio, part.MIME, part.Filename)
	return llm.TranscribeResponse{Text: text, Model: m.Name}, m.finishRequest(ctx, "transcription", usage, err)
}

// Synthesize 优先使用请求声音，用量写入失败时仍交给调用方上传音频。
func (m *Model) Synthesize(ctx context.Context, text, voice string) ([]byte, string, error) {
	if voice == "" {
		voice = m.Voice
	}
	audio, mime, usage, err := m.Provider.strategy.(provider.Synthesizer).Synthesize(ctx, m.Model, text, voice)
	return audio, mime, m.finishRequest(ctx, "speech synthesis", usage, err)
}

// Rerank 保留供应商策略校验并按分数排好序的文档下标。
func (m *Model) Rerank(ctx context.Context, query string, documents []string) (llm.RerankResponse, error) {
	results, usage, err := m.Provider.strategy.(provider.Reranker).Rerank(ctx, m.Model, query, documents)
	return llm.RerankResponse{Results: results, Model: m.Name}, m.finishRequest(ctx, "reranking", usage, err)
}
