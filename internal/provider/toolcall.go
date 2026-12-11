package provider

import (
	"crypto/rand"
	"errors"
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
