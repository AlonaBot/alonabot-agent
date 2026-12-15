# 源码开发

[English](../en/development.md)

在本仓根目录执行。使用 `go.mod` 声明的 Go 版本，并确保 Go 在 PATH 中；SDK 以该文件固定版本为准。CLI 沿用组件工具链构建：

```fish
go mod download github.com/AlonaBot/AlonaBot
env GOTOOLCHAIN=(go env GOVERSION) go -C (go list -m -f '{{.Dir}}' github.com/AlonaBot/AlonaBot) install ./cmd/alonabot
```

将 Go bin 目录加入 PATH。跨仓开发可用本地 `go.work` 指向对应 Core checkout；发行验证使用锁定的 SDK。

现有 GORM 依赖使用 `go.mod` 固定的上游正式版本。

## 在终端运行

```fish
go run ./cmd/alonabot-agent
```

在同一终端输入 `/new`，默认会收到 `Conversation cleared.`。按 Ctrl-C 停止。Core 将本地状态写入工作目录下的 `data/`。要使用 `/ask 你好`，请在启动前创建 `data/plugins/alonabot-agent-official/config.json`，按 [Agent 配置 Schema](../../../plugin_config_schema.json) 在 `providers` 中配置 Provider，在 `models` 中添加聊天模型，并将模型名称设为 `chat_model`。

此命令通过 `embedded.New().Plugin(agent.New()).Console().Run()` 在同一进程中运行 Core 和 Agent。Go 宿主可通过 `embedded.New().Plugin(agent.New()).Start(ctx)` 登记同一个 Agent。两种方式都通过 `component.FromFS` 读取内嵌的清单、配置 Schema、翻译和资源。发布时，`alonabot pack` 生成独立组件入口，并优先使用 CLI 注入的工程资源。

## SDK 回调类型

命令使用 `sdk.CommandContext`，`p.OnMessage()` 的新消息回调使用 `sdk.MessageContext`，调度任务使用 `sdk.TaskContext`，对话使用 `sdk.ContinuationContext`。用 `p.RPC` 或 `p.RPCStream` 登记模型服务，用 `p.AgentHook` 或 `p.AgentObserver` 登记 AI Hook。工具用 `p.Tool(name).Description(description).Handle(handler)` 登记，路由用 `p.HTTP(method, path).Handle(handler)` 登记。记忆工具和私有 RPC 共用可信身份校验与事务处理。gopls 需使用 Go 1.27 或更新版本构建，以识别泛型方法。

集成测试用 `plugintest.New(t).Plugin(p).Config(p, configuration).Start()` 登记插件和配置并启动。登记具名可选参数时，先用 `.Args(...)` 声明参数名，再调用 `.Optional(...)`，让普通 Go 构建也能显示正确的用法。

这组源码接口需要 `v0.6.0-dev.0.0.20261208190134-f84a3c6945e3` 版 Core SDK 与 `alonabot` CLI。

## 验证改动

仓库根的 [`.pre-commit-config.yaml`](../../../.pre-commit-config.yaml) 在提交时对暂存的 Go 文件运行 `gofmt -w` 与 Core 的[注释检查](https://github.com/AlonaBot/AlonaBot/blob/main/scripts/commentcheck/main.go)（`-fix` 自动补正 step 注释的空行，并报告编号与文档注释写法的问题），再运行 `golangci-lint run`。安装 [pre-commit](https://pre-commit.com/) 与 golangci-lint 后在仓库根执行一次 `pre-commit install`；钩子修改了文件时提交会中止，检查改动后重新暂存并提交。CI 运行同样的检查。

将 `/path/to/AlonaBot` 替换为本机 Core checkout 路径；直接传 `main.go` 可在组件模块中运行 Core 的检查器。

按影响选择检查。Go、依赖和 CI 门禁变更触发以下 Go 检查；组件资源和检查工作流变更也触发 `alonabot check .`。

```fish
gofmt -l .
go run /path/to/AlonaBot/scripts/commentcheck/main.go .
go vet ./...
golangci-lint run
go test -race ./...
for target in linux/amd64 linux/arm64 windows/amd64 darwin/amd64 darwin/arm64
    set -l parts (string split / $target)
    env GOOS=$parts[1] GOARCH=$parts[2] CGO_ENABLED=0 go build ./...
end
alonabot check .
```

WebUI 读取管理页面 HTML 后注入自己选择的公共脚本与样式，再装入沙箱 iframe。Agent 只提供页面 HTML、`assets/pages.js`、`assets/pages.css` 与业务接口，通过 `window.AlonaBot` 使用公共 API。页面使用 `document.baseURI` 识别原页面路径。部署前先更新支持页面装配的 WebUI。

本仓当前没有 `go:generate` 入口，直接维护对应资源。

文档和 GitHub 元数据检查改动链接、YAML、脚本及 `git diff --check`。CI 的 Repository 比较事件 base SHA 与 HEAD；纯文档改动跳过 Go 检查。PR 记录实际命令、平台、失败与未运行项。

## 源码导航

- `agent.go`: 公开构造入口
- `internal/handler/`: 顶层装配；实现按领域拆分，见[模块地图](architecture/modules.md)
- `docs/agent/`：维护入口、术语、模块依赖与编码规范
- `plugin.yaml`: 组件身份与打包声明
- `internal/provider/`：Provider 接口、协议策略与共享 HTTP 传输
- `mcptest/`：MCP 模拟端

[Core 源码开发](https://github.com/AlonaBot/AlonaBot/blob/main/docs/zh-CN/development/README.md) · [组件开发文档](https://alonabot.github.io/docs/tutorial/project)
