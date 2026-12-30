package tools

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	platformapi "github.com/AlonaBot/AlonaBot/sdk/platform"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	agentmcp "github.com/AlonaBot/alonabot-agent/internal/mcp"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 工具可读名称省略的组件标记。
const (
	toolPluginPrefix   = "alonabot-plugin-"
	toolOfficialSuffix = "-official"
)

const (
	toolNameLimit  = 64 // 六种 Provider 的共同命名范围。
	toolNamePrefix = "_"
	toolHashDigits = 8 // FNV-1a 32 位的十六进制宽度。
	// ToolSummaryBytes 沿用 Core 操作确认的 UTF-8 字节上限。
	ToolSummaryBytes = 1024 // core.tool.confirm 的 UTF-8 字节上限。
)

// Visibility 决定开启工具搜索时模型何时获得完整工具定义。
type Visibility uint8

const (
	// VisibilityAlways 在本轮开始时直接提供完整定义。
	VisibilityAlways Visibility = iota
	// VisibilityDeferred 将完整定义留待 ToolSearch 加载。
	VisibilityDeferred
)

// AgentToolResult 保存本地工具的执行结果，只有 Content 进入模型上下文。
type AgentToolResult struct {
	Content           []ContentBlock  `json:"content"`
	Details           json.RawMessage `json:"details"`                     // 日志与界面使用的详情。
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"` // 供程序读取的结果。
	Usage             json.RawMessage `json:"usage,omitempty"`             // 工具自身用量，独立于模型请求。
	IsError           bool            `json:"isError,omitempty"`           // 保留可读结果的执行失败。
	Terminate         bool            `json:"terminate,omitempty"`         // 当前调用请求在整批完成后结束。
}

// ContentBlock 按 Type 携带文本或图片，图片字节在 JSON 中编码为 base64。
type ContentBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     []byte `json:"data,omitempty"`
	MIMEType string `json:"mimeType,omitempty"`
	Legend   string `json:"-"` // 本轮模型使用的动图帧说明。
}

// TextResult 将文本工具的完整输出作为一个模型可读块。
func TextResult(text string) AgentToolResult {
	return AgentToolResult{Content: []ContentBlock{{Type: "text", Text: text}}}
}

// Tool 固定本轮工具定义、执行来源和显式可见性，Core 操作键始终保留原值。
type Tool struct {
	Review       Review // 仅当前轮次的 confirm 操作在实际授权点调用。
	confirm      bool   // 有效策略要求交互确认。
	forceConfirm bool   // Core 尚未接收本地操作的默认确认声明。
	Visibility   Visibility
	sanitize     func(string) string

	original   string // Core 完整服务名、agent/shell 或 mcp/<server>/<tool>，执行和确认始终使用它。
	Definition provider.Tool
	peer       *agentmcp.Peer
	session    *mcp.ClientSession // 本轮目录捕获的来源，不随下一轮重建映射。
	mcpName    string
	effect     toolapi.Effect
	source     *adapterSource                                                            // 隔离的目标能力经 Core 动作 RPC 调用。
	Forward    func(json.RawMessage) (string, json.RawMessage, error)                    // 展开执行副本，保留模型原始调用。
	Local      func(context.Context, Approval, json.RawMessage) (AgentToolResult, error) // 返回完整结果与执行错误，由 Invoke 统一记录与编码。
	blocked    bool                                                                      // 后台任务没有 Actor，拒绝所有需要交互确认的工具。
}

// Catalog 保存本轮工具目录、有效策略及已加载定义，搜索加载持续到轮次结束。
type Catalog struct {
	ResultImages []provider.Image // 当前批次按调用顺序查看的图片，由工具循环移交给模型。
	Definitions  []provider.Tool
	AccountID    string // 当前目标从发现取得的可信账号，仅用于隔离历史能力。
	ByName       map[string]Tool
	loaded       map[string]bool // 开启搜索时记录本轮已提供给模型的工具。
	requested    map[string]bool // 本轮搜索明确加载的原始工具身份，不把恢复的身份无限续期。
	called       map[string]bool // 本轮实际使用的工具，可独立于更早的历史条目继续执行。
	retained     map[string]bool // 先前在同一目标与 Profile 下加载或调用的身份。
	sanitize     func(string) string
	policies     map[string]toolapi.Policy // 本轮 Profile 下 Agent 自身操作的策略。
	unpublished  []toolapi.OperationSpec   // 本代次首次同步成功前，按内置声明补足默认确认。
}

// Contains 报告当前目录仍包含该操作，包括钩子的收窄结果。
func (c *Catalog) Contains(operation string) bool {
	for _, tool := range c.ByName {
		if tool.original == operation {
			return true
		}
	}
	return false
}

// Policy 返回本轮读取的操作策略；具体执行仍由 Core 复核。
func (c *Catalog) Policy(operation string) toolapi.Policy {
	return c.policies[operation]
}

// HasTool 报告本轮目录是否仍提供该工具。
func (c *Catalog) HasTool(name string) bool {
	_, ok := c.ByName[name]
	return ok
}

// NewLocal 绑定本地操作的模型定义与执行入口，策略由目录登记时确定。
func NewLocal(operation string, definition provider.Tool, run func(context.Context, Approval, json.RawMessage) (string, error)) Tool {
	return NewLocalResult(operation, definition, func(ctx context.Context, approve Approval, raw json.RawMessage) (AgentToolResult, error) {
		text, err := run(ctx, approve, raw)
		return TextResult(text), err
	})
}

// NewLocalResult 绑定返回内容块与执行状态的本地工具。
func NewLocalResult(operation string, definition provider.Tool, run func(context.Context, Approval, json.RawMessage) (AgentToolResult, error)) Tool {
	return Tool{original: operation, Definition: definition, Local: run, Visibility: VisibilityAlways}
}

// requiresConfirmation 仅在 Core 可能按未声明操作放行时强制执行内置确认要求。
func (c *Catalog) requiresConfirmation(operation string) bool {
	return slices.ContainsFunc(c.unpublished, func(spec toolapi.OperationSpec) bool {
		return spec.Name == operation && spec.DefaultPolicy == toolapi.DefaultConfirm
	})
}

// AddLocal 加入 Agent 自身执行的工具；策略禁止时不展示给模型。
func (c *Catalog) AddLocal(tool Tool) {
	operation := tool.original
	if c.policies[operation] == toolapi.PolicyDeny {
		return
	}
	tool.confirm = c.policies[operation] == toolapi.PolicyConfirm
	tool.forceConfirm = c.requiresConfirmation(operation)
	tool.sanitize = c.sanitize
	c.ByName[tool.Definition.Name] = tool
	c.Definitions = append(c.Definitions, tool.Definition)
}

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
	tools, accountID, err := adapterTools(c, target, interactive)
	if err != nil {
		return Catalog{}, err
	}
	for _, tool := range core {
		if tool.Policy == toolapi.PolicyConfirm {
			policies[tool.Name] = tool.Policy
		}
		if tool.Name == agentmemory.MemoryTool && !c.Config().Bool("memory_enabled") {
			continue
		}
		visibility := VisibilityDeferred
		if tool.AlwaysVisible {
			visibility = VisibilityAlways
		}
		tools = append(tools, Tool{Visibility: visibility, original: tool.Name, effect: tool.Effect, confirm: tool.Policy == toolapi.PolicyConfirm, blocked: !interactive && tool.Policy == toolapi.PolicyConfirm, Definition: provider.Tool{Description: tool.Description, InputSchema: tool.InputSchema}})
	}
	for _, tool := range local {
		if policies[tool.original] != toolapi.PolicyDeny {
			tool.confirm = policies[tool.original] == toolapi.PolicyConfirm
			tools = append(tools, tool)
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

	builtinsPublished := a.SyncOperations(c)

	// 3. 统一分配模型可用名称，绑定当前目录的脱敏规则。
	catalog := mapTools(tools)
	if !builtinsPublished {
		catalog.unpublished = a.Builtins
	}
	catalog.AccountID = accountID
	catalog.policies = policies
	catalog.sanitize = a.Sanitize
	for name, tool := range catalog.ByName {
		tool.sanitize = a.Sanitize
		if tool.Local != nil {
			tool.forceConfirm = catalog.requiresConfirmation(tool.original)
		}
		catalog.ByName[name] = tool
	}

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
		operation := mcpOperation(peer.Config.Name, tool.Name)
		if policies[operation] == toolapi.PolicyDeny {
			continue
		}
		confirm := policies[operation] == toolapi.PolicyConfirm
		tools = append(tools, Tool{
			original: operation, confirm: confirm, blocked: !interactive && confirm,
			Visibility: VisibilityDeferred, peer: peer, session: session, mcpName: tool.Name,
			effect:     agentmcp.Effect(tool.Annotations),
			Definition: provider.Tool{Description: tool.Description, InputSchema: schema},
		})
	}
	return tools, nil
}

// mapTools 优先使用可读来源名，仅对过长或碰撞的名称添加确定性短哈希。
func mapTools(entries []Tool) Catalog {
	sort.Slice(entries, func(i, j int) bool { return entries[i].original < entries[j].original })
	shortOwners := make(map[string]map[string]bool)
	for _, tool := range entries {
		if tool.source != nil || tool.peer != nil || tool.Definition.Name != "" || tool.original == agentmemory.MemoryTool {
			continue
		}
		plugin, _, _ := strings.Cut(tool.original, "/")
		short := normalizedToolName(strings.TrimSuffix(strings.TrimPrefix(plugin, toolPluginPrefix), toolOfficialSuffix))
		if shortOwners[short] == nil {
			shortOwners[short] = map[string]bool{}
		}
		shortOwners[short][plugin] = true
	}
	bases := make([]string, len(entries))
	counts := map[string]int{}
	for index, tool := range entries {
		var name string
		switch {
		case tool.Definition.Name != "":
			name = tool.Definition.Name
		case tool.original == agentmemory.MemoryTool:
			name = "Memory"
		case tool.source != nil:
			name = tool.source.base
		case tool.peer != nil:
			name = "mcp__" + normalizedToolName(tool.peer.Config.Name) + "__" + normalizedToolName(tool.mcpName)
		default:
			plugin, operation, _ := strings.Cut(tool.original, "/")
			short := normalizedToolName(strings.TrimSuffix(strings.TrimPrefix(plugin, toolPluginPrefix), toolOfficialSuffix))
			if len(shortOwners[short]) > 1 {
				short = normalizedToolName(plugin)
			}
			name = "plugin__" + short + "__" + normalizedToolName(operation)
		}
		bases[index] = name
		counts[name]++
	}
	catalog := Catalog{ByName: make(map[string]Tool, len(entries))}
	for index, tool := range entries {
		name := bases[index]
		if len(name) > toolNameLimit || counts[name] > 1 {
			name = hashedName(name, tool.original)
		}
		for collision := 1; ; collision++ {
			if _, exists := catalog.ByName[name]; !exists {
				break
			}
			name = hashedName(bases[index], tool.original+"/"+strconv.Itoa(collision))
		}
		tool.Definition.Name = name
		catalog.ByName[name] = tool
		catalog.Definitions = append(catalog.Definitions, tool.Definition)
	}
	return catalog
}

// hashedName 将名称限制在 Provider 共同上限内，后缀只占九个 ASCII 字节。
func hashedName(base, original string) string {
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(original))
	suffix := "_" + fmt.Sprintf("%0*x", toolHashDigits, hash.Sum32())
	return base[:min(len(base), toolNameLimit-len(suffix))] + suffix
}

// normalizedToolName 将非法字符归一化为下划线，生成 Provider 可接受的名称片段。
func normalizedToolName(original string) string {
	var name strings.Builder
	for _, ch := range original {
		if ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '_' {
			name.WriteRune(ch)
		} else {
			name.WriteByte('_')
		}
	}
	result := name.String()
	if result == "" || result[0] >= '0' && result[0] <= '9' {
		result = toolNamePrefix + result
	}
	return result
}

// RunCatalog 收集 Core 开放给 Agent 的工具，后续由调用方的选择收窄范围。
func (a *Reporter) RunCatalog(c *sdk.RPCContext) (Catalog, error) {
	listed, err := toolapi.List(c)
	if err != nil {
		return Catalog{}, err
	}
	var entries []Tool
	for _, entry := range listed {
		visibility := VisibilityDeferred
		if entry.AlwaysVisible {
			visibility = VisibilityAlways
		}
		entries = append(entries, Tool{original: entry.Name, effect: entry.Effect, confirm: entry.Policy == toolapi.PolicyConfirm, sanitize: a.Sanitize, Visibility: visibility, blocked: c.User() == "" && entry.Policy == toolapi.PolicyConfirm, Definition: provider.Tool{Description: entry.Description, InputSchema: entry.InputSchema}})
	}
	catalog := mapTools(entries)
	catalog.sanitize = a.Sanitize
	return catalog, nil
}

// FullName 返回执行与准入使用的完整工具名。
func (t Tool) FullName() string { return t.original }

// summarize 先按来源脱敏再截断，供参数和结果摘要共用。
func (t Tool) summarize(raw string, limit int) string {
	if t.sanitize != nil {
		raw = t.sanitize(raw)
	}
	return SafeSummary(raw, limit)
}

// ResultSummary 对钩子替换的正文沿用工具的脱敏与历史长度限制。
func (t Tool) ResultSummary(text string) string {
	if t.peer != nil {
		text = t.peer.Config.Sanitize(text)
	}
	return t.summarize(text, resultSummaryLimit)
}

// callRecord 对已执行和跳过的调用使用相同的参数脱敏规则。
func (t Tool) callRecord(arguments json.RawMessage) agentmemory.ToolCallRecord {
	// 未展开的转发参数含二次编码的 JSON，摘要只读取目标名。
	args := string(arguments)
	if t.original == CallDeferredName {
		var target struct {
			Name string `json:"name"`
		}
		args = ""
		if json.Unmarshal(arguments, &target) == nil {
			args = target.Name
		}
	}
	return agentmemory.ToolCallRecord{Name: t.Definition.Name, OriginalName: t.original, ArgsSummary: t.summarize(args, argumentSummaryLimit)}
}

// Skipped 记录未执行的请求，跳过工具执行、回执和完成钩子。
func (t Tool) Skipped(run *records.Run, arguments json.RawMessage, reason string) agentmemory.ToolCallRecord {
	record := t.callRecord(arguments)
	record.Status = "skipped"
	record.ResultSummary = t.ResultSummary(reason)
	run.Send(time.Now(), execution.Report{Stage: "tool", Name: t.original, Status: "skipped", Body: &execution.Body{Arguments: string(arguments), Result: reason}})
	return record
}

// Invoke 在同一出口记录拦截或实际执行，保留原始结果、回执和成功工具的结束请求。
func (t Tool) Invoke(ctx context.Context, outcome *agent.ToolResult, denial error) (record agentmemory.ToolCallRecord, deliveries []*message.SendResult, terminate bool, images []provider.Image) {
	started := time.Now()
	arguments := outcome.Call.Arguments
	var content string
	var local AgentToolResult
	record = t.callRecord(arguments)
	record.Status = "ok"
	events := records.From(ctx)
	toolName := fmt.Sprintf("Agent [%s] tool %q", events.LogSource(), record.OriginalName)
	if record.Name != record.OriginalName {
		toolName += fmt.Sprintf(" (%q)", record.Name)
	}
	slog.Debug(toolName+" started", "run_id", events.ID, "tool", record.Name, "original_tool", record.OriginalName, "status", "running", "duration_ms", int64(0), "args_summary", record.ArgsSummary, "result_summary", "")
	var failure error
	var preview string

	defer func() {
		record.DurationMs = time.Since(started).Milliseconds()
		raw := content
		content = ToolResult(content, failure)
		if len(local.Details) > 0 {
			raw = string(local.Details)
		}
		// 结构化失败回执已包含错误，保持模型可直接解析的原文。
		if local.IsError && failure == nil {
			failure = errors.New(content)
		}
		if t.peer != nil {
			raw = t.peer.Config.Sanitize(raw)
			content = t.peer.Config.Sanitize(content)
		}
		outcome.Text = content
		t.report(events, started, arguments, raw, preview, failure)
		if failure != nil {
			outcome.Failure = &agent.Failure{Code: errcode.Of(failure).String(), Message: failure.Error()}
			record.Status = "error"
			if errcode.Of(failure) == errcode.PermissionDenied {
				record.Status = "denied"
			}
		}
		// 搜索结果含第三方完整参数定义，历史仅记录加载身份。
		if t.original == SearchToolsName && failure == nil {
			record.ResultSummary = "tool search completed"
		} else {
			record.ResultSummary = t.summarize(content, resultSummaryLimit)
		}
		fields := []any{"run_id", events.ID, "tool", record.Name, "original_tool", record.OriginalName, "status", record.Status, "duration_ms", record.DurationMs, "args_summary", record.ArgsSummary, "result_summary", record.ResultSummary}
		if failure != nil {
			reason := outcome.Failure.Code
			// 本地工具可能直接把命令输出作为错误，正文只记录失败类别。
			if local.IsError {
				reason += " (tool reported an error)"
			} else if denial != nil || t.blocked {
				reason += " (invocation denied)"
			} else if t.Local == nil {
				reason += " (remote invocation failed)"
			} else {
				reason += " (local execution failed)"
			}
			slog.Warn(fmt.Sprintf("%s failed after %dms: %s", toolName, record.DurationMs, reason), fields...)
		} else {
			slog.Info(fmt.Sprintf("%s completed in %dms", toolName, record.DurationMs), fields...)
		}
	}()

	// 1. 本地和 Core 工具沿用各自的授权入口。
	if denial != nil {
		failure = denial
		return
	}
	if t.blocked {
		failure = errcode.PermissionDenied.New("tool requires an interactive actor")
		return
	}
	if t.Local != nil {
		local, failure = t.Local(ctx, t.approval(ctx), arguments)
		for _, block := range local.Content {
			if block.Type == "image" {
				images = append(images, provider.Image{MediaType: block.MIMEType, Data: block.Data, Legend: block.Legend})
			} else {
				content += block.Text
			}
		}
		outcome.Raw = local.StructuredContent
		terminate = local.Terminate && !local.IsError && failure == nil
		return
	}
	if t.peer == nil {
		var result json.RawMessage
		// Core 工具与平台动作在调用内部完成授权，SDK 只返回一次调用结果。
		var id string
		if t.confirm {
			id = rand.Text()
			events.Send(started, execution.Report{Stage: "confirmation", Name: id, Status: "waiting_confirmation"})
		}
		model, err := t.review(ctx, string(arguments), t.effect)
		if err != nil {
			failure = err
		} else if t.source != nil {
			result, failure = t.source.call(arguments, model)
		} else {
			var invoked toolapi.Result
			invoked, failure = toolapi.InvokeApproved(ctx, t.original, arguments, model)
			result, deliveries, terminate = invoked.Content, invoked.Deliveries, invoked.Terminate
		}
		if t.confirm {
			status := approvalStatus(failure)
			if status == "failed" {
				status = "unknown"
			}
			events.Send(started, execution.Report{Stage: "confirmation", Name: id, Status: status})
		}
		// 平台动作错误仍可附带部分结果，只有空 RawMessage 留空。
		if len(result) > 0 {
			outcome.Raw = result
		}
		content = string(result)
		return
	}

	// 2. MCP 确认完成后只调用一次，失败结果和协议载荷同时保留。
	if failure = t.approval(ctx)(string(arguments), t.effect, false); failure != nil {
		return
	}
	if failure = ctx.Err(); failure != nil {
		return
	}
	result, err := t.session.CallTool(ctx, &mcp.CallToolParams{Name: t.mcpName, Arguments: arguments})
	failure = err
	if result != nil {
		for _, part := range result.Content {
			if image, ok := part.(*mcp.ImageContent); ok {
				preview = base64.StdEncoding.EncodeToString(image.Data)
				break
			}
		}
		encoded, encodeError := json.Marshal(result)
		failure = errors.Join(failure, encodeError)
		content = string(encoded)
		if result.IsError {
			failure = errors.Join(failure, errors.New("MCP tool returned isError"))
		}
	}
	return
}

// ToolResult 保留完整成功载荷，失败时附上可识别的 Core 错误码及全部原因。
func ToolResult(content string, err error) string {
	if err == nil {
		return content
	}
	code := errcode.Of(err)
	if code == 0 {
		code = errcode.Unavailable
	}
	// SDK Error.Error 保留 code 与 safe_message；Join 错误也保留全部说明。
	detail := err.Error()
	prefix := code.String() + ": "
	detail = strings.TrimPrefix(detail, prefix)
	failure := "error: " + code.String() + ": " + detail
	if content != "" {
		return content + "\n" + failure
	}
	return failure
}
