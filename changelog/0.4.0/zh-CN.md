# alonabot-agent 0.4.0 - 2026-11-30

### 新增

- 默认开启工具搜索，按关键词分页加载 Core、MCP 和管理员 shell 工具，减少每次请求携带的工具定义；可通过 `tool_search` 关闭，并支持 Profile 覆盖 ([#31](https://github.com/AlonaBot/alonabot-agent/pull/31))。
- `/ask` 和自由对话读取引用正文与图片，保留来源、视觉/转述映射和历史；部分读取失败保留问题、有效内容及具体缺失项 ([#21](https://github.com/AlonaBot/alonabot-agent/pull/21))。
- 新增 `send_message` 富消息发送与 `get_message_format` 按需格式发现，支持声明的平台扩展、合并转发和可见标签选项按钮 ([#21](https://github.com/AlonaBot/alonabot-agent/pull/21))。
- 新增本轮附件复用和管理员确认后的本地文件上传；发送策略为 allow 时仍须确认后读取文件 ([#21](https://github.com/AlonaBot/alonabot-agent/pull/21))。
- 模型调用（含图片转述）和工具执行提供可读的运行摘要，保留完成耗时、可用用量、失败原因与 Trace 关联；摘要省略请求正文、模型输出、工具参数和结果 ([#14](https://github.com/AlonaBot/alonabot-agent/pull/14))。

### 变更

- 自由对话默认开启私聊与群聊提及或回复（`["private", "mention"]`），已保存的显式触发设置保持不变 ([#33](https://github.com/AlonaBot/alonabot-agent/pull/33))。
- SDK 对齐 Core v0.5.0 发布提交 `5aa79c654fe7`，包含专用回调 Context 和配置热更新；Agent v0.4.0 需要 Core v0.5.0 及以上 ([#22](https://github.com/AlonaBot/alonabot-agent/pull/22), [#32](https://github.com/AlonaBot/alonabot-agent/pull/32), [Core #370](https://github.com/AlonaBot/AlonaBot/pull/370))。
- 交互与定时对话按正文、富消息、后续正文的顺序投递，历史保留有序文字摘要与完整发送回执 ([#21](https://github.com/AlonaBot/alonabot-agent/pull/21))。
- 富消息在平台投递前拒绝 `BeforeSend` 改链，回执保留原始 `parts` 下标，历史保留 rejected 结果及错误 ([#21](https://github.com/AlonaBot/alonabot-agent/pull/21))。
- 定时正文按目标当前出站描述分块 ([#21](https://github.com/AlonaBot/alonabot-agent/pull/21))。

### 修复

- 命中自由对话触发条件但缺少可用默认对话模型时记录 WARN，提示管理员在 WebUI 模型页设置默认对话模型；每个 Agent 实例只记录一次 ([#33](https://github.com/AlonaBot/alonabot-agent/pull/33))。
- 定时正文与富消息发送保留可信任务父调用，出站 Hook 继承原有作用域和调用祖先链 ([#21](https://github.com/AlonaBot/alonabot-agent/pull/21))。
- 本地工具与 shell 调用失败时记录正确的失败状态和工具名；文本生成服务从请求到完成沿用一致的模型标识 ([#14](https://github.com/AlonaBot/alonabot-agent/pull/14))。
