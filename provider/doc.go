// Package provider 统一调用 OpenAI、Responses、Anthropic、Gemini 和 Ollama 模型协议。
//
// # 包的组成
//
// [Client] 复用显式连接；[Request] 和 [Event] 定义流式输入输出；[ToolCall] 的协议重放信息仅在当前轮次使用；[ClassifyError] 提供安全诊断。
package provider
