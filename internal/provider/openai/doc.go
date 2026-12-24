// Package openai 实现 OpenAI 的对话、模型发现与单次模型能力。
//
// # 包的组成
//
// `openai.go` 定义 [OpenAIProvider] 与 [OpenAIResponsesProvider]，实现流式调用、模型发现和单次模型能力。
// `convert.go` 编码请求参数，并映射 Chat Completions 停止原因。
// `decisions.go` 提交 Decisions 和 System One 请求，将有序答案转换为按键索引的概率分布。
package openai
