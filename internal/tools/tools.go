package tools

import (
	"context"
	"encoding/json"

	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/modelcontextprotocol/go-sdk/mcp"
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

// LocalCall 执行已绑定的本地操作，完整结果和执行错误由 Invoke 统一记录与编码。
type LocalCall func(context.Context, Approval, json.RawMessage) (AgentToolResult, error)

// Tool 固定本轮工具定义、执行来源和显式可见性，Core 操作键始终保留原值。
type Tool struct {
	Review       Review // 仅当前轮次的 confirm 操作在实际授权点调用。
	confirm      bool   // 有效策略要求交互确认。
	forceConfirm bool   // Core 尚未接收本地操作的默认确认声明。
	Visibility   Visibility
	sanitize     func(string) string

	original   string // Core 完整服务名、agent/shell 或 mcp/<server>/<tool>，执行和确认始终使用它。
	Definition provider.Tool
	mcp        *mcpSource
	effect     toolapi.Effect
	source     *adapterSource                                         // 隔离的目标能力经 Core 动作 RPC 调用。
	Enable     func() bool                                            // 仅在策略允许后调用一次，返回是否将本地工具加入本轮目录。
	Forward    func(json.RawMessage) (string, json.RawMessage, error) // 展开执行副本，保留模型原始调用。
	Local      LocalCall
	ForRequest func(contains func(string) bool) LocalCall // 仅在执行副本上按本次请求可见的操作收窄能力。
	blocked    bool                                       // 后台任务没有 Actor，拒绝所有需要交互确认的工具。
}

// mcpSource 固定发现时的服务器和会话调用，后续重连只影响新目录。
type mcpSource struct {
	server, name string
	sanitize     func(string) string
	call         func(context.Context, *mcp.CallToolParams) (*mcp.CallToolResult, error)
}

// NewLocal 绑定本地操作的模型定义与执行入口，策略由目录登记时确定。
func NewLocal(operation string, definition provider.Tool, run func(context.Context, Approval, json.RawMessage) (string, error)) Tool {
	return NewLocalResult(operation, definition, func(ctx context.Context, approve Approval, raw json.RawMessage) (AgentToolResult, error) {
		text, err := run(ctx, approve, raw)
		return TextResult(text), err
	})
}

// NewLocalResult 绑定返回内容块与执行状态的本地工具。
func NewLocalResult(operation string, definition provider.Tool, run LocalCall) Tool {
	return Tool{original: operation, Definition: definition, Local: run, Visibility: VisibilityAlways}
}

// FullName 返回执行与准入使用的完整工具名。
func (t Tool) FullName() string { return t.original }
