# 验证改动

[开发指南](README.md) · [文档目录](../README.zh-CN.md)

仓库根的 [`.pre-commit-config.yaml`](../../.pre-commit-config.yaml) 在提交时对暂存的 Go 文件运行 `gofmt -w` 与 Core 的[注释检查](https://github.com/AlonaBot/AlonaBot/blob/main/scripts/commentcheck/main.go)（`-fix` 自动补正 step 注释的空行，并报告编号与文档注释写法的问题），再运行 `golangci-lint run`。安装 [pre-commit](https://pre-commit.com/) 与 golangci-lint 后在仓库根执行一次 `pre-commit install`；钩子修改了文件时提交会中止，检查改动后重新暂存并提交。CI 运行同样的检查。

## 集成场景

在仓库根运行 `go test ./tests`，用 `go test -v ./tests -run '^TestRedirectRecipient$'` 单独复现改口场景。按[测试规范](../standards/tests.md)核对故障覆盖和兼容 SDK 升级。比较平台时用 `go test -list '^Test' ./tests` 查看编入的用例，用 `-v` 查实际跳过项。

| 场景 | 观察结果与运行条件 |
| --- | --- |
| [对话](../../tests/conversation_test.go) | 空闲命令、富消息和按钮、错误反馈、流式与缓冲 Markdown |
| [执行](../../tests/execution_test.go) | 轮次结果保留、提醒时间、改口后旧收件人的发送次数、停止或重置后的历史 |
| [工具](../../tests/tools_test.go) | MCP 搜索、延迟加载、审批结果与实际派发次数 |
| [媒体](../../tests/media_test.go) | 图文顺序、投递回执、附件授权与清理、动图重放 |
| [模型](../../tests/models_test.go) | [协作插件](../../tests/modelservicecaller/)调用模型服务、旧配置迁移、压缩与摘要复用 |
| [技能](../../tests/skills_test.go) | 导入、改名、重载和停用设置。`TestSkillFilesScriptsAndProfiles` 需要 POSIX shell，Windows 仅跳过此项 |
| [钩子](../../tests/agent_hooks_test.go) | 记忆注入、重入和投递，仅在 `unix` 构建标签下编入 |
| [共用环境](../../tests/harness_test.go) | 启动 Core 与插件，隔离外部发现请求，使用本地模拟供应商 |

包内并发场景用 `go test -race ./internal/dispatch ./internal/turn` 运行。[延续逆序启动](../../internal/dispatch/queue_test.go)检查输入接纳顺序，[轮次逆序就绪](../../internal/turn/admission_test.go)检查历史执行槽的取得顺序。

## 独立 MCP 进程

集成场景中的 MCP 服务与独立 stdio 命令分开验证。用 `go run ./tests/mcptest` 启动独立进程，通过 stdio 发送 `initialize`，确认响应中的服务名为 `agent-test`。发送 `notifications/initialized` 后调用 `tools/list`，收到 `echo/tool` 再关闭标准输入。

## 构建与检查

将 `/path/to/AlonaBot` 替换为本机 Core checkout 路径；直接传 `main.go` 可在组件模块中运行 Core 的检查器。

按影响选择检查。Go、迁移 SQL、依赖和 CI 门禁变更触发以下 Go 检查；组件资源、迁移 SQL 和检查工作流变更也触发 `alonabot check .`。PR 不启用 race，也不构建五个平台；发布流程和手动触发启用 race，五平台构建由发布打包完成。

```fish
gofmt -l .
go tool wire diff ./internal/app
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

按[页面开发指南](pages.md)核对清单入口、相对资源路径和沙箱内的业务请求。

装配代码变更按[生成装配代码](environment.md#生成装配代码)处理。

文档和 GitHub 元数据检查改动链接、YAML、脚本及 `git diff --check`。CI 的 Repository 比较事件 base SHA 与 HEAD；纯文档改动跳过 Go 检查。PR 记录实际命令、平台、失败与未运行项。
