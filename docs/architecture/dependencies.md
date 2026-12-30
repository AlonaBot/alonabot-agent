# 依赖方向

[架构](README.md) · [模块地图](modules.md) · [状态归属](state-ownership.md)

`handler` 构造实例并注入依赖。跨模块业务由消费方声明所需方法或函数，契约值和纯函数可直接使用。`api` 负责协议适配，业务包不反向导入 `handler` 或 `api`。`migration` 可直接引用持久化实体。

下表只列本仓直接导入，默认相对 `internal/`。根包、命令、`i18n` 和 `tests` 使用仓库根路径。`pages/assets` 是嵌入资源。

| 来源 | 允许依赖的本仓包 |
| --- | --- |
| 根 `agent` | `handler` |
| `cmd/alonabot-agent` | 根 `agent` |
| `handler` | `api`、`compression`、`config`、`conversation`、`dispatch`、`execution`、`generation`、`hooks`、`lifecycle`、`mcp`、`memory`、`messaging`、`migration`、`models`、`modelservice`、`personas`、`provider`、`records`、`reply`、`run`、`skills`、`tasks`、`tasks/scheduled`、`tools`、`tools/approval`、`tools/builtin`、`turn` |
| `api` | `httpapi`、`mcp`、`memory`、`models`、`personas`、`skills`、`tasks` |
| `lifecycle` | `config`、`mcp`、`skills` |
| `migration` | `mcp`、`memory`、`models`、`personas`、`turn` |
| `execution` | `config`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records`、`tools`、`tools/builtin` |
| `conversation` | `compression`、`config`、`dispatch`、`execution`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records`、`reply`、`skills`、`tasks`、`tools`、`tools/builtin`、`turn` |
| `turn` | `config`、`dispatch`、`execution`、`generation`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records`、`reply` |
| `run` | `config`、`execution`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records`、`tools` |
| `tasks/scheduled` | `compression`、`config`、`execution`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records`、`skills`、`tasks`、`tools`、`tools/builtin`、`turn` |
| `tasks` | `messaging` |
| `generation` | `config`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records` |
| `modelservice` | `config`、`generation`、`models`、`provider` |
| `hooks` | `compression`、`config`、`memory`、`models`、`provider`、`records`、`tools`、`tools/builtin` |
| `compression` | `config`、`memory`、`models`、`provider` |
| `memory` | `config`、`models`、`provider`、`reply` |
| `messaging` | `httpapi`、`memory`、`provider`、`tools` |
| `tools` | `mcp`、`memory`、`provider`、`records` |
| `tools/builtin` | `config`、`httpapi`、`memory`、`messaging`、`provider`、`skills`、`tasks`、`tools` |
| `tools/approval` | `config`、`models`、`provider`、`tools` |
| `skills`、`mcp` | `environment` |
| `personas` | `reply` |
| `config` | `mcp`、`provider` |
| `models` | `config`、`i18n`、`provider`、`provider/anthropic`、`provider/gemini`、`provider/ollama`、`provider/openai`、`records`、`reply` |
| `provider/openai`、`provider/gemini` | `provider`、`provider/internal/decision`、`provider/internal/transport` |
| `provider/anthropic`、`provider/ollama` | `provider`、`provider/internal/transport` |
| `provider/internal/decision` | `provider` |
| `provider` | `provider/internal/transport` |
| `provider/internal/transport` | `records` |
| `tests` | 根 `agent`、`tests/modelservicecaller` |
| `i18n`、`dispatch`、`environment`、`httpapi`、`records`、`reply`、`tests/modelservicecaller`、`tests/mcptest` | 无 |

调整依赖时，在仓库根运行以下命令，按模块路径筛选本仓包。生产包核对 `Imports`，`tests` 另查 `XTestImports`。包内测试的导入不计入生产依赖。再检查调用点，确认业务操作由持有状态的一方执行。

```fish
go list -f '{{.ImportPath}} {{join .Imports " "}}' ./...
go list -f '{{join .XTestImports " "}}' ./tests
```
