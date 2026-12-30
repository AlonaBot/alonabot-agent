// Package conversation 处理聊天输入、插件轮次的响应、历史压缩和只读上下文查询。
//
// # 包的组成
//
// [InteractiveInput] 在原调用中申请延续，按钮沿用 SDK 已创建的延续。
// [Service] 负责接纳与交互反馈，[Responses] 按每个候选模型准备请求和媒体。
// [Responses.PrepareTurn] 绑定插件结果与分段投递，[Responses.Context] 只读取历史。
// [HistoryCommands] 处理压缩、重置和任务用量估算，[Preferences] 管理思考等级，[Usage] 查询模型用量。
package conversation
