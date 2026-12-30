package execution

import (
	"context"

	"github.com/AlonaBot/AlonaBot/sdk/agent"
	"github.com/AlonaBot/AlonaBot/sdk/message"
	toolapi "github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/hooks"
	"github.com/AlonaBot/alonabot-agent/internal/provider"
	"github.com/AlonaBot/alonabot-agent/internal/records"
	"github.com/AlonaBot/alonabot-agent/internal/tools"
)

// Catalog 只开放生成所需的工具定义、调用解析、确认策略和使用记录。
type Catalog interface {
	HookDefinitions() []provider.Tool
	ToolForCall(*provider.ToolCall, *[]string) (tools.Tool, bool)
	Policy(string) toolapi.Policy
	RecordUse(string)
}

// ToolHooks 使用每次请求实际可见的工具范围，并按执行顺序记录回执与过滤后的结果。
type ToolHooks interface {
	BeforeToolCall(context.Context, *agent.ToolCall) (error, bool, error)
	AfterToolCall(context.Context, *agent.ToolResult) (bool, error)
	AllowedTools() *[]string
	SetEndReason(string)
	Log() *records.Run
	RecordDeliveries([]*message.SendResult)
	RecordStep(*agent.ToolResult)
}

// BindHooks 关联当前轮次的钩子快照。允许列表和请求编号在每次生成后重新读取。
func BindHooks(h *hooks.Run) ToolHooks { return toolHooks{h} }

type toolHooks struct{ *hooks.Run }

func (h toolHooks) AllowedTools() *[]string    { return h.RequestTools }
func (h toolHooks) SetEndReason(reason string) { h.EndReason = reason }
func (h toolHooks) Log() *records.Run          { return h.Records }
func (h toolHooks) RecordDeliveries(deliveries []*message.SendResult) {
	h.ToolDeliveries = append(h.ToolDeliveries, deliveries...)
}
func (h toolHooks) RecordStep(outcome *agent.ToolResult) {
	h.Result.Steps = append(h.Result.Steps, agent.RunStep{Kind: agent.ToolStep, RequestID: h.Meta.RequestID, Tool: outcome})
}
