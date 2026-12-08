package agent

import (
	"bytes"
	"context"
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

	componentapi "github.com/AlonaBot/AlonaBot/sdk/component"
	"github.com/AlonaBot/AlonaBot/sdk/config"
	"github.com/AlonaBot/AlonaBot/sdk/errcode"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/provider"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	toolNameLimit    = 64 // 六种 Provider 的共同命名范围。
	toolNamePrefix   = "_"
	toolHashDigits   = 16   // FNV-1a 64 位的十六进制宽度。
	toolSummaryBytes = 1024 // core.tool.confirm 的 UTF-8 字节上限。
)

type roundTool struct {
	original   string // Core 完整服务名、agent/shell 或 mcp/<server>/<tool>，执行和确认始终使用它。
	definition provider.Tool
	peer       *mcpPeer
	session    *mcp.ClientSession // 本轮目录捕获的来源，不随下一轮重建映射。
	mcpName    string
	effect     toolapi.Effect
	shell      bool
	local      func(json.RawMessage) (string, error) // 返回完整结果与执行错误，由 invoke 统一记录与编码。
	blocked    bool                                  // 后台任务没有 Actor，拒绝所有需要交互确认的工具。
}

type toolCatalog struct {
	definitions []provider.Tool
	byName      map[string]roundTool
	loaded      map[string]bool           // 开启搜索时记录本轮已提供给模型的工具。
	policies    map[string]toolapi.Policy // 本轮 Profile 下 Agent 自身操作的策略，未列出的操作为 allow。
}

// addLocal 加入 Agent 自身执行的工具；当前策略禁止 operation 时不展示给模型。
func (c *toolCatalog) addLocal(operation string, tool roundTool) {
	if c.policies[operation] == toolapi.PolicyDeny {
		return
	}
	c.byName[tool.definition.Name] = tool
	c.definitions = append(c.definitions, tool.definition)
}

// listTools 汇总当前身份可见的 Core、MCP 与本地工具；Core 查询或调用取消时返回错误。
// 单个 MCP 连接失败时记录原因，并保留其余来源的工具。
func (a *component) listTools(c interface {
	context.Context
	Config() config.Values
}, logger *slog.Logger, actor taskActor, skills []skill) (toolCatalog, error) {
	// 1. 读取 Core 准许列出的工具，并按记忆配置与当前管理员身份收窄本地工具。
	core, err := toolapi.List(c)
	if err != nil {
		return toolCatalog{}, err
	}
	policies, err := toolapi.OperationPolicies(c)
	if err != nil {
		return toolCatalog{}, err
	}
	tools := make([]roundTool, 0, len(core))
	for _, tool := range core {
		if tool.Name == memoryTool && !c.Config().Bool("memory_enabled") {
			continue
		}
		tools = append(tools, roundTool{original: tool.Name, blocked: actor.Creator.User == "" && tool.Policy == toolapi.PolicyConfirm, definition: provider.Tool{Description: tool.Description, InputSchema: tool.InputSchema}})
	}
	if actor.Creator.User != "" && actor.Admin && policies[shellOperation] != toolapi.PolicyDeny {
		tools = append(tools, roundTool{original: shellOperation, shell: true, definition: provider.Tool{
			Description: "Run a shell command on the Core host and return stdout, stderr, and the exit code.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"command":{"type":"string"}},"required":["command"],"additionalProperties":false}`),
		}})
	}

	// 2. 汇总本轮 MCP 连接的工具，隐藏策略禁止的工具，记录单个来源失败并响应调用取消。
	for _, peer := range a.mcpSnapshotFor(c) {
		session, entries, err := peer.tools(c)
		var additions []roundTool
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
				operation := mcpOperation(peer.config.Name, tool.Name)
				if policies[operation] == toolapi.PolicyDeny {
					continue
				}
				additions = append(additions, roundTool{original: operation, blocked: actor.Creator.User == "", peer: peer, session: session, mcpName: tool.Name, effect: mcpEffect(tool.Annotations), definition: provider.Tool{Description: tool.Description, InputSchema: schema}})
			}
		}
		if err != nil {
			if c.Err() != nil {
				return toolCatalog{}, c.Err()
			}
			logger.WarnContext(c, "MCP tools unavailable", "server", peer.config.sanitize(peer.config.Name), "error", peer.config.sanitize(err.Error()))
			continue
		}
		tools = append(tools, additions...)
	}

	a.syncOperations(c)

	// 3. 为外部工具分配模型可用名称，并加入技能与任务工具。
	catalog := mapTools(tools)
	catalog.policies = policies
	addSkillTool(c, &catalog, skills)
	a.addTaskTools(c, actor, &catalog)
	return catalog, nil
}

func mapTools(tools []roundTool) toolCatalog {
	// 按来源排序使碰撞处理与目录/分页的返回顺序无关。
	sort.Slice(tools, func(i, j int) bool { return tools[i].original < tools[j].original })
	catalog := toolCatalog{byName: make(map[string]roundTool, len(tools))}
	for _, tool := range tools {
		base := normalizedToolName(tool.original)
		hash := fnv.New64a()
		hash.Write([]byte(tool.original))
		suffix := "_" + fmt.Sprintf("%0*x", toolHashDigits, hash.Sum64())
		name := base[:min(len(base), toolNameLimit-len(suffix))] + suffix
		for collision := 1; ; collision++ {
			if _, exists := catalog.byName[name]; !exists {
				break
			}
			nextSuffix := suffix + "_" + strconv.Itoa(collision)
			name = base[:min(len(base), toolNameLimit-len(nextSuffix))] + nextSuffix
		}
		tool.definition.Name = name
		catalog.byName[name] = tool
		catalog.definitions = append(catalog.definitions, tool.definition)
	}
	return catalog
}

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

func (t roundTool) invoke(ctx context.Context, logger *slog.Logger, arguments json.RawMessage) string {
	// 1. 按工具来源选择可读名称，只记录执行摘要，不记录参数和结果正文。
	started := time.Now()
	name := t.original
	if t.local != nil {
		name = t.definition.Name
	}
	if t.peer != nil {
		name = t.peer.config.sanitize(name)
	}
	logger.InfoContext(ctx, fmt.Sprintf("Agent is calling tool %s", name), "tool", name)
	var failure error
	defer func() {
		fields := []any{"tool", name, "duration_ms", time.Since(started).Milliseconds()}
		if failure != nil {
			detail := failure.Error()
			if t.peer != nil {
				detail = t.peer.config.sanitize(detail)
			}
			logger.WarnContext(ctx, fmt.Sprintf("Agent tool %s failed: %s", name, detail), append(fields, "error", detail)...)
			return
		}
		logger.InfoContext(ctx, fmt.Sprintf("Agent finished tool %s in %s", name, time.Since(started).Round(time.Millisecond)), fields...)
	}()

	// 2. 本地与 Core 工具先交回错误，再统一编码，避免把失败结果记成完成。
	if t.blocked {
		failure = errcode.PermissionDenied.New("tool requires an interactive actor")
		return "error: PERMISSION_DENIED"
	}
	if t.shell {
		result, err := runShell(ctx, arguments)
		failure = err
		return toolResult(result, err)
	}
	if t.local != nil {
		result, err := t.local(arguments)
		failure = err
		return toolResult(result, err)
	}
	if t.peer == nil {
		result, err := toolapi.Invoke(ctx, t.original, arguments)
		failure = err
		return toolResult(string(result), err)
	}

	// 3. 参数原文完整展示，确认成功后再发出唯一一次 tools/call。
	if err := toolapi.Authorize(ctx, t.original, string(arguments), t.effect); err != nil {
		failure = err
		return toolResult("", err)
	}
	if err := ctx.Err(); err != nil {
		failure = err
		return toolResult("", err)
	}
	result, err := t.session.CallTool(ctx, &mcp.CallToolParams{Name: t.mcpName, Arguments: arguments})
	var content string
	if result != nil {
		encoded, encodeError := json.Marshal(result)
		if encodeError != nil {
			err = errors.Join(err, fmt.Errorf("encode MCP tool result: %w", encodeError))
		} else {
			content = string(encoded)
		}
	}
	failure = err
	if failure == nil && result != nil && result.IsError {
		failure = errors.New("MCP tool returned isError")
	}
	// 完整 JSON 保留 content 的非文本块、structuredContent、isError；外部错误也先脱敏。
	return t.peer.config.sanitize(toolResult(content, err))
}

// runShell 经 Core 确认后在组件数据目录执行命令，将非零退出码连同完整输出返回。
// 参数、确认、启动或结果编码失败时返回错误。
func runShell(ctx context.Context, arguments json.RawMessage) (string, error) {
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
	if err := toolapi.Authorize(ctx, shellOperation, *input.Command, toolapi.Destructive); err != nil {
		return "", err
	}
	command := exec.CommandContext(ctx, "sh", "-c", *input.Command)
	if runtime.GOOS == "windows" {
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

func toolResult(content string, err error) string {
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
	if strings.HasPrefix(detail, prefix) {
		detail = strings.TrimPrefix(detail, prefix)
	}
	failure := "error: " + code.String() + ": " + detail
	if content != "" {
		return content + "\n" + failure
	}
	return failure
}
