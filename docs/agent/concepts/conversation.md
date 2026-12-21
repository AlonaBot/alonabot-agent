# 对话轮次

[领域概念](README.md) · [维护入口](../README.md)

先区分交互消息与定时执行。交互从命令或自由对话触发，定时执行从调度载荷恢复目标。共享群聊按会话管理历史，开启 member_sessions 后按成员隔离。检查重置权限时用同一群里的两个成员和机器人管理员分别验证。

`messaging.ArchiveContext` 按目标 SID 和 Profile 选择归档前文。群聊开启 `member_sessions` 时，关闭 `group_context` 就跳过归档查询，开启则在计算窗口预算前排除出站记录。共享群聊和私聊沿用原有规则。插件主动查询的 `ArchivedMessages` 仍读取完整归档窗口。

`runtime` 编排入口，`runtime/turn` 管理轮次，`runtime/dispatch` 分配会话执行槽，`runtime/toolloop` 推进模型与工具循环。工具执行前先交付已生成正文，之后再发送后续正文。排查重复回复时，沿消息接纳、正文投递、工具结果和历史写入核对顺序，参见[对话流程](../../guide/zh-CN/workflow.md)。
