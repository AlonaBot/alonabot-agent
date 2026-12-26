# 0.6.0 - 2026-12-26

## 新增

- 技能可以附带文件和脚本：`Skill` 工具能读取技能目录中的文本文件并执行其中的脚本。脚本以 Core 的系统用户身份运行，默认允许所有用户触发，请只安装可信的技能；需要限制时，把 `agent/load_skill` 设为确认或拒绝。 ([#110](https://github.com/AlonaBot/alonabot-agent/pull/110))
- 技能可以在技能页停用，也可以按配置文件分别启用。技能页用文件管理器查看和编辑技能，「导入」把其他工具的技能目录链接进来。 ([#110](https://github.com/AlonaBot/alonabot-agent/pull/110))
- 任务执行期间可以调整要求：`/steer` 修改当前任务，`/queue` 排到后面，`/interrupt` 合并后重新请求，`/stop` 停止，`/busy` 选择默认做法。群聊中，本轮发起人在 15 秒内追补不需要再次点名，可用 `follow_up_seconds` 调整或关闭。 ([#81](https://github.com/AlonaBot/alonabot-agent/pull/81), [#86](https://github.com/AlonaBot/alonabot-agent/pull/86))
- 可以把同一个人连发的几条消息合并成一次请求，由 `merge_messages` 开启，默认关闭。 ([#81](https://github.com/AlonaBot/alonabot-agent/pull/81))
- 新增 `/status` 查看自己的任务进度和上下文占用；开启 `usage_enabled` 后可用 `/usage` 查看自己的模型用量。 ([#82](https://github.com/AlonaBot/alonabot-agent/pull/82), [#86](https://github.com/AlonaBot/alonabot-agent/pull/86))
- 新增 `/think` 查看和选择模型的思考等级，按会话和模型分别保存。 ([#72](https://github.com/AlonaBot/alonabot-agent/pull/72))
- 新增 `RenderImage` 和 `ViewImage` 工具：Agent 可以把 HTML 或 Markdown 渲染成图片发送，并查看图片内容。渲染需要 htmlrender v0.2.1 或更高版本。 ([#79](https://github.com/AlonaBot/alonabot-agent/pull/79))
- Agent 可以发现并调用当前平台提供的动作，例如读取群消息历史。平台动作默认允许，可在配置文件中逐项改为确认或拒绝。 ([#73](https://github.com/AlonaBot/alonabot-agent/pull/73), [#126](https://github.com/AlonaBot/alonabot-agent/pull/126))
- 供应商支持多个 Key、尝试次数、限流冷却、响应超时、代理、非流式请求、自定义请求头和额外请求体，自建服务可以不填 Key。原有配置自动迁移，迁移后不能直接退回旧版 Agent。 ([#66](https://github.com/AlonaBot/alonabot-agent/pull/66), [#67](https://github.com/AlonaBot/alonabot-agent/pull/67), [#94](https://github.com/AlonaBot/alonabot-agent/pull/94))
- 模型的上下文长度、最大输出、输入类型和工具能力自动从供应商和 models.dev 获取，也可以手动填写。图片按模型限制自动缩放。 ([#68](https://github.com/AlonaBot/alonabot-agent/pull/68), [#115](https://github.com/AlonaBot/alonabot-agent/pull/115))
- 支持语音识别、语音合成、向量、重排和决策模型，Gemini 决策模型也可使用。 ([#94](https://github.com/AlonaBot/alonabot-agent/pull/94), [#115](https://github.com/AlonaBot/alonabot-agent/pull/115))
- 插件可以向 Agent 提交独立任务（`run`）和对话轮次（`turn`），读取会话上下文（`context`），并在生成请求中附带图片。 ([#60](https://github.com/AlonaBot/alonabot-agent/pull/60), [#61](https://github.com/AlonaBot/alonabot-agent/pull/61), [#71](https://github.com/AlonaBot/alonabot-agent/pull/71), [#74](https://github.com/AlonaBot/alonabot-agent/pull/74))
- 插件钩子可以改写回复正文、修改或拦截工具调用、处理工具结果；工具可以主动结束本轮，不再多请求一次模型。 ([#60](https://github.com/AlonaBot/alonabot-agent/pull/60), [#114](https://github.com/AlonaBot/alonabot-agent/pull/114))
- 定时任务可以命名，并按每天、每周、每月、固定间隔、仅一次或自定义 Cron 设置。 ([#110](https://github.com/AlonaBot/alonabot-agent/pull/110))
- 管理员发送、引用或转发的文件、视频和语音会保存到 Core 主机，Agent 可以用 `Shell` 和主机上的程序读取。`ViewImage` 也可以按路径查看主机上的图片。附件在 24 小时未改动后删除，`/new` 会立即删除当前会话的附件。 ([#119](https://github.com/AlonaBot/alonabot-agent/pull/119))
- 支持的模型可以直接接收语音、视频和 PDF，普通成员也能使用。官方 Gemini 地址自动开启；其他地址请在模型的 `input_modalities` 中填写 `audio`、`video` 或 `file`，OpenAI 兼容接口只支持 MP3 和 WAV 语音。附件只用于当前一轮，与图片合计最多 14 MiB。 ([#123](https://github.com/AlonaBot/alonabot-agent/pull/123))
- 新增 `tool_call_limit` 和 `command_timeout_seconds`，分别设置每轮工具调用次数和单条命令的运行时间，可按配置文件覆盖。模型反复执行同样的调用或连续失败时，Agent 会提醒、拦截，并在总结进度后停止。 ([#121](https://github.com/AlonaBot/alonabot-agent/pull/121))

## 变更

- **需要 Core v0.7.0**：使用组件协议 3.0，须与 Core 和其他组件一起升级。升级前请备份数据；旧版 Core 不能加载本版本，新版 Core 也不能加载旧包。 ([#73](https://github.com/AlonaBot/alonabot-agent/pull/73), [#108](https://github.com/AlonaBot/alonabot-agent/pull/108))
- 移除 `skills_dir`，升级后不再读取该目录，其中的文件不会改动。请在技能页「导入」中选择原目录。 ([#110](https://github.com/AlonaBot/alonabot-agent/pull/110))
- 群聊共用一份对话时，只有机器人管理员可以使用 `/new`、`/compact` 和 `/think`。其他成员在 `/help` 中看不到这些命令，直接发送也不会执行。私聊和成员独立会话不受影响。 ([#57](https://github.com/AlonaBot/alonabot-agent/pull/57), [#59](https://github.com/AlonaBot/alonabot-agent/pull/59), [#64](https://github.com/AlonaBot/alonabot-agent/pull/64), [#72](https://github.com/AlonaBot/alonabot-agent/pull/72))
- `/new` 和 `/compact` 不再出现在平台自带的命令菜单中，`/help` 仍会列出。 ([#64](https://github.com/AlonaBot/alonabot-agent/pull/64))
- 每轮工具调用不再限制为 20 次，默认不限。需要控制费用时，请设置 `tool_call_limit`。`Shell` 命令和技能脚本默认最多运行 180 秒，需要更久时请调大 `command_timeout_seconds`，或设为 0 取消限制。 ([#121](https://github.com/AlonaBot/alonabot-agent/pull/121))
- `Shell` 的工作目录由数据目录改为其中的 `workspace`，24 小时未改动的内容会自动删除。请调整使用相对路径的命令，并把需要长期保留的文件存到其他位置。 ([#119](https://github.com/AlonaBot/alonabot-agent/pull/119))
- Windows 上的 `Shell` 由 `cmd` 改为系统自带的 Windows PowerShell 5.1，`&&`、`||`、`%VAR%` 等写法不再可用。带引号的路径、多行命令和中文输出可以正常使用，超时或取消时会结束整个进程树。技能脚本支持 `.ps1`。 ([#122](https://github.com/AlonaBot/alonabot-agent/pull/122))
- 使用 `Shell` 时，Agent 会把 Core 主机的操作系统和架构告诉模型，以便直接选用合适的命令。 ([#125](https://github.com/AlonaBot/alonabot-agent/pull/125))
- 同一会话中的对话、定时任务和插件提交的任务依次执行，群里多人同时提问时回复会逐条产生。 ([#74](https://github.com/AlonaBot/alonabot-agent/pull/74))
- 模型能看到消息的发言人、时间、会话和被提及的人，默认带入当前时间。时间等变化的内容移到输入末尾，更容易命中供应商的提示词缓存。 ([#58](https://github.com/AlonaBot/alonabot-agent/pull/58), [#62](https://github.com/AlonaBot/alonabot-agent/pull/62), [#77](https://github.com/AlonaBot/alonabot-agent/pull/77))
- 移除 `GET /plugins/alonabot-agent-official/models/usage`，模型用量统一由 Core 的 `GET /api/v1/usage` 提供。 ([#96](https://github.com/AlonaBot/alonabot-agent/pull/96), [#112](https://github.com/AlonaBot/alonabot-agent/pull/112))
- 模型服务的名称前缀由 `llm.` 改为 `ai.`，Go 插件改用 `sdk/ai/*`。插件显式指定模型时不再自动回退到其他模型。 ([#66](https://github.com/AlonaBot/alonabot-agent/pull/66), [#108](https://github.com/AlonaBot/alonabot-agent/pull/108))
- MCP 依赖升级到 v1.4.1，包含上游对 JSON 解析的安全修复。
- 人格、MCP、技能和任务页重做，长列表分页显示；休眠时也能打开。 ([#108](https://github.com/AlonaBot/alonabot-agent/pull/108), [#110](https://github.com/AlonaBot/alonabot-agent/pull/110))
- 记忆系统仍在完善中，本版本暂时隐藏记忆扩展页入口与记忆配置项，默认关闭记忆注入并移除内置 `memory` 工具声明；既有记忆数据与旧配置字段保留不删，待后续完善后恢复。 ([#128](https://github.com/AlonaBot/alonabot-agent/pull/128))
- 使用 Go 1.27.5 构建，包含上游对标准库的安全修复。

## 修复

- 可以读取表情、骰子、分享卡片、位置等平台专有消息，引用它们时不再回答「消息为空」。 ([#117](https://github.com/AlonaBot/alonabot-agent/pull/117))
- 回复中的 Markdown 会按格式显示，不再露出 `**` 等符号。Telegram 在发送完成后更新格式，QQ 直接按 Markdown 发送。 ([#103](https://github.com/AlonaBot/alonabot-agent/pull/103), [#105](https://github.com/AlonaBot/alonabot-agent/pull/105))
- 同一个人连发的消息按发送顺序处理。 ([#102](https://github.com/AlonaBot/alonabot-agent/pull/102))
- 带图片的消息在主模型不可用时，会跳过不支持图片的回退模型。 ([#100](https://github.com/AlonaBot/alonabot-agent/pull/100))
- 没有产生任何回复时会提示用户，停止、失败和重载中断的对话也会记入历史。插件工具已把结果发给用户时不再误报没有内容。 ([#90](https://github.com/AlonaBot/alonabot-agent/pull/90), [#113](https://github.com/AlonaBot/alonabot-agent/pull/113))
- 流式回复中途失败时，历史只记录用户实际收到的内容。 ([#78](https://github.com/AlonaBot/alonabot-agent/pull/78))
- 上下文自动压缩失败时，只要仍在长度限制内就继续对话；`/stop` 和 `/new` 可以中止压缩。 ([#88](https://github.com/AlonaBot/alonabot-agent/pull/88))
- 在聊天中创建的 Cron 任务默认使用 `timezone` 设置，此前总是按 UTC 执行。已有任务保留原时区，需要时请重新创建。 ([#97](https://github.com/AlonaBot/alonabot-agent/pull/97))
- 在管理页清空会话时，同时停止正在生成的回复并清除图片。 ([#107](https://github.com/AlonaBot/alonabot-agent/pull/107))
- Agent 不再把自己写成主动发送消息时的提及对象。 ([#56](https://github.com/AlonaBot/alonabot-agent/pull/56))
- 模型直接调用尚未加载的工具时，会得到加载方法的提示，不再只收到「未知工具」。 ([#116](https://github.com/AlonaBot/alonabot-agent/pull/116))
- 动图最多保留 9 个关键画面，短暂出现的文字或动作不容易漏掉。超过 256 帧的动图不再使整条消息读取失败，过长时只读取开头部分。 ([#120](https://github.com/AlonaBot/alonabot-agent/pull/120))
- 图片过大被供应商拒绝时会提示请求过大，不再误报对话过长。被拒绝的图片不会随后续消息重发，对话可以继续。 ([#124](https://github.com/AlonaBot/alonabot-agent/pull/124))
