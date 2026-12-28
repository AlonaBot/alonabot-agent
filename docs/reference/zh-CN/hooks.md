# AI 钩子与提示词段落

[English](../en/hooks.md) · [目录](README.md)

`BeforeRun` 和 `BeforeRequest` 只提供媒体模态、MIME、大小和文件名。替换消息时保持媒体所在位置和角色，Agent 沿用原授权。

自动压缩（`auto`）和 `/compact`（`manual`，有 Session、无 RunID）沿用 `hook_allowed_plugins`。每批移出记录先同步调用 `BeforeAgentCompact`；摘要基础指令在 `compression_prompt` 非空时直接替换内置提示词（留空沿用内置提示词），其后按用户重点、带插件 ID 的追加段落排列。后续插件可读前序贡献。裁剪（`trim`）忽略重点，摘要（`summary`）使用重点。检查点发布后、模型请求发出前同步调用 `AfterAgentCompact`，裁剪时摘要为空；重置或更大检查点使本次发布作废时跳过通知。

两个阶段只接收发言人、角色和带媒体占位及工具摘要的文本。小窗口回退可能再次压缩不同记录，同一请求仍只调用一次 `BeforeRequest`。本轮工具活动摘要跳过压缩钩子，内部摘要请求跳过 `BeforeRequest`、`OnResponse` 和修改钩子。

已安装的插件可在对话和定时 Agent 任务的 `BeforeRun`、`BeforeRequest`、`OnResponse`、`AfterRun` 阶段参与处理。`hook_allowed_plugins` 指定准入的插件，默认 `["*"]` 允许所有插件；填写具体插件 ID 可收紧范围，清空列表则关闭 AI 钩子。每轮只发现一次，按优先级、插件 ID、路由 ID 排序。独立 `ai.generate` 和 `ai.generate.stream` 只运行 `BeforeRequest`、`OnResponse` 和对应的[正文改写钩子](#修改钩子)；调用链重入 Agent 时跳过钩子。

系统提示词保留人格、`skills`、运行指引和默认位置的插件注入。`alonabot-agent-official` 将 `memory`（当前会话记忆）和 `profile`（当前发言人可见的用户记忆）放在本轮输入之后、工具往返之前。会话记忆和用户记忆标明来源，仅作资料。每次推理重新读取 `datetime`（日期、时间、星期和时区），放在请求末尾，排在所有工具结果之后。重试和模型回退复用该时间。这些段落仅随请求发送。Agent 段落使用 Request 作用域，RouteID 为空。关闭 `memory_enabled` 时省略 `memory` 和 `profile`。没有会话记忆时 `memory` 文本为空，空技能和用户记忆省略。压缩将人格和 Agent 段落计入固定内容。

`InjectionChange.Position` 控制段落位置，`Scope` 控制有效期。省略位置或使用 `hook.System` 时沿用系统指令。一次检索供整轮使用时选 `hook.Run` 和 `hook.Turn`，资料跟在本轮输入之后。每次刷新实时状态时选 `hook.Request` 和 `hook.RequestEnd`，资料放在全部工具结果之后、当前时间之前。恢复的 `known_formats` 也在本轮输入之后。独立生成将两类资料依次放在输入末尾。`SystemText()` 只拼接人格与系统段落。

新 Agent 通过 `in.Meta.InjectionPositions` 声明位置支持。旧 Agent 上，SDK 的 `BeforeAgentRun` / `BeforeAgentRequest` 对非系统位置的写入返回 `FailedPrecondition`，避免把检索资料提升为系统指令。插件可以主动跳过不支持的位置。更新和删除仍按插件、作用域和 Key 定位。动态改写系统指令、工具或历史会缩短可复用前缀。

Anthropic Messages 请求使用顶层 `cache_control: {"type":"ephemeral"}` 启用自动缓存。实际命中取决于模型的最短缓存长度和前缀是否相同。

新配置的 `datetime_prompt` 默认开启，已显式保存的值保持不变。`timezone` 可按 Profile 设置 IANA 时区，如 `Asia/Shanghai`，留空使用主机时区。模型用 `ScheduleTask` 创建 cron 任务时，未指定时区则使用 `timezone`，该项留空时按 UTC 执行。非法时区会返回配置错误。

`BeforeRun` 通过 `RunPatch.Request` 返回 `*hook.RunRequestPatch`。`Messages`、`System`、`Model`、`MaxOutputTokens`、`Fallback` 和 `Tools` 逐字段生效，省略的字段保留前序值。空工具选择禁用工具，消息替换须保留媒体所在位置和角色。

插件通过 `RequestView.Persona` 读取人格原文，通过 `Injection(pluginID, key)` 读取指定段落。`RequestPatch.Persona` 只替换当前请求的人格。插件仅能更新自己的注入；Run 注入持续整轮，Request 注入持续一次请求，同名 Request 内容覆盖该请求的 Run 内容。注入及请求 Patch 保留在运行态，历史继续保存用户原文。重试与备用模型沿用已修改请求，每个模型请求只运行一次请求前与响应后钩子。

必需的修改钩子失败会结束操作，对话回复包含错误码。Optional 钩子遇到 Unavailable、DeadlineExceeded、NotFound 时记录警告并跳过；其他错误结束操作。观察钩子错误记录警告后继续。AfterRun 接收输入、模型与工具步骤、投递文本及消息句柄、历史写入结果。普通交互会话被 `/new` 重置时报告取消并保留已投递事实。

## 修改钩子

| 钩子 | 触发时机 | 可修改 |
| --- | --- | --- |
| `RewriteStream` | 对话、插件轮次、定时任务、`agent.Run` 和 `ai.generate.stream` 的正文投递前 | 正文 |
| `RewriteResponse` | `ai.generate` 成功后、`OnResponse` 前 | 正文 |
| `BeforeToolCall` | 参数校验、工具策略、用户确认和执行之前 | 参数，或拦截 |
| `AfterToolCall` | 工具执行后、结果交给模型前，成功和失败都触发 | 模型看到的文字和历史摘要 |

四个钩子沿用上述准入、排序和失败规则。摘要、图片转述等内部请求跳过它们。

`RewriteStream` 在有正文的请求中依次收到一次 `Start`、若干 `Delta` 和一次 `End`，没有正文时不触发。Agent 合并增量后再调用钩子：不能编辑消息的会话和定时任务在正文收齐后只触发一次 `Delta`；其他入口立即处理第一段，之后最多每秒一次，请求工具或正文结束时立即处理剩余文字。失败、取消或被补充要求打断时，丢弃未处理的文字，已启动且尚未收到 `End` 的钩子改收一次 `Abort`。`State` 由 Agent 按钩子和请求保存。上一个钩子的输出合并为下一个钩子的一次 `Delta`，为空时跳过。处理可能跨批次的词语时，把末尾片段留在 `State`，在 `End` 输出。`End` 的文字先于工具执行送达。模型重试和回退发生在改写之前，不会重复输出。历史、后续请求和 `OnResponse` 使用改写后的正文，执行追踪保留模型原文。整段改为空时静默结束，不提示空回复。每次触发都是一次跨进程调用。

`BeforeToolCall` 覆盖插件工具、MCP、内置工具和平台动作，`CallDeferred` 按实际目标触发。后一个钩子读取前一个改过的参数，改写后的参数仍须通过原有校验、策略和确认。首个 `Block` 生效，模型收到 `PERMISSION_DENIED` 和 `Reason`，该调用计入每轮工具次数。同时设置 `Terminate` 时，同批剩余调用不再执行，也不再请求模型；已有补充要求时继续处理。

`AfterToolCall` 只替换 `Text`。`Raw`、`Failure`、发送回执、图片和执行追踪保持原样（内置工具和 MCP 工具的 `Raw` 可能为空），被拦截或跳过的调用不触发。钩子失败时本轮结束，历史只保留一句说明，不写入未过滤的结果。`ToolSearch` 返回的工具定义以可信目录为准，隐藏工具请在 `BeforeRun` 中收窄 `Tools`。

## 由工具结束本轮

已把结果直接交给用户的工具（如发图）可在成功时调用 `ToolContext.Terminate()`，省去一次模型请求。查询类工具应让模型继续解读结果。同一批调用须全部成功且都要求结束才生效；已有补充要求时继续处理。主动结束不提示空回复，没有内容送达时历史会写明。
