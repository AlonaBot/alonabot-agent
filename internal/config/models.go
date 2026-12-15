package config

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// 从远端模型 ID 推断能力时使用的名称片段。
const (
	embeddingModelKeyword     = "embed"
	whisperModelKeyword       = "whisper"
	transcriptionModelKeyword = "transcribe"
	synthesisModelKeyword     = "tts"
)

//go:embed testdata/model_test.wav
var modelTestWAV []byte

type modelDiscoveryRequest struct {
	Provider string            `json:"provider"`
	Protocol provider.Protocol `json:"protocol"`
	BaseURL  string            `json:"base_url"`
	APIKey   string            `json:"api_key"`
}

type discoveredModel struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

type modelDiscoveryResponse struct {
	Capabilities *syncResponse     `json:"capabilities,omitempty"`
	Models       []discoveredModel `json:"models"`
	Description  string            `json:"description,omitempty"`
}

type modelTestResponse struct {
	OK          bool   `json:"ok"`
	DurationMS  int64  `json:"duration_ms"`
	Description string `json:"description,omitempty"`
}

// DiscoverModels 按配置名或显式连接发现上游模型，返回可选模型类别。
func (a *Configuration) DiscoverModels(w http.ResponseWriter, r *http.Request) {
	var request modelDiscoveryRequest
	if !agenthttpapi.DecodeModelRequest(w, r, &request) {
		return
	}
	var strategy provider.Provider
	if request.Provider != "" {
		if request.Protocol != "" || request.BaseURL != "" || request.APIKey != "" {
			agenthttpapi.WriteModelError(w, http.StatusBadRequest, "Specify a provider name or a connection, not both.")
			return
		}
		selected := a.provider(request.Provider)
		if selected == nil {
			agenthttpapi.WriteModelError(w, http.StatusNotFound, "Unknown configured provider.")
			return
		}
		strategy = selected.Strategy
	} else {
		connection := provider.Connection{BaseURL: request.BaseURL, APIKey: request.APIKey, ProxyURL: a.proxyURL}
		var err error
		client := newProviderClient(connection)
		defer client.CloseIdleConnections()
		strategy, err = newProviderStrategy(request.Protocol, connection, client)
		if errors.Is(err, errUnsupportedProtocol) {
			agenthttpapi.WriteModelError(w, http.StatusBadRequest, "Provide a supported provider protocol.")
			return
		}
		if err != nil {
			agenthttpapi.WriteModelError(w, http.StatusBadRequest, "Provide an HTTP(S) base URL without credentials, query or fragment, and the required API key.")
			return
		}
	}
	ids, description, err := strategy.ListModels(r.Context())
	if err != nil {
		agenthttpapi.WriteModelError(w, http.StatusBadGateway, modelProbeError(err, "Model discovery"))
		return
	}
	response := modelDiscoveryResponse{Models: make([]discoveredModel, 0, len(ids)), Description: description}
	for _, entry := range ids {
		id := entry.ID
		response.Models = append(response.Models, discoveredModel{ID: id, Type: inferModelType(id)})
	}
	if request.Provider != "" {
		response.Capabilities = new(a.refresh(r.Context(), a.provider(request.Provider), ids))
	}
	agenthttpapi.WriteModelJSON(w, http.StatusOK, response)
}

// inferModelType 根据远端模型标识判断发现列表中的建议类别。
func inferModelType(id string) string {
	id = strings.ToLower(id)
	switch {
	case strings.Contains(id, embeddingModelKeyword):
		return ModelEmbedding
	case strings.Contains(id, modelRerank):
		return modelRerank
	case strings.Contains(id, whisperModelKeyword), strings.Contains(id, transcriptionModelKeyword):
		return modelSpeechToText
	case strings.Contains(id, synthesisModelKeyword):
		return modelTextToSpeech
	default:
		return ModelChat
	}
}

// TestModel 对配置模型发起一次协议探测并返回耗时与安全结果。
func (a *Configuration) TestModel(w http.ResponseWriter, r *http.Request) {
	var request struct {
		Model string `json:"model"`
	}
	if !agenthttpapi.DecodeModelRequest(w, r, &request) {
		return
	}
	if request.Model == "" {
		agenthttpapi.WriteModelError(w, http.StatusBadRequest, "Provide a configured model name.")
		return
	}
	selected := a.Model(request.Model)
	if selected == nil {
		agenthttpapi.WriteModelError(w, http.StatusNotFound, "Unknown configured model.")
		return
	}
	started := time.Now()
	err := probeModel(r.Context(), selected)
	response := modelTestResponse{OK: err == nil, DurationMS: time.Since(started).Milliseconds()}
	if err != nil {
		response.Description = modelProbeError(err, "Model test")
	}
	agenthttpapi.WriteModelJSON(w, http.StatusOK, response)
}

// TestProviderKeys 按配置顺序独立探测指定密钥或全部密钥，序号从 1 开始。
func (a *Configuration) TestProviderKeys(w http.ResponseWriter, r *http.Request) {
	// 1. 只允许探测指定供应商下的对话模型。
	var request struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
		KeyIndex *int   `json:"key_index"`
	}
	if !agenthttpapi.DecodeModelRequest(w, r, &request) {
		return
	}
	p := a.provider(request.Provider)
	if p == nil {
		agenthttpapi.WriteModelError(w, http.StatusNotFound, "Unknown configured provider.")
		return
	}
	if request.KeyIndex != nil && (*request.KeyIndex < 1 || *request.KeyIndex > len(p.keys)) {
		agenthttpapi.WriteModelError(w, http.StatusBadRequest, "Invalid key index.")
		return
	}
	var selected *Model
	for i := range a.Catalog {
		m := &a.Catalog[i]
		if m.Provider == p && m.ModelType == ModelChat && (request.Model == "" || m.Name == request.Model) {
			selected = a.Model(m.Name)
			break
		}
	}
	if selected == nil {
		agenthttpapi.WriteModelError(w, http.StatusNotFound, "No matching chat model for this provider.")
		return
	}

	// 2. 每个密钥只发一次请求，响应仅包含分类和状态码。
	type keyResult struct {
		KeyIndex int `json:"key_index"`
		modelTestResponse
	}
	var results []keyResult
	for i, key := range p.keys {
		if request.KeyIndex != nil && *request.KeyIndex != i+1 {
			continue
		}
		started := time.Now()
		err := probeChat(r.Context(), selected, key.strategy)
		result := keyResult{KeyIndex: i + 1, modelTestResponse: modelTestResponse{OK: err == nil, DurationMS: time.Since(started).Milliseconds()}}
		if err != nil {
			report := provider.ClassifyError(err)
			result.Description = string(report.Category)
			if report.StatusCode != 0 {
				result.Description += fmt.Sprintf(" (HTTP %d)", report.StatusCode)
			}
		}
		results = append(results, result)
	}
	agenthttpapi.WriteModelJSON(w, http.StatusOK, struct {
		Model   string      `json:"model"`
		Results []keyResult `json:"results"`
	}{selected.Name, results})
}

// probeChat 复用指定密钥的策略探测对话模型，禁止重定向。
func probeChat(ctx context.Context, selected *Model, strategy provider.Provider) error {
	ctx = context.WithValue(ctx, probeContextKey{}, true)
	_, err := strategy.Stream(ctx, provider.Request{Model: selected.Model, MaxTokens: selected.MaxOutputTokens, Messages: []provider.Message{{Role: provider.RoleUser, Content: "Say hello."}}}, func(provider.Event) error { return nil })
	return err
}

// probeModel 按模型类别发起一次最小请求，保留上游失败原因。
func probeModel(ctx context.Context, selected *Model) error {
	switch selected.ModelType {
	case ModelChat:
		return probeChat(ctx, selected, selected.Provider.Strategy)
	case modelSpeechToText:
		strategy, ok := selected.Provider.Strategy.(provider.Transcriber)
		if !ok {
			return errUnsupportedModelCapability
		}

		_, err := strategy.Transcribe(ctx, selected.Model, modelTestWAV)
		return err
	case modelTextToSpeech:
		strategy, ok := selected.Provider.Strategy.(provider.Synthesizer)
		if !ok {
			return errUnsupportedModelCapability
		}

		_, _, err := strategy.Synthesize(ctx, selected.Model, "Hello there.")
		return err
	case ModelEmbedding:
		strategy, ok := selected.Provider.Strategy.(provider.Embedder)
		if !ok {
			return errUnsupportedModelCapability
		}

		_, _, err := strategy.Embed(ctx, selected.Model, []string{"hello"})
		return err
	case modelRerank:
		strategy, ok := selected.Provider.Strategy.(provider.Reranker)
		if !ok {
			return errUnsupportedModelCapability
		}

		_, err := strategy.Rerank(ctx, selected.Model, "weather", []string{"It is sunny today.", "The book is on the table."})
		return err
	case modelDecision:
		strategy, ok := selected.Provider.Strategy.(provider.Decider)
		if !ok {
			return errUnsupportedModelCapability
		}

		_, err := strategy.Decide(ctx, selected.Model, "Is the sky usually blue on a clear day?")
		return err
	default:
		return errors.New("unsupported model type")
	}
}

// ModelsUsage 读取当前日期的各模型用量并返回管理页响应。
func (a *Configuration) ModelsUsage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	db, err := gormdb.Open(ctx)
	if err == nil {
		var rows []ModelUsage
		rows, err = readUsage(ctx, db, time.Now())
		if err == nil {
			agenthttpapi.WriteModelJSON(w, http.StatusOK, struct {
				Models []ModelUsage `json:"models"`
			}{Models: rows})
			return
		}
	}
	slog.Error("model usage read failed", "error", err)
	agenthttpapi.WriteModelError(w, http.StatusInternalServerError, "Could not read model usage.")
}

// modelProbeError 将模型探测错误映射为固定提示，避免上游说明回显凭据或正文。
func modelProbeError(err error, operation string) string {
	switch ProviderErrorCategory(err) {
	case providerCanceled:
		return operation + " was canceled."
	case providerTimeout:
		return operation + " timed out."
	case providerNetworkError:
		return operation + " failed to reach the provider."
	default:
		return operation + " failed. Check the provider connection and model settings."
	}
}
