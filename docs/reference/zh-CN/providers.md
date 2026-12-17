# 供应商与回退

[English](../en/providers.md) · [目录](README.md)

安装后，在 WebUI 的模型设置中添加 Provider，填写名称、协议、地址及 API key，再添加引用该 Provider 的聊天模型并选择 `chat_model`。Provider 协议支持 `openai`、`openai-compatible`、`anthropic-messages`、`openai-responses`、`gemini-generate-content` 与 `ollama-chat`，以 [plugin_config_schema.json](../../../plugin_config_schema.json) 为配置依据。

在供应商的 `api_keys` 中按主备顺序添加密钥，例如 `[{"key":"主密钥"},{"key":"备用密钥"}]`。除 Ollama 外至少填一个非空密钥。`key_order` 默认 `ordered`，每次从第一个可用密钥开始；设为 `round_robin` 后，同一供应商的请求轮流选择起始密钥。可恢复失败时依次换密钥。每个对话模型的所有密钥共用供应商的 `max_attempts`（默认 3，最小 1，含首次）。例如两个密钥、三次尝试，主备顺序为 1、2、1。

全局 `cooldown_enabled` 默认开启。供应商的 `cooldown` 默认 `inherit`，可选 `enabled` 或 `disabled` 覆盖全局设置。开启时，HTTP 429 给出恢复时间就跳过对应供应商、密钥和模型的组合，直到到期；未给出时间时仅在本次请求内换密钥。轮询和冷却状态在重启后清空。

所有密钥都在冷却或可恢复失败耗尽预算时，按 `fallback_chat_models` 的顺序切换，使用目标模型自己的预算和上下文窗口。跳过 `input_modalities` 未覆盖请求媒体的模型。交付增量或工具调用后停止重放。插件调用 `llm.Generate`、`agent.Run` 及其流式版本时，留空 `Model` 会使用回退链；显式指定 `Model` 时须设置 `Fallback: true` 才会回退。
