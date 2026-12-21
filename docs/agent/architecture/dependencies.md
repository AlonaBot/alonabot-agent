# 依赖方向

[架构](README.md) · [维护入口](../README.md)

下表列出本仓 Go 静态 import 的允许方向。标准库、Core SDK/contracts 及已声明第三方依赖按领域职责使用。`tests/` 集成测试从公开 Agent 入口驱动 Core 与协议协作方。

| 来源 | 允许依赖的本仓包 |
| --- | --- |
| 根 `agent` | `handler` |
| `cmd/alonabot-agent` | 根 `agent` |
| `handler` | `runtime`、`pages`、`config`、`compression`、`hooks`、`mcp`、`memory`、`personas`、`skills`、`tasks`、`tools` |
| `runtime` | `records`、`config`、`compression`、`hooks`、`memory`、`messaging`、`personas`、`skills`、`tasks`、`tools`、`provider` |
| `pages` | `httpapi`、`mcp`、`memory`、`personas`、`skills`、`tasks` |
| `hooks` | `records`、`config`、`compression`、`memory`、`messaging`、`tools`、`provider` |
| `compression` | `config`、`memory`、`provider` |
| `skills` | `httpapi`、`tools`、`provider` |
| `tasks` | `httpapi`、`messaging`、`tools`、`provider` |
| `messaging` | `httpapi`、`memory`、`tools`、`provider` |
| `tools` | `records`、`mcp`、`memory`、`httpapi`、`provider` |
| `memory` | `config`、`httpapi`、`provider` |
| `config` | `records`、`httpapi`、`mcp`、`provider`、`provider/openai`、`provider/anthropic`、`provider/gemini`、`provider/ollama` |
| `provider/openai`、`provider/anthropic`、`provider/gemini`、`provider/ollama` | `provider`、`provider/internal/transport` |
| `provider` | `provider/internal/transport` |
| `mcp`、`personas` | `httpapi` |
| `provider/internal/transport` | `records` |
| `tests` | 根 `agent`、`tests/modelservicecaller`、`memory`（解码历史记录） |
| `httpapi`、`records`、`tests/modelservicecaller`、`tests/mcptest` | 叶子包 |

工具发现只消费交互身份与管理员状态；Skill 和任务工具由 runtime 调用各自所有者登记。MCP 通过装配层注入的回调通知 Reporter，维持单向 import。正文投递通过回调通知 hooks，发送状态继续由消息领域持有。

新增依赖边时定位语义所有者，同步此表并通过 `go list -deps ./...` 与编译检查。Core 策略键及持久化格式按共享契约维护。
