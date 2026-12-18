# 状态归属

[架构](README.md) · [维护入口](../README.md)

会话历史、重置代次和图片归属由 memory.Store 在会话分片锁下维护。排查重置后旧请求回写时，先比对轮次读取的代次和提交时的代次，再查投递回执。压缩估算的 EMA 由 compression.Coordinator 共享，窗口与检查点属于单轮 Context。

技能编辑由 skills.Directory 串行化，读者读取已发布快照。MCP 配置文件与连接快照分别加锁，单个 Peer 协调发现、重连与关闭。tools.Reporter 保存最近成功上报的目录，单轮 Catalog 的加载状态随轮次结束释放。

`TurnService` 在登记锁内切换收集、排队、等待模型、规划、执行工具、等待确认、流式输出和收尾阶段。`sessionQueues` 按实例会话与发起人串行接收媒体，按历史键分配执行槽。`BusyPreference` 按会话和用户保存个人策略。独立 `agent.Run` 不占历史槽。

每次生成使用独立取消上下文，调度重发与供应商故障重试分别计数。工具开始前在登记锁内检查追补。工具执行期间的追补以原工具父调用发起 `execution.VoidConfirmations`，工具返回后取消并等待它退出，再进入下一次授权。重置按代次取消旧轮次，投递与历史提交仍复核代次。
