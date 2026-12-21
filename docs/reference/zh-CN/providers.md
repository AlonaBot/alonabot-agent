# 供应商与回退

[English](../en/providers.md) · [目录](README.md)

安装后，在 WebUI 的模型设置中添加 Provider，填写名称、协议、地址及 API key，再添加引用该 Provider 的聊天模型并选择 `chat_model`。Provider 协议支持 `openai`、`openai-compatible`、`anthropic-messages`、`openai-responses`、`gemini-generate-content` 与 `ollama-chat`，以 [plugin_config_schema.json](../../../plugin_config_schema.json) 为配置依据。

在供应商的 `api_keys` 中按主备顺序添加密钥，例如 `[{"key":"主密钥"},{"key":"备用密钥"}]`。除 Ollama 外至少填一个非空密钥。`key_order` 默认 `ordered`，每次从第一个可用密钥开始；设为 `round_robin` 后，同一供应商的请求轮流选择起始密钥。可恢复失败时依次换密钥。每个对话模型的所有密钥共用供应商的 `max_attempts`（默认 3，最小 1，含首次）。例如两个密钥、三次尝试，主备顺序为 1、2、1。

全局 `cooldown_enabled` 默认开启。供应商的 `cooldown` 默认 `inherit`，可选 `enabled` 或 `disabled` 覆盖全局设置。开启时，HTTP 429 给出恢复时间就跳过对应供应商、密钥和模型的组合，直到到期；未给出时间时仅在本次请求内换密钥。轮询和冷却状态在重启后清空。

所有密钥都在冷却或可恢复失败耗尽预算时，按 `fallback_chat_models` 的顺序切换，使用目标模型自己的预算和上下文窗口。跳过 `input_modalities` 未覆盖请求媒体的模型。交付增量或工具调用后停止重放。插件调用 `llm.Generate`、`agent.Run` 及其流式版本时，留空 `Model` 会使用回退链；显式指定 `Model` 时须设置 `Fallback: true` 才会回退。

发现已配置供应商的模型时会同步能力，也可用 `POST /models/capabilities/sync` 同步全部模型。`GET /models/capabilities` 显示各字段的有效值与来源。手工值优先，其次是上游、models.dev。目录匹配有歧义时，用 `GET /models/catalog/search?q=模型名` 查找完整 ID，填写 `catalog_entry` 后重新同步。

- `context_window` 和 `max_output_tokens` 默认均为 `0`，表示自动。窗口未知时按历史条数重放，输出上限未知时使用 2048。显式填写 `max_output_tokens: 2048` 可固定上限。升级时删除旧键 `max_tokens`，仅当旧值与 2048 不同且新键缺失时才转移旧值。
- `tool_call` 和 `structured_output` 仅供展示，默认 `auto` 使用同步值，也可手工选择 `supported`（支持）或 `unsupported`（不支持）。
- `reasoning_levels` 和 `reasoning_default` 声明离散的思考等级及其默认值；默认值必须与等级一起填写，且属于该集合。`GET /models/capabilities` 显示有效的 `reasoning` 值与来源：手工值优先于上游声明，models.dev 不提供思考等级。等级原样传给 OpenAI 的 `reasoning_effort` 和 Anthropic 的 `output_config.effort`。Gemini 写入 `thinkingLevel`，因此只接受 `minimal`、`low`、`medium`、`high`、`xhigh`；Gemini 2.5 系列使用 `thinkingBudget`，暂不支持思考等级。无法传递等级的协议（如 `ollama-chat`）会忽略该设置，由 `/think` 说明原因。

`models[].input_modalities` 默认 `[]`，表示自动。仅文本请填写 `["text"]`，与其他类型同选时忽略 `text`。其他输入可组合填写 `image`、`file`、`video`、`audio`，文本始终可用。旧 `image_input: true` 迁移为 `["image"]`。目前 Provider 直接接收用户图片，文件、视频和音频在对话中保留文字占位。

将 `image_max_edge` 设为像素上限后，Agent 只缩小超限的请求副本，历史原图保持不变。默认 0 关闭缩放。回退和图片描述使用各自模型的设置。`image_format` 可选 `jpeg`、`png` 或默认的 `keep`；`keep` 保留 JPEG、PNG，WebP 和 GIF 首帧有透明时转 PNG，否则转 JPEG。`image_quality` 仅用于 JPEG，范围 1–100，默认 85。
