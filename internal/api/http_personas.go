package api

import (
	"context"
	"net/http"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/web"
	"github.com/AlonaBot/alonabot-agent/internal/personas"
)

type personaAdministration interface {
	List(context.Context) ([]personas.ListedPersona, error)
	Create(context.Context, personas.Persona) error
	UpdatePrompt(context.Context, personas.Persona) error
	Rename(context.Context, string, personas.Persona, string) error
	Delete(context.Context, string) error
}

type personaInput struct {
	OriginalName string  `json:"original_name,omitempty"`
	Name         string  `json:"name"`
	Prompt       *string `json:"prompt"`
}

// RegisterPersonaHTTP 仅在更名涉及配置引用时读取本次请求的管理授权。
func RegisterPersonaHTTP(p *sdk.Plugin, store personaAdministration) {
	const path = pagePrefix + "personas"
	p.HTTP(http.MethodGet, path).Handle(page(http.StatusOK, func(r *http.Request) (any, error) {
		listed, err := store.List(r.Context())
		return map[string][]personas.ListedPersona{"personas": listed}, err
	}))
	p.HTTP(http.MethodPost, path).Handle(personaWrite(http.StatusCreated, func(r *http.Request, _ string, input personas.Persona) error {
		return store.Create(r.Context(), input)
	}))
	p.HTTP(http.MethodPut, path).Handle(personaWrite(http.StatusOK, func(r *http.Request, old string, input personas.Persona) error {
		if old == "" || old == input.Name {
			return store.UpdatePrompt(r.Context(), input)
		}
		return store.Rename(r.Context(), old, input, web.AdminGrant(r))
	}))
	p.HTTP(http.MethodDelete, path).Handle(page(http.StatusOK, func(r *http.Request) (any, error) {
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		if name == "" {
			return nil, errcode.InvalidArgument.New("name is required")
		}
		return personas.Persona{Name: name}, store.Delete(r.Context(), name)
	}))
}

// personaWrite 区分提示词缺失与显式清空，保留正文空白。
func personaWrite(status int, save func(*http.Request, string, personas.Persona) error) http.HandlerFunc {
	return pageInput(status, func(r *http.Request, input personaInput) (any, error) {
		name := strings.TrimSpace(input.Name)
		if name == "" {
			return nil, errcode.InvalidArgument.New("name is required")
		}
		if input.Prompt == nil {
			return nil, errcode.InvalidArgument.New("prompt is required")
		}
		entry := personas.Persona{Name: name, Prompt: *input.Prompt}
		return entry, save(r, strings.TrimSpace(input.OriginalName), entry)
	})
}
