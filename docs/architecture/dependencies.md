# 依赖方向

[架构](README.md) · [文档目录](../README.zh-CN.md)

下表规定本仓 Go 包之间直接依赖的允许方向，已按 `go list` 的 `Imports` 校准，`tests` 行另计 `XTestImports`。包内临时测试的导入只用于本地验证。标准库、Core SDK/contracts 及已声明第三方依赖按领域职责使用。`tests/` 集成测试从公开 Agent 入口驱动 Core 与协议协作方。

| 来源 | 允许依赖的本仓包 |
| --- | --- |
| 根 `agent` | `handler` |
| `cmd/alonabot-agent` | 根 `agent` |
| `handler` | `compression`、`config`、`hooks`、`mcp`、`memory`、`models`、`pages`、`personas`、`runtime`、`skills`、`tasks`、`tools`、`tools/builtin` |
| `runtime` | `compression`、`config`、`hooks`、`memory`、`messaging`、`models`、`personas`、`provider`、`records`、`runtime/dispatch`、`runtime/generation`、`runtime/toolloop`、`runtime/turn`、`skills`、`tasks`、`tools`、`tools/builtin` |
| `runtime/dispatch` | 叶子包 |
| `runtime/generation` | `config`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records` |
| `runtime/toolloop` | `hooks`、`memory`、`messaging`、`models`、`provider`、`runtime/turn`、`tools`、`tools/builtin` |
| `runtime/turn` | `config`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records`、`runtime/dispatch`、`runtime/generation`、`tools`、`tools/builtin` |
| `pages` | `httpapi`、`mcp`、`memory`、`personas`、`skills`、`tasks` |
| `hooks` | `compression`、`config`、`memory`、`models`、`provider`、`records`、`tools`、`tools/builtin` |
| `compression` | `config`、`memory`、`models`、`provider` |
| `skills` | `environment`、`httpapi` |
| `tasks` | `httpapi`、`messaging` |
| `messaging` | `httpapi`、`memory`、`provider`、`tools` |
| `tools` | `mcp`、`memory`、`provider`、`records` |
| `tools/builtin` | `config`、`httpapi`、`memory`、`messaging`、`provider`、`skills`、`tasks`、`tools` |
| `memory` | `config`、`httpapi`、`models`、`provider` |
| `config` | `mcp`、`provider` |
| `models` | `config`、`httpapi`、根 `i18n`、`provider`、`provider/anthropic`、`provider/gemini`、`provider/ollama`、`provider/openai`、`records` |
| `provider/openai`、`provider/gemini` | `provider`、`provider/internal/transport`、`provider/internal/decision` |
| `provider/internal/decision` | 无 |
| `provider/anthropic`、`provider/ollama` | `provider`、`provider/internal/transport` |
| `provider` | `provider/internal/transport` |
| `mcp` | `environment`、`httpapi` |
| `personas` | `httpapi` |
| `provider/internal/transport` | `records` |
| `tests` | 根 `agent`、`tests/modelservicecaller`、`memory`（解码历史记录）、`tools/builtin`（注入操作目录同步故障） |
| 根 `i18n`、`environment`、`httpapi`、`records`、`tests/modelservicecaller`、`tests/mcptest` | 叶子包 |

`provider/internal/transport` 通过 `records.Sent` 标记 HTTP 请求及状态码。`models` 将模型、耗时和用量交给 `records` 上报 Core。对话决策沿用 `RetryStream` 的记录，Gemini 批量向量改为逐条请求时合并上报一次。

`runtime` 将执行回调交给 `turn`，插件延续取得执行槽后回到入口编排。`tools/builtin` 调用技能和任务领域能力，向 `tools.Catalog` 登记工具。`handler` 将 `builtin.Operations` 注入 `tools.Reporter`。MCP 通过装配层注入的回调通知 Reporter，维持单向 import。正文投递通过回调通知 hooks，发送状态继续由消息领域持有。

新增依赖边时定位语义所有者，同步此表并通过 `go list -deps ./...` 与编译检查。Core 策略键及持久化格式按共享契约维护。
