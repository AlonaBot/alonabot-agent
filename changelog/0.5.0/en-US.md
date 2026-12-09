# alonabot-agent 0.5.0 - 2026-12-09

### Added

- AI hooks: the Agent dispatches plugin hooks in conversation turns, scheduled Agent tasks and model service calls, so plugins can read or adjust the persona, input, model, tools and injected sections before and after a run and around each model request. The system prompt consists of the original persona and attributed sections (`skills`, `memory`, `profile`, plugin injections, `datetime`). New `datetime_prompt` and `timezone` settings can be overridden per Profile ([#41](https://github.com/AlonaBot/alonabot-agent/pull/41), [#47](https://github.com/AlonaBot/alonabot-agent/pull/47)).
- Long conversations can be compressed by model capacity: once a model sets `context_window`, reaching `compression_threshold` either trims whole turns (`truncate`) or writes a rolling summary (`summary`, the default). Original records are kept. `/compact [focus]` compresses manually, and Profiles can set the compression mode, model, threshold and retained focus ([#37](https://github.com/AlonaBot/alonabot-agent/pull/37)).
- Plugins can use the `@agent/llm.embed` embedding and `@agent/llm.generate.stream` streaming services, which share `llm_service_allowed_plugins` admission with `llm.generate`; all three allow reentry from hook call chains. Adds a global `embedding_model`; `memory_enabled` can turn off built-in memory per Profile while keeping existing data ([#38](https://github.com/AlonaBot/alonabot-agent/pull/38)).
- MCP servers are stored in `mcp.json` in the data directory (compatible with the `mcpServers` layout), and the admin page can add, edit, enable, disable and delete them or edit the raw JSON. The first start migrates old configuration and database records and keeps the old data. `mcp.json` stores secrets in plain text; do not commit or share it ([#40](https://github.com/AlonaBot/alonabot-agent/pull/40)).
- The admin page can create, edit and delete external skills, and manage personas (renaming or deleting rewrites references in every Profile) and scheduled tasks ([#40](https://github.com/AlonaBot/alonabot-agent/pull/40)).
- The Agent can run without Core: after `go run ./cmd/alonabot-agent`, chat directly in the terminal. Go programs can also embed it with `embedded.New().Plugin(agent.New())`. See [Run in a terminal](../../docs/development.md#run-in-a-terminal) ([#50](https://github.com/AlonaBot/alonabot-agent/pull/50)).
- When built with Core 0.6.0, Agent logs are attributed to the matching call and can be viewed per call in management clients ([#51](https://github.com/AlonaBot/alonabot-agent/pull/51), [Core #431](https://github.com/AlonaBot/AlonaBot/pull/431)).

### Changed

- **Requires Core v0.6.0**: this version uses component protocol 2.0 and must be upgraded together with Core ([#49](https://github.com/AlonaBot/alonabot-agent/pull/49)).
- New scheduled task targets use the full session SID, and existing tasks keep their trigger times. Old Telegram group and channel targets have their type confirmed by the platform before delivery; if that lookup fails, recurring tasks retry at the next trigger and one-time tasks end with the original error. Conversation history, images and notes stay readable under their original storage keys ([#49](https://github.com/AlonaBot/alonabot-agent/pull/49)).
- AI hooks apply to all installed plugins by default; list plugin IDs in `hook_allowed_plugins` to narrow the scope, or clear the list to turn hooks off ([#47](https://github.com/AlonaBot/alonabot-agent/pull/47)).
- Built-in and MCP tools are reported to Core at startup, so policies can be set in WebUI before the first call, and `deny`ed tools are no longer offered to the model; configured MCP servers now connect at startup. Skill loading, message format queries and task listing also follow tool policies and are allowed by default ([#48](https://github.com/AlonaBot/alonabot-agent/pull/48)).
- Failed model requests get replies by failure category: regular users see a hint and next step without model names or raw errors, while Core administrators also see a redacted diagnosis in private chats. Without a configured model, an explicit `/ask` gives setup guidance by role ([#35](https://github.com/AlonaBot/alonabot-agent/pull/35)).
- Interactive rich messages keep using the reply configuration, and reading a quote expands only the directly quoted message ([#49](https://github.com/AlonaBot/alonabot-agent/pull/49)).

### Fixed

- An accepted free conversation stops further message propagation, preventing duplicate replies from repeaters and other listeners; without a default chat model, later plugins continue ([#39](https://github.com/AlonaBot/alonabot-agent/pull/39), [Core #378](https://github.com/AlonaBot/AlonaBot/pull/378)).
- Conversation failures that were already logged and replied to are no longer logged again by Core ([#44](https://github.com/AlonaBot/alonabot-agent/pull/44)).
