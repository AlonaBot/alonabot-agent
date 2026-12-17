# 模块与状态所有者

[架构](README.md) · [维护入口](../README.md)

公开入口 `agent.New()` 读取内嵌清单、Schema、翻译和资源，再调用 `handler.Register(p)`。装配层建立领域对象，运行层组合它们执行对话。

| 包 | 职责与状态 |
| --- | --- |
| `handler` | 装配、迁移、生命周期和 SDK 注册。保留迁移 1～3 及全部已发布表名。 |
| `runtime` | `Engine` 编排交互与后台轮次、工具循环、斜杠命令、事件、图片转述及 generate/generateStream/embed 服务。 |
| `config` | 模型与 Provider 目录、策略构造、重试回退、压缩策略解析、模型管理 HTTP、选项服务及用量存储。 |
| `tools` | `Catalog` 拥有单轮工具与加载状态；`Reporter` 拥有操作上报锁和最近成功目录；统一执行日志及安全调用记录。 |
| `messaging` | 入站引用与转发展开、目标声明、SendMessage/GetMessageFormat、分段正文流及完整投递回执。 |
| `memory` | `Store` 拥有会话分片锁；管理笔记、用户档案、历史格式、图片归属和 reset 代次，媒体读取与历史重放共用图片校验。 |
| `compression` | `Coordinator` 拥有并发 EMA 状态；`Context` 拥有单轮窗口视图、裁剪、摘要及检查点发布。 |
| `skills` | `Directory` 拥有编辑锁与目录快照；技能由 `catalog.go` 合并目录、`document.go` 校验正文；`files.go` 和 `archive.go` 负责落盘，`directory.go` 发布快照，页面和工具分别位于 `page.go` 与 `tool.go`。 |
| `mcp` | `Connections` 拥有文件管理锁与连接快照锁；`Peer` 的门禁保护连接、发现、重连和关闭。 |
| `tasks` | 调度工具、载荷、旧目标解码及管理接口；工具与页面共用触发规则校验，后台轮次由 runtime 执行。 |
| `personas` | 人格存储、基础人格快照锁及 Core Profile 引用维护。 |
| `hooks` | `Run` 持有轮次路由快照，按身份合并压缩重点。`compression` 经 `CompactHooks` 在移出历史前派发 BeforeCompact，检查点发布并解锁后派发 AfterCompact。媒体授权留在 runtime，钩子只接收描述。 |
| `pages` | 管理页路由及 `assets/`，JSON 操作交给领域所有者；Conversations 返回包含 `tool_calls` 的原始条目。 |
| `httpapi` | 严格单 JSON 值解码及响应编码，统一工具、页面和模型管理的解码机制。 |
| `provider` | 共享策略接口、请求与结果类型、请求校验和错误分类。 |
| `provider/openai`、`provider/anthropic`、`provider/gemini`、`provider/ollama` | 五种连接策略处理六种协议的请求编码、流解析与模型发现；`openai.OpenAIProvider` 另提供五种单次模型能力。 |
| `provider/internal/transport` | 共享的 HTTP、SSE、模型分页和凭据脱敏。 |
| `modelservicecaller`、`mcptest` | 集成测试的真实 SDK 调用方与最小 MCP 协作方。 |

除根入口和 `mcptest` 外，上述包均位于 `internal/`。

正文发送器由轮次拥有。缓冲 channel 向 SDK Stream 交付增量；关闭当前段并等待回执后再执行工具。执行入口按顺序收集 `ToolCallRecord`，附到本轮最后一个 assistant 条目；纯工具轮次也产生条目。后续请求追加紧凑安全文本摘要，协议私有重放载荷留在当前轮次。

人格、技能、记忆、档案与插件钩子保持原有组合关系。排版规则和轻量 `<available-deferred-tools>` 目录独立注入：前者按目标 Markdown 支持情况指导实际换行，后者只列名称和首行摘要。
