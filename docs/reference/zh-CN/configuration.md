# 配置字段

[English](../en/configuration.md) · [目录](README.md)

嵌套模板见 [Schema](../../../plugin_config_schema.json)。横线表示未声明默认值。

| 字段 | 类型 | 默认值 | Profile 覆盖 | 用途 |
|---|---|---|---|---|
| `proxy_url` | string | — | — | 默认代理地址 |
| `providers` | template_list | — | — | Provider |
| `default_persona` | string | — | ✓ | 默认人格 |
| `turn_result_retention_seconds` | int | 3600 | — | 轮次结果保留时间（秒） |
| `history_entries` | int | 20 | — | 历史条数 |
| `mcp_servers` | list | — | — | 旧版 MCP 服务器（迁移至 mcp.json） |
| `skills_dir` | string | "" | — | 外部技能目录 |
| `llm_service_allowed_plugins` | list | ["*"] | — | 允许生成文本的插件 |
| `embedding_model` | string | — | — | 嵌入模型 |
| `memory_enabled` | bool | true | ✓ | 启用内置记忆 |
| `chat_model` | string | — | ✓ | 对话模型 |
| `models` | list | — | — | 模型 |
| `tool_search` | bool | true | ✓ | 工具搜索 |
| `cooldown_enabled` | bool | true | — | 默认启用限流冷却 |
| `fallback_chat_models` | list | [] | — | 回退对话模型 |
| `image_caption_model` | string | — | ✓ | 图像转述模型 |
| `image_caption_prompt` | text | — | — | 图像转述提示词 |
| `triggers` | list | ["private", "mention"] | ✓ | 自由对话触发方式 |
| `wake_words` | list | [] | ✓ | 唤醒词 |
| `respond_to_bare_mention` | bool | true | ✓ | 响应群聊中的纯提及 |
| `show_group_name` | bool | false | ✓ | 在模型输入中包含群名 |
| `group_context` | bool | false | ✓ | 从消息归档中读取近期群聊前文 |
| `member_sessions` | bool | false | ✓ | 群成员独立会话 |
| `compression_mode` | string | "summary" | ✓ | 上下文压缩 |
| `compression_model` | string | — | ✓ | 压缩模型 |
| `compression_threshold` | int | 80 | ✓ | 压缩触发比例（%） |
| `compression_prompt` | text | — | ✓ | 摘要保留重点 |
| `hook_allowed_plugins` | list | ["*"] | — | 执行 AI 钩子的插件 |
| `datetime_prompt` | bool | true | ✓ | 在本轮输入后附加日期与时间 |
| `timezone` | string | "" | ✓ | 时区 |
