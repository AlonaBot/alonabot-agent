# alonabot-agent 0.4.1 - Unreleased

### Fixed

- Accepted free conversations stop further message propagation, preventing duplicate replies from repeaters and other listeners. Without a default chat model, later plugins continue. Use a Core build containing the Agent-before-Raw dispatch fix as well ([#39](https://github.com/AlonaBot/alonabot-agent/pull/39), [Core #378](https://github.com/AlonaBot/AlonaBot/pull/378)).

### Changed

- Conversation routing, permissions, independent messaging and translation now use the SDK category packages ([Core #384](https://github.com/AlonaBot/AlonaBot/pull/384)).
- Upgrade to the protocol 2.0 SDK; build and run with a matching protocol 2.0 Core ([Core #387](https://github.com/AlonaBot/AlonaBot/pull/387)).
- AI hooks now run for all installed plugins by default. Set `hook_allowed_plugins` to specific plugin IDs to restrict them, or clear it to turn hooks off ([#47](https://github.com/AlonaBot/alonabot-agent/pull/47)).
- Built-in and MCP tools are reported to Core at startup, so their policies can be set in the WebUI before the first call; tools set to `deny` are no longer offered to the model. Configured MCP servers now connect at startup. Use a Core build that includes the operation catalog API ([#48](https://github.com/AlonaBot/alonabot-agent/pull/48), [Core #392](https://github.com/AlonaBot/AlonaBot/pull/392)).
- Skill loading, message format lookup and task listing now follow tool policies and are allowed by default ([#48](https://github.com/AlonaBot/alonabot-agent/pull/48)).
