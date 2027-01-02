# 配置字段

[English](../en/configuration.md) · [目录](README.md)

嵌套模板见 [Schema](../../../plugin_config_schema.json)。横线表示未声明默认值。

在 WebUI 的「配置文件 → AI」调整对话与消息处理，在「模型」管理提供商和模型。Core 命令权限控制 `/usage` 和 `/busy` 的访问。

`conversation_service_enabled` 只控制用户聊天。关闭后，Agent 跳过自由消息和追补，对 `/ask` 和续聊按钮回复停用提示。插件仍可调用模型服务。即使任务由插件发起，用户也无法通过 `/queue 内容`、`/steer` 或 `/interrupt` 追加输入，仍可用 `/queue` 和 `/status` 查询任务，或用 `/stop` 停止任务。

升级时，若 `llm_service_allowed_plugins` 或 `hook_allowed_plugins` 缺少 `"*"`（包括空列表），Agent 会停止迁移。请先核对已安装插件的模型、钩子和会话读取权限，确认接受开放范围后再删除对应旧键。

普通表单隐藏 `turn_result_retention_seconds`、旧版迁移字段 `mcp_servers`、由技能面板管理的 `skills` 和记忆设置 `memory_enabled`、`memory_profile_scope`。

| 字段 | 类型 | 默认值 | Profile 覆盖 | 用途 |
|---|---|---|---|---|
| `proxy_url` | string | — | — | 默认代理地址 |
| `providers` | template_list | — | — | Provider |
| `default_persona` | string | — | ✓ | 默认人格。找不到时记录警告并使用默认系统提示词，启动照常继续。删除人格保留配置引用 |
| `turn_result_retention_seconds` | int | 3600 | — | 轮次结果保留时间（秒） |
| `history_entries` | int | 20 | ✓ | 历史条数 |
| `mcp_servers` | list | — | — | 旧版 MCP 服务器（迁移至 mcp.json） |
| `skills` | dict | `{}` | ✓ | 技能名到是否启用的映射，未列出的技能启用。在 WebUI「配置文件 → AI → 技能」中设置，参见[技能格式](skills.md) |
| `conversation_service_enabled` | bool | true | ✓ | 允许用户直接与 Agent 对话 |
| `embedding_model` | string | — | — | 嵌入模型 |
| `memory_enabled` | bool | false | ✓ | 启用内置记忆 |
| `memory_profile_scope` | string | `global` | — | 管理员设置用户记忆范围。`global` 全局共享，`per_chat` 按聊天隔开。本人私聊始终带入全部用户记忆。 |
| `chat_model` | string | — | ✓ | 对话模型 |
| `models` | list | — | — | 模型 |
| `tool_call_limit` | int | 0 | ✓ | 每轮工具调用上限。0 表示不限，追补共用。 |
| `command_timeout_seconds` | int | 180 | ✓ | 命令超时（秒）。适用于 Shell 和技能脚本，0 表示不限。 |
| `tool_search` | bool | true | ✓ | 工具搜索 |
| `cooldown_enabled` | bool | true | — | 默认启用限流冷却 |
| `fallback_chat_models` | list | [] | — | 回退对话模型 |
| `image_caption_model` | string | — | ✓ | 图像转述模型 |
| `audio_transcription_model` | string | — | ✓ | 为无法直接读取音频的模型转写插件输入 |
| `image_caption_prompt` | text | 仅描述可见内容和可读文字，避免猜测 | ✓ | 图像转述提示词 |
| `merge_messages` | bool | false | ✓ | 合并连续消息。个人助手和生产力建议开启 |
| `merge_quiet_seconds` | float | 2 | ✓ | 安静等待秒数。个人助手 1.5，生产力 2 |
| `merge_max_seconds` | float | 10 | ✓ | 从首条起最长等待秒数，两种场景均建议 10 |
| `follow_up_seconds` | float | 15 | ✓ | 群聊发起人免点名秒数，0 关闭。私聊沿用触发规则，生产力建议 30。平台须上报未点名事件 |
| `busy_policy` | string | auto | ✓ | 个人助手建议 `auto` 自动按阶段处理；生产力建议 `steer` 在下个输出或工具边界转向；`queue` 另开一轮；`interrupt` 仅等待模型时重发，否则排队 |
| `triggers` | list | ["private", "mention"] | ✓ | 自由对话触发方式 |
| `wake_words` | list | [] | ✓ | 唤醒词 |
| `respond_to_bare_mention` | bool | true | ✓ | 响应群聊中的纯提及 |
| `show_group_name` | bool | false | ✓ | 在模型输入中包含群名 |
| `member_sessions` | bool | false | ✓ | 群成员独立会话 |
| `compression_mode` | string | "summary" | ✓ | 上下文压缩 |
| `compression_model` | string | — | ✓ | 压缩模型 |
| `compression_threshold` | int | 80 | ✓ | 压缩触发比例（%） |
| `compression_prompt` | text | — | ✓ | 压缩上下文提示词（非空替换内置提示词，留空使用内置提示词） |
| `datetime_prompt` | bool | true | ✓ | 在本轮输入后附加日期与时间 |
| `timezone` | string | "" | ✓ | 日期提示、用量查询和定时任务使用的时区 |

## 向量维度与合成声音

先按[供应商协议](providers.md)选择模型类型，再填写对应字段。

| `models[]` 字段 | 适用类型 | 设置 |
| --- | --- | --- |
| `dimensions` | `embedding` | 非负整数。默认 `0` 省略维度参数，使用模型默认值。修改后，使用该模型的插件需要重建已存的向量。 |
| `voice` | `text_to_speech` | 声音名称。留空时 OpenAI 系列协议使用 `alloy`，Gemini 使用 `Kore`。 |

## 在一个字段中选择多种模型

要独立选择供应商，将字符串字段的 `options_from.source` 设为 `@agent/ai.providers`。它返回供应商配置名称，包括尚未绑定模型的供应商。`@agent/ai.models` 显示 `供应商名称/模型名称`，保存模型配置名称。

插件可以在 `@agent/ai.models` 的 `options_from.filter.type` 中用英文逗号分隔类型。例如，让用户在对话与决策模型中任选一个时，字段配置可写成下面这样。

```json
{"type":"string","options_from":{"source":"@agent/ai.models","filter":{"type":"chat,decision"}}}
```

单一类型可直接写 `"embedding"`。指定多种类型或省略筛选时，选项说明会按查询语言显示模型类型。保存的值仍是模型配置名。
