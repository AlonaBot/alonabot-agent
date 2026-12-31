package tools

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	agentmcp "github.com/AlonaBot/alonabot-agent/internal/mcp"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// mcpDiscoverTimeout 限制上报前等待 MCP 服务器响应的时间：发现期间持有连接锁，无响应的服务器会使管理页无法删除它。
const mcpDiscoverTimeout = 15 * time.Second

// mcpOperation 生成保持兼容的 mcp/<server>/<tool> 操作策略键。
func mcpOperation(server string, tool *mcp.Tool) toolapi.OperationSpec {
	return toolapi.OperationSpec{Name: "mcp/" + server + "/" + tool.Name, Description: tool.Description, DefaultPolicy: toolapi.DefaultAllow, Effect: agentmcp.Effect(tool.Annotations)}
}

// PublishOperations 激活后先上报内置操作，再发现 MCP 工具并发布完整目录。
func (a *Reporter) PublishOperations(ctx context.Context) {
	a.SyncOperations(ctx)
	peers := a.MCP.SnapshotFor(ctx)
	if len(peers) > 0 {
		a.DiscoverOperations(ctx, peers)
	}
}

// DiscoverOperations 并行发现指定服务器工具，保留单服务器失败与其最近成功目录。
func (a *Reporter) DiscoverOperations(ctx context.Context, peers []*agentmcp.Peer) {
	discoverCtx, cancel := context.WithTimeout(ctx, mcpDiscoverTimeout)
	defer cancel()

	var wg sync.WaitGroup
	for _, peer := range peers {
		wg.Go(func() {
			if _, _, err := peer.Tools(discoverCtx); err != nil && ctx.Err() == nil {
				server, detail := peer.Config.Sanitize(peer.Config.Name), peer.Config.Sanitize(err.Error())
				slog.Warn(fmt.Sprintf("Agent could not read tools from MCP server %s: %s", server, detail), "server", server, "error", detail)
			}
		})
	}
	wg.Wait()

	a.SyncOperations(ctx)
}

// SyncOperations 串行汇总并上报内置与 MCP 操作，返回本代次的内置声明是否已被 Core 接受。
func (a *Reporter) SyncOperations(ctx context.Context) bool {
	// 1. 读取目录与上报在同一把锁内完成，较早的目录不会覆盖较新的目录。
	a.operationsMu.Lock()
	defer a.operationsMu.Unlock()

	operations := slices.Clone(a.Builtins)
	for _, peer := range a.MCP.Snapshot() {
		tools := peer.LastTools.Load()
		if tools == nil {
			continue
		}
		for _, tool := range *tools {
			operations = append(operations, mcpOperation(peer.Config.Name, tool))
		}
	}

	// 2. 服务器名和工具名都可以包含斜杠，拼接后同名的操作在 Core 中共用一条策略，只上报一次。
	slices.SortStableFunc(operations, func(x, y toolapi.OperationSpec) int { return strings.Compare(x.Name, y.Name) })
	operations = slices.CompactFunc(operations, func(x, y toolapi.OperationSpec) bool { return x.Name == y.Name })
	if slices.Equal(operations, a.syncedOperations) {
		return true
	}

	// 3. 上报不随单次请求取消，避免放弃等待的旧请求晚于新目录生效；失败后重报目录。
	// 每次上报都含同一组内置声明，后续 MCP 更新失败仍保留已发布的内置策略。
	a.syncedOperations = nil
	if err := toolapi.SyncOperations(context.WithoutCancel(ctx), operations); err != nil {
		slog.Warn(fmt.Sprintf("Agent could not report its tool operations to Core: %v", err), "error", err)
		return a.builtinsPublished
	}
	a.syncedOperations = operations
	a.builtinsPublished = true
	return true
}

// Connections 提供当前全部连接和按调用身份筛选的连接快照。
type Connections interface {
	Snapshot() []*agentmcp.Peer
	SnapshotFor(context.Context) []*agentmcp.Peer
}

// Reporter 串行发布 Core 操作目录，最近成功目录由 operationsMu 保护。
type Reporter struct {
	Builtins          []toolapi.OperationSpec // 组件装配时确定的本地操作。
	MCP               Connections
	SanitizeModels    func(string) string
	operationsMu      sync.Mutex
	syncedOperations  []toolapi.OperationSpec
	builtinsPublished bool
}

// Reset 清空启动代次的运行快照，调用方在组件启动阶段执行。
func (a *Reporter) Reset() {
	a.syncedOperations = nil
	a.builtinsPublished = false
}

// Changed 按目录变化范围重新发现或同步操作目录。
func (a *Reporter) Changed(ctx context.Context, peers []*agentmcp.Peer) {
	if len(peers) > 0 {
		a.DiscoverOperations(ctx, peers)
	} else {
		a.SyncOperations(ctx)
	}
}

// Sanitize 使用当前模型目录和最新的 MCP 连接快照清理工具输出。
func (a *Reporter) Sanitize(text string) string {
	text = a.SanitizeModels(text)
	for _, peer := range a.MCP.Snapshot() {
		text = peer.Config.Sanitize(text)
	}
	return text
}
