// Package anthropic 实现 Anthropic Messages 流式生成与分页模型发现。
//
// # 包的组成
//
// `anthropic.go` 管理 SDK 连接、请求和模型分页。`stream.go` 组装内容块并合并累计用量。
// `convert.go` 编码消息与工具参数，并映射停止原因。
package anthropic
