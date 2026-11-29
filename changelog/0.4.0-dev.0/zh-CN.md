# alonabot-agent 0.4.0-dev.0 - Unreleased

### Added

- 模型调用（含图片转述）和工具执行提供可读的运行摘要，保留完成耗时、可用用量、失败原因与 Trace 关联；摘要省略请求正文、模型输出、工具参数和结果 ([#14](https://github.com/AlonaBot/alonabot-agent/pull/14))。

### Fixed

- 本地工具与 shell 调用失败时记录正确的失败状态和工具名；文本生成服务从请求到完成沿用一致的模型标识 ([#14](https://github.com/AlonaBot/alonabot-agent/pull/14))。
