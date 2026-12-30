package mcp

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
)

type pageMCPTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Effect      toolapi.Effect `json:"effect"`
}

// ServerStatus 展示连接与工具状态，环境变量和请求头只公开名称。
type ServerStatus struct {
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

// status 在门禁保护下读取单服务器连接状态及最近工具目录。
func (p *Peer) status(ctx context.Context) (ServerStatus, error) {
	select {
	case p.gate <- struct{}{}:
	case <-ctx.Done():
		return ServerStatus{}, ctx.Err()
	}
	defer func() { <-p.gate }()
	result := ServerStatus{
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

// Directory 同时返回服务器状态及文件加载问题。
type Directory struct {
	Servers  []ServerStatus `json:"servers"`
	Problems []Problem      `json:"problems"`
	FilePath string         `json:"file_path,omitempty"`
}

// List 从同一代目录读取服务器和问题，逐个等待门禁时不持目录锁。
func (a *Connections) List(ctx context.Context) (Directory, error) {
	path, err := a.ensureMCPLoaded(ctx)
	if err != nil {
		return Directory{}, err
	}
	a.mcpMu.RLock()
	peers, problems := a.mcp, append([]Problem{}, a.mcpProblems...)
	a.mcpMu.RUnlock()
	result := Directory{FilePath: path, Problems: problems, Servers: make([]ServerStatus, 0, len(peers))}
	for _, peer := range peers {
		status, err := peer.status(ctx)
		if err != nil {
			return result, err
		}
		result.Servers = append(result.Servers, status)
	}
	return result, nil
}

// Reconnect 重连失败仍返回服务器当前状态，错误说明经服务器配置脱敏。
func (a *Connections) Reconnect(ctx context.Context, name string) (ServerStatus, error) {
	if _, err := a.ensureMCPLoaded(ctx); err != nil {
		return ServerStatus{}, err
	}
	peers := a.Snapshot()
	i := peerIndex(peers, name)
	if i < 0 {
		return ServerStatus{}, errcode.NotFound.New("unknown MCP server")
	}
	peer := peers[i]
	if err := peer.reconnect(ctx); err != nil {
		slog.Warn("Agent could not reconnect to the MCP server", "server", peer.Config.Sanitize(name), "error", peer.Config.Sanitize(err.Error()))
	}
	a.Changed(ctx, nil)
	return peer.status(ctx)
}
