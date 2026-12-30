package gemini

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk/ai/decide"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/decision"
)

// Embed 按输入顺序返回向量。单条输入走 embedContent，多条走批量接口；部分中转没有批量接口（HTTP 404），此时改为逐条请求。
func (c *GeminiProvider) Embed(ctx context.Context, model string, texts []string, dimensions int) ([][]float32, *provider.Usage, error) {
	// 1. 每条请求都携带完整模型资源名，并单独声明输出维度。
	requests := make([]map[string]any, len(texts))
	for i, text := range texts {
		request := map[string]any{"model": "models/" + model, "content": map[string]any{"parts": []map[string]string{{"text": text}}}}
		if dimensions != 0 {
			request["embedContentConfig"] = map[string]int{"outputDimensionality": dimensions}
		}
		requests[i] = request
	}
	path := "models/" + url.PathEscape(model)
	if len(requests) == 1 {
		return c.embedEach(ctx, path, requests)
	}

	// 2. 批量响应没有序号，按位置核对向量。
	var result struct {
		Embeddings    []struct{ Values []float32 }
		UsageMetadata struct{ PromptTokenCount *int }
	}
	if err := c.connection.SingleJSON(ctx, path+":batchEmbedContents", map[string]any{"requests": requests}, &result); err != nil {
		if provider.ClassifyError(err).StatusCode == http.StatusNotFound {
			return c.embedEach(ctx, path, requests)
		}
		return nil, nil, err
	}
	vectors := make([][]float32, len(result.Embeddings))
	for i, entry := range result.Embeddings {
		vectors[i] = entry.Values
	}
	return provider.OrderedEmbeddings(vectors, len(texts), result.UsageMetadata.PromptTokenCount)
}

// embedEach 依次提交每条请求并累加用量，只累加已报告的输入令牌。
func (c *GeminiProvider) embedEach(ctx context.Context, path string, requests []map[string]any) ([][]float32, *provider.Usage, error) {
	vectors := make([][]float32, len(requests))
	var tokens *int
	for i, request := range requests {
		var result struct {
			Embedding     struct{ Values []float32 }
			UsageMetadata struct{ PromptTokenCount *int }
		}
		if err := c.connection.SingleJSON(ctx, path+":embedContent", request, &result); err != nil {
			if tokens != nil {
				return nil, &provider.Usage{InputTokens: tokens}, err
			}
			return nil, nil, err
		}
		vectors[i] = result.Embedding.Values
		if count := result.UsageMetadata.PromptTokenCount; count != nil {
			if tokens == nil {
				tokens = new(int)
			}
			*tokens += *count
		}
	}
	return provider.OrderedEmbeddings(vectors, len(requests), tokens)
}

// Transcribe 专用转写模型只接收音频，通用模型另附逐字转写要求。没有人声时返回空文本。
func (c *GeminiProvider) Transcribe(ctx context.Context, model string, audio []byte, mediaType, _ string) (string, *provider.Usage, error) {
	parts := []map[string]any{{"inlineData": map[string]any{"mimeType": mediaType, "data": audio}}}
	if !strings.Contains(strings.ToLower(model), "transcribe") {
		parts = append(parts, map[string]any{"text": "Transcribe the audio verbatim. Return only the transcript."})
	}
	result, usage, err := c.audioParts(ctx, model, parts, nil)
	if err != nil {
		return "", usage, err
	}
	var text strings.Builder
	for _, part := range result {
		if !part.Thought {
			text.WriteString(part.Text)
		}
	}
	return text.String(), usage, nil
}

// Synthesize 合并首个候选中的同格式音频，保留供应商声明的媒体类型，裸 PCM 转为 WAV。
func (c *GeminiProvider) Synthesize(ctx context.Context, model, text, voice string) ([]byte, string, *provider.Usage, error) {
	if voice == "" {
		voice = "Kore"
	}
	generation := map[string]any{"responseModalities": []string{"AUDIO"}, "speechConfig": map[string]any{"voiceConfig": map[string]string{"voice": voice}}}
	result, usage, err := c.audioParts(ctx, model, []map[string]any{{"text": text}}, generation)
	if err != nil {
		return nil, "", usage, err
	}
	var audio []byte
	var mediaType string
	for _, part := range result {
		if part.InlineData == nil {
			continue
		}
		declared := cmp.Or(part.InlineData.MIMEType, provider.AudioWAV)
		if !strings.HasPrefix(declared, "audio/") || mediaType != "" && mediaType != declared {
			return nil, "", usage, errors.New("provider returned inconsistent audio media type")
		}
		mediaType = declared
		audio = append(audio, part.InlineData.Audio...)
	}
	if len(audio) == 0 {
		return nil, "", usage, errors.New("provider response is missing audio")
	}
	if base, parameters, err := mime.ParseMediaType(mediaType); err == nil && base == linearPCM {
		audio, err = waveFile(audio, parameters["rate"])
		return audio, provider.AudioWAV, usage, err
	}
	return audio, mediaType, usage, nil
}

const linearPCM = "audio/l16"

// waveFile 为单声道 16 位小端 PCM 补 WAV 头。Gemini 3.8 之前的语音模型只返回裸 PCM，未声明采样率时为 24 kHz。
func waveFile(samples []byte, declaredRate string) ([]byte, error) {
	const (
		headerSize  = 36 // RIFF 长度字段之后、采样数据之前的字节数
		formatSize  = 16
		pcm         = 1
		channels    = 1
		sampleBytes = 2
	)
	rate, err := strconv.ParseUint(cmp.Or(declaredRate, "24000"), 10, 32)
	if err != nil {
		return nil, fmt.Errorf("parse provider audio sample rate: %w", err)
	}
	file := []byte("RIFF")
	file = binary.LittleEndian.AppendUint32(file, uint32(headerSize+len(samples)))
	file = append(file, "WAVEfmt "...)
	file = binary.LittleEndian.AppendUint32(file, formatSize)
	file = binary.LittleEndian.AppendUint16(file, pcm)
	file = binary.LittleEndian.AppendUint16(file, channels)
	file = binary.LittleEndian.AppendUint32(file, uint32(rate))
	file = binary.LittleEndian.AppendUint32(file, uint32(rate)*channels*sampleBytes)
	file = binary.LittleEndian.AppendUint16(file, channels*sampleBytes)
	file = binary.LittleEndian.AppendUint16(file, sampleBytes*8)
	file = append(file, "data"...)
	file = binary.LittleEndian.AppendUint32(file, uint32(len(samples)))
	return append(file, samples...), nil
}

type audioPart struct {
	Text       string
	Thought    bool
	InlineData *struct {
		MIMEType string
		Audio    []byte `json:"data"`
	}
}

// audioParts 只读取首个候选，保留请求被拦截或生成中断的原因。
func (c *GeminiProvider) audioParts(ctx context.Context, model string, parts []map[string]any, generation map[string]any) ([]audioPart, *provider.Usage, error) {
	body := map[string]any{"contents": []map[string]any{{"role": provider.RoleUser, "parts": parts}}}
	if generation != nil {
		body["generationConfig"] = generation
	}
	var result struct {
		Candidates []struct {
			Content      struct{ Parts []audioPart }
			FinishReason string
		}
		UsageMetadata  struct{ PromptTokenCount, CandidatesTokenCount, ThoughtsTokenCount *int }
		PromptFeedback struct{ BlockReason string }
	}
	if err := c.connection.SingleJSON(ctx, "models/"+url.PathEscape(model)+":generateContent", body, &result); err != nil {
		return nil, nil, err
	}
	counts := result.UsageMetadata
	var usage *provider.Usage
	if counts.PromptTokenCount != nil || counts.CandidatesTokenCount != nil || counts.ThoughtsTokenCount != nil {
		usage = &provider.Usage{InputTokens: counts.PromptTokenCount, OutputTokens: counts.CandidatesTokenCount, ReasoningTokens: counts.ThoughtsTokenCount}
		if usage.OutputTokens != nil && usage.ReasoningTokens != nil {
			*usage.OutputTokens += *usage.ReasoningTokens
		}
	}
	if len(result.Candidates) == 0 {
		return nil, usage, fmt.Errorf("provider returned no audio candidate%s", c.connection.ErrorMessage(result.PromptFeedback.BlockReason))
	}
	candidate := result.Candidates[0]
	if candidate.FinishReason != "" && candidate.FinishReason != finishReasonStop {
		return nil, usage, fmt.Errorf("provider stopped audio generation%s", c.connection.ErrorMessage(candidate.FinishReason))
	}
	return candidate.Content.Parts, usage, nil
}

// Decide 提交一组图文问题，答案校验失败时仍返回上游报告的用量。
func (c *GeminiProvider) Decide(ctx context.Context, model string, input provider.Message, questions map[string]decide.Question) (map[string]decide.Answer, *provider.Usage, error) {
	var content any = input.Content
	if input.State != nil {
		content = input.State
	}
	if len(input.Images) > 0 {
		var parts []map[string]any
		for _, b := range input.Blocks() {
			if part := b.Media; part != nil {
				parts = append(parts, map[string]any{"type": "image", "mime_type": part.MediaType, "data": part.Bytes})
			} else {
				parts = append(parts, map[string]any{"type": "text", "text": b.Text})
			}
		}
		content = parts
	}
	request := map[string]any{"model": model, "input": content, "questions": decision.Questions(questions, false)}
	var result struct {
		Answers decision.Answers
		Usage   struct {
			Input  *int `json:"total_input_tokens"`
			Output *int `json:"total_output_tokens"`
		}
	}
	err := c.connection.SingleJSON(ctx, "decisions", request, &result)
	var usage *provider.Usage
	if result.Usage.Input != nil || result.Usage.Output != nil {
		usage = &provider.Usage{InputTokens: result.Usage.Input, OutputTokens: result.Usage.Output}
	}
	if err != nil {
		return nil, usage, err
	}
	answers, err := result.Answers.Parse(questions)
	return answers, usage, err
}
