package builtin

import (
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/permission/caller"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"github.com/AlonaBot/AlonaBot/sdk/tool"
	"github.com/AlonaBot/alonabot-agent/internal/memory"
)

// memoryDescription 告诉模型何时写入、哪些内容不保存，以及何时可以声称已保存。
const memoryDescription = "Save durable facts for later conversations. It only writes: saved facts already appear in the conversation, so never call it to look something up. Call it before answering when a message contains a request to remember something; a lasting fact about the speaker (health, habits, preferences, work, family), even if the message mainly asks for something else; a change to or withdrawal of a saved fact; or a lasting arrangement this chat agreed on.\n" +
	"Never save passwords or keys, even when asked: decline and say why. Never save one-off requests, questions, your own replies, guesses, claims about other people or role-play content.\n" +
	"Say a fact was saved, changed or deleted only after this tool succeeds. If nobody asked, save without mentioning it. Example: write_memory({\"operations\":[{\"op\":\"add\",\"target\":\"user\",\"text\":\"Prefers concise replies\"}]})."

// memoryRequest 携带 memory 工具的操作列表，Operations 按顺序在同一事务中执行。
type memoryRequest struct {
	Operations []memory.Operation `json:"operations" jsonschema:"Applied in order, all or none. One fact per entry."`
}

// memoryResponse 不含字段：memory 工具成功时不返回内容。
type memoryResponse struct{}

// RegisterMemory 为私有工具和既有 RPC 登记共用的原子记忆操作。
func RegisterMemory(p *sdk.Plugin) {
	p.Tool(memory.ChatTarget).
		Visible().
		Description(memoryDescription).
		DefaultPolicy(tool.DefaultAllow).
		Effect(tool.Write).
		Permission(caller.Self).
		Handle(func(c *sdk.ToolContext, in memoryRequest) (memoryResponse, error) {
			return memoryResponse{}, memory.Apply(c, in.Operations)
		})
	p.RPC(rpc.JSON[memoryRequest, memoryResponse](memory.MemoryTool)).Permission(caller.Self).
		Handle(func(c *sdk.RPCContext, in memoryRequest) (memoryResponse, error) {
			return memoryResponse{}, memory.Apply(c, in.Operations)
		})
}
