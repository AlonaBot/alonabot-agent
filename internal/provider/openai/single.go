package openai

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"slices"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/ai/rerank"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// OpenAI 语音合成响应支持的音频和二进制媒体类型。
const (
	audioMediaTypePrefix = "audio/"
	binaryMediaType      = "application/octet-stream"
)

// singleUsage 保留转写、重排和决策响应中的可选计数。
type singleUsage struct {
	Input  *int `json:"input_tokens"`
	Output *int `json:"output_tokens"`
}

func (usage singleUsage) tokens() *provider.Usage {
	if usage.Input == nil && usage.Output == nil {
		return nil
	}
	return &provider.Usage{InputTokens: usage.Input, OutputTokens: usage.Output}
}

// Transcribe 向当前模型提交音频并返回转写正文。
func (c *singleCalls) Transcribe(ctx context.Context, model string, audio []byte, mediaType, filename string) (string, *provider.Usage, error) {
	// 1. 保留调用方的文件名，缺省时用音频类型生成扩展名。
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := c.connection.WriteFormFields(form); err != nil {
		return "", nil, fmt.Errorf("write transcription fields: %w", err)
	}
	if err := form.WriteField("model", model); err != nil {
		return "", nil, err
	}
	if filename == "" {
		media, _, _ := strings.Cut(mediaType, ";")
		extension := strings.TrimPrefix(strings.ToLower(media), audioMediaTypePrefix)
		switch extension {
		case "mpeg":
			extension = "mp3"
		case "x-wav", "wave":
			extension = "wav"
		case "mp4", "x-m4a":
			extension = "m4a"
		}
		filename = "audio." + extension
	}
	file, err := form.CreateFormFile("file", filename)
	if err != nil {
		return "", nil, err
	}
	if _, err := file.Write(audio); err != nil {
		return "", nil, err
	}
	if err := form.Close(); err != nil {
		return "", nil, err
	}

	// 2. 允许静音音频返回空文本，缺失字段则视为协议错误。
	response, err := c.connection.SingleRequest(ctx, "audio/transcriptions", form.FormDataContentType(), &body)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = response.Body.Close() }()
	var result struct {
		Text  *string
		Usage singleUsage
	}
	if err := c.connection.DecodeJSON(response.Body, &result); err != nil {
		return "", nil, err
	}
	if result.Text == nil {
		return "", result.Usage.tokens(), errors.New("provider response is missing transcription text")
	}
	return *result.Text, result.Usage.tokens(), nil
}

// Synthesize 提交待合成文本并返回原始音频及媒体类型。
func (c *singleCalls) Synthesize(ctx context.Context, model, text, voice string) ([]byte, string, *provider.Usage, error) {
	if voice == "" {
		voice = "alloy"
	}
	request := map[string]string{"model": model, "input": text, "voice": voice}
	response, err := c.connection.PostJSON(ctx, "audio/speech", request)
	if err != nil {
		return nil, "", nil, err
	}
	defer func() { _ = response.Body.Close() }()
	audio, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, "", nil, fmt.Errorf("read provider audio: %w", c.connection.SafeRequestError(err))
	}
	mime := response.Header.Get("Content-Type")
	if len(audio) == 0 || !strings.HasPrefix(mime, audioMediaTypePrefix) && mime != binaryMediaType {
		return nil, "", nil, errors.New("provider response is missing audio")
	}
	return audio, mime, nil, nil
}

// Embed 发起一次向量请求，校验序号后返回与输入同序的向量及可选用量。
func (c *singleCalls) Embed(ctx context.Context, model string, texts []string, dimensions int) ([][]float32, *provider.Usage, error) {
	request := map[string]any{"model": model, "input": texts, "encoding_format": "float"}
	if dimensions != 0 {
		request["dimensions"] = dimensions
	}
	var result struct {
		Vectors []struct {
			Index     *int
			Embedding []float32
		} `json:"data"`
		Usage *struct {
			PromptTokens *int `json:"prompt_tokens"`
		}
	}
	if err := c.connection.SingleJSON(ctx, "embeddings", request, &result); err != nil {
		return nil, nil, err
	}
	var usage *provider.Usage
	if result.Usage != nil && result.Usage.PromptTokens != nil {
		usage = &provider.Usage{InputTokens: result.Usage.PromptTokens}
	}
	if len(result.Vectors) != len(texts) {
		return nil, usage, errors.New("provider response must include an embedding vector for each input")
	}
	vectors := make([][]float32, len(texts))
	for _, entry := range result.Vectors {
		if entry.Index == nil || *entry.Index < 0 || *entry.Index >= len(texts) || vectors[*entry.Index] != nil || len(entry.Embedding) == 0 {
			return nil, usage, errors.New("provider returned an invalid embedding vector index or value")
		}
		vectors[*entry.Index] = entry.Embedding
	}
	return vectors, usage, nil
}

// Rerank 按相关性降序返回的输入序号与分数。
func (c *singleCalls) Rerank(ctx context.Context, model string, query string, texts []string) ([]rerank.RankedDocument, *provider.Usage, error) {
	request := map[string]any{"model": model, "query": query, "documents": texts}
	var result struct {
		Usage   singleUsage
		Results []struct {
			Index *int     `json:"index"`
			Score *float64 `json:"relevance_score"`
		}
	}
	if err := c.connection.SingleJSON(ctx, "rerank", request, &result); err != nil {
		return nil, nil, err
	}
	if result.Results == nil || len(result.Results) != len(texts) {
		return nil, result.Usage.tokens(), errors.New("provider response must include a rerank result for each document")
	}
	seen := make([]bool, len(texts))
	ranked := make([]rerank.RankedDocument, 0, len(result.Results))
	for _, item := range result.Results {
		if item.Index == nil || *item.Index < 0 || *item.Index >= len(texts) || seen[*item.Index] || item.Score == nil {
			return nil, result.Usage.tokens(), errors.New("provider returned an invalid rerank result")
		}
		seen[*item.Index] = true
		ranked = append(ranked, rerank.RankedDocument{Index: *item.Index, Score: *item.Score})
	}
	slices.SortStableFunc(ranked, func(a, b rerank.RankedDocument) int { return cmp.Compare(b.Score, a.Score) })
	return ranked, result.Usage.tokens(), nil
}
