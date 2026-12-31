# 状态归属

[架构](README.md) · [模块地图](modules.md) · [对话轮次](../concepts/conversation.md)

## 实例与调用

[装配函数](../../internal/app/wire_gen.go)每次创建一套实例状态。`OnStart` 原位更新配置和模型目录，各入口持有的接口继续指向同一实例。MCP 连接只通知本实例的工具上报器。

[service.Context](../../internal/service/context.go) 随调用创建。进入 `Continue` 回调后使用回调收到的上下文绑定服务，让取消、翻译和配置跟随本次延续。队列与执行器仍使用 `context.Context`。

## 执行与收尾

- `dispatch.Queues` 分开维护两种顺序。[conversation.Service](../../internal/conversation/input.go) 在原调用中通过 `ContinueInput` 预留位置，延续申请失败时释放位置。先按会话与发起人接纳输入，再按历史键分配执行槽。后续轮次先等前驱结束，独立 Run 跳过历史排队。
- `turn.Service` 持有轮次登记表、订阅者和保留结果。`selectTargetAndCountQueued` 在同一登记锁内选择控制目标并统计本人排队数。可控轮次的 `execution.State` 与登记表共用锁，在锁内处理追补、取消、操作认领和阶段转换。模型调用、确认和投递在锁外执行。
- `execution.Round` 保存本轮请求、工具预算、重复与失败计数。追补沿用本轮状态。每次生成有独立的取消上下文，追补触发的重新生成与供应商故障重试分别计数。工具执行期间收到追补时，用原父调用撤销待处理的确认，等撤销结束再开始下一次授权。
- `messaging.Round` 记录投递和历史片段。插件轮次在分段间收到 `Steer` 时，[投递逻辑](../../internal/conversation/plugin_delivery.go)从汇总正文移除尚未尝试发送的后缀。完整模型步骤保留，实际送达情况看 `Deliveries`。

工具返回后先记录已完成的步骤，再检查取消。[执行器](../../internal/execution/execute.go)按顺序执行已登记的收尾动作，先保存历史，再通知 `AfterRun`，释放已取得的执行槽，最后发布结果。恢复路径直接处理[中断记录](../concepts/conversation.md#轮次收尾)。

执行或收尾发生 `panic` 时，执行器把原因并入已有错误，继续执行剩余动作，每项只执行一次。即使收尾再次触发 `panic`，最后仍抛出最初的值。[插件轮次延续](../../internal/turn/submission.go)捕获该值，保留部分结果并向 SDK 返回 `Internal`。

## 历史与配置

`memory.Store` 在会话分片锁下维护历史、重置代次和图片归属。管理页清空会话与 `/new` 共用 `ResetConversation`。排查旧轮次回写时，核对接纳、投递、压缩检查点发布和历史提交时的代次。管理员附件保存在会话的 `workspace`，供 Shell 使用，重置时删除，过期文件由[后台任务](lifecycle.md)清理。`compression.Coordinator` 共享 EMA 估算，窗口和检查点属于单轮 `compression.Context`。

`config.Configuration` 保存校验后的配置。`models.Registry` 管理模型目录，同一 `models.Provider` 的模型共享连接池和密钥轮询起点。能力同步先持久化再发布快照，刷新时保留各模型的密钥冷却时间。`records.Run` 汇总当前运行的用量，Core 持久化逐请求用量。上报失败记警告，保留模型调用结果。

## 工具与任务

`skills.Directory` 串行编辑并发布快照，`Available` 合并技能页和配置文件中的停用设置。MCP 配置文件与连接快照分别加锁，单个 `Peer` 协调发现、重连与关闭。`tools.Reporter` 通过当前模型和 MCP 连接快照脱敏，保存最近成功上报的操作目录。`builtin.Discovery` 按本轮身份绑定技能与任务工具，`tools.Catalog` 只保存本轮可见工具与加载状态。追补附件只更新仍获准的发送工具。

`tasks.Runs` 按任务键登记在途执行，管理页与定时执行共用该实例。任务工具通过 [ForSession](../../internal/tasks/tasks.go) 绑定本轮身份和目标。取消时先标记来源，再调用 Core，失败时撤销本次标记。定时任务按任务 ID 使用独立历史键。
