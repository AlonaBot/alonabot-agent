package models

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
	"github.com/AlonaBot/AlonaBot/sdk/llm"
	"github.com/AlonaBot/alonabot-agent/internal/config"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// 从远端模型 ID 推断能力时使用的名称片段。
const (
	embeddingModelKeyword     = "embed"
	whisperModelKeyword       = "whisper"
	transcriptionModelKeyword = "transcribe"
	synthesisModelKeyword     = "tts"
	jevModelKeyword           = "jev"
	decideModelKeyword        = "decide"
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

// DiscoverModels 按配置名或显式连接返回上游模型及建议类别。按配置名发现时还会同步模型能力，保存失败时返回旧快照和错误说明。
func (a *Registry) DiscoverModels(w http.ResponseWriter, r *http.Request) {
	var request modelDiscoveryRequest
	if !agenthttpapi.DecodeModelRequest(w, r, &request) {
		return
	}
	var strategy provider.Provider
	var selected *Provider
	if request.Provider != "" {
		if request.Protocol != "" || request.BaseURL != "" || request.APIKey != "" {
			agenthttpapi.WriteModelError(w, http.StatusBadRequest, "Specify a provider name or a connection, not both.")
			return
		}
		selected = a.provider(request.Provider)
		if selected == nil {
			agenthttpapi.WriteModelError(w, http.StatusNotFound, "Unknown configured provider.")
			return
		}
		strategy = selected.strategy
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
			agenthttpapi.WriteModelError(w, http.StatusBadRequest, "Provide an HTTP(S) base URL without credentials, query or fragment.")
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
	if selected != nil {
		response.Capabilities = new(a.refresh(r.Context(), selected, ids))
	}
	agenthttpapi.WriteModelJSON(w, http.StatusOK, response)
}

// inferModelType 根据远端模型标识判断发现列表中的建议类别。
func inferModelType(id string) string {
	id = strings.ToLower(id)
	switch {
	case strings.Contains(id, jevModelKeyword), strings.Contains(id, config.ModelDecision), strings.Contains(id, decideModelKeyword):
		return config.ModelDecision
	case strings.Contains(id, embeddingModelKeyword):
		return config.ModelEmbedding
	case strings.Contains(id, config.ModelRerank):
		return config.ModelRerank
	case strings.Contains(id, whisperModelKeyword), strings.Contains(id, transcriptionModelKeyword):
		return config.ModelSpeechToText
	case strings.Contains(id, synthesisModelKeyword):
		return config.ModelTextToSpeech
	default:
		return config.ModelChat
	}
}

// TestModel 对配置模型发起一次协议探测并返回耗时与安全结果。
func (a *Registry) TestModel(w http.ResponseWriter, r *http.Request) {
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
	err := probeModel(r.Context(), selected, selected.Provider.strategy)
	response := modelTestResponse{OK: err == nil, DurationMS: time.Since(started).Milliseconds()}
	if err != nil {
		response.Description = modelProbeError(err, "Model test")
	}
	agenthttpapi.WriteModelJSON(w, http.StatusOK, response)
}

// TestProviderKeys 按配置顺序独立探测指定密钥或全部密钥，序号从 1 开始。
func (a *Registry) TestProviderKeys(w http.ResponseWriter, r *http.Request) {
	// 1. 显式指定时按名称选择，否则优先对话模型，再用首个模型。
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
	for i := range a.catalog {
		m := &a.catalog[i]
		if m.Provider != p || request.Model != "" && request.Model != m.Name {
			continue
		}
		if selected == nil || m.ModelType == config.ModelChat {
			selected = a.Model(m.Name)
		}
		if request.Model != "" || m.ModelType == config.ModelChat {
			break
		}
	}
	if selected == nil {
		agenthttpapi.WriteModelError(w, http.StatusNotFound, "No matching model for this provider.")
		return
	}

	// 2. 每个选中的密钥探测一次，返回模型名及各密钥的序号、成功状态和耗时。失败说明只含分类和可选的 HTTP 状态码。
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
		err := probeModel(r.Context(), selected, key.strategy)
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

// probeModel 使用指定连接执行一次探测。目录构造时已核对各协议的模型能力。
func probeModel(ctx context.Context, selected *Model, strategy provider.Provider) error {
	ctx = context.WithValue(ctx, probeContextKey{}, true)
	switch selected.ModelType {
	case config.ModelChat:
		_, err := strategy.Stream(ctx, provider.Request{Model: selected.Model, MaxTokens: selected.MaxOutputTokens, Messages: []provider.Message{{Role: provider.RoleUser, Content: "Say hello."}}}, func(provider.Event) error { return nil })
		return err
	case config.ModelSpeechToText:
		_, _, err := strategy.(provider.Transcriber).Transcribe(ctx, selected.Model, modelTestWAV, "audio/wav", "")
		return err
	case config.ModelTextToSpeech:
		_, _, _, err := strategy.(provider.Synthesizer).Synthesize(ctx, selected.Model, "Hello there.", selected.Voice)
		return err
	case config.ModelEmbedding:
		_, _, err := selected.embed(ctx, strategy.(provider.Embedder), []string{"hello"})
		return err
	case config.ModelRerank:
		_, _, err := strategy.(provider.Reranker).Rerank(ctx, selected.Model, "weather", []string{"It is sunny today.", "The book is on the table."})
		return err
	case config.ModelDecision:
		_, _, err := strategy.(provider.Decider).Decide(ctx, selected.Model, "The sky is blue.", map[string]llm.Question{"blue": {Type: llm.QuestionYesNo, Instructions: "Is the sky blue?"}})
		return err
	default:
		return errors.New("unsupported model type")
	}
}

// ModelsUsage 读取当前日期的各模型用量并返回管理页响应。
func (a *Registry) ModelsUsage(w http.ResponseWriter, r *http.Request) {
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

// modelProbeError 说明模型探测失败的原因，上游拒绝请求时附上 HTTP 状态和脱敏后的说明。
func modelProbeError(err error, operation string) string {
	switch ProviderErrorCategory(err) {
	case providerCanceled:
		return operation + " was canceled."
	case providerTimeout:
		return operation + " timed out."
	case providerNetworkError:
		return operation + " failed to reach the provider."
	}
	report := provider.ClassifyError(err)
	switch {
	case report.StatusCode == 0:
		return operation + " failed: " + report.Summary
	case report.Summary == "":
		return fmt.Sprintf("%s failed: HTTP %d", operation, report.StatusCode)
	default:
		return fmt.Sprintf("%s failed: HTTP %d, %s", operation, report.StatusCode, report.Summary)
	}
}
