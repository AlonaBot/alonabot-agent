// Package gemini 实现 Gemini GenerateContent 流式生成、分页模型发现与单次模型能力。
//
// # 包的组成
//
// `gemini.go` 定义 [GeminiProvider]，管理流式调用、模型发现和工具调用签名。
// `convert.go` 编码消息与函数声明，并定义流块的线格式。
// `single.go` 处理批量向量、音频转写与合成、文字决策。
package gemini
