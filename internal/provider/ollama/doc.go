// Package ollama 实现 Ollama 聊天流、向量与模型发现。
//
// # 包的组成
//
// `ollama.go` 定义 [OllamaProvider]，管理 HTTP 连接、NDJSON 流、向量与模型发现。
// `convert.go` 编码聊天请求，并定义 NDJSON 响应行的线格式。
package ollama
