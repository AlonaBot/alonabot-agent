# 验证改动

[开发指南](README.md) · [维护入口](../README.md)

仓库根的 [`.pre-commit-config.yaml`](../../../.pre-commit-config.yaml) 在提交时对暂存的 Go 文件运行 `gofmt -w` 与 Core 的[注释检查](https://github.com/AlonaBot/AlonaBot/blob/main/scripts/commentcheck/main.go)（`-fix` 自动补正 step 注释的空行，并报告编号与文档注释写法的问题），再运行 `golangci-lint run`。安装 [pre-commit](https://pre-commit.com/) 与 golangci-lint 后在仓库根执行一次 `pre-commit install`；钩子修改了文件时提交会中止，检查改动后重新暂存并提交。CI 运行同样的检查。

在仓库根运行 `go test ./tests`。`TestAgentHooks` 受 `unix` 构建标签约束。迁移时用 `go test -list '^Test' ./tests` 对照同平台的原用例清单。包内测试随所属包运行。

集成套件不会启动 MCP 模拟端。用 `go run ./tests/mcptest` 启动独立进程，通过 stdio 发送 `initialize`，确认响应中的服务名为 `agent-test`。发送 `notifications/initialized` 后调用 `tools/list`，收到 `echo/tool` 再关闭标准输入。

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
