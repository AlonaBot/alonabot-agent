# 模块与状态所有者

[架构](README.md) · [文档目录](../README.zh-CN.md)

公开入口 `agent.New()` 读取内嵌清单、Schema、翻译和资源，再调用 `handler.Register(p)`。装配层建立领域对象，运行层组合它们执行对话。

| 包 | 职责与状态 |
| --- | --- |
| `handler` | 装配、迁移、生命周期和 SDK 注册。保留已发布迁移编号及全部已发布表名。 |
| `runtime` | `Engine` 编排交互对话、定时任务、插件轮次和独立 Run，处理斜杠命令、上下文读取与模型服务准入、输入校验和选型。转写读取授权音频，合成只向直接调用插件授权，发送范围限当前会话。 |
| `runtime/dispatch` | `Queues` 按发起人串行接收输入，按历史键分配执行槽，维护队列顺序与等待者唤醒。 |
| `runtime/turn` | `Service` 登记交互和插件轮次，管理控制、订阅、结果读取和过期。`Admission` 收集输入并等待前驱，`Run` 在生成、工具和投递边界接收追补。 |
| `runtime/generation` | `Service` 处理插件普通与流式生成，共用准入、请求准备、媒体转述和模型回退，流式输出响应下游取消。 |
| `runtime/toolloop` | `Loop.Run` 推进模型请求，等待正文回执后按序执行工具，将结果和图片送入下一次请求。 |
| `config` | 迁移旧配置，读取并校验全局配置与模型引用，解析 Profile 压缩策略。 |
| 根 `i18n` | 复用组件翻译文件，按模型选项查询指定的语言格式化类型名称。 |
| `models` | `Registry` 组织模型目录、供应商连接与能力快照，按模型和密钥重试与回退。包内提供模型管理 HTTP 和选项服务，六类模型通过 `records.Run.Send` 向 Core 上报请求与用量。向量、语音、重排和专用决策使用首个连接。Gemini 批量向量接口返回 HTTP 404 时逐条请求。对话决策复用 `RetryStream`，关闭模型回退，在本包校验并归一化概率。 |
| `tools/builtin` | 声明内置操作键，按本轮身份、目标和策略装配 Shell、技能、任务、消息、图片与搜索工具，登记私有记忆入口。 |
| `tools` | `Catalog` 拥有单轮工具与加载状态；`Reporter` 拥有操作上报锁和最近成功目录；统一执行日志及安全调用记录。 |
| `messaging` | 入站引用与转发展开、目标声明、消息格式查询与发送、分段正文流、完整投递回执。 |
| `memory` | `Store` 拥有会话分片锁；管理笔记、用户档案、历史格式、图片归属、最近使用的模型、思考等级选择和 reset 代次，媒体读取与历史重放共用图片校验。 |
| `compression` | `Coordinator` 拥有并发 EMA 状态；`Context` 拥有单轮窗口视图、裁剪、摘要及检查点发布。 |
| `skills` | `Directory` 拥有编辑锁与目录快照；技能由 `catalog.go` 读取目录、`document.go` 校验正文；`files.go` 和 `archive.go` 负责落盘，`importing.go` 查找并链接本机技能，`directory.go` 发布快照，`state.go` 保存技能页的停用设置，`resources.go` 限定在技能目录内读写附属文件并组装脚本命令，`page.go` 提供管理页面，`tool.go` 生成技能提示和正文。 |
| `mcp` | `Connections` 拥有文件管理锁与连接快照锁；`Peer` 的门禁保护连接、发现、重连和关闭。 |
| `environment` | 列出技能脚本和 stdio MCP 进程可见的基本环境变量。 |
| `tasks` | 任务调度、载荷、旧目标解码及管理接口；工具与页面共用触发规则校验，后台轮次由 runtime 执行。 |
| `personas` | 人格存储、基础人格快照锁及 Core Profile 引用维护。 |
| `hooks` | `Run` 持有轮次路由快照，按身份合并压缩重点。`compression` 经 `CompactHooks` 在移出历史前派发 BeforeCompact，检查点发布并解锁后派发 AfterCompact。`RewriteStream` 包在模型重试之外、投递之前，`toolloop` 在认领工具前后派发 BeforeToolCall 和 AfterToolCall，`Run.EndReason` 记录工具或钩子的主动结束，由 `finishRound` 统一判断。媒体授权留在 runtime，钩子只接收描述。 |
| `pages` | 管理页路由及 `assets/`，JSON 操作交给领域所有者。 |
| `records` | 持有单次运行的标识和逐请求用量汇总，清理正文并在父调用返回前同步上报 Core。 |
| `httpapi` | 严格单 JSON 值解码及响应编码，统一工具、页面和模型管理的解码机制。 |
| `provider` | 共享策略接口、请求与结果类型、请求校验和错误分类。 |
| `provider/openai`、`provider/anthropic`、`provider/gemini`、`provider/ollama` | 五种连接策略处理六种协议的请求编码、流解析与模型发现；OpenAI 两种策略支持向量、转写、合成、重排和决策，Gemini 支持向量、转写、合成和决策，Ollama 支持向量。 |
| `provider/internal/decision` | System One 与 Gemini 共用问题对象编解码，OpenAI Decisions 共用答案校验。 |
| `provider/internal/transport` | 共享的 HTTP、SSE、模型分页和凭据脱敏。 |
| `tests/` | 通过 `agent.New()` 驱动集成场景。`tests/modelservicecaller/` 嵌入自身的 `plugin.yaml`，作为独立插件调用 SDK。`tests/mcptest/` 提供单独启动的 stdio MCP 服务。 |

除根入口和 `tests/` 外，上述包均位于 `internal/`。

`turn.Run`、`FollowUp` 和 `Steer` 共用模型服务准入，查询、订阅、读取与取消只核对轮次所有权。`turn` 包的 `submission.Run` 与 `submission.FollowUp` 在 RPC 内校验输入、读取图片、捕获 `Reentrant()`，仅在 `Continue` 成功后登记轮次。文件、视频和语音（含转发和引用快照内的片段）在提交时以 `FailedPrecondition` 拒绝。Core 校验响应后启动延续。`FollowUp` 复用原会话与历史键，权限取自本次延续，先等前驱 `done` 再申请会话槽。会话排队、记忆、工具目录、策略、授权、确认与模型请求共用延续派生的可取消上下文。等待前驱和会话空位都消耗自身延续期限，超时记录等待原因并标记中断。主动取消优先于中断。

服务延续的 `Event()` 为空。格式查询与显式发送使用延续方法携带父调用，禁止本地路径，追补附件按授权来源加入本轮目录。Core 保留插件链、Scopes、SendForbidden、Profile、Actor、默认目标和会话类型；确认沿用原 Actor 和默认目标。跨会话发送遵守会话准入，但实例许可和工具访问按当前 Agent 组件检查，未另查提交插件的许可。重入时跳过钩子。`BeforeRun` 的 `Skip` 使本轮静默结束且不写历史。`BeforeRequest` 替换消息后，插件轮次与交互对话共用 `imageRestorer`，按实际模型恢复图片或缓存的转述。

提交绑定 `Settings.ResetGeneration`。管理页清空会话与 `/new` 共用 `ResetConversation`，取消旧代次任务与队列，旧代次的 `FollowUp` 返回 `FailedPrecondition`，`Steer` 返回 `rejected`。出队时先核对代次，`BeforeRun` 放行后才持锁复核并读取历史、聊天笔记和可见的发言人档案。请求模型、执行每个工具及发送前均复核代次；`turn.Call.SendTo` 持会话锁完成核对与投递，压缩检查点发布和 `AppendImages` 写入时也复核原代次，失效时轮次报告 `FailedPrecondition`。

`toolloop.Loop.Run` 持有整轮消息、工具计数和已加载目录。每次请求前按顺序追加转向；最后一段投递后，`turn.Run.BeginModel` 在锁内取走迟到输入或关闭接收。正文和富消息经 `Round.OnDelivery` 直接记录投递尝试并发布 `sent`。轮次历史只记平台接受的内容，无 ID 也保留；部分成功按物理回执筛选完整片段。

`turn.Service.mutex` 保护轮次所有权、转向队列、事件序号、终态发布和过期移除。插件轮次登记时启动 `startTimer`，保留期内延续未开始则由 `abandon` 标记中断；回调开始后停止该计时器。`execute` 在退出时统一调用 `finish`，遇到 panic 也保留部分结果并向 SDK 返回 `Internal`。`finish` 在关闭 `done` 前固定 `ended` 事件并启动结果保留计时。原插件可重复读取 `Result`，经过 `turn_result_retention_seconds`（默认 3600 秒）后删除轮次。删除后插件按 ID 查询返回 `NotFound`。

`/status` 从登记锁内的本人快照读取阶段和后续排队数。`hooks.Run` 在每次请求准备完成后通知轮次更新实际模型、思考等级与输入估算。`/usage` 由 Profile 的 `usage_enabled` 控制，向 `core.agent.usage` 只传时间区间，实例和用户由 Core 从父调用确定。

Core 通过私有 `agent.tasks.list` 读取跨会话快照，按历史键从 1 编排队位置，摘要只含阶段。`agent.tasks.cancel` 复用 `/stop` 的取消流程。交互轮次退出后，登记表仅额外保留结束 ID 一个结果保留期，供管理端区分 `already_finished` 与 `not_found`。

普通交互对话的正文发送器由轮次拥有。缓冲 channel 向 SDK Stream 交付增量；关闭当前段并等待回执后再执行工具。执行入口按顺序收集 `ToolCallRecord`，附到本轮最后一个 assistant 条目；普通对话的纯工具轮次也产生条目；插件轮次也保留纯工具操作，省去 `SendMessage` 的候选参数。后续请求将工具安全摘要和 `SendMessage` 的格式摘要、投递回执放入独立的 `user` 角色系统记录，助手正文只保留实际回复，协议私有重放载荷留在当前轮次。

人格、技能和默认位置的插件注入进入系统提示。聊天笔记、发言人档案、已查格式和 `Turn` 资料跟在本轮输入之后。`RequestEnd` 资料排在工具结果之后、当前时间之前。每次模型请求在全部工具结果之后附加当前时间，保留工具历史的缓存前缀。`ToolSearch` 通过结果提供参数定义，`CallDeferred` 按实际目标调用，钩子仍可逐项筛选。排版规则和轻量 `<available-deferred-tools>` 目录独立注入：前者按目标 Markdown 支持情况指导实际换行，后者只列名称和首行摘要。
