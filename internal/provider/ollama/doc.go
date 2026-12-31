// Package ollama 实现 Ollama 聊天流、向量与模型发现。
//
// # 包的组成
//
// `ollama.go` 管理连接、请求、向量和模型发现。`stream.go` 逐行读取 NDJSON 并核对终止标记。
// `convert.go` 编码聊天请求，并定义 NDJSON 响应行的线格式。
package ollama
