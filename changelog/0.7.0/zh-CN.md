# 0.7.0 - 2026-12-29

## 变更

- 可以按配置文件调整图片转述提示词和历史条数。关闭 `conversation_service_enabled` 后，用户聊天暂停，插件仍可调用模型服务。 ([#141](https://github.com/AlonaBot/alonabot-agent/pull/141), [#142](https://github.com/AlonaBot/alonabot-agent/pull/142))
- `/agent on` 和 `/agent off` 控制整个配置文件，保留原来的消息触发偏好。同一配置文件下的会话会一起受影响。 ([#136](https://github.com/AlonaBot/alonabot-agent/pull/136))
- 移除了模型服务和钩子的插件白名单。若 `llm_service_allowed_plugins` 或 `hook_allowed_plugins` 不含 `"*"`，包括空列表，升级会暂停。请先核实已安装插件的访问范围，接受新权限后再删除对应旧键。 ([#142](https://github.com/AlonaBot/alonabot-agent/pull/142))
- 自定义压缩提示词会替换内置提示词。若之前只写了补充要求，请改为完整的压缩指令。 ([#132](https://github.com/AlonaBot/alonabot-agent/pull/132))
- Agent 可以在回复过程中结束发送、撤回或原地编辑消息。命令回复和错误提示使用 Markdown，`/new` 会给出使用提示。 ([#138](https://github.com/AlonaBot/alonabot-agent/pull/138), [#133](https://github.com/AlonaBot/alonabot-agent/pull/133))
- 对话提示会引导模型先核实信息并加载按需工具。实时资料放在请求末尾，减少对历史前缀的改动。 ([#137](https://github.com/AlonaBot/alonabot-agent/pull/137), [#144](https://github.com/AlonaBot/alonabot-agent/pull/144))

## 修复

- 通过 stdio 启动的 MCP 服务器可以使用基本环境变量。 ([#130](https://github.com/AlonaBot/alonabot-agent/pull/130))
