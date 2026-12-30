package api

import (
	"context"
	"net/http"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/permission/request"
	"github.com/AlonaBot/alonabot-agent/internal/httpapi"
	"github.com/AlonaBot/alonabot-agent/internal/models"
)

type modelQueries interface {
	DiscoverModels(context.Context, models.DiscoveryInput) (models.Discovery, error)
	SearchCatalog(context.Context, string) ([]models.CatalogEntry, error)
}

type modelCapabilities interface {
	Capabilities() models.CapabilityReport
	SyncCapabilities(context.Context) (models.CapabilityReport, error)
}

type modelProbes interface {
	TestModel(context.Context, string) (models.ProbeResult, error)
	TestProviderKeys(context.Context, string, string, *int) (models.ProviderProbes, error)
}

type modelAdministration interface {
	modelQueries
	modelCapabilities
	modelProbes
}

// RegisterModelHTTP 绑定只允许 WebUI 访问的模型目录、能力同步与探测操作。
func RegisterModelHTTP(p *sdk.Plugin, registry modelAdministration) {
	p.HTTP(http.MethodPost, "/models/discover").Permission(request.WebUI).Handle(modelInput(registry.DiscoverModels))
	p.HTTP(http.MethodGet, "/models/capabilities").Permission(request.WebUI).Handle(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeHTTPJSON(w, http.StatusOK, registry.Capabilities())
	}))
	p.HTTP(http.MethodPost, "/models/capabilities/sync").Permission(request.WebUI).Handle(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		report, err := registry.SyncCapabilities(r.Context())
		if err != nil {
			// 只有等待被调用方或实例取消才没有报告，部分失败仍返回完整报告。
			return
		}
		writeHTTPJSON(w, http.StatusOK, report)
	}))
	p.HTTP(http.MethodGet, "/models/catalog/search").Permission(request.WebUI).Handle(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entries, err := registry.SearchCatalog(r.Context(), r.URL.Query().Get("q"))
		if err != nil {
			if err != r.Context().Err() {
				writeHTTPJSON(w, http.StatusBadGateway, pageFailure{Description: err.Error()})
			}
			return
		}
		writeHTTPJSON(w, http.StatusOK, map[string][]models.CatalogEntry{"models": entries})
	}))
	p.HTTP(http.MethodPost, "/models/test").Permission(request.WebUI).Handle(modelInput(func(ctx context.Context, input struct {
		Model string `json:"model"`
	}) (models.ProbeResult, error) {
		if input.Model == "" {
			return models.ProbeResult{}, errcode.InvalidArgument.New("Provide a configured model name.")
		}
		return registry.TestModel(ctx, input.Model)
	}))
	p.HTTP(http.MethodPost, "/providers/keys/test").Permission(request.WebUI).Handle(modelInput(func(ctx context.Context, input struct {
		Provider string `json:"provider"`
		Model    string `json:"model"`
		KeyIndex *int   `json:"key_index"`
	}) (models.ProviderProbes, error) {
		return registry.TestProviderKeys(ctx, input.Provider, input.Model, input.KeyIndex)
	}))
}

// modelInput 只公开探测层脱敏后的说明，单个模型探测失败随正常响应返回。
func modelInput[T, R any](run func(context.Context, T) (R, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var input T
		if err := httpapi.DecodeJSON(r.Body, &input); err != nil {
			writeHTTPJSON(w, http.StatusBadRequest, pageFailure{Description: "Invalid model request JSON: " + err.Error()})
			return
		}
		result, err := run(r.Context(), input)
		if err != nil {
			status, description := http.StatusBadGateway, err.Error()
			if failure, ok := err.(*errcode.Error); ok {
				description = failure.Message
				switch failure.Code {
				case errcode.InvalidArgument:
					status = http.StatusBadRequest
				case errcode.NotFound:
					status = http.StatusNotFound
				}
			}
			writeHTTPJSON(w, status, pageFailure{Description: description})
			return
		}
		writeHTTPJSON(w, http.StatusOK, result)
	}
}
