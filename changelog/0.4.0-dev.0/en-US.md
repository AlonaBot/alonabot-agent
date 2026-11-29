# alonabot-agent 0.4.0-dev.0 - Unreleased

### Added

- Model requests, including image captions, and tool calls provide readable runtime summaries with completion time, available usage, failure reasons, and Trace correlation. Request bodies, model output, tool arguments and results remain outside these summaries ([#14](https://github.com/AlonaBot/alonabot-agent/pull/14)).

### Fixed

- Local tool and shell invocation errors are logged as failures with a tool name. Text-generation service records use the same model identity from request to completion ([#14](https://github.com/AlonaBot/alonabot-agent/pull/14)).
