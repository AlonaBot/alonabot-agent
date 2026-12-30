English · [简体中文](README.zh-CN.md)

<p align="center">
  <img src="assets/icons/agent.svg" alt="AlonaBot Agent" width="96">
</p>

<h1 align="center">AlonaBot Agent</h1>

<p align="center">
  The official AI agent for AlonaBot, bringing model-powered conversations, memory, and tools to your chats.
</p>

<p align="center">
  <a href="https://github.com/AlonaBot/alonabot-agent/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/AlonaBot/alonabot-agent/ci.yml?branch=main&amp;label=CI" alt="CI"></a>
  <a href="https://github.com/AlonaBot/alonabot-agent/releases/latest"><img src="https://img.shields.io/github/v/release/AlonaBot/alonabot-agent" alt="Latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="License: MIT"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/AlonaBot/alonabot-agent?label=Go" alt="Go version from go.mod"></a>
</p>

## Features

- **Multiple model providers** — Connect OpenAI, Anthropic, Gemini, DeepSeek, Ollama, and OpenAI-compatible services; configure retries and fallback chat models.
- **[Model services for plugins](docs/reference/en/model-services.md)** — Use the `sdk/ai` packages to generate ordered text and media, embed inputs, transcribe or synthesize speech, rerank documents, and answer probability questions.
- **Flexible conversations** — Use `/ask`, private chats, or group mentions and replies by default, with optional wake words; optionally keep separate group conversations per member.
- **Personas and memory** — Choose a persona per configuration profile and maintain persistent chat memory and user memory.
- **Images and quoted context** — Read quoted and forwarded message chains, pass images to vision models, or configure image captioning for text-only models.
- **Tools, MCP, and skills** — Call plugin tools, connect `stdio` or `streamable-http` MCP servers, and load skills with supporting files and scripts.
- **Scheduled tasks** — Core administrators can ask the agent to schedule one-shot, interval, or cron tasks, then view and cancel them in WebUI.
- **WebUI management** — Manage personas, MCP servers, skills, and memory; discover and test models and view token usage.

## Screenshots

The WebUI Models page manages the providers and models used by Agent, with model testing and daily token usage.

![WebUI Models page showing a provider, its chat model, the test button, and token usage](docs/assets/images/en-US/models.png)

## Installation

**Bundled distributions include Agent preinstalled and enabled.** Configure a chat model to start using it.

For a separate installation, open **Plugins → Store** in WebUI and install **AlonaBot Agent**, or run this on the machine running Core:

```fish
alonabot plugin install alonabot-agent-official
```

The component ID comes from [plugin.yaml](plugin.yaml). The ID command installs the archive from the distribution's `packages/` directory. To install from GitHub Releases, use:

```fish
alonabot plugin install --source AlonaBot/alonabot-agent --yes
```

## Configuration

1. Open **Models** in WebUI and add a provider: enter its name, protocol, base URL, and API key. Leave the API key list empty for endpoints that need no authentication.
2. Add a chat model that references that provider. Set its model ID and add `image` to `input_modalities` if the model accepts images.
3. Select the model's configured name as `chat_model` in the active configuration profile.
4. Send `/ask Hello` in a chat connected to AlonaBot. Use `/new` (alias `/reset`) to clear the current conversation.

The main settings below follow [plugin_config_schema.json](plugin_config_schema.json). “Unspecified” means the schema declares no default.

| Field | Description | Default |
| --- | --- | --- |
| `providers` | Provider connections: name, protocol, base URL, and API key | Unspecified; protocol and URL depend on the template |
| `models` | Named models referencing a provider and remote model ID | Unspecified |
| `models[].type` | Model type; use `chat` for conversations | `chat` |
| `models[].max_output_tokens` | 0 selects automatic resolution, with 2048 tokens when unknown | `0` |
| `models[].context_window` | 0 selects automatic resolution; a manual window must exceed the configured output limit | `0` |
| `models[].input_modalities` | `[]` uses synced inputs; `["text"]` selects text only | `[]` |
| `models[].reasoning_levels` | Discrete thinking levels such as `medium`, `high`, `max`; `[]` uses synced values | `[]` |
| `models[].reasoning_default` | Level used until a conversation selects one; requires `reasoning_levels` and must be listed in them | Unspecified |
| `chat_model` | Configured name of the chat model to use | Unspecified |
| `default_persona` | Persona selected for the configuration profile | Unspecified |
| `history_entries` | History entry limit in truncate mode or when capacity is unknown | `20` |
| `compression_mode` | Context mode: `truncate` or `summary` | `summary` |
| `compression_model` | Compression model; empty uses the actual current chat model | Unspecified |
| `compression_threshold` | Trigger percentage of input budget, 51–99 | `80` |
| `compression_prompt` | Custom context compression prompt (replaces the built-in summary prompt when set; leave empty to use the built-in prompt) | Unspecified |
| `triggers` | Free conversation triggers: `mention`, `wake_word`, `private` | `["private", "mention"]` |
| `wake_words` | Words that trigger a conversation | `[]` |
| `member_sessions` | Keep separate group conversations per member | `false` |
| `providers[].<template>.max_attempts` | Attempts per chat model across all keys, including the first request; at least 1 | `3` |
| `cooldown_enabled` | Skip rate-limited keys until the reported recovery time | `true` |
| `fallback_chat_models` | Chat models to try in order after retryable failures | `[]` |
| `image_caption_model` | Image-capable chat model for captioning images for text-only models; leave empty to keep placeholders | Unspecified |
| `image_caption_prompt` | Prompt for image captioning | Describe visible content and readable text only |
| `mcp_servers` | MCP connections: command, args, and secret env for `stdio`; URL and secret headers for `streamable-http` | Unspecified; transport defaults to `stdio` |
| `conversation_service_enabled` | Allow users to chat directly with the Agent | `true` |

Provider protocols: `openai`, `openai-compatible`, `anthropic-messages`, `openai-responses`, `gemini-generate-content`, and `ollama-chat`.

The Agent is enabled by default. Administrators can use `/agent off` and `/agent on` or the **Enable Agent** switch in **Profiles → AI** for all chats using the current profile. Turning it off stops `/ask`, automatic replies, button follow-ups, and scheduled turns for those chats.

Administrators can use `/provider`, `/persona`, and `/profile` to select a chat model, persona, or configuration profile. Users can use `/think`, `/think <level>`, and `/think reset` to show, select, or reset the thinking level of the current chat model in their conversation. Free conversation defaults to private chats and group mentions or replies; `mention` covers both group triggers. Explicitly saved `triggers` values, including `[]` to stop automatic replies while keeping `/ask` available, are preserved.

The `agent/shell` tool lets administrators run commands on the Core host in Agent's data directory and receive complete stdout, stderr, and the exit code. Its policy can be set to `allow`, `confirm`, or `deny` in WebUI tool settings.

See the [usage guide](docs/README.md) for quoted messages, media, tool permissions, MCP, and skills.

## Development

[Install the AlonaBot CLI](CONTRIBUTING.md#development), then from the repository root run `alonabot run . --console` and type `/new` in the terminal. To chat with a model, [configure a Provider and run `/ask`](docs/guide/en/quickstart.md).

- [Development and checks](CONTRIBUTING.md#development)
- [Contribution guide](CONTRIBUTING.md)
- [Packaging and releases](CONTRIBUTING.md#packaging-and-releases)
- [AlonaBot documentation](https://alonabot.github.io/)
- [AlonaBot Core repository](https://github.com/AlonaBot/AlonaBot)

License: [MIT](LICENSE).
