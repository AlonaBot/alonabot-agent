// Package conversation 处理聊天输入、插件轮次的响应及只读上下文查询。
//
// # 包的组成
//
// [Service] 负责接纳与交互反馈，[Responses] 按每个候选模型准备请求和媒体。
// [Responses.PrepareTurn] 绑定插件结果与分段投递，[Responses.Context] 只读取历史。
package conversation
