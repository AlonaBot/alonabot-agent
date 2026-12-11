// Package gemini 实现 Gemini GenerateContent 流式生成与分页模型发现。
//
// # 包的组成
//
// `gemini.go` 定义 [GenerateContent]，管理流式调用、模型发现和工具调用签名。
// `convert.go` 编码消息与函数声明，并定义流块的线格式。
package gemini
