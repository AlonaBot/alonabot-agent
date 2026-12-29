# 组件生命周期

[架构](README.md) · [文档目录](../README.zh-CN.md)

从 [Register](../../internal/handler/register.go) 跟踪装配。`OnStart` 先用 `config.ReadConfiguration` 校验配置，再由 `models.New` 构建模型目录。两步都成功后才更新共享配置和 `models.Registry`，随后重置压缩估算并调用 `PersonaPrompt`。人格缺失时记录警告，使用默认系统提示词继续启动；其他读取错误仍中止启动。删除人格只删除本地记录，更名才更新 Core 引用。

随后启动技能目录，重置 MCP 连接与操作上报状态。OnActivated 调用 PublishOperations，先上报内置工具，再随 MCP 发现更新。`OnStop` 先调用 `turn.Service.Stop` 停止轮次，再调用 `CloseMCP` 关闭连接，合并返回两步的错误。排查启动正常但工具缺失时分别核对激活、连接发现和上报结果。
