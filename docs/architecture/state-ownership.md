# 状态归属

[架构](README.md) · [文档目录](../README.zh-CN.md)

会话历史、重置代次和图片归属由 memory.Store 在会话分片锁下维护。管理员附件按会话写入插件数据目录的 `workspace`，重置会话时删除；该目录也是 Shell 的工作目录，过期文件由 `memory.SweepWorkspace` 清理。排查重置后旧请求回写时，先比对轮次读取的代次和提交时的代次，再查投递回执。压缩估算的 EMA 由 compression.Coordinator 共享，窗口与检查点属于单轮 Context。

`config.Configuration` 保存校验后的配置。`models.Registry` 管理运行中的模型目录，`models.Provider` 为同一供应商的模型共享连接池和密钥轮询起点。能力同步先持久化再发布快照，刷新时保留各模型的密钥冷却时间。

Core 持久化逐请求用量，管理端通过 `GET /api/v1/usage` 查询。`records.Run` 只维护当前运行的合计，独立模型服务在父调用返回前同步上报。上报失败只记警告，保留模型调用结果。

技能编辑由 skills.Directory 串行化，读者读取已发布快照。技能页的停用设置存于插件数据目录的 `skills.json`，配置文件的设置存于 `skills` 配置字段，`Directory.Available` 合并两者。MCP 配置文件与连接快照分别加锁，单个 Peer 协调发现、重连与关闭。`tools.Reporter` 保存最近成功上报的目录。`tools/builtin` 将操作绑定到本轮 `messaging.Round`，搜索加载状态归本轮 `tools.Catalog`，附件追补只更新仍获准的发送工具。

`turn.Service` 在登记锁内切换收集、排队、等待模型、规划、执行工具、等待确认、流式输出和收尾阶段。`dispatch.Queues` 按实例会话与发起人串行接收媒体，按历史键分配执行槽。等待取消时从队列移除，取得槽的调用方负责释放一次。`BusyPreference` 按会话和用户保存个人策略。独立 `agent.Run` 不占历史槽。

`generation.Service` 负责插件生成请求与流式取消。`toolloop.Loop` 持有本轮工具预算、最近四圈调用与结果、各已知工具的失败次数、未知工具共用的失败次数和收尾原因，追补沿用这些状态，向调用方的记录追加已完成步骤后再检查取消，确保 `AfterRun` 能看到已完成的操作。调用方负责保存历史。

每次生成使用独立取消上下文，调度重发与供应商故障重试分别计数。工具开始前在登记锁内检查追补。工具执行期间的追补以原工具父调用发起 `execution.VoidConfirmations`，工具返回后取消并等待它退出，再进入下一次授权。重置按代次取消旧轮次，投递与历史提交仍复核代次。

插件轮次中，`hooks.Run.OnResponse` 将完整模型正文写入 `Run.Steps` 并累加到 `Run.Text`。`turnRound` 在投递前或分段间遇到 `Steer` 时，从 `Run.Text` 移除本次生成尚未尝试发送的后缀。已尝试发送的正文即使投递失败也保留，实际送达情况以 `Deliveries` 为准。
