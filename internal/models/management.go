package models

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log/slog"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/sdk/ai/decide"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/config"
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

// DiscoveryInput 指定已配置供应商或本次发现所用的显式连接。
type DiscoveryInput struct {
	Provider string            `json:"provider"`
	Protocol provider.Protocol `json:"protocol"`
	BaseURL  string            `json:"base_url"`
	APIKey   string            `json:"api_key"`
}

// DiscoveredModel 保留远端模型标识及推断出的类型。
type DiscoveredModel struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

// Discovery 包含上游返回的模型及目录下载状态。
type Discovery struct {
	CatalogPending bool              `json:"catalog_pending"`
	Models         []DiscoveredModel `json:"models"`
	Description    string            `json:"description,omitempty"`
}

// ProbeResult 记录单次探测耗时与可公开的失败说明。
type ProbeResult struct {
	OK          bool   `json:"ok"`
	DurationMS  int64  `json:"duration_ms"`
	Description string `json:"description,omitempty"`
}

// discoveryFailure 保留探测原错，向管理端仅提供可公开的分类说明。
type discoveryFailure struct{ cause error }

// Error 返回探测失败的可公开说明。
func (e discoveryFailure) Error() string { return modelProbeError(e.cause, "Model discovery") }

// Unwrap 保留探测请求的错误链。
func (e discoveryFailure) Unwrap() error { return e.cause }

// DiscoverModels 按配置名或显式连接返回上游模型及建议类别。后台复用上游列表同步能力。
func (a *Registry) DiscoverModels(ctx context.Context, request DiscoveryInput) (Discovery, error) {
	// 1. 已配置的供应商复用连接，显式连接由本次探测释放。
	var strategy provider.Provider
	var selected *Provider
	if request.Provider != "" {
		if request.Protocol != "" || request.BaseURL != "" || request.APIKey != "" {
			return Discovery{}, errcode.InvalidArgument.New("Specify a provider name or a connection, not both.")
		}
		selected = a.provider(request.Provider)
		if selected == nil {
			return Discovery{}, errcode.NotFound.New("Unknown configured provider.")
		}
		strategy = selected.strategy
	} else {
		connection := provider.Connection{BaseURL: request.BaseURL, APIKey: request.APIKey, ProxyURL: a.proxyURL}
		var err error
		client := newProviderClient(connection)
		defer client.CloseIdleConnections()
		strategy, err = newProviderStrategy(request.Protocol, connection, client)
		if errors.Is(err, errUnsupportedProtocol) {
			return Discovery{}, errcode.InvalidArgument.New("Provide a supported provider protocol.")
		}
		if err != nil {
			return Discovery{}, errcode.InvalidArgument.New("Provide an HTTP(S) base URL without credentials, query or fragment.")
		}
	}

	// 2. 复用本次上游列表同步能力，不等待后台目录下载。
	<-a.capabilities.ready
	order := a.capabilities.sequence.Add(1)
	file := a.capabilities.readCatalog()
	d := a.updateCatalog(file)
	ids, description, err := strategy.ListModels(ctx)
	if err != nil {
		return Discovery{}, discoveryFailure{cause: err}
	}
	response := Discovery{Models: make([]DiscoveredModel, 0, len(ids)), Description: description}
	if selected != nil {
		for _, m := range a.catalog {
			if m.Provider == selected {
				a.syncBackground(capabilitySync{only: selected, listed: &ids, order: order}, file)
				break
			}
		}
	}
	if file == nil || d.first {
		select {
		case <-d.done:
			file = d.file
		default:
			response.CatalogPending = true
		}
	}

	// 3. 根据现有目录与模型名推断模型类别。
	types := map[string]string{}
	if file != nil {
		if err := file.scan(func(v catalogVendor) bool { collectTypes(types, v); return true }); err != nil {
			slog.Warn("Agent could not read model types from models.dev", "error", err)
			types = nil
		}
	}
	for _, entry := range ids {
		response.Models = append(response.Models, DiscoveredModel{ID: entry.ID, Type: discoveryType(types, entry.ID)})
	}
	return response, nil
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
func (a *Registry) TestModel(ctx context.Context, name string) (ProbeResult, error) {
	selected := a.Model(name)
	if selected == nil {
		return ProbeResult{}, errcode.NotFound.New("Unknown configured model.")
	}
	started := time.Now()
	err := probeModel(ctx, selected, selected.Provider.strategy)
	response := ProbeResult{OK: err == nil, DurationMS: time.Since(started).Milliseconds()}
	if err != nil {
		response.Description = modelProbeError(err, "Model test")
	}
	return response, nil
}

// KeyProbe 标明被探测密钥的序号，不携带密钥值。
type KeyProbe struct {
	KeyIndex int `json:"key_index"`
	ProbeResult
}

// ProviderProbes 保留实际选用的模型和每个密钥的独立结果。
type ProviderProbes struct {
	Model   string     `json:"model"`
	Results []KeyProbe `json:"results"`
}

// TestProviderKeys 按配置顺序独立探测指定密钥或全部密钥，序号从 1 开始。
func (a *Registry) TestProviderKeys(ctx context.Context, providerName, model string, index *int) (ProviderProbes, error) {
	// 1. 未指定模型时优先对话模型，其次选用首个模型。
	p := a.provider(providerName)
	if p == nil {
		return ProviderProbes{}, errcode.NotFound.New("Unknown configured provider.")
	}
	if index != nil && (*index < 1 || *index > len(p.keys)) {
		return ProviderProbes{}, errcode.InvalidArgument.New("Invalid key index.")
	}
	var selected *Model
	for i := range a.catalog {
		m := &a.catalog[i]
		if m.Provider != p || model != "" && model != m.Name {
			continue
		}
		if selected == nil || m.ModelType == config.ModelChat {
			selected = a.Model(m.Name)
		}
		if model != "" || m.ModelType == config.ModelChat {
			break
		}
	}
	if selected == nil {
		return ProviderProbes{}, errcode.NotFound.New("No matching model for this provider.")
	}

	// 2. 每个选中的密钥探测一次，返回模型名及各密钥的序号、成功状态和耗时。失败说明只含分类和可选的 HTTP 状态码。
	var results []KeyProbe
	for i, key := range p.keys {
		if index != nil && *index != i+1 {
			continue
		}
		started := time.Now()
		err := probeModel(ctx, selected, key.strategy)
		result := KeyProbe{KeyIndex: i + 1, ProbeResult: ProbeResult{OK: err == nil, DurationMS: time.Since(started).Milliseconds()}}
		if err != nil {
			report := provider.ClassifyError(err)
			result.Description = string(report.Category)
			if report.StatusCode != 0 {
				result.Description += fmt.Sprintf(" (HTTP %d)", report.StatusCode)
			}
		}
		results = append(results, result)
	}
	return ProviderProbes{Model: selected.Name, Results: results}, nil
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
		input := provider.Message{Role: provider.RoleUser, Content: "The sky is blue."}
		question := decide.Question{Type: decide.QuestionYesNo, Instructions: "Is the sky blue?"}
		if selected.AcceptsImages() {
			// JEV 拒绝 64 像素的缩略图，使用已验证的 512 像素样本。
			const side = 512
			var data bytes.Buffer
			sample := image.NewPaletted(image.Rect(0, 0, side, side), color.Palette{color.RGBA{R: 255, A: 255}})
			if err := png.Encode(&data, sample); err != nil {
				return fmt.Errorf("encode probe image: %w", err)
			}
			input.Content = "Inspect the image."
			input.Images = []provider.Image{{MediaType: "image/png", Data: data.Bytes()}}
			question = decide.Question{Type: decide.QuestionChoice, Instructions: "Which color is shown?", Choices: map[string]string{"red": "Red", "blue": "Blue", "green": "Green"}}
		}
		answers, _, err := strategy.(provider.Decider).Decide(ctx, selected.Model, input, map[string]decide.Question{"probe": question})
		if err == nil && selected.AcceptsImages() && answers["probe"].Choice != "red" {
			return errors.New("decision model did not identify the probe image")
		}
		return err
	default:
		return errors.New("unsupported model type")
	}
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

// collectTypes 只在本次发现保留声明过的类型，空值标记同一标识下的冲突。
func collectTypes(types map[string]string, v catalogVendor) {
	for id, m := range v.Models {
		typ := m.Type
		switch typ {
		case "":
			continue
		case "reranking":
			typ = config.ModelRerank
		case "transcription":
			typ = config.ModelSpeechToText
		case "speech":
			typ = config.ModelTextToSpeech
		}
		for _, key := range []string{normalize(id), normalize(m.Canonical)} {
			if key == "" {
				continue
			}
			if prev, ok := types[key]; ok && prev != typ {
				types[key] = ""
			} else {
				types[key] = typ
			}
		}
	}
}

// discoveryType 完整标识有歧义时直接按名称判断，避免末段覆盖冲突。
func discoveryType(types map[string]string, id string) string {
	key := normalize(id)
	typ, ok := types[key]
	if !ok {
		typ = types[key[strings.LastIndex(key, "/")+1:]]
	}
	if typ != "" {
		return typ
	}
	return inferModelType(id)
}
