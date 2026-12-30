# 组件生命周期

[架构](README.md) · [文档目录](../README.zh-CN.md)

[handler.Register](../../internal/handler/register.go) 绑定配置迁移，按[迁移清单](../../internal/migration/register.go)登记数据库迁移，再由 [lifecycle.Services.Register](../../internal/lifecycle/register.go) 注册三个回调。

1. `OnStart` 校验配置并构建模型目录。两步都成功后才更新实例共享的配置和目录，重置压缩估算。随后检查默认人格，启动技能目录，重置 MCP 连接和工具上报状态。
2. `OnActivated` 启动装配时传入的 `memory.SweepWorkspace` 和模型能力同步，调用 `turn.Submissions.Recover` [恢复中断轮次](../concepts/conversation.md#轮次收尾)，再发布工具目录。排查工具缺失时分别核对首次上报、MCP 发现和后续更新。
3. `OnStop` 取消工作区清理，停止模型能力同步与轮次，关闭 MCP 连接。轮次停止与连接关闭的错误合并返回。
