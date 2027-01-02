package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	platformapi "github.com/AlonaBot/AlonaBot/sdk/platform"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	agentconfig "github.com/AlonaBot/alonabot-agent/internal/config"
	agentmcp "github.com/AlonaBot/alonabot-agent/internal/mcp"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
)

// DiscoveryContext 提供工具发现所需的当前配置和目标适配器。
type DiscoveryContext interface {
	context.Context
	Config() config.Config
	AdapterFor(string) (*platformapi.Client, error)
}

// ListTools 汇总当前身份可用的 Core、MCP 与本地工具，明确标记常驻及延迟可见性。
func (a *Reporter) ListTools(c DiscoveryContext, target string, interactive bool, local ...Tool) (Catalog, error) {
	// 1. 读取 Core 准许列出的工具，并按记忆配置收窄记忆工具。
	core, err := toolapi.List(c)
	if err != nil {
		return Catalog{}, err
	}
	policies, err := toolapi.OperationPolicies(c)
	if err != nil {
		return Catalog{}, err
	}
	tools, accountID, adapterID, err := adapterTools(c, target, interactive)
	if err != nil {
		return Catalog{}, err
	}
	for _, tool := range core {
		if tool.Policy == toolapi.PolicyConfirm {
			policies[tool.Name] = tool.Policy
		}
		if tool.Name == agentmemory.MemoryTool && !c.Config().Bool(agentconfig.MemoryEnabledKey) {
			continue
		}
		tools = append(tools, coreTool(tool, interactive))
	}
	catalog := Catalog{AdapterID: adapterID, AccountID: accountID, policies: policies, sanitize: a.Sanitize}
	for _, tool := range local {
		if bound, ok := catalog.bindLocal(tool); ok {
			tools = append(tools, bound)
		}
	}

	// 2. 汇总本轮 MCP 连接的工具，隐藏策略禁止的工具，记录单个来源失败并响应调用取消。
	for _, peer := range a.MCP.SnapshotFor(c) {
		additions, err := mcpTools(c, peer, policies, interactive)
		if err != nil {
			if c.Err() != nil {
				return Catalog{}, c.Err()
			}
			slog.Warn("Agent could not load tools from an MCP server", "server", peer.Config.Sanitize(peer.Config.Name), "error", peer.Config.Sanitize(err.Error()))
			continue
		}
		tools = append(tools, additions...)
	}

	// 3. 同步后统一分配名称，按上报结果绑定默认确认要求。
	if !a.SyncOperations(c) {
		catalog.unpublished = a.Builtins
	}
	catalog.mapTools(tools)
	return catalog, nil
}

// coreTool 仅接收 Core 已授权列出的条目，非交互调用保留定义并在执行前拒绝确认操作。
func coreTool(entry toolapi.Info, interactive bool) Tool {
	visibility := VisibilityDeferred
	if entry.AlwaysVisible {
		visibility = VisibilityAlways
	}
	confirm := entry.Policy == toolapi.PolicyConfirm
	return Tool{
		original: entry.Name, effect: entry.Effect, confirm: confirm, blocked: !interactive && confirm,
		Visibility: visibility, Definition: provider.Tool{Description: entry.Description, InputSchema: entry.InputSchema},
	}
}

// RunCatalog 收集 Core 开放给 Agent 的工具，后续由调用方的选择收窄范围。
func (a *Reporter) RunCatalog(c *sdk.RPCContext) (Catalog, error) {
	listed, err := toolapi.List(c)
	if err != nil {
		return Catalog{}, err
	}
	var entries []Tool
	interactive := c.User() != ""
	for _, entry := range listed {
		entries = append(entries, coreTool(entry, interactive))
	}
	catalog := Catalog{sanitize: a.Sanitize}
	catalog.mapTools(entries)
	return catalog, nil
}

// mcpTools 将单个服务器的目录绑定到本轮会话，任一声明无效时整组返回错误。
func mcpTools(ctx context.Context, peer *agentmcp.Peer, policies map[string]toolapi.Policy, interactive bool) ([]Tool, error) {
	session, entries, err := peer.Tools(ctx)
	if err != nil {
		return nil, err
	}
	var tools []Tool
	for _, tool := range entries {
		schema, err := json.Marshal(tool.InputSchema)
		if err != nil {
			return nil, fmt.Errorf("encode MCP tool schema: %w", err)
		}
		if schema[0] != '{' {
			return nil, errors.New("MCP tool input schema must be an object")
		}
		spec := mcpOperation(peer.Config.Name, tool)
		if policies[spec.Name] == toolapi.PolicyDeny {
			continue
		}
		confirm := policies[spec.Name] == toolapi.PolicyConfirm
		tools = append(tools, Tool{
			original: spec.Name, confirm: confirm, blocked: !interactive && confirm,
			Visibility: VisibilityDeferred, mcp: &mcpSource{server: peer.Config.Name, name: tool.Name, sanitize: peer.Config.Sanitize, call: session.CallTool},
			effect:     spec.Effect,
			Definition: provider.Tool{Description: spec.Description, InputSchema: schema},
		})
	}
	return tools, nil
}
