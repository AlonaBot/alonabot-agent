# First conversation

[简体中文](../zh-CN/quickstart.md) · [Index](README.md)

Use the Go version in [go.mod](../../../go.mod) at the repository root.

```fish
go run ./cmd/alonabot-agent
```

Type `/new` to see `Conversation cleared.` in the terminal. Press Ctrl-C to stop. Core stores local state in `data/` under the working directory. To use `/ask hello`, create `data/plugins/alonabot-agent-official/config.json` before startup. Use [the Agent schema](../../../plugin_config_schema.json) to configure a Provider in `providers`, add a chat model in `models`, and set its name as `chat_model`.

After installation, add a provider in the WebUI model settings with a name, protocol, base URL, and API key (if the endpoint requires one). Add a chat model referencing that provider and select it as `chat_model`. Provider protocols are `openai`, `openai-compatible`, `anthropic-messages`, `openai-responses`, `gemini-generate-content`, and `ollama-chat`. [plugin_config_schema.json](../../../plugin_config_schema.json) defines the configuration.

Restart and send /ask hello to verify model access.
