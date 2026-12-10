// Package compression 管理模型上下文预算、窗口校准、裁剪与滚动摘要。
//
// # 包的组成
//
// [Coordinator] 持有模型校准状态；[Context] 管理一轮可压缩视图；[Context.Prepare] 返回实际请求。
package compression
