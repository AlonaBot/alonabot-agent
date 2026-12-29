# 0.7.0 - 2026-12-29

## Changed

- Each profile can set its own image description prompt and history length. Turning off `conversation_service_enabled` pauses user chats while keeping model calls available to plugins. ([#141](https://github.com/AlonaBot/alonabot-agent/pull/141), [#142](https://github.com/AlonaBot/alonabot-agent/pull/142))
- `/agent on` and `/agent off` affect every chat in the profile and preserve its message trigger settings. ([#136](https://github.com/AlonaBot/alonabot-agent/pull/136))
- The model service and hook allowlists have been removed. Migration stops if `llm_service_allowed_plugins` or `hook_allowed_plugins` lacks `"*"`, including an empty list. Review the access granted to installed plugins and remove those keys only if you accept the new permissions. ([#142](https://github.com/AlonaBot/alonabot-agent/pull/142))
- A custom context compression prompt now replaces the built-in prompt. Expand any supplemental instructions into a complete prompt. ([#132](https://github.com/AlonaBot/alonabot-agent/pull/132))
- The Agent can end delivery, recall a message or edit it in place. Command replies and errors use Markdown, and `/new` offers a usage tip. ([#138](https://github.com/AlonaBot/alonabot-agent/pull/138), [#133](https://github.com/AlonaBot/alonabot-agent/pull/133))
- The conversation prompt asks the model to verify information and load on-demand tools before calling them. Live context goes at the end of the request to keep the history prefix stable. ([#137](https://github.com/AlonaBot/alonabot-agent/pull/137), [#144](https://github.com/AlonaBot/alonabot-agent/pull/144))

## Fixed

- MCP servers started over stdio can use basic environment variables. ([#130](https://github.com/AlonaBot/alonabot-agent/pull/130))
