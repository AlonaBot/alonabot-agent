package mcp

import (
	"fmt"
	"log/slog"
	"net/http"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
)

type pageMCPTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Effect      toolapi.Effect `json:"effect"`
}

type pageMCPServer struct {
	Name        string        `json:"name"`
	Transport   string        `json:"transport"`
	Status      string        `json:"status"`
	Tools       []pageMCPTool `json:"tools"`
	Error       string        `json:"error,omitempty"`
	Managed     bool          `json:"managed"`
	Command     string        `json:"command,omitempty"`
	Args        []string      `json:"args,omitempty"`
	URL         string        `json:"url,omitempty"`
	EnvNames    []string      `json:"env_names,omitempty"`
	HeaderNames []string      `json:"header_names,omitempty"`
}

// pageStatus 在门禁保护下读取单服务器连接状态及最近工具目录。
func (p *Peer) pageStatus(r *http.Request) (pageMCPServer, error) {
	select {
	case p.gate <- struct{}{}:
	case <-r.Context().Done():
		return pageMCPServer{}, r.Context().Err()
	}
	defer func() { <-p.gate }()
	result := pageMCPServer{
		Name:      p.Config.Name,
		Transport: p.Config.Transport,
		Status:    "disconnected",
		Tools:     []pageMCPTool{},
		Managed:   p.managed,
		Command:   p.Config.Command,
		Args:      append([]string(nil), p.Config.Args...),
		URL:       p.Config.URL,
	}
	for _, pair := range p.Config.Env {
		result.EnvNames = append(result.EnvNames, pair.Name)
	}
	for _, pair := range p.Config.Headers {
		result.HeaderNames = append(result.HeaderNames, pair.Name)
	}
	if p.session != nil {
		result.Status = "connected"
		// gate 内只接收当前会话的结束通知，保留最近成功的工具目录。
		if ended := p.sessionEnd; ended.session == p.session {
			select {
			case <-ended.done:
				p.lastError = ended.err
				if p.lastError == nil {
					p.lastError = fmt.Errorf("MCP session closed")
				}
			default:
			}
		}
	}
	if p.lastError != nil {
		result.Status = "error"
		result.Error = p.Config.Sanitize(p.lastError.Error())
	}
	if tools := p.LastTools.Load(); tools != nil {
		for _, tool := range *tools {
			result.Tools = append(result.Tools, pageMCPTool{Name: p.Config.Sanitize(tool.Name), Description: p.Config.Sanitize(tool.Description), Effect: Effect(tool.Annotations)})
		}
	}
	return result, nil
}

// PageMCP 返回服务器目录、加载问题和文件路径。指定名称时尝试重连并返回单台服务器的状态，重连错误记入日志后继续查询状态。
func (a *Connections) PageMCP(r *http.Request, name string) (any, error) {
	filePath, err := a.ensureMCPLoaded(r.Context())
	if err != nil {
		return nil, err
	}
	servers := []pageMCPServer{}
	for _, peer := range a.Snapshot() {
		if name != "" && peer.Config.Name != name {
			continue
		}
		if name != "" {
			if err := peer.reconnect(r.Context()); err != nil {
				slog.Warn(fmt.Sprintf("MCP server %q reconnect failed: %s", peer.Config.Sanitize(name), peer.Config.Sanitize(err.Error())), "server", peer.Config.Sanitize(name), "error", peer.Config.Sanitize(err.Error()))
			}
			a.Changed(r.Context(), nil)
		}
		server, err := peer.pageStatus(r)
		if err != nil {
			return nil, err
		}
		if name != "" {
			return server, nil
		}
		servers = append(servers, server)
	}
	if name != "" {
		return nil, errcode.NotFound.New("unknown MCP server")
	}
	return struct {
		Servers  []pageMCPServer `json:"servers"`
		Problems []Problem       `json:"problems"`
		FilePath string          `json:"file_path,omitempty"`
	}{servers, a.mcpProblemsSnapshot(), filePath}, nil
}
