# 依赖方向

[架构](README.md) · [模块地图](modules.md) · [状态归属](state-ownership.md)

`app` 使用 Wire 在构建前生成装配代码。`service` 声明共享能力并绑定当前调用，具体实现由 `app` 注入。跨模块业务由消费方声明所需方法或函数，契约值和纯函数可直接使用。`handler` 只适配消息命令，`event` 适配消息和按钮，`tasks/scheduled` 登记定时触发，`api` 登记 RPC、HTTP 与配置查询。业务包不反向导入 `app`、`handler`、`event` 或 `api`。`migration` 用固定 SQL 保存各版本的表结构，业务模型变更不影响历史脚本。

下表只列本仓直接导入，默认相对 `internal/`。根包、命令、`i18n` 和 `tests` 使用仓库根路径。`pages/assets` 是嵌入资源。

| 来源 | 允许依赖的本仓包 |
| --- | --- |
| 根 `agent` | `app` |
| `cmd/alonabot-agent` | 根 `agent` |
| `app` | `api`、`compression`、`config`、`conversation`、`dispatch`、`event`、`execution`、`generation`、`handler`、`hooks`、`lifecycle`、`mcp`、`memory`、`messaging`、`migration`、`models`、`modelservice`、`personas`、`run`、`service`、`skills`、`tasks`、`tasks/scheduled`、`tools`、`tools/approval`、`tools/builtin`、`turn` |
| `service` | `compression`、`config`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records`、`skills`、`tasks`、`tools` |
| `handler` | `config`、`conversation`、`messaging`、`personas`、`reply`、`turn` |
| `event` | `config`、`messaging` |
| `api` | `httpapi`、`mcp`、`memory`、`models`、`personas`、`skills`、`tasks` |
| `lifecycle` | `config`、`mcp` |
| `migration` | `config` |
| `execution` | `config`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records`、`tools`、`tools/builtin` |
| `conversation` | `compression`、`config`、`dispatch`、`execution`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records`、`reply`、`service`、`skills`、`tasks`、`tools`、`tools/builtin`、`turn` |
| `turn` | `config`、`dispatch`、`execution`、`generation`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records`、`reply` |
| `run` | `config`、`execution`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records`、`service`、`tools` |
| `tasks/scheduled` | `config`、`execution`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records`、`service`、`tasks`、`tools/builtin`、`turn` |
| `tasks` | `messaging` |
| `generation` | `config`、`hooks`、`memory`、`messaging`、`models`、`provider`、`records` |
| `modelservice` | `config`、`generation`、`models`、`provider` |
| `hooks` | `compression`、`config`、`memory`、`models`、`provider`、`records`、`tools`、`tools/builtin` |
| `compression` | `config`、`memory`、`models`、`provider` |
| `memory` | `config`、`models`、`provider`、`reply` |
| `messaging` | `config`、`httpapi`、`memory`、`provider`、`tools` |
| `tools` | `config`、`mcp`、`memory`、`provider`、`records` |
| `tools/builtin` | `config`、`httpapi`、`memory`、`messaging`、`provider`、`skills`、`tasks`、`tools` |
| `tools/approval` | `config`、`models`、`provider`、`tools` |
| `skills` | `config`、`environment` |
| `mcp` | `environment` |
| `personas` | `config`、`models` |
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
