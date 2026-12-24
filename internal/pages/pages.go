package pages

import (
	"context"
	"net/http"
	"strings"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/permission/request"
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
	skillsImportRoute       = "skills/import"
	skillsReloadRoute       = "skills/reload"
	skillsEnabledRoute      = "skills/enabled"
	skillsFilesRoute        = "skills/files"
	skillsFileRoute         = "skills/file"
	memoryRoute             = "memory"
	conversationRoute       = "conversation"
	conversationDisplayPath = "/pages/conversations"
	tasksRoute              = "tasks"
	pageAPIPrefix           = "/pages/api/"
)

// RegisterPages 登记本组件页面的业务接口，管理后台也可清除记忆和读取技能列表。
func (a *Router) RegisterPages(p *sdk.Plugin) {
	p.HTTP(http.MethodDelete, pageAPIPrefix+memoryRoute).Permission(request.WebUI).Handle(http.HandlerFunc(a.serveResponse))
	p.HTTP(http.MethodGet, pageAPIPrefix+skillsRoute).Permission(request.WebUI).Handle(http.HandlerFunc(a.serveResponse))
	p.HTTP(http.MethodGet, conversationDisplayPath).Handle(http.HandlerFunc(a.serveResponse))
	for _, route := range []struct{ method, path string }{
		{http.MethodGet, personasRoute}, {http.MethodPost, personasRoute}, {http.MethodPut, personasRoute}, {http.MethodDelete, personasRoute},
		{http.MethodGet, mcpRoute}, {http.MethodPost, mcpRoute}, {http.MethodPut, mcpRoute}, {http.MethodDelete, mcpRoute}, {http.MethodPost, mcpReconnectRoute}, {http.MethodPost, mcpReloadRoute},
		{http.MethodPost, skillsRoute}, {http.MethodDelete, skillsRoute}, {http.MethodPost, skillsUploadRoute}, {http.MethodGet, skillsImportRoute}, {http.MethodPost, skillsImportRoute}, {http.MethodPost, skillsReloadRoute},
		{http.MethodPut, skillsEnabledRoute}, {http.MethodGet, skillsFilesRoute}, {http.MethodGet, skillsFileRoute}, {http.MethodPut, skillsFileRoute},
		{http.MethodGet, memoryRoute}, {http.MethodPost, memoryRoute}, {http.MethodPatch, memoryRoute},
		{http.MethodGet, conversationRoute}, {http.MethodDelete, conversationRoute},
		{http.MethodGet, tasksRoute}, {http.MethodPost, tasksRoute}, {http.MethodPut, tasksRoute}, {http.MethodDelete, tasksRoute},
	} {
		p.HTTP(route.method, pageAPIPrefix+route.path).Handle(http.HandlerFunc(a.serveResponse))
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
	case skillsImportRoute:
		result, status, err = a.Skills.PageSkillsImport(r)
	case skillsReloadRoute:
		if r.ContentLength != 0 {
			if err = agenthttpapi.DecodePageRequest(r, &struct{}{}); err != nil {
				break
			}
		}
		// 重载与编辑共用操作锁，旧目录的读取不得在新写入之后发布。
		result = a.Skills.Reload(r.Context())
	case skillsEnabledRoute:
		result, err = a.Skills.PageSkillEnabled(r)
	case skillsFilesRoute:
		result, err = a.Skills.PageSkillFiles(r)
	case skillsFileRoute:
		result, err = a.Skills.PageSkillFile(r)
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

// Router 将管理请求交给领域所有者。
type Router struct {
	ResetRuns func(context.Context, string, uint64)
	TaskRuns  *agenttasks.Runs
	Memory    *memory.Store
	Skills    *skills.Directory
	Personas  *personas.Store
	MCP       *agentmcp.Connections
}
