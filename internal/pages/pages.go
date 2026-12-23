package pages

import (
	"context"
	"embed"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/web"
	agenthttpapi "github.com/AlonaBot/alonabot-agent/internal/httpapi"
	agentmcp "github.com/AlonaBot/alonabot-agent/internal/mcp"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/personas"
	"github.com/AlonaBot/alonabot-agent/internal/skills"
	agenttasks "github.com/AlonaBot/alonabot-agent/internal/tasks"
)

// Agent 管理页面及 JSON 接口的注册路径与分派键。
const (
	personasRoute           = "personas"
	mcpRoute                = "mcp"
	mcpReconnectRoute       = "mcp/reconnect"
	mcpReloadRoute          = "mcp/reload"
	skillsRoute             = "skills"
	skillsUploadRoute       = "skills/upload"
	skillsReloadRoute       = "skills/reload"
	memoryRoute             = "memory"
	conversationRoute       = "conversation"
	conversationDisplayPath = "/pages/conversations"
	tasksRoute              = "tasks"
	pageAPIPrefix           = "/pages/api/"
)

//go:embed assets
var pageFiles embed.FS

// RegisterPages 登记管理页、JSON 接口及内嵌静态资源，管理操作沿用会话认证。
func (a *Router) RegisterPages(p *sdk.Plugin) {
	// 1. 登记管理页及其公开静态资源。
	for _, declaration := range []struct{ path, title string }{
		{personasRoute, "Personas"}, {mcpRoute, "MCP"}, {skillsRoute, "Skills"}, {memoryRoute, "Memory"}, {tasksRoute, "User tasks"},
	} {
		p.HTTP(http.MethodGet, "/pages/"+declaration.path).PageTitle(declaration.title).Handle(http.HandlerFunc(a.servePage))
	}
	assets, err := fs.Sub(pageFiles, "assets")
	if err != nil {
		panic(err)
	} // embed 的目录在构建时确定。
	p.HTTP(http.MethodGet, "/pages/assets/").Auth(web.AuthStatic).Handle(http.StripPrefix("/pages/assets/", http.FileServerFS(assets)))

	// 2. 以管理会话认证登记页面的业务接口。
	p.HTTP(http.MethodGet, conversationDisplayPath).Handle(http.HandlerFunc(a.serveResponse))
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, personasRoute}, {http.MethodPost, personasRoute}, {http.MethodPut, personasRoute}, {http.MethodDelete, personasRoute},
		{http.MethodGet, mcpRoute}, {http.MethodPost, mcpRoute}, {http.MethodPut, mcpRoute}, {http.MethodDelete, mcpRoute}, {http.MethodPost, mcpReconnectRoute}, {http.MethodPost, mcpReloadRoute},
		{http.MethodGet, skillsRoute}, {http.MethodPost, skillsRoute}, {http.MethodPut, skillsRoute}, {http.MethodDelete, skillsRoute}, {http.MethodPost, skillsUploadRoute}, {http.MethodPost, skillsReloadRoute},
		{http.MethodGet, memoryRoute}, {http.MethodPost, memoryRoute}, {http.MethodPatch, memoryRoute}, {http.MethodDelete, memoryRoute},
		{http.MethodGet, conversationRoute}, {http.MethodDelete, conversationRoute},
		{http.MethodGet, tasksRoute}, {http.MethodPost, tasksRoute}, {http.MethodPut, tasksRoute}, {http.MethodDelete, tasksRoute},
	} {
		p.HTTP(route.method, pageAPIPrefix+route.path).Handle(http.HandlerFunc(a.serveResponse))
	}
}

// servePage 返回内嵌管理页 HTML，读取或写入失败时记录原因。
func (a *Router) servePage(w http.ResponseWriter, r *http.Request) {
	body, err := pageFiles.ReadFile("assets/index.html")
	if err != nil {
		agenthttpapi.PageError(w, r, fmt.Errorf("read embedded page: %w", err))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if _, err := w.Write(body); err != nil {
		slog.Debug("write agent page failed", "error", err)
	}
}

// serveResponse 将已认证的管理请求分派给领域所有者，再写入完整 JSON 结果。
func (a *Router) serveResponse(w http.ResponseWriter, r *http.Request) {
	var result any
	var err error
	status := http.StatusOK
	switch strings.TrimPrefix(r.URL.Path, pageAPIPrefix) {
	case personasRoute:
		result, status, err = a.Personas.PagePersonas(r)
	case mcpRoute:
		result, status, err = a.MCP.PageMCPManage(r)
	case mcpReconnectRoute:
		var input struct {
			Name string `json:"name"`
		}
		err = agenthttpapi.DecodePageRequest(r, &input)
		if err == nil {
			if input.Name == "" {
				err = errcode.InvalidArgument.New("name is required")
			} else {
				result, err = a.MCP.PageMCP(r, input.Name)
			}
		}
	case mcpReloadRoute:
		if r.ContentLength != 0 {
			if err = agenthttpapi.DecodePageRequest(r, &struct{}{}); err != nil {
				break
			}
		}
		reloadErr := a.MCP.ReloadMCP(r.Context())
		result, err = a.MCP.PageMCP(r, "")
		if err == nil && reloadErr != nil {
			result = agentmcp.PageMCPPartialFailure{
				Description:  "MCP configuration reloaded, but closing previous connections failed: " + reloadErr.Error(),
				CleanupError: reloadErr.Error(),
			}
			status = http.StatusInternalServerError
		}
	case skillsRoute:
		result, status, err = a.Skills.PageSkillsManage(r)
	case skillsUploadRoute:
		result, status, err = a.Skills.PageSkillsUpload(r)
	case skillsReloadRoute:
		if r.ContentLength != 0 {
			if err = agenthttpapi.DecodePageRequest(r, &struct{}{}); err != nil {
				break
			}
		}
		// 重载与编辑共用操作锁，旧目录的读取不得在新写入之后发布。
		result = a.Skills.Reload(r.Context())
	case memoryRoute:
		result, status, err = a.Memory.PageMemory(r)
	case conversationRoute, conversationDisplayPath:
		result, err = a.Memory.PageConversation(r, a.ResetRuns)
	case tasksRoute:
		result, status, err = a.TaskRuns.PageTasks(r)
	}
	if err != nil {
		agenthttpapi.PageError(w, r, err)
		return
	}
	agenthttpapi.WriteModelJSON(w, status, result)
}

// Router 将管理请求交给领域所有者，并提供同包内嵌资源。
type Router struct {
	ResetRuns func(context.Context, string, uint64)
	TaskRuns  *agenttasks.Runs
	Memory    *memory.Store
	Skills    *skills.Directory
	Personas  *personas.Store
	MCP       *agentmcp.Connections
}
