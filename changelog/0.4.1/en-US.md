# alonabot-agent 0.4.1 - Unreleased

### Fixed

- Accepted free conversations stop further message propagation, preventing duplicate replies from repeaters and other listeners. Without a default chat model, later plugins continue. Use a Core build containing the Agent-before-Raw dispatch fix as well ([#39](https://github.com/AlonaBot/alonabot-agent/pull/39), [Core #378](https://github.com/AlonaBot/AlonaBot/pull/378)).

### Changed

- Conversation routing, permissions, independent messaging and translation now use the SDK category packages ([Core #384](https://github.com/AlonaBot/AlonaBot/pull/384)).
- Upgrade to the protocol 2.0 SDK; build and run with a matching protocol 2.0 Core ([Core #387](https://github.com/AlonaBot/AlonaBot/pull/387)).
- AI hooks now run for all installed plugins by default. Set `hook_allowed_plugins` to specific plugin IDs to restrict them, or clear it to turn hooks off ([#47](https://github.com/AlonaBot/alonabot-agent/pull/47)).
