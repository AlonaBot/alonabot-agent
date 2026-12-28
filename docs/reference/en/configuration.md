# Configuration

[简体中文](../zh-CN/configuration.md) · [Index](README.md)

See [schema](../../../plugin_config_schema.json) for nested templates. A dash means no explicit default.

In the WebUI, use **Profiles → AI** for conversations and message handling, **Models** for providers, models and service settings, and **Permissions → Agent access** for plugin grants and per-profile restrictions on `/usage` and `/busy`.

The standard form hides `turn_result_retention_seconds`, the legacy migration field `mcp_servers`, the `skills` map managed by the Skills panel, and the memory settings `memory_enabled` and `memory_profile_scope`.

| Field | Type | Default | Profile | Purpose |
|---|---|---|---|---|
| `proxy_url` | string | — | — | Default proxy URL |
| `providers` | template_list | — | — | Providers |
| `default_persona` | string | — | ✓ | Default persona. A missing persona logs a warning and startup continues with the default system prompt. Deletion leaves references in place |
| `turn_result_retention_seconds` | int | 3600 | — | Turn result retention (seconds) |
| `history_entries` | int | 20 | — | History entries |
| `mcp_servers` | list | — | — | Legacy MCP servers (migrated to mcp.json) |
| `skills` | dict | `{}` | ✓ | Map from skill name to whether it is on. Skills not listed are on. Set it in **Profiles → AI → Skills**; see [Skill format](skills.md) |
| `llm_service_allowed_plugins` | list | ["*"] | — | Plugins allowed to call model services or submit conversation input through turn.Run, FollowUp and Steer |
| `embedding_model` | string | — | — | Embedding model |
| `memory_enabled` | bool | false | ✓ | Enable built-in memory |
| `memory_profile_scope` | string | `global` | — | Administrator setting for user memory. `global` shares entries across chats. `per_chat` limits groups to their own entries. The speaker’s private chat includes all entries. |
| `chat_model` | string | — | ✓ | Chat model |
| `models` | list | — | — | Models |
| `tool_call_limit` | int | 0 | ✓ | Tool calls per turn. 0 for unlimited. Follow-ups share the limit. |
| `command_timeout_seconds` | int | 180 | ✓ | Command timeout (seconds). Shell and skill scripts. 0 for unlimited. |
| `tool_search` | bool | true | ✓ | Tool search |
| `cooldown_enabled` | bool | true | — | Enable rate limit cooldown by default |
| `fallback_chat_models` | list | [] | — | Fallback chat models |
| `image_caption_model` | string | — | ✓ | Image caption model |
| `image_caption_prompt` | text | Describe visible content and readable text only, without speculation | — | Image caption prompt |
| `merge_messages` | bool | false | ✓ | Merge consecutive messages. Enable for personal and productivity use |
| `merge_quiet_seconds` | float | 2 | ✓ | Quiet seconds. Personal: 1.5; productivity: 2 |
| `merge_max_seconds` | float | 10 | ✓ | Maximum seconds from first message. Use 10 for both |
| `follow_up_seconds` | float | 15 | ✓ | Group initiator window in seconds; 0 disables it. Private chats use triggers; productivity: 30. Requires unmentioned events |
| `busy_policy` | string | auto | ✓ | Personal: `auto` adapts to the phase. Productivity: `steer` redirects at the next output or tool boundary. `queue` starts a separate turn. `interrupt` restarts pending requests and otherwise queues |
| `usage_enabled` | bool | false | ✓ | Allow users to query their own model usage on this instance with `/usage` |
| `advanced_controls` | bool | false | ✓ | Allow non-admins to use `/busy` |
| `triggers` | list | ["private", "mention"] | ✓ | Free conversation triggers |
| `wake_words` | list | [] | ✓ | Wake words |
| `respond_to_bare_mention` | bool | true | ✓ | Reply to a group mention without a message |
| `show_group_name` | bool | false | ✓ | Include the group name in model input |
| `member_sessions` | bool | false | ✓ | Separate group conversations by member |
| `compression_mode` | string | "summary" | ✓ | Context compression |
| `compression_model` | string | — | ✓ | Compression model |
| `compression_threshold` | int | 80 | ✓ | Compression threshold (%) |
| `compression_prompt` | text | — | ✓ | Context compression prompt (replaces built-in prompt when set) |
| `hook_allowed_plugins` | list | ["*"] | — | Plugins whose AI hooks run |
| `datetime_prompt` | bool | true | ✓ | Include the date and time after the current input |
| `timezone` | string | "" | ✓ | Time zone for date prompts, usage queries and scheduled tasks |

## Embedding dimensions and speech voices

Choose a model type supported by the [provider protocol](providers.md), then set the corresponding field.

| Field in `models[]` | Model type | Setting |
| --- | --- | --- |
| `dimensions` | `embedding` | A nonnegative integer. The default `0` omits the parameter and uses the model default. After a change, plugins using the model must rebuild their stored vectors. |
| `voice` | `text_to_speech` | Voice name. Leave blank to use `alloy` for OpenAI protocols or `Kore` for Gemini. |

## Offer several model types in one field

Plugins can list comma-separated types in `options_from.filter.type` for `@agent/ai.models`. For example, use this field to let users pick either a chat model or a decision model.

```json
{"type":"string","options_from":{"source":"@agent/ai.models","filter":{"type":"chat,decision"}}}
```

For one type, use a value such as `"embedding"`. With multiple types or no filter, each description includes the model type in the query language. The field still stores the configured model name.
