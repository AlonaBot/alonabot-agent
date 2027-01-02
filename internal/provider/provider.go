package provider

import (
	"cmp"
	"encoding/json"
	"slices"
)

// Protocol 标识 Provider 的 HTTP API 协议。
type Protocol string

// 支持的 Provider 协议。
const (
	// OpenAI 选择 OpenAI 官方 Chat Completions 协议。
	OpenAI Protocol = "openai"
	// OpenAICompatible 选择兼容 Chat Completions 的请求参数。
	OpenAICompatible Protocol = "openai-compatible"
	// AnthropicMessages 选择 Anthropic Messages 协议。
	AnthropicMessages Protocol = "anthropic-messages"
	// OpenAIResponses 选择 OpenAI Responses 协议。
	OpenAIResponses Protocol = "openai-responses"
	// GeminiGenerateContent 选择 Gemini GenerateContent 协议。
	GeminiGenerateContent Protocol = "gemini-generate-content"
	// OllamaChat 选择 Ollama Chat 协议。
	OllamaChat Protocol = "ollama-chat"
)

// AppliesReasoningLevel 判断协议能否把思考等级写入请求参数，无法映射的协议忽略该等级。
func AppliesReasoningLevel(protocol Protocol) bool {
	switch protocol {
	case OpenAI, OpenAICompatible, OpenAIResponses, AnthropicMessages, GeminiGenerateContent:
		return true
	default:
		return false
	}
}

// geminiThinkingLevels 是 Gemini 3 系列 thinkingLevel 接受的等级名称，对应官方 REST 枚举的小写形式；
// Gemini 2.5 系列使用 thinkingBudget（token 数），不按等级声明。
var geminiThinkingLevels = []string{"minimal", "low", "medium", "high", "xhigh"}

// ReasoningLevelAllowed 判断协议是否接受该等级名称；没有声明取值约束的协议接受任意非空名称。
func ReasoningLevelAllowed(protocol Protocol, level string) bool {
	if protocol == GeminiGenerateContent {
		return slices.Contains(geminiThinkingLevels, level)
	}
	return level != ""
}

// Image 保留输入图片的原始内容及其归属信息。
type Image struct {
	Legend    string `json:",omitempty"` // 随实际附图提供给模型的画面说明。
	MediaType string // image/jpeg、image/png、image/gif 或 image/webp
	Data      []byte // 图片的原始字节，编码时转为 base64
}

// InlineAttachment 保存本轮直发或引用的附件，Marker 对应正文中的占位前缀。
type InlineAttachment struct {
	Marker    string
	MediaType string
	Bytes     []byte
}

// Message 保存统一角色、正文、媒体和当前轮次工具活动。
type Message struct {
	Ordered     []Block         `json:"-"`
	State       json.RawMessage `json:"-"`
	Role        string          // system、user 或 assistant
	Content     string
	ToolCalls   []ToolCall         // 只出现在 assistant 消息中
	ToolResults []ToolResult       // 只出现在 user 消息中
	Inline      []InlineAttachment `json:"-"`
	Images      []Image            // 只出现在 user 消息中
}

// Tool 声明当前模型可调用的名称、说明和完整参数 Schema。
type Tool struct {
	HookAlias   string `json:"-"` // 官方组件改名前的钩子名称，仅在当前目录内有效。
	Name        string // 同一 Request 中唯一
	Description string
	InputSchema json.RawMessage // JSON Schema，必须是 JSON 对象
}

// Request 携带一次流式模型请求的消息、工具声明、输出上限与推理强度。
type Request struct {
	Model          string // 本次请求使用的远端模型 ID。
	Messages       []Message
	Tools          []Tool
	MaxTokens      int    // 必须大于 0；由调用方显式给出，不猜缺省值
	ReasoningLevel string // 请求的推理强度，空值沿用供应商默认。上游公开的思考文本或摘要另存于 Result.Reasoning。
}

// ToolCall 保存一次模型工具调用的编号、名称、完整参数和当前协议重放载荷。
type ToolCall struct {
	ID             string
	Name           string
	Arguments      json.RawMessage // 完整的 JSON 对象。
	Replay         json.RawMessage // 由流解析写入，同协议原样回传；调用方保留整个 ToolCall，不解析。
	ReplayProtocol Protocol        `json:"-"` // Replay 的来源协议。
}

// ToolResult 关联一次工具调用与其完整结果正文。
type ToolResult struct {
	ToolCallID string
	Content    string
}

// Event 按流顺序交付正文增量或已经组装完整的工具调用。
type Event struct {
	Media    *InlineAttachment
	Text     string
	ToolCall *ToolCall
	Buffered bool // 仅由正文改写层发出，表示正文已到达但尚未投递。
}

// StopReason 标识一次请求结束、等待工具或输出达到上限的原因。
type StopReason string

// 统一的停止原因。
const (
	// StopEnd 标记模型自然结束或命中停止序列。
	StopEnd StopReason = "end" // 自然结束或命中停止序列
	// StopToolUse 标记模型需要工具结果以继续本轮。
	StopToolUse StopReason = "tool_use" // 等待工具结果
	// StopMaxTokens 标记模型输出已达到明确上限。
	StopMaxTokens StopReason = "max_tokens" // 达到 Request.MaxTokens，输出被截断
)

// Usage 保留上游声明的输入和输出 token，零值仍有实际含义。
type Usage struct {
	InputTokens, OutputTokens                          *int
	ReasoningTokens, CacheReadTokens, CacheWriteTokens *int
}

// AppendUsage 在日志中只追加已知计数，保留真实的零值。
func (u *Usage) AppendUsage(fields []any) []any {
	if u.InputTokens != nil {
		fields = append(fields, "input_tokens", *u.InputTokens)
	}
	if u.OutputTokens != nil {
		fields = append(fields, "output_tokens", *u.OutputTokens)
	}
	return fields
}

// Result 汇总请求结束原因及可选用量，失败时可同时携带部分结果。
type Result struct {
	Reasoning  string     // 上游公开返回的思考正文。
	StopReason StopReason // Provider 未给出时为空
	Total      *Usage     // 重试层逐项汇总同一请求中进入 HTTP 客户端的尝试，任一次缺报的计数项为 nil。
	Usage      *Usage     // Provider 未返回用量时为 nil
}

// UpdateUsage 仅覆盖本次事件明确报告的累计计数，保留零值。上游缺少整个用量对象时由调用方跳过。
func (r *Result) UpdateUsage(delta Usage) {
	if r.Usage == nil {
		r.Usage = &delta
		return
	}
	u := r.Usage
	u.InputTokens = cmp.Or(delta.InputTokens, u.InputTokens)
	u.OutputTokens = cmp.Or(delta.OutputTokens, u.OutputTokens)
	u.ReasoningTokens = cmp.Or(delta.ReasoningTokens, u.ReasoningTokens)
	u.CacheReadTokens = cmp.Or(delta.CacheReadTokens, u.CacheReadTokens)
	u.CacheWriteTokens = cmp.Or(delta.CacheWriteTokens, u.CacheWriteTokens)
}
