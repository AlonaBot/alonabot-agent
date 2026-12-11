// Package openai 实现 OpenAI 的对话、模型发现与单次模型能力。
//
// # 包的组成
//
// [ChatCompletions] 支持官方与兼容请求格式，并提供音频、向量、重排及判定能力。
// [Responses] 解析 Responses 流并保留当前轮次的推理重放内容。
package openai
