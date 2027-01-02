# Configuration

[简体中文](../zh-CN/configuration.md) · [Index](README.md)

See [schema](../../../plugin_config_schema.json) for nested templates. A dash means no explicit default.

Use **Profiles → AI** for conversations and message handling and **Models** for providers and models. Core command permissions govern `/usage` and `/busy`.

`conversation_service_enabled` controls direct chat only. When disabled, the Agent skips free chat and follow-ups and replies to `/ask` and choice buttons with a disabled notice. Plugins can still call model services. The Agent rejects user input through `/queue text`, `/steer` and `/interrupt` even when a plugin started the task. Users can still check the queue with `/queue`, view the task with `/status` or stop it with `/stop`.

Migration stops if `llm_service_allowed_plugins` or `hook_allowed_plugins` lacks `"*"`, including empty lists. Review model access, hooks and context reads for installed plugins before deleting a restricted list to allow access.

The standard form hides `turn_result_retention_seconds`, the legacy migration field `mcp_servers`, the `skills` map managed by the Skills panel, and the memory settings `memory_enabled` and `memory_profile_scope`.

| Field | Type | Default | Profile | Purpose |
|---|---|---|---|---|
| `proxy_url` | string | — | — | Default proxy URL |
| `providers` | template_list | — | — | Providers |
| `default_persona` | string | — | ✓ | Default persona. A missing persona logs a warning and startup continues with the default system prompt. Deletion leaves references in place |
| `turn_result_retention_seconds` | int | 3600 | — | Turn result retention (seconds) |
| `history_entries` | int | 20 | ✓ | History entries |
| `mcp_servers` | list | — | — | Legacy MCP servers (migrated to mcp.json) |
| `skills` | dict | `{}` | ✓ | Map from skill name to whether it is on. Skills not listed are on. Set it in **Profiles → AI → Skills**; see [Skill format](skills.md) |
| `conversation_service_enabled` | bool | true | ✓ | Allow users to chat directly with the Agent |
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
| `audio_transcription_model` | string | — | ✓ | Transcription model for audio the selected chat model cannot read |
| `image_caption_prompt` | text | Describe visible content and readable text only, without speculation | ✓ | Image caption prompt |
| `merge_messages` | bool | false | ✓ | Merge consecutive messages. Enable for personal and productivity use |
| `merge_quiet_seconds` | float | 2 | ✓ | Quiet seconds. Personal: 1.5; productivity: 2 |
| `merge_max_seconds` | float | 10 | ✓ | Maximum seconds from first message. Use 10 for both |
| `follow_up_seconds` | float | 15 | ✓ | Group initiator window in seconds; 0 disables it. Private chats use triggers; productivity: 30. Requires unmentioned events |
| `busy_policy` | string | auto | ✓ | Personal: `auto` adapts to the phase. Productivity: `steer` redirects at the next output or tool boundary. `queue` starts a separate turn. `interrupt` restarts pending requests and otherwise queues |
| `triggers` | list | ["private", "mention"] | ✓ | Free conversation triggers |
| `wake_words` | list | [] | ✓ | Wake words |
| `respond_to_bare_mention` | bool | true | ✓ | Reply to a group mention without a message |
| `show_group_name` | bool | false | ✓ | Include the group name in model input |
| `member_sessions` | bool | false | ✓ | Separate group conversations by member |
| `compression_mode` | string | "summary" | ✓ | Context compression |
| `compression_model` | string | — | ✓ | Compression model |
| `compression_threshold` | int | 80 | ✓ | Compression threshold (%) |
| `compression_prompt` | text | — | ✓ | Context compression prompt (replaces built-in prompt when set) |
| `datetime_prompt` | bool | true | ✓ | Include the date and time after the current input |
| `timezone` | string | "" | ✓ | Time zone for date prompts, usage queries and scheduled tasks |

## Embedding dimensions and speech voices

Choose a model type supported by the [provider protocol](providers.md), then set the corresponding field.

| Field in `models[]` | Model type | Setting |
| --- | --- | --- |
| `dimensions` | `embedding` | A nonnegative integer. The default `0` omits the parameter and uses the model default. After a change, plugins using the model must rebuild their stored vectors. |
| `voice` | `text_to_speech` | Voice name. Leave blank to use `alloy` for OpenAI protocols or `Kore` for Gemini. |

## Offer several model types in one field

Set `options_from.source` on a string field to `@agent/ai.providers` to select a provider by its configured name, even before adding a model. `@agent/ai.models` displays `provider/name` and stores the configured model name.

Plugins can list comma-separated types in `options_from.filter.type` for `@agent/ai.models`. For example, use this field to let users pick either a chat model or a decision model.

```json
{"type":"string","options_from":{"source":"@agent/ai.models","filter":{"type":"chat,decision"}}}
```

For one type, use a value such as `"embedding"`. With multiple types or no filter, each description includes the model type in the query language. The field still stores the configured model name.
