package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/alonabot-agent/internal/mcp"
)

type mcpAdministration interface {
	List(context.Context) (mcp.Directory, error)
	Add(context.Context, []mcp.ServerInput) error
	Replace(context.Context, mcp.ServerInput) (mcp.ServerStatus, error)
	Remove(context.Context, string) error
	Reconnect(context.Context, string) (mcp.ServerStatus, error)
	ReloadMCP(context.Context) error
}

type mcpImport struct {
	Servers []mcp.ServerInput `json:"servers"`
	mcp.ServerInput
}

// RegisterMCPHTTP 保留批量和单条导入，以及已发布配置的清理失败响应。
func RegisterMCPHTTP(p *sdk.Plugin, servers mcpAdministration) {
	const path = pagePrefix + "mcp"
	p.HTTP(http.MethodGet, path).Handle(page(http.StatusOK, func(r *http.Request) (any, error) { return servers.List(r.Context()) }))
	p.HTTP(http.MethodPost, path).Handle(pageInput(http.StatusCreated, func(r *http.Request, input mcpImport) (any, error) {
		if len(input.Servers) == 0 {
			input.Servers = []mcp.ServerInput{input.ServerInput}
		}
		if err := servers.Add(r.Context(), input.Servers); err != nil {
			return nil, err
		}
		return servers.List(r.Context())
	}))
	p.HTTP(http.MethodPut, path).Handle(pageInput(http.StatusOK, func(r *http.Request, input mcp.ServerInput) (any, error) {
		status, err := servers.Replace(r.Context(), input)
		return status, mcpFailure(err, "MCP server configuration was updated, but closing the previous connection failed: ", "")
	}))
	p.HTTP(http.MethodDelete, path).Handle(page(http.StatusOK, func(r *http.Request) (any, error) {
		name := strings.TrimSpace(r.URL.Query().Get("name"))
		if name == "" {
			return nil, errcode.InvalidArgument.New("name is required")
		}
		err := servers.Remove(r.Context(), name)
		return struct{}{}, mcpFailure(err, "MCP server configuration was removed, but closing the previous connection failed: ", name)
	}))
	p.HTTP(http.MethodPost, path+"/reconnect").Handle(pageInput(http.StatusOK, func(r *http.Request, input struct {
		Name string `json:"name"`
	}) (any, error) {
		if input.Name == "" {
			return nil, errcode.InvalidArgument.New("name is required")
		}
		return servers.Reconnect(r.Context(), input.Name)
	}))
	p.HTTP(http.MethodPost, path+"/reload").Handle(page(http.StatusOK, func(r *http.Request) (any, error) {
		if err := reloadInput(r); err != nil {
			return nil, err
		}
		if err := servers.ReloadMCP(r.Context()); err != nil {
			return nil, mcpFailure(err, "MCP configuration reloaded, but closing previous connections failed: ", "")
		}
		return servers.List(r.Context())
	}))
}

// mcpFailure 仅在目录已发布时向管理页返回脱敏的清理失败详情。
func mcpFailure(err error, prefix, removed string) error {
	var cleanup *mcp.CleanupError
	if !errors.As(err, &cleanup) {
		return err
	}
	return &mcpPartialFailure{cause: err, Description: prefix + err.Error(), Removed: removed, CleanupError: err.Error()}
}

type mcpPartialFailure struct {
	cause        error
	Description  string `json:"description"`
	Removed      string `json:"removed,omitempty"`
	CleanupError string `json:"cleanup_error"`
}

// Error 返回已脱敏的操作说明。
func (e *mcpPartialFailure) Error() string { return e.Description }

// Unwrap 保留已发布配置的清理失败原因。
func (e *mcpPartialFailure) Unwrap() error { return e.cause }
