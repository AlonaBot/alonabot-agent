# 对话轮次

[领域概念](README.md) · [文档目录](../README.zh-CN.md)

先区分交互消息与定时执行。交互从命令或自由对话触发，定时执行从调度载荷恢复目标。共享群聊按会话管理历史，开启 member_sessions 后按成员隔离。检查重置权限时用同一群里的两个成员和机器人管理员分别验证。

`conversation` 接纳交互消息，`turn` 登记轮次并处理控制请求，`dispatch` 分配历史执行槽。[四个执行入口](../architecture/modules.md#四个执行入口)共用 `execution.Executor`。模型请求、追补和工具调用的顺序见[执行与收尾](../architecture/state-ownership.md#执行与收尾)。

工具执行前先交付已生成正文，之后再发送后续正文。工具超限或连续失败触发收尾时，保留工具定义并再生成一次总结，忽略总结中的调用。总结失败时保留两项错误。超限、重复拒绝和连续失败后剩余的调用按 ID 回填原因，历史标为 `skipped`。排查重复回复时，沿消息接纳、正文投递、工具结果和历史写入核对顺序，参见[对话流程](../guide/zh-CN/workflow.md)。

## 轮次收尾

[`execution.FinishRound`](../../internal/execution/finish.go) 汇总整轮回执，按确认正文和消息引用判断是否已经投递。插件工具通过工具上下文发送的消息由 Core 随 `tool.Invoke` 返回回执，经 `execution.Round` 存入 `hooks.Run.ToolDeliveries`；目标为当前会话且平台已接受（含部分接受）时同样算已投递，但不写入轮次的 `Deliveries`。`BeforeRun` 要求静默时跳过收尾写入。`SendMessage` 和 `EditMessage` 的候选参数从历史摘要移除，部分成功仅回放能对应到已确认片段的内容。失败提示与模型正文分开，错误详情留在日志中。

[`turn.Run.Save`](../../internal/turn/history.go) 在登记锁内调用 [`State.Close`](../../internal/execution/state.go) 关闭接纳。已接纳但模型尚未处理的追补只随原始输入写入本轮历史，后到的 `Steer` 返回 `rejected`。重置时丢弃旧代次的待处理输入，写入时 `AppendImages` 在会话锁内复核代次。

用户停止或插件取消时，`Save` 沿用原调用上下文并解除取消信号，记录已确认的投递和取消原因，跳过失败提示和重载恢复。

重载时，Core 先取消在途调用，再发送 `STOPPING`。旧实例把中断记录写入受管 SQLite 的 `interruptions` 表，按 RunID 保存目标、历史键及代次、输入与图片、已确认的历史、结束原因和工具执行标记。

新实例在 `OnActivated` 调用 [`turn.Submissions.Recover`](../../internal/turn/reload.go)，通过 `execution.Request.Restore` 处理每条中断记录。恢复时持会话锁复核代次，丢弃已重置的记录。Core 确认追加后标记 `history_written`，整轮没有确认投递时才发通知。完成后删除记录，失败按 RunID 记录日志并留待下次启动。恢复只补历史和通知，不执行模型或工具。Core 调用与本地标记分属不同存储，进程在两者之间异常退出可能造成重复。停止期限内未能落库的轮次只能查旧实例日志。
