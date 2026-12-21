# 对话轮次

[领域概念](README.md) · [维护入口](../README.md)

先区分交互消息与定时执行。交互从命令或自由对话触发，定时执行从调度载荷恢复目标。共享群聊按会话管理历史，开启 member_sessions 后按成员隔离。检查重置权限时用同一群里的两个成员和机器人管理员分别验证。

`messaging.ArchiveContext` 按目标 SID 和 Profile 选择归档前文。群聊开启 `member_sessions` 时，关闭 `group_context` 就跳过归档查询，开启则在计算窗口预算前排除出站记录。共享群聊和私聊沿用原有规则。插件主动查询的 `ArchivedMessages` 仍读取完整归档窗口。

`runtime` 编排入口，`runtime/turn` 管理轮次，`runtime/dispatch` 分配会话执行槽，`runtime/toolloop` 推进模型与工具循环。工具执行前先交付已生成正文，之后再发送后续正文。排查重复回复时，沿消息接纳、正文投递、工具结果和历史写入核对顺序，参见[对话流程](../../guide/zh-CN/workflow.md)。

## 轮次收尾

`runtime.finishRound` 汇总整轮回执，按确认正文和消息引用判断是否已经投递。`BeforeRun` 要求静默时跳过收尾写入。`SendMessage` 的候选参数从历史摘要移除，部分成功仅回放能对应到已确认片段的内容。失败提示与模型正文分开，错误详情留在日志中。

`turn.Run.Save` 按接纳代次追加原始输入、追补、已投递内容、工具摘要和结束原因。用户停止与插件取消沿用原调用的存储上下文并解除取消信号。`/new` 持有会话锁时直接丢弃尚未启动的旧输入，其余轮次由 `AppendImages` 在同一把锁内复核代次。定时任务沿用 `task/` 加任务 ID 的独立历史键。管理页删除、替换任务和 `CancelTask` 在调用 Core 前由 `tasks.Runs` 标记对应的在途执行。用户取消只追加输入、确认投递和取消原因，不发失败提示，也不进入重载恢复。

Core 先取消在途调用，再发送 `STOPPING`。`turn.Run.Save` 优先识别用户和插件的显式取消。若原延续收到 `context.Canceled` 或 `turn.Service.Stop` 已标记中断，旧实例只向受管 SQLite 的 `interruptions` 表写入收尾记录。转向只取消当前生成。迁移 8 同时创建个人忙碌策略表和中断表。中断记录按 RunID 保存目标实例、SID、历史键及代次、输入与图片、已确认的历史和结束原因及工具执行标记。中断表不保存未投递正文。

新实例在 `OnActivated` 调用 `turn.Service.Recover`。恢复时持会话锁复核代次，丢弃已重置的记录。Core 确认追加后标记 `history_written`，整轮没有确认投递时才发通知。完成后删除记录，失败按 RunID 记录日志并留待下次启动。恢复只补历史和通知，不执行模型或工具。Core 调用与本地标记分属不同存储，进程在两者之间异常退出可能造成重复。停止期限内未能落库的轮次只能查旧实例日志。
