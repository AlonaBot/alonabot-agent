package models

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/AlonaBot/alonabot-agent/internal/config"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/provider/anthropic"
	"github.com/AlonaBot/alonabot-agent/internal/provider/gemini"
	"github.com/AlonaBot/alonabot-agent/internal/provider/ollama"
	"github.com/AlonaBot/alonabot-agent/internal/provider/openai"
)

var (
	errUnsupportedProtocol        = errors.New("unsupported provider protocol")
	errUnsupportedModelCapability = errors.New("model type requires openai or openai-compatible protocol")
)

// newProviderStrategy 将配置协议绑定到连接策略，保留构造失败与协议错误。
func newProviderStrategy(protocol provider.Protocol, connection provider.Connection, httpClient *http.Client) (provider.Provider, error) {
	switch protocol {
	case provider.OpenAI, provider.OpenAICompatible:
		return openai.NewOpenAIProvider(connection, httpClient, protocol == provider.OpenAI)
	case provider.OpenAIResponses:
		return openai.NewOpenAIResponsesProvider(connection, httpClient)
	case provider.AnthropicMessages:
		return anthropic.NewAnthropicProvider(connection, httpClient)
	case provider.GeminiGenerateContent:
		return gemini.NewGeminiProvider(connection, httpClient)
	case provider.OllamaChat:
		return ollama.NewOllamaProvider(connection, httpClient)
	default:
		return nil, fmt.Errorf("%w %q", errUnsupportedProtocol, protocol)
	}
}

// supportsModelType 检查策略是否实现非聊天模型所需的单次请求能力。
func supportsModelType(strategy provider.Provider, modelType string) bool {
	var ok bool
	switch modelType {
	case config.ModelSpeechToText:
		_, ok = strategy.(provider.Transcriber)
	case config.ModelTextToSpeech:
		_, ok = strategy.(provider.Synthesizer)
	case config.ModelEmbedding:
		_, ok = strategy.(provider.Embedder)
	case config.ModelRerank:
		_, ok = strategy.(provider.Reranker)
	case config.ModelDecision:
		_, ok = strategy.(provider.Decider)
	}

	return ok
}
