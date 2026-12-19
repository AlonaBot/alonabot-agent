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
)

// Agent 自身执行的操作名，上报、策略查询和确认使用同一个值。
const (
	shellOperation = "agent/shell"
	// RenderImageOperation 控制向受限渲染服务提交文档。
	RenderImageOperation = "agent/render_image"
	// ViewImageOperation 控制模型主动查看本轮图片。
	ViewImageOperation = "agent/view_image"
	// SendMessageOperation 保留富消息发送的 Core 策略键。
	SendMessageOperation = "agent/send_message"
	// MessageFormatOperation 保留消息格式查询的 Core 策略键。
	MessageFormatOperation = "agent/get_message_format"
	// LoadSkillOperation 保留技能加载的 Core 策略键。
	LoadSkillOperation = "agent/load_skill"
	// ScheduleTaskOperation 保留创建任务的 Core 策略键。
	ScheduleTaskOperation = "agent/schedule_task"
	// ListTasksOperation 保留查询任务的 Core 策略键。
	ListTasksOperation = "agent/list_tasks"
	// CancelTaskOperation 保留取消任务的 Core 策略键。
	CancelTaskOperation = "agent/cancel_task"
)

// mcpDiscoverTimeout 限制上报前等待 MCP 服务器响应的时间：发现期间持有连接锁，无响应的服务器会使管理页无法删除它。
const mcpDiscoverTimeout = 15 * time.Second

// builtinOperations 列出不依赖外部连接的操作。
var builtinOperations = []toolapi.OperationSpec{
	{Name: RenderImageOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	{Name: ViewImageOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	{Name: shellOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Destructive},
	{Name: SendMessageOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Write},
	{Name: MessageFormatOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	{Name: LoadSkillOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	{Name: ScheduleTaskOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Write},
	{Name: ListTasksOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.ReadOnly},
	{Name: CancelTaskOperation, DefaultPolicy: toolapi.DefaultAllow, Effect: toolapi.Write},
}

// mcpOperation 生成保持兼容的 mcp/<server>/<tool> 操作策略键。
func mcpOperation(server, tool string) string { return "mcp/" + server + "/" + tool }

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

// SyncOperations 串行汇总并上报内置与 MCP 操作，跳过已被 Core 接受的同一目录。
func (a *Reporter) SyncOperations(ctx context.Context) {
	// 1. 读取目录与上报在同一把锁内完成，较早的目录不会覆盖较新的目录。
	a.operationsMu.Lock()
	defer a.operationsMu.Unlock()

	operations := slices.Clone(builtinOperations)
	for _, peer := range a.MCP.Snapshot() {
		tools := peer.LastTools.Load()
		if tools == nil {
			continue
		}
		for _, tool := range *tools {
			operations = append(operations, toolapi.OperationSpec{Name: mcpOperation(peer.Config.Name, tool.Name), DefaultPolicy: toolapi.DefaultAllow, Effect: agentmcp.Effect(tool.Annotations)})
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
		slog.Warn(fmt.Sprintf("Agent could not report its tool operations to Core: %v", err), "error", err)
		return
	}
	a.syncedOperations = operations
}

// Reporter 串行发布 Core 操作目录，最近成功目录由 operationsMu 保护。
type Reporter struct {
	MCP              *agentmcp.Connections
	Sanitize         func(string) string
	operationsMu     sync.Mutex
	syncedOperations []toolapi.OperationSpec
}

// Reset 清空启动代次的运行快照，调用方在组件启动阶段执行。
func (a *Reporter) Reset() { a.syncedOperations = nil }

// Changed 按目录变化范围重新发现或同步操作目录。
func (a *Reporter) Changed(ctx context.Context, peers []*agentmcp.Peer) {
	if len(peers) > 0 {
		a.DiscoverOperations(ctx, peers)
	} else {
		a.SyncOperations(ctx)
	}
}
