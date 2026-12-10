package config

import (
	"context"
	_ "embed"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/gormdb"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/provider"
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
	Models      []discoveredModel `json:"models"`
	Description string            `json:"description,omitempty"`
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
	connection := provider.Config{Protocol: request.Protocol, BaseURL: request.BaseURL, APIKey: request.APIKey}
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
		connection = selected.connection
	} else {
		switch connection.Protocol {
		case provider.OpenAI, provider.OpenAICompatible, provider.OpenAIResponses, provider.AnthropicMessages, provider.GeminiGenerateContent, provider.OllamaChat:
		default:
			agenthttpapi.WriteModelError(w, http.StatusBadRequest, "Provide a supported provider protocol.")
			return
		}
		if !validProviderBaseURL(connection.BaseURL) || connection.APIKey == "" && connection.Protocol != provider.OllamaChat {
			agenthttpapi.WriteModelError(w, http.StatusBadRequest, "Provide an HTTP(S) base URL without credentials, query or fragment, and the required API key.")
			return
		}
	}
	ids, description, err := provider.Discover(r.Context(), connection, http.DefaultClient)
	if err != nil {
		agenthttpapi.WriteModelError(w, http.StatusBadGateway, modelProbeError(err, "Model discovery"))
		return
	}
	response := modelDiscoveryResponse{Models: make([]discoveredModel, 0, len(ids)), Description: description}
	for _, id := range ids {
		response.Models = append(response.Models, discoveredModel{ID: id, Type: inferModelType(id)})
	}
	agenthttpapi.WriteModelJSON(w, http.StatusOK, response)
}

// inferModelType 根据远端模型标识判断发现列表中的建议类别。
func inferModelType(id string) string {
	id = strings.ToLower(id)
	switch {
	case strings.Contains(id, "embed"):
		return ModelEmbedding
	case strings.Contains(id, "rerank"):
		return modelRerank
	case strings.Contains(id, "whisper"), strings.Contains(id, "transcribe"):
		return modelSpeechToText
	case strings.Contains(id, "tts"):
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

// probeModel 按模型类别发起一次最小请求，保留上游失败原因。
func probeModel(ctx context.Context, selected *Model) error {
	switch selected.ModelType {
	case ModelChat:
		// 重用各 chat 协议的结束判断，但探测只请求当前端点一次。
		connection := selected.Provider.connection
		connection.Model = selected.Model
		client, err := provider.New(connection, &http.Client{
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		})
		if err != nil {
			return err
		}
		_, err = client.Stream(ctx, provider.Request{
			MaxTokens: selected.MaxTokens,
			Messages:  []provider.Message{{Role: provider.RoleUser, Content: "Say hello."}},
		}, func(provider.Event) error { return nil })
		return err
	case modelSpeechToText:
		_, err := selected.Client.Transcribe(ctx, modelTestWAV)
		return err
	case modelTextToSpeech:
		_, _, err := selected.Client.Synthesize(ctx, "Hello there.")
		return err
	case ModelEmbedding:
		_, _, err := selected.Client.Embed(ctx, []string{"hello"})
		return err
	case modelRerank:
		_, err := selected.Client.Rerank(ctx, "weather", []string{"It is sunny today.", "The book is on the table."})
		return err
	case modelDecision:
		_, err := selected.Client.Decide(ctx, "Is the sky usually blue on a clear day?")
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
	case "canceled":
		return operation + " was canceled."
	case "timeout":
		return operation + " timed out."
	case "network_error":
		return operation + " failed to reach the provider."
	default:
		return operation + " failed. Check the provider connection and model settings."
	}
}
