# alonabot-agent 0.4.0 - 2026-11-30

### Added

- Tool search is enabled by default and loads Core, MCP, and administrator shell tools in keyword search pages, reducing tool definitions sent with each request. Disable it with `tool_search`, with per-Profile overrides supported ([#31](https://github.com/AlonaBot/alonabot-agent/pull/31)).
- `/ask` and free conversation read quoted text and images with source mapping, vision/caption input, and history; partial reads preserve the question, valid content, and specific missing-content details ([#21](https://github.com/AlonaBot/alonabot-agent/pull/21)).
- Rich messaging through `send_message` and on-demand format discovery through `get_message_format`, including declared platform extensions, forwarded nodes, and visible choice buttons ([#21](https://github.com/AlonaBot/alonabot-agent/pull/21)).
- Attachment reuse and administrator-confirmed local file uploads. Local file reads always require confirmation, including under an allow sending policy ([#21](https://github.com/AlonaBot/alonabot-agent/pull/21)).
- Model requests, including image captions, and tool calls provide readable runtime summaries with completion time, available usage, failure reasons, and Trace correlation. Request bodies, model output, tool arguments and results remain outside these summaries ([#14](https://github.com/AlonaBot/alonabot-agent/pull/14)).

### Changed

- Free conversation defaults to private chats and group mentions or replies (`["private", "mention"]`); explicitly saved trigger settings are preserved ([#33](https://github.com/AlonaBot/alonabot-agent/pull/33)).
- The SDK is aligned with Core v0.5.0 release commit `5aa79c654fe7`, including specialized callback contexts and configuration hot reload. Agent v0.4.0 requires Core v0.5.0 or later ([#22](https://github.com/AlonaBot/alonabot-agent/pull/22), [#32](https://github.com/AlonaBot/alonabot-agent/pull/32), [Core #370](https://github.com/AlonaBot/AlonaBot/pull/370)).
- Interactive and scheduled conversations deliver body segments around rich messages and retain ordered text summaries and complete delivery receipts in history ([#21](https://github.com/AlonaBot/alonabot-agent/pull/21)).
- Rich-message sends reject `BeforeSend` chain changes before platform delivery, preserving receipt indexes for the original `parts` and retaining the rejected result and error in history ([#21](https://github.com/AlonaBot/alonabot-agent/pull/21)).
- Scheduled body splitting uses the target's current outbound description ([#21](https://github.com/AlonaBot/alonabot-agent/pull/21)).

### Fixed

- Triggered free conversations without an available default chat model log a warning once per Agent instance, directing administrators to set a default chat model on the WebUI Models page ([#33](https://github.com/AlonaBot/alonabot-agent/pull/33)).
- Scheduled body and rich-message sends retain the trusted task parent, preserving outbound Hook scope and call ancestry ([#21](https://github.com/AlonaBot/alonabot-agent/pull/21)).
- Local tool and shell invocation errors are logged as failures with a tool name. Text-generation service records use the same model identity from request to completion ([#14](https://github.com/AlonaBot/alonabot-agent/pull/14)).
