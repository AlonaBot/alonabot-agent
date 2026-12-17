# 组件生命周期

[架构](README.md) · [维护入口](../README.md)

从 [Register](../../../internal/handler/register.go) 跟踪装配。OnStart 解析配置、重置压缩估算并读取默认人格。配置解析或人格读取失败会返回错误，后续技能与连接初始化尚未执行。

随后启动技能目录，重置 MCP 连接与操作上报状态。OnActivated 调用 PublishOperations，先上报内置工具，再随 MCP 发现更新。OnStop 调用 CloseMCP。排查启动正常但工具缺失时分别核对激活、连接发现和上报结果。
