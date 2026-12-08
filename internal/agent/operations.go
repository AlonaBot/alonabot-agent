package agent

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
)

// Agent 自身执行的操作名，上报、策略查询和确认使用同一个值。
const (
	shellOperation         = "agent/shell"
	sendMessageOperation   = "agent/send_message"
	messageFormatOperation = "agent/get_message_format"
	loadSkillOperation     = "agent/load_skill"
	scheduleTaskOperation  = "agent/schedule_task"
	listTasksOperation     = "agent/list_tasks"
	cancelTaskOperation    = "agent/cancel_task"
)

// mcpDiscoverTimeout 限制上报前等待 MCP 服务器响应的时间：发现期间持有连接锁，无响应的服务器会使管理页无法删除它。
const mcpDiscoverTimeout = 15 * time.Second

// builtinOperations 列出不依赖外部连接的操作。
var builtinOperations = []toolapi.OperationSpec{
	{Name: shellOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Destructive},
	{Name: sendMessageOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Write},
	{Name: messageFormatOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	{Name: loadSkillOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	{Name: scheduleTaskOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Write},
	{Name: listTasksOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	{Name: cancelTaskOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Write},
}

// mcpOperation 返回 MCP 工具在 Core 中的操作名。
func mcpOperation(server, tool string) string { return "mcp/" + server + "/" + tool }

// publishOperations 在激活后先上报内置操作，再连接已配置的 MCP 服务器并上报完整目录。
func (a *component) publishOperations(ctx context.Context) {
	a.syncOperations(ctx)
	peers := a.mcpSnapshotFor(ctx)
	if len(peers) > 0 {
		a.discoverOperations(ctx, peers)
	}
}

// discoverOperations 并行读取 peers 的工具目录后上报；单个服务器失败只记录日志，保留它上次成功的目录。
func (a *component) discoverOperations(ctx context.Context, peers []*mcpPeer) {
	discoverCtx, cancel := context.WithTimeout(ctx, mcpDiscoverTimeout)
	defer cancel()

	var wg sync.WaitGroup
	for _, peer := range peers {
		wg.Go(func() {
			if _, _, err := peer.tools(discoverCtx); err != nil && ctx.Err() == nil {
				server, detail := peer.config.sanitize(peer.config.Name), peer.config.sanitize(err.Error())
				slog.WarnContext(ctx, fmt.Sprintf("Agent could not read tools from MCP server %s: %s", server, detail), "server", server, "error", detail)
			}
		})
	}
	wg.Wait()

	a.syncOperations(ctx)
}

// syncOperations 向 Core 整份上报内置操作和各 MCP 连接最近成功的工具目录，目录未变时跳过。
// 上报失败只记录日志，下一次目录变化或对话轮次会重试；执行前的确认不依赖上报结果。
func (a *component) syncOperations(ctx context.Context) {
	// 1. 读取目录与上报在同一把锁内完成，较早的目录不会覆盖较新的目录。
	a.operationsMu.Lock()
	defer a.operationsMu.Unlock()

	operations := slices.Clone(builtinOperations)
	for _, peer := range a.mcpSnapshot() {
		tools := peer.lastTools.Load()
		if tools == nil {
			continue
		}
		for _, tool := range *tools {
			operations = append(operations, toolapi.OperationSpec{Name: mcpOperation(peer.config.Name, tool.Name), DefaultPolicy: toolapi.DefaultAllow, Effect: mcpEffect(tool.Annotations)})
		}
	}

	// 2. 服务器名和工具名都可以包含斜杠，拼接后同名的操作在 Core 中共用一条策略，只上报一次。
	slices.SortStableFunc(operations, func(x, y toolapi.OperationSpec) int { return strings.Compare(x.Name, y.Name) })
	operations = slices.CompactFunc(operations, func(x, y toolapi.OperationSpec) bool { return x.Name == y.Name })
	if slices.Equal(operations, a.syncedOperations) {
		return
	}

	// 3. 上报不随单次请求取消，避免放弃等待的旧请求晚于新目录生效；失败时 Core 的目录未知，清空记录使下次重新上报。
	a.syncedOperations = nil
	if err := toolapi.SyncOperations(context.WithoutCancel(ctx), operations); err != nil {
		slog.WarnContext(ctx, fmt.Sprintf("Agent could not report its tool operations to Core: %v", err), "error", err)
		return
	}
	a.syncedOperations = operations
}
