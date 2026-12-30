package provider

import (
	"crypto/rand"
	"errors"

	"github.com/AlonaBot/alonabot-agent/internal/provider/internal/transport"
)

// NewToolCallID 为缺少调用编号的协议生成本轮唯一标识。
func NewToolCallID() string {
	return rand.Text()
}

// ToolCallName 从结果之前的 assistant 消息中查找最近匹配的工具调用名称。
func ToolCallName(messages []Message, id string) (string, error) {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != RoleAssistant {
			continue
		}
		for _, call := range messages[i].ToolCalls {
			if call.ID == id {
				return call.Name, nil
			}
		}
	}
	return "", errors.New("tool result has no matching assistant call")
}

// Complete 在协议补全编号、拼接全部参数后校验工具调用。
func (call ToolCall) Complete() bool {
	return call.ID != "" && call.Name != "" && transport.IsJSONObject(call.Arguments)
}
