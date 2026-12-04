# alonabot-agent 0.4.1 - 未发布

### 修复

- 自由对话成功接纳后停止后续消息传播，避免复读和其他监听器重复回复；缺少默认聊天模型时继续交给后续插件。需配套使用包含 Agent 优先于 Raw 分发修复的 Core ([#39](https://github.com/AlonaBot/alonabot-agent/pull/39), [Core #378](https://github.com/AlonaBot/AlonaBot/pull/378))。

### 变更

- 对话路由、权限、独立消息操作和翻译改用 SDK 分类包，源码依赖固定到 Core 提交 `eb43c618edc2` ([Core #384](https://github.com/AlonaBot/AlonaBot/pull/384))。
