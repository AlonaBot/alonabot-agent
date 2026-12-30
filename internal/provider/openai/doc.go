// Package openai 实现 OpenAI 的对话、模型发现与单次模型能力。
//
// # 包的组成
//
// `openai.go` 建立共享连接并发现模型。`chat.go` 拼接 Chat 增量，`responses.go` 解析 Responses 终态和推理重放。
// `single.go` 提交语音、向量与重排请求。
// `convert.go` 编码请求参数，并映射 Chat Completions 停止原因。
// `decisions.go` 提交 Decisions 和 System One 请求，将有序答案转换为按键索引的概率分布。
package openai
