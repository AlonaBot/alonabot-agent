package provider

const (
	// RoleUser 标识用户输入与工具结果消息。
	RoleUser = "user"
	// RoleAssistant 标识模型正文及当前轮次工具调用。
	RoleAssistant = "assistant"
	// RoleSystem 标识系统人格与运行时注入消息。
	RoleSystem = "system"
)
