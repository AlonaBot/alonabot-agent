# AI 钩子与提示词段落

[English](../en/hooks.md) · [目录](README.md)

`BeforeRun` 和 `BeforeRequest` 只提供媒体模态、MIME、大小和文件名。替换消息时保持媒体所在位置和角色，Agent 沿用原授权。

自动压缩（`auto`）和 `/compact`（`manual`，有 Session、无 RunID）沿用 `hook_allowed_plugins`。每批移出记录先同步调用 `compact.Before`，按 `compression_prompt`、用户重点、带插件 ID 的追加段落排列。后续插件可读前序贡献。裁剪（`trim`）忽略重点，摘要（`summary`）使用重点。检查点发布后、模型请求发出前同步调用 `compact.After`，裁剪时摘要为空；重置或更大检查点使本次发布作废时跳过通知。

两个阶段只接收发言人、角色和带媒体占位及工具摘要的文本。小窗口回退可能再次压缩不同记录，同一请求仍只调用一次 `BeforeRequest`。本轮工具活动摘要跳过压缩钩子，内部摘要请求跳过 `BeforeRequest` 和 `OnResponse`。

已安装的插件可在对话和定时 Agent 任务的 `BeforeRun`、`BeforeRequest`、`OnResponse`、`AfterRun` 阶段参与处理。`hook_allowed_plugins` 指定准入的插件，默认 `["*"]` 允许所有插件；填写具体插件 ID 可收紧范围，清空列表则关闭 AI 钩子。每轮只发现一次，按优先级、插件 ID、路由 ID 排序。独立 `ai.generate` 和 `ai.generate.stream` 只运行请求前与响应后的钩子；调用链重入 Agent 时跳过钩子。

系统提示词保留人格、`skills`、运行指引和插件注入。`alonabot-agent-official` 将 `memory`（当前会话记忆）、`profile`（当前发言人可见的用户记忆）和 `datetime`（日期、时间、星期和时区）放在本轮输入之后、工具往返之前。会话记忆和用户记忆标明来源，仅作资料。三者每轮读取一次，重试和工具循环复用，仅随请求发送。Agent 段落使用 Request 作用域，RouteID 为空。关闭 `memory_enabled` 时省略 `memory` 和 `profile`。没有会话记忆时 `memory` 文本为空，空技能和用户记忆省略。压缩将人格和 Agent 段落计入固定内容。

Anthropic Messages 请求使用顶层 `cache_control: {"type":"ephemeral"}` 启用自动缓存。实际命中取决于模型的最短缓存长度和前缀是否相同。

新配置的 `datetime_prompt` 默认开启，已显式保存的值保持不变。`timezone` 可按 Profile 设置 IANA 时区，如 `Asia/Shanghai`，留空使用主机时区。模型用 `ScheduleTask` 创建 cron 任务时，未指定时区则使用 `timezone`，该项留空时按 UTC 执行。非法时区会返回配置错误。

`BeforeRun` 通过 `RunPatch.Request` 返回 `*hook.RunRequestPatch`。`Messages`、`System`、`Model`、`MaxOutputTokens`、`Fallback` 和 `Tools` 逐字段生效，省略的字段保留前序值。空工具选择禁用工具，消息替换须保留媒体所在位置和角色。

插件通过 `RequestView.Persona` 读取人格原文，通过 `Injection(pluginID, key)` 读取指定段落。`RequestPatch.Persona` 只替换当前请求的人格。插件仅能更新自己的注入；Run 注入持续整轮，Request 注入持续一次请求，同名 Request 内容覆盖该请求的 Run 内容。注入及请求 Patch 保留在运行态，历史继续保存用户原文。重试与备用模型沿用已修改请求，每个模型请求只运行一次请求前与响应后钩子。

必需的修改钩子失败会结束操作，对话回复包含错误码。Optional 钩子遇到 Unavailable、DeadlineExceeded、NotFound 时记录警告并跳过；其他错误结束操作。观察钩子错误记录警告后继续。AfterRun 接收输入、模型与工具步骤、投递文本及消息句柄、历史写入结果。普通交互会话被 `/new` 重置时报告取消并保留已投递事实。
