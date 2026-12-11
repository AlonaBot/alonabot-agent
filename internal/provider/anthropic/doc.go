// Package anthropic 实现 Anthropic Messages 流式生成与分页模型发现。
//
// # 包的组成
//
// `anthropic.go` 定义 [AnthropicProvider]，管理 Anthropic SDK 连接、流式调用和模型发现。
// `convert.go` 编码消息与工具参数，并映射停止原因。
package anthropic
