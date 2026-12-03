# alonabot-agent 0.4.1 - Unreleased

### Fixed

- Accepted free conversations stop further message propagation, preventing duplicate replies from repeaters and other listeners. Without a default chat model, later plugins continue. Use a Core build containing the Agent-before-Raw dispatch fix as well ([#39](https://github.com/AlonaBot/alonabot-agent/pull/39), [Core #378](https://github.com/AlonaBot/AlonaBot/pull/378)).
