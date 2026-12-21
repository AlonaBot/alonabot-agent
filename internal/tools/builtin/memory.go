package builtin

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
)

// memoryRequest 携带 memory 工具的操作列表，Operations 按顺序在同一事务中执行。
type memoryRequest struct {
	Operations []memory.Operation `json:"operations"`
}

// memoryResponse 不含字段：memory 工具成功时不返回内容。
type memoryResponse struct{}

// RegisterMemory 为私有工具和既有 RPC 登记共用的原子记忆操作。
func RegisterMemory(p *sdk.Plugin) {
	p.Tool(memory.ChatTarget).
		Visible().
		Description("Store durable chat notes or facts about the current user. Apply ordered add, patch, or remove operations atomically. Use old_text matching exactly one entry for patch or remove.").
		DefaultPolicy(tool.DefaultAllow).
		Effect(tool.Write).
		Access(tool.AccessPrivate).
		Handle(func(c *sdk.ToolContext, in memoryRequest) (memoryResponse, error) {
			return memoryResponse{}, memory.Apply(c, in.Operations)
		})
	p.RPC(rpc.JSON[memoryRequest, memoryResponse](memory.MemoryTool)).Access(rpc.AccessPrivate).
		Handle(func(c *sdk.RPCContext, in memoryRequest) (memoryResponse, error) {
			return memoryResponse{}, memory.Apply(c, in.Operations)
		})
}
