// Package provider 定义模型策略的请求、结果、可选能力和失败分类。
//
// # 包的组成
//
// [Provider] 提供流式调用和模型发现；[Connection] 描述连接，[Request] 指定远端模型。
// [ToolCall] 的协议重放信息仅在当前轮次使用；[ClassifyError] 和 [Retryable] 提供失败诊断与重试判断。
package provider
