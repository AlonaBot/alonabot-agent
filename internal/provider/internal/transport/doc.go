// Package transport 提供模型策略共用的 HTTP 请求、响应读取与错误脱敏。
//
// # 包的组成
//
// [Connection] 管理请求地址、认证与客户端；[Connection.ListModels] 读取模型分页。
// [ReadSSE] 解析 SSE 帧；[FailureDetails] 保留请求失败的状态和连接阶段。
package transport
