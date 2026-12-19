# Configuration

[简体中文](../zh-CN/configuration.md) · [Index](README.md)

See [schema](../../../plugin_config_schema.json) for nested templates. A dash means no explicit default.

| Field | Type | Default | Profile | Purpose |
|---|---|---|---|---|
| `proxy_url` | string | — | — | Default proxy URL |
| `providers` | template_list | — | — | Providers |
| `default_persona` | string | — | ✓ | Default persona |
| `turn_result_retention_seconds` | int | 3600 | — | Turn result retention (seconds) |
| `history_entries` | int | 20 | — | History entries |
| `mcp_servers` | list | — | — | Legacy MCP servers (migrated to mcp.json) |
| `skills_dir` | string | "" | — | Skills directory |
| `llm_service_allowed_plugins` | list | ["*"] | — | Plugins allowed to generate text |
| `embedding_model` | string | — | — | Embedding model |
| `memory_enabled` | bool | true | ✓ | Enable built-in memory |
| `chat_model` | string | — | ✓ | Chat model |
| `models` | list | — | — | Models |
| `tool_search` | bool | true | ✓ | Tool search |
| `cooldown_enabled` | bool | true | — | Enable rate limit cooldown by default |
| `fallback_chat_models` | list | [] | — | Fallback chat models |
| `image_caption_model` | string | — | ✓ | Image caption model |
| `image_caption_prompt` | text | — | — | Image caption prompt |
| `triggers` | list | ["private", "mention"] | ✓ | Free conversation triggers |
| `wake_words` | list | [] | ✓ | Wake words |
| `respond_to_bare_mention` | bool | true | ✓ | Reply to a group mention without a message |
| `show_group_name` | bool | false | ✓ | Include the group name in model input |
| `group_context` | bool | false | ✓ | Include recent group messages from the message archive |
| `member_sessions` | bool | false | ✓ | Separate group conversations by member |
| `compression_mode` | string | "summary" | ✓ | Context compression |
| `compression_model` | string | — | ✓ | Compression model |
| `compression_threshold` | int | 80 | ✓ | Compression threshold (%) |
| `compression_prompt` | text | — | ✓ | Summary preservation priorities |
| `hook_allowed_plugins` | list | ["*"] | — | Plugins whose AI hooks run |
| `datetime_prompt` | bool | true | ✓ | Include the date and time after the current input |
| `timezone` | string | "" | ✓ | IANA timezone for the date and time prompt |
