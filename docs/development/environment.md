# 环境准备

[开发指南](README.md) · [文档目录](../README.zh-CN.md)

在本仓根目录执行。使用 `go.mod` 声明的 Go 版本，并确保 Go 在 PATH 中；SDK 以该文件固定版本为准。CLI 沿用组件工具链构建：

```fish
go mod download github.com/AlonaBot/AlonaBot
env GOTOOLCHAIN=(go env GOVERSION) go -C (go list -m -f '{{.Dir}}' github.com/AlonaBot/AlonaBot) install ./cmd/alonabot
```

将 Go bin 目录加入 PATH。跨仓开发可用本地 `go.work` 指向对应 Core checkout；发行验证使用锁定的 SDK。

现有 GORM 依赖使用 `go.mod` 固定的上游正式版本。

## 生成装配代码

普通构建和 `alonabot run . --console` 直接使用 [wire_gen.go](../../internal/app/wire_gen.go)。调整[依赖图](../../internal/app/wire.go)、构造函数或注入字段后，在仓库根目录使用 `go.mod` 锁定的 Wire 重新生成并检查差异。

```fish
go tool wire gen ./internal/app
go tool wire diff ./internal/app
```

将生成文件和对应源码一起提交。CI 检查生成结果是否同步。

## SDK 回调类型

命令使用 `sdk.CommandContext`，`p.OnMessage()` 的新消息回调使用 `sdk.MessageContext`，调度任务使用 `sdk.TaskContext`，对话使用 `sdk.ContinuationContext`。用 `p.RPC` 或 `p.RPCStream` 登记模型服务，用 `p.BeforeAgentRequest()`、`p.AfterAgentRun()` 等按阶段拆分的独立方法登记 AI Hook。工具用 `p.Tool(name).Description(description).Handle(handler)` 登记，路由用 `p.HTTP(method, path).Handle(handler)` 登记。gopls 需使用 Go 1.27 或更新版本构建，以识别泛型方法。

用[共用测试环境](../../tests/harness_test.go)通过 Core 与 SDK Session 驱动 `agent.New()`，`tests/` 不导入本仓 `internal/`。命令参数结构体用指针字段声明可选值，用 `arg` 标签指定用法中的参数名。例如，给 `Name *string` 标注 `arg:"name"`。

## 源码导航

- `agent.go`: 公开构造入口
- `internal/app/` 负责实例装配，`internal/handler/` 适配命令，`internal/event/` 适配消息与按钮，见[模块地图](../architecture/modules.md)
- `CONTEXT.md`、`docs/`：领域词汇、架构、概念、开发指南与编码规范，见[文档目录](../README.zh-CN.md)
- `plugin.yaml`: 组件身份与打包声明
- `internal/provider/`：Provider 接口、协议策略与共享 HTTP 传输
- [tests/](../../tests/)：同模块集成测试、内嵌插件清单的 `modelservicecaller/` 和独立 stdio 命令 `mcptest/`，见[验证改动](verification.md)

[Core 源码开发](https://github.com/AlonaBot/AlonaBot/blob/main/docs/development/environment.md) · [组件开发文档](https://alonabot.github.io/docs/tutorial/project)
