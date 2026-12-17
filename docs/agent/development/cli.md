# CLI 与终端开发

[开发指南](README.md) · [维护入口](../README.md)

## 在终端运行

```fish
go run ./cmd/alonabot-agent
```

在同一终端输入 `/new`，默认会收到 `Conversation cleared.`。按 Ctrl-C 停止。Core 将本地状态写入工作目录下的 `data/`。要使用 `/ask 你好`，请在启动前创建 `data/plugins/alonabot-agent-official/config.json`，按 [Agent 配置 Schema](../../../plugin_config_schema.json) 在 `providers` 中配置 Provider，在 `models` 中添加聊天模型，并将模型名称设为 `chat_model`。

此命令通过 `embedded.New().Plugin(agent.New()).Console().Run()` 在同一进程中运行 Core 和 Agent。Go 宿主可通过 `embedded.New().Plugin(agent.New()).Start(ctx)` 登记同一个 Agent。两种方式都通过 `component.FromFS` 读取内嵌的清单、配置 Schema、翻译和资源。发布时，`alonabot pack` 生成独立组件入口，并优先使用 CLI 注入的工程资源。

按[环境准备](environment.md)构建 CLI。修改清单或资源后在组件根执行 `alonabot check .`，再按[发布指南](../releasing.md)打包。在独立 Core 环境中安装该归档并核对组件 ID 与版本，再重复终端的对话检查。
