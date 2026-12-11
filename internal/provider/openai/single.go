package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"strings"

	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
)

// Transcribe 向当前模型提交 WAV 音频并返回转写正文。
func (c *ChatCompletions) Transcribe(ctx context.Context, model string, audio []byte) (string, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	if err := form.WriteField("model", model); err != nil {
		return "", err
	}
	file, err := form.CreateFormFile("file", "audio.wav")
	if err != nil {
		return "", err
	}
	if _, err := file.Write(audio); err != nil {
		return "", err
	}
	if err := form.Close(); err != nil {
		return "", err
	}
	var result struct{ Text *string }
	if err := c.singleJSON(ctx, "audio/transcriptions", form.FormDataContentType(), &body, &result); err != nil {
		return "", err
	}
	if result.Text == nil {
		return "", errors.New("provider response is missing transcription text")
	}
	return *result.Text, nil
}

// Synthesize 提交待合成文本并返回原始音频及媒体类型。
func (c *ChatCompletions) Synthesize(ctx context.Context, model string, text string) ([]byte, string, error) {
	const testVoice = "alloy" // OpenAI 的语音请求要求 voice；接口固定使用一种声音。
	request := map[string]string{"model": model, "input": text, "voice": testVoice}
	response, err := c.singleRequest(ctx, "audio/speech", transport.JSON, jsonBody(request))
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = response.Body.Close() }()
	audio, err := io.ReadAll(response.Body)
	if err != nil {
		return nil, "", fmt.Errorf("read provider audio: %w", c.connection.SafeRequestError(err))
	}
	mime := response.Header.Get("Content-Type")
	if len(audio) == 0 || !strings.HasPrefix(mime, "audio/") && mime != "application/octet-stream" {
		return nil, "", errors.New("provider response is missing audio")
	}
	return audio, mime, nil
}

// Embed 发起一次向量请求，校验序号后返回与输入同序的向量及可选用量。
func (c *ChatCompletions) Embed(ctx context.Context, model string, texts []string) ([][]float32, *provider.Usage, error) {
	request := map[string]any{"model": model, "input": texts, "encoding_format": "float"}
	var result struct {
		Vectors []struct {
			Index     *int
			Embedding []float32
		} `json:"data"`
		Usage *struct {
			PromptTokens int `json:"prompt_tokens"`
		}
	}
	if err := c.singleJSON(ctx, "embeddings", transport.JSON, jsonBody(request), &result); err != nil {
		return nil, nil, err
	}
	if len(result.Vectors) != len(texts) {
		return nil, nil, errors.New("provider response must include an embedding vector for each input")
	}
	vectors := make([][]float32, len(texts))
	for _, entry := range result.Vectors {
		if entry.Index == nil || *entry.Index < 0 || *entry.Index >= len(texts) || vectors[*entry.Index] != nil || len(entry.Embedding) == 0 {
			return nil, nil, errors.New("provider returned an invalid embedding vector index or value")
		}
		vectors[*entry.Index] = entry.Embedding
	}
	var usage *provider.Usage
	if result.Usage != nil {
		usage = &provider.Usage{InputTokens: result.Usage.PromptTokens}
	}
	return vectors, usage, nil
}

// Rerank 返回上游按相关性排列的输入序号与分数。
func (c *ChatCompletions) Rerank(ctx context.Context, model string, query string, texts []string) ([]provider.RankedText, error) {
	request := map[string]any{"model": model, "query": query, "documents": texts}
	var result struct {
		Results []struct {
			Index *int     `json:"index"`
			Score *float64 `json:"relevance_score"`
		}
	}
	if err := c.singleJSON(ctx, "rerank", transport.JSON, jsonBody(request), &result); err != nil {
		return nil, err
	}
	if result.Results == nil || len(result.Results) != len(texts) {
		return nil, errors.New("provider response must include a rerank result for each document")
	}
	seen := make([]bool, len(texts))
	ranked := make([]provider.RankedText, 0, len(result.Results))
	for _, item := range result.Results {
		if item.Index == nil || *item.Index < 0 || *item.Index >= len(texts) || seen[*item.Index] || item.Score == nil {
			return nil, errors.New("provider returned an invalid rerank result")
		}
		seen[*item.Index] = true
		ranked = append(ranked, provider.RankedText{Index: *item.Index, Score: *item.Score})
	}
	return ranked, nil
}

// Decide 返回肯定答案概率，并校验其落在闭区间 0 到 1。
func (c *ChatCompletions) Decide(ctx context.Context, model string, prompt string) (float64, error) {
	request := map[string]any{
		"model": model,
		"messages": []map[string]string{
			{"role": provider.RoleSystem, "content": `Return a JSON object with one number, "probability": the probability that the answer is yes, between 0 and 1.`},
			{"role": provider.RoleUser, "content": prompt},
		},
		"response_format": map[string]string{"type": "json_object"},
	}
	var result struct {
		Choices []struct{ Message struct{ Content string } }
	}
	if err := c.singleJSON(ctx, "chat/completions", transport.JSON, jsonBody(request), &result); err != nil {
		return 0, err
	}
	var decision struct{ Probability *float64 }
	if len(result.Choices) == 0 || json.Unmarshal([]byte(result.Choices[0].Message.Content), &decision) != nil ||
		decision.Probability == nil || *decision.Probability < 0 || *decision.Probability > 1 {
		return 0, errors.New("provider decision must be a JSON object with a probability between 0 and 1")
	}
	return *decision.Probability, nil
}

// jsonBody 将请求值编码为可读取的 JSON 请求体。
func jsonBody(value any) *bytes.Reader {
	// 请求只包含可直接编码为 JSON 的字符串、切片和对象。
	data, _ := json.Marshal(value)
	return bytes.NewReader(data)
}

// singleJSON 发起一次 JSON 模型请求并完整解码响应，失败时保留原始原因。
func (c *ChatCompletions) singleJSON(ctx context.Context, path, contentType string, body io.Reader, result any) error {
	response, err := c.singleRequest(ctx, path, contentType, body)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	return c.connection.DecodeJSON(response.Body, result)
}

// singleRequest 按请求路径构造端点并执行一次模型调用。
func (c *ChatCompletions) singleRequest(ctx context.Context, path, contentType string, body io.Reader) (*http.Response, error) {
	response, err := c.connection.RequestOnce(ctx, http.MethodPost, c.connection.Endpoint(path), contentType, body)
	if err != nil {
		return nil, err
	}
	if transport.FailedStatus(response.StatusCode) {
		defer func() { _ = response.Body.Close() }()
		return nil, c.connection.SingleStatusError(response)
	}
	return response, nil
}
