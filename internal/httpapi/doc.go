// Package httpapi 在 HTTP 与模型工具信任边界严格解码 JSON 并写入完整响应。
//
// # 包的组成
//
// [DecodeJSON] 统一单值解码；[DecodePageRequest] 和 [DecodeMessageArguments] 添加边界错误码；[WriteModelJSON] 输出结果。
package httpapi
