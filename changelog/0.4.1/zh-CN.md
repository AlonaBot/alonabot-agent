# alonabot-agent 0.4.1 - 未发布

### 修复

- 自由对话成功接纳后停止后续消息传播，避免复读和其他监听器重复回复；缺少默认聊天模型时继续交给后续插件。需配套使用包含 Agent 优先于 Raw 分发修复的 Core ([#39](https://github.com/AlonaBot/alonabot-agent/pull/39), [Core #378](https://github.com/AlonaBot/AlonaBot/pull/378))。

### 变更

- 适配 Core 0.6 SDK。定时任务的新目标使用完整会话 SID，已有任务保留原触发时间。旧 Telegram 群聊和频道目标在投递前由平台确认类型，频道准入规则继续生效。若查询失败，周期任务下次触发时再查，一次性任务以原错误结束。会话历史、图片和笔记在升级后可按原存储键读取。
- 交互富消息继续使用回复配置，发送回执保留原片段序号。读取引用时只展开直接引用的消息。

- 对话路由、权限、独立消息操作和翻译改用 SDK 分类包 ([Core #384](https://github.com/AlonaBot/AlonaBot/pull/384))。
- 升级到协议 2.0 SDK，需与协议 2.0 Core 配套构建和运行 ([Core #387](https://github.com/AlonaBot/AlonaBot/pull/387))。
- AI 钩子默认对所有已安装插件生效；可在 `hook_allowed_plugins` 中填写具体插件 ID 收紧范围，或清空列表关闭 ([#47](https://github.com/AlonaBot/alonabot-agent/pull/47))。
- 启动后即向 Core 上报内置工具和 MCP 工具，首次调用前可在 WebUI 设置策略；`deny` 的工具不再提供给模型。已配置的 MCP 服务器改为启动时连接，需配套使用包含操作目录接口的 Core ([#48](https://github.com/AlonaBot/alonabot-agent/pull/48), [Core #392](https://github.com/AlonaBot/AlonaBot/pull/392))。
- 技能加载、消息格式查询和任务列表也遵循工具策略，默认允许 ([#48](https://github.com/AlonaBot/alonabot-agent/pull/48))。
