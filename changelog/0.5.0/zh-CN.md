# alonabot-agent 0.5.0 - 2026-12-09

### 新增

- 支持 AI 钩子：Agent 在对话轮次、定时 Agent 任务和模型服务调用中调度插件的钩子，插件可在运行前后、每次模型请求前后读取或调整人格、输入、模型、工具与注入段落。系统提示词由人格原文与有归属的段落组成（`skills`、`memory`、`profile`、插件注入、`datetime`）。新增 `datetime_prompt` 和 `timezone` 设置，可按 Profile 覆盖 ([#41](https://github.com/AlonaBot/alonabot-agent/pull/41), [#47](https://github.com/AlonaBot/alonabot-agent/pull/47))。
- 长对话可按模型容量压缩上下文：模型填写 `context_window` 后，达到 `compression_threshold` 时按完整轮次裁剪（`truncate`）或生成滚动摘要（`summary`，缺省）。原始记录全部保留；新增 `/compact [重点]` 手动压缩，Profile 可设置压缩方式、模型、阈值与保留重点 ([#37](https://github.com/AlonaBot/alonabot-agent/pull/37))。
- 为插件提供 `@agent/llm.embed` 向量化和 `@agent/llm.generate.stream` 流式生成服务，与 `llm.generate` 共用 `llm_service_allowed_plugins` 准入，三者都允许在钩子调用链中重入。新增全局 `embedding_model`；`memory_enabled` 可按 Profile 关闭内置记忆，关闭时保留已有数据 ([#38](https://github.com/AlonaBot/alonabot-agent/pull/38))。
- MCP 服务器改存数据目录下的 `mcp.json`（兼容 `mcpServers` 结构），管理页可新增、编辑、启停、删除和编辑原始 JSON；首次启动时从旧配置和数据库迁移，旧数据保留。`mcp.json` 以明文保存密钥，请勿提交或分享 ([#40](https://github.com/AlonaBot/alonabot-agent/pull/40))。
- 管理页可创建、编辑和删除外部技能，管理人格（重命名或删除时同步改写各配置文件中的引用）和定时任务 ([#40](https://github.com/AlonaBot/alonabot-agent/pull/40))。
- 可以脱离 Core 直接运行：`go run ./cmd/alonabot-agent` 后在终端直接对话；Go 程序也可以用 `embedded.New().Plugin(agent.New())` 嵌入。见[在终端运行](../../docs/development.zh-CN.md#在终端运行) ([#50](https://github.com/AlonaBot/alonabot-agent/pull/50))。
- 用 Core 0.6.0 构建后，Agent 的日志自动归到对应的调用，可在管理端按调用查看 ([#51](https://github.com/AlonaBot/alonabot-agent/pull/51), [Core #431](https://github.com/AlonaBot/AlonaBot/pull/431))。

### 变更

- **需要 Core v0.6.0**：本版本使用组件协议 2.0，须与 Core 一起升级 ([#49](https://github.com/AlonaBot/alonabot-agent/pull/49))。
- 定时任务的新目标使用完整会话 SID，已有任务保留原触发时间；旧 Telegram 群聊和频道目标在投递前由平台确认类型，查询失败时周期任务下次再试、一次性任务以原错误结束。会话历史、图片和笔记升级后仍按原存储键读取 ([#49](https://github.com/AlonaBot/alonabot-agent/pull/49))。
- AI 钩子默认对所有已安装插件生效；可在 `hook_allowed_plugins` 中填写插件 ID 收紧范围，或清空列表关闭 ([#47](https://github.com/AlonaBot/alonabot-agent/pull/47))。
- 启动后即向 Core 上报内置工具和 MCP 工具，首次调用前就能在 WebUI 设置策略，`deny` 的工具不再提供给模型；已配置的 MCP 服务器改为启动时连接。技能加载、消息格式查询和任务列表也遵循工具策略，默认允许 ([#48](https://github.com/AlonaBot/alonabot-agent/pull/48))。
- 模型请求失败时按原因分类回复：普通用户看到不含模型名和原始报错的提示与下一步建议，Core 管理员在私聊中额外看到脱敏诊断。未配置模型时，显式 `/ask` 按身份给出配置引导 ([#35](https://github.com/AlonaBot/alonabot-agent/pull/35))。
- 交互富消息继续使用回复配置，读取引用时只展开直接引用的消息 ([#49](https://github.com/AlonaBot/alonabot-agent/pull/49))。

### 修复

- 自由对话接纳后停止后续消息传播，避免复读和其他监听器重复回复；缺少默认聊天模型时继续交给后续插件 ([#39](https://github.com/AlonaBot/alonabot-agent/pull/39), [Core #378](https://github.com/AlonaBot/AlonaBot/pull/378))。
- 已记录并回复用户的对话失败不再由 Core 重复记录 ([#44](https://github.com/AlonaBot/alonabot-agent/pull/44))。
