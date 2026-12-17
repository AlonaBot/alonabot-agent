# Providers and fallback

[简体中文](../zh-CN/providers.md) · [Index](README.md)

After installation, add a provider in the WebUI model settings with a name, protocol, base URL, and API key. Add a chat model referencing that provider and select it as `chat_model`. Provider protocols are `openai`, `openai-compatible`, `anthropic-messages`, `openai-responses`, `gemini-generate-content`, and `ollama-chat`. [plugin_config_schema.json](../../../plugin_config_schema.json) defines the configuration.

Add keys to each provider's `api_keys` in priority order, for example `[{"key":"primary"},{"key":"backup"}]`. All providers except Ollama require at least one nonempty key. The default `key_order` is `ordered`, starting with the first available key. With `round_robin`, requests to the same provider rotate their starting key. Retryable failures advance to the next key. Each chat model shares its provider's `max_attempts` across all keys (default 3, minimum 1, including the first call). With two available keys and three attempts, ordered mode tries 1, 2, 1.

Global `cooldown_enabled` defaults to true. Each provider's `cooldown` can `inherit` this setting (default) or override it with `enabled` or `disabled`. When enabled, an HTTP 429 with a recovery time suspends that provider, key and model combination until then. Without a recovery time, key switching only affects the current request. Rotation and cooldown state reset on restart.

When all keys are cooling down or retryable failures exhaust the budget, Agent tries `fallback_chat_models` in order, using each model's own budget and context window. It skips models whose `input_modalities` do not cover the request's media. Delivery of text or a tool call stops automatic replay. For `llm.Generate`, `agent.Run` and their streaming variants, leaving `Model` empty enables fallback. An explicit `Model` requires `Fallback: true` to enable it.
