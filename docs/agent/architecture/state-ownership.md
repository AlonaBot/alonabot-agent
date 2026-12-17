# 状态归属

[架构](README.md) · [维护入口](../README.md)

会话历史、重置代次和图片归属由 memory.Store 在会话分片锁下维护。排查重置后旧请求回写时，先比对轮次读取的代次和提交时的代次，再查投递回执。压缩估算的 EMA 由 compression.Coordinator 共享，窗口与检查点属于单轮 Context。

技能编辑由 skills.Directory 串行化，读者读取已发布快照。MCP 配置文件与连接快照分别加锁，单个 Peer 协调发现、重连与关闭。tools.Reporter 保存最近成功上报的目录，单轮 Catalog 的加载状态随轮次结束释放。
