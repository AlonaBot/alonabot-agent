package tools

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"log/slog"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/agent"
	componentapi "github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	agentmcp "github.com/AlonaBot/alonabot-agent/internal/mcp"
	agentmemory "github.com/AlonaBot/alonabot-agent/internal/memory"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// 工具可读名称省略的组件标记及 Shell 的平台选择值。
const (
	toolPluginPrefix   = "alonabot-plugin-"
	toolOfficialSuffix = "-official"
	windowsGOOS        = "windows"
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

// Tool 固定本轮工具定义、执行来源和显式可见性，Core 操作键始终保留原值。
type Tool struct {
	confirm    bool // 有效策略要求交互确认。
	Visibility Visibility
	sanitize   func(string) string

	original   string // Core 完整服务名、agent/shell 或 mcp/<server>/<tool>，执行和确认始终使用它。
	Definition provider.Tool
	peer       *agentmcp.Peer
	session    *mcp.ClientSession // 本轮目录捕获的来源，不随下一轮重建映射。
	mcpName    string
	effect     toolapi.Effect
	source     *adapterSource // 隔离的目标能力经 Core 动作 RPC 调用。
	shell      bool
	Local      func(Approval, json.RawMessage) (string, error) // 返回完整结果与执行错误，由 invoke 统一记录与编码。
	blocked    bool                                            // 后台任务没有 Actor，拒绝所有需要交互确认的工具。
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
	policies     map[string]toolapi.Policy // 本轮 Profile 下 Agent 自身操作的策略，未列出的操作为 allow。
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

// AddLocal 加入 Agent 自身执行的工具；当前策略禁止 operation 时不展示给模型。
func (c *Catalog) AddLocal(operation string, tool Tool) {
	if c.policies[operation] == toolapi.PolicyDeny {
		return
	}
	tool.confirm = c.policies[operation] == toolapi.PolicyConfirm
	tool.original = operation
	tool.Visibility = VisibilityAlways
	tool.sanitize = c.sanitize
	c.ByName[tool.Definition.Name] = tool
	c.Definitions = append(c.Definitions, tool.Definition)
}

// ListTools 汇总当前身份可用的 Core、MCP 与 Shell 工具，明确标记常驻及延迟可见性。
func (a *Reporter) ListTools(c interface {
	context.Context
	Config() config.Config
	AdapterFor(string) (*sdk.AdapterClient, error)
}, target string, interactive, admin bool) (Catalog, error) {
	// 1. 读取 Core 准许列出的工具，并按记忆配置与当前管理员身份收窄本地工具。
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
		tools = append(tools, Tool{Visibility: visibility, original: tool.Name, confirm: tool.Policy == toolapi.PolicyConfirm, blocked: !interactive && tool.Policy == toolapi.PolicyConfirm, Definition: provider.Tool{Description: tool.Description, InputSchema: tool.InputSchema}})
	}
	if interactive && admin && policies[shellOperation] != toolapi.PolicyDeny {
		tools = append(tools, Tool{original: shellOperation, confirm: policies[shellOperation] == toolapi.PolicyConfirm, shell: true, Definition: provider.Tool{
			Description: "Run a shell command on the Core host. Requires an interactive Core Admin and the current operation policy. Return stdout, stderr, and the exit code.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"],"additionalProperties":false}`),
		}})
	}

	// 2. 汇总本轮 MCP 连接的工具，隐藏策略禁止的工具，记录单个来源失败并响应调用取消。
	for _, peer := range a.MCP.SnapshotFor(c) {
		session, entries, err := peer.Tools(c)
		var additions []Tool
		if err == nil {
			for _, tool := range entries {
				schema, encodeError := json.Marshal(tool.InputSchema)
				if encodeError != nil {
					err = fmt.Errorf("encode MCP tool schema: %w", encodeError)
					break
				}
				if schema[0] != '{' {
					err = fmt.Errorf("MCP tool input schema must be an object")
					break
				}
				operation := mcpOperation(peer.Config.Name, tool.Name)
				if policies[operation] == toolapi.PolicyDeny {
					continue
				}
				additions = append(additions, Tool{original: operation, confirm: policies[operation] == toolapi.PolicyConfirm, blocked: !interactive && policies[operation] == toolapi.PolicyConfirm, Visibility: VisibilityDeferred, peer: peer, session: session, mcpName: tool.Name, effect: agentmcp.Effect(tool.Annotations), Definition: provider.Tool{Description: tool.Description, InputSchema: schema}})
			}
		}
		if err != nil {
			if c.Err() != nil {
				return Catalog{}, c.Err()
			}
			slog.Warn("MCP tools unavailable", "server", peer.Config.Sanitize(peer.Config.Name), "error", peer.Config.Sanitize(err.Error()))
			continue
		}
		tools = append(tools, additions...)
	}

	a.SyncOperations(c)

	// 3. 为外部工具分配模型可用名称，并加入技能与任务工具。
	catalog := mapTools(tools)
	catalog.AccountID = accountID
	catalog.policies = policies
	catalog.sanitize = a.Sanitize
	for name, tool := range catalog.ByName {
		tool.sanitize = a.Sanitize
		catalog.ByName[name] = tool
	}

	return catalog, nil
}

// mapTools 优先使用可读来源名，仅对过长或碰撞的名称添加确定性短哈希。
func mapTools(entries []Tool) Catalog {
	sort.Slice(entries, func(i, j int) bool { return entries[i].original < entries[j].original })
	shortOwners := make(map[string]map[string]bool)
	for _, tool := range entries {
		if tool.source != nil || tool.peer != nil || tool.original == shellOperation || tool.original == agentmemory.MemoryTool {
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
		case tool.original == shellOperation:
			name = "Shell"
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

// RunCatalog 只纳入 Core 允许 Agent 调用且归直接调用方所有的工具。目录未提供第三方工具的访问名单。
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
		entries = append(entries, Tool{original: entry.Name, confirm: entry.Policy == toolapi.PolicyConfirm, sanitize: a.Sanitize, Visibility: visibility, blocked: c.User() == "" && entry.Policy == toolapi.PolicyConfirm, Definition: provider.Tool{Description: entry.Description, InputSchema: entry.InputSchema}})
	}
	catalog := mapTools(entries)
	catalog.sanitize = a.Sanitize
	return catalog, nil
}

// FullName 返回执行与准入使用的完整工具名。
func (t Tool) FullName() string { return t.original }

// Invoke 统一执行工具，独立轮次另保留 Core 原始载荷和执行错误。
func (t Tool) Invoke(ctx context.Context, arguments json.RawMessage, outcome *agent.ToolResult) (content string, record agentmemory.ToolCallRecord) {
	started := time.Now()
	summarize := func(raw string, limit int) string {
		if t.sanitize != nil {
			raw = t.sanitize(raw)
		}
		return SafeSummary(raw, limit)
	}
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
	record = agentmemory.ToolCallRecord{Name: t.Definition.Name, OriginalName: t.original, Status: "ok", ArgsSummary: summarize(args, argumentSummaryLimit)}
	slog.Info("Agent started a tool call", "tool", record.Name, "original_tool", record.OriginalName, "status", "running", "duration_ms", int64(0), "args_summary", record.ArgsSummary, "result_summary", "")
	var failure error
	var preview string
	events := records.From(ctx)

	defer func() {
		record.DurationMs = time.Since(started).Milliseconds()
		raw := content
		content = ToolResult(content, failure)
		if t.peer != nil {
			raw = t.peer.Config.Sanitize(raw)
			content = t.peer.Config.Sanitize(content)
		}
		t.report(events, started, arguments, raw, preview, failure)
		if failure != nil {
			if outcome != nil {
				outcome.Failure = &agent.Failure{Code: errcode.Of(failure).String(), Message: failure.Error()}
			}
			record.Status = "error"
			if errcode.Of(failure) == errcode.PermissionDenied {
				record.Status = "denied"
			}
		}
		// 搜索结果含第三方完整参数定义，历史仅记录加载身份。
		if t.original == SearchToolsName && failure == nil {
			record.ResultSummary = "tool search completed"
		} else {
			record.ResultSummary = summarize(content, resultSummaryLimit)
		}
		fields := []any{"tool", record.Name, "original_tool", record.OriginalName, "status", record.Status, "duration_ms", record.DurationMs, "args_summary", record.ArgsSummary, "result_summary", record.ResultSummary}
		if failure != nil {
			slog.Warn("Agent tool call failed", fields...)
		} else {
			slog.Info("Agent completed a tool call", fields...)
		}
	}()

	// 1. 本地、Shell 和 Core 工具沿用各自的授权入口。
	if t.blocked {
		failure = errcode.PermissionDenied.New("tool requires an interactive actor")
		return "", record
	}
	if t.shell {
		var result string
		result, failure = runShell(ctx, t.approval(ctx), arguments)
		return result, record
	}
	if t.Local != nil {
		var result string
		result, failure = t.Local(t.approval(ctx), arguments)
		return result, record
	}
	if t.peer == nil {
		var result json.RawMessage
		// Core 工具与平台动作在调用内部完成授权，SDK 只返回一次调用结果。
		var id string
		if t.confirm {
			id = rand.Text()
			events.Send(started, execution.Report{Stage: "confirmation", Name: id, Status: "waiting_confirmation"})
		}
		if t.source != nil {
			result, failure = t.source.call(arguments)
		} else {
			result, failure = toolapi.Invoke(ctx, t.original, arguments)
		}
		if t.confirm {
			status := approvalStatus(failure)
			if status == "failed" {
				status = "unknown"
			}
			events.Send(started, execution.Report{Stage: "confirmation", Name: id, Status: status})
		}
		// 平台动作错误仍可附带部分结果，只有空 RawMessage 留空。
		if outcome != nil && len(result) > 0 {
			outcome.Raw = result
		}
		return string(result), record
	}

	// 2. MCP 确认完成后只调用一次，失败结果和协议载荷同时保留。
	if failure = t.approval(ctx)(string(arguments), t.effect, false); failure != nil {
		return "", record
	}
	if failure = ctx.Err(); failure != nil {
		return "", record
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
	return content, record
}

// runShell 经 Core 确认后在组件数据目录执行命令，将非零退出码连同完整输出返回。
// 参数、确认、启动或结果编码失败时返回错误。
func runShell(ctx context.Context, approve Approval, arguments json.RawMessage) (string, error) {
	var input struct {
		Command *string `json:"command"`
	}
	if err := json.Unmarshal(arguments, &input); err != nil {
		return "", errcode.InvalidArgument.New(err.Error())
	}
	if input.Command == nil {
		return "", errcode.InvalidArgument.New("command is required")
	}

	// 1. 完整命令经 Core 策略确认后才启动进程。
	if err := approve(*input.Command, toolapi.Destructive, false); err != nil {
		return "", err
	}
	command := exec.CommandContext(ctx, "sh", "-c", *input.Command)
	if runtime.GOOS == windowsGOOS {
		command = exec.CommandContext(ctx, "cmd", "/C", *input.Command)
	}
	command.Dir = componentapi.DataDir(ctx)
	var stdout, stderr bytes.Buffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err := command.Run()

	// 2. 非零退出码作为执行结果保留，启动失败仍返回完整错误。
	exitCode := 0
	var exitError *exec.ExitError
	if errors.As(err, &exitError) {
		exitCode = exitError.ExitCode()
	} else if err != nil {
		return "", err
	}
	result, err := json.Marshal(struct {
		Stdout   string `json:"stdout"`
		Stderr   string `json:"stderr"`
		ExitCode int    `json:"exit_code"`
	}{stdout.String(), stderr.String(), exitCode})
	return string(result), err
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
