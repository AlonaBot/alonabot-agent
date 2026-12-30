# 供应商与回退

[English](../en/providers.md) · [目录](README.md)

安装后，在 WebUI 的模型设置中添加 Provider，填写名称、协议、地址及 API key（无需鉴权时不填），再添加引用该 Provider 的聊天模型并选择 `chat_model`。Provider 协议支持 `openai`、`openai-compatible`、`anthropic-messages`、`openai-responses`、`gemini-generate-content` 与 `ollama-chat`，以 [plugin_config_schema.json](../../../plugin_config_schema.json) 为配置依据。`gemini-generate-content` 的地址未写版本号时自动补上 `/v1beta`。

在供应商的 `api_keys` 中按主备顺序添加密钥，例如 `[{"key":"主密钥"},{"key":"备用密钥"}]`。自建 vLLM、LM Studio 等无需鉴权的服务可将列表留空，请求不会携带认证头；已添加的密钥不能为空白。`key_order` 默认 `ordered`，每次从第一个可用密钥开始；设为 `round_robin` 后，同一供应商的请求轮流选择起始密钥。可恢复失败时依次换密钥。每个对话模型的所有密钥共用供应商的 `max_attempts`（默认 3，最小 1，含首次）。例如两个密钥、三次尝试，主备顺序为 1、2、1。

全局 `cooldown_enabled` 默认开启。供应商的 `cooldown` 默认 `inherit`，可选 `enabled` 或 `disabled` 覆盖全局设置。开启时，HTTP 429 给出恢复时间就跳过对应供应商、密钥和模型的组合，直到到期；未给出时间时仅在本次请求内换密钥。轮询和冷却状态在重启后清空。

所有密钥都在冷却或可恢复失败耗尽预算时，按 `fallback_chat_models` 的顺序切换，使用目标模型自己的预算和上下文窗口。对话回退时按候选模型重新判断附件支持，缺少所需图片能力时跳过该模型。交付增量或工具调用后停止重放。插件调用 `llm.Generate`、`agent.Run` 及其流式版本时，留空 `Model` 会使用回退链；显式指定 `Model` 时须设置 `Fallback: true` 才会回退。

Agent 将 models.dev 目录和 ETag 一起保存在插件数据目录的 `models.dev.json.gz`。激活时仅在文件缺失或损坏时下载。打开模型列表会在后台检查更新，手动调用 `POST /models/capabilities/sync` 会先检查更新再同步全部模型。更新失败时继续使用本地目录。`GET /models/catalog/search?q=模型名` 优先搜索本地文件。文件缺失或损坏时，搜索会等待一次下载，已有下载任务时共用该任务。匹配有歧义时，可从搜索结果中选择完整 ID，填入 `catalog_entry` 后重新同步。

拉取模型列表时，Agent 先用完整模型 ID 匹配目录中的模型 ID 或 `canonical_model_id`，再用最后一段匹配，忽略大小写。只采用供应商一致声明的类型，忽略未声明的条目。类型冲突、缺失或目录尚未就绪时，按模型名称推断。首次下载完成后，WebUI 会保留已显示的模型，并在列表末尾追加新匹配的模型。

激活后，Agent 会在后台为新增模型和缺少有效记录的模型同步能力。打开已配置供应商的模型列表也会更新该供应商的能力。保存后可立即使用模型，后续请求会自动采用同步结果。用 `GET /models/capabilities` 查看有效值和来源，手工值优先，其次是供应商声明和 models.dev。

- `context_window` 和 `max_output_tokens` 默认均为 `0`，表示自动。窗口未知时按历史条数重放，输出上限未知时使用 2048。显式填写 `max_output_tokens: 2048` 可固定上限。升级时删除旧键 `max_tokens`，仅当旧值与 2048 不同且新键缺失时才转移旧值。
- `tool_call` 和 `structured_output` 仅供展示，默认 `auto` 使用同步值，也可手工选择 `supported`（支持）或 `unsupported`（不支持）。
- `reasoning_levels` 和 `reasoning_default` 声明离散的思考等级及其默认值；默认值必须与等级一起填写，且属于该集合。`GET /models/capabilities` 显示有效的 `reasoning` 值与来源：手工值优先于上游声明，models.dev 不提供思考等级。等级原样传给 OpenAI 的 `reasoning_effort` 和 Anthropic 的 `output_config.effort`。Gemini 写入 `thinkingLevel`，因此只接受 `minimal`、`low`、`medium`、`high`、`xhigh`；Gemini 2.5 系列使用 `thinkingBudget`，暂不支持思考等级。无法传递等级的协议（如 `ollama-chat`）会忽略该设置，由 `/think` 说明原因。

`models[].input_modalities` 默认 `[]`，表示自动。仅文本请填写 `["text"]`，与其他类型同选时忽略 `text`。其他输入可组合填写 `image`、`file`、`video`、`audio`，文本始终可用。旧 `image_input: true` 迁移为 `["image"]`。

对话中直接发送或引用的音频、视频和 PDF 仅随本轮请求发送，与图片合计最多 14 MiB。`gemini-generate-content` 支持音频、视频和 PDF（`file`），官方 Gemini 地址自动采用 models.dev 声明。中转网关需手动勾选对应的 `input_modalities`。`openai` 和 `openai-compatible` Chat 仅支持 MP3、WAV，需手动勾选 `audio`。其他协议、合并转发和后续轮次只保留这些附件的文字占位。

将 `image_max_edge` 设为像素上限后，Agent 只缩小超限的请求副本，历史原图保持不变。默认 0 关闭缩放。回退和图片描述使用各自模型的设置。`image_format` 可选 `jpeg`、`png` 或默认的 `keep`；`keep` 保留 JPEG、PNG，WebP 和 GIF 首帧有透明时转 PNG，否则转 JPEG。`image_quality` 仅用于 JPEG，范围 1–100，默认 85。

## 按用途选择协议

添加模型时，把 `models[].type` 设为模型实际支持的用途。所有协议都支持对话（`chat`）。下表列出各协议还可使用的类型和相对 `base_url` 的请求路径。

| 协议 | 可选类型和端点 |
| --- | --- |
| `openai`、`openai-responses` | `embedding` → `embeddings`，`speech_to_text` → `audio/transcriptions`，`text_to_speech` → `audio/speech`，`rerank` → `rerank`，`decision` → `decisions` |
| `openai-compatible` | 向量、语音和重排同上，`decision` → `systemone` |
| `gemini-generate-content` | `embedding` → 单条输入用 `models/{id}:embedContent`，多条用 `models/{id}:batchEmbedContents`（返回 HTTP 404 时改为逐条请求），`speech_to_text` 和 `text_to_speech` → `models/{id}:generateContent`，`decision` → `decisions` |
| `ollama-chat` | `embedding` → `api/embed` |
| `anthropic-messages` | 仅对话 |

检查供应商密钥时可指定模型。留空时优先使用该供应商的第一个对话模型，只有其他类型时使用配置顺序中的第一个模型。向量测试会核对指定的维度，合成测试使用配置的声音。详见[配置字段](configuration.md)。

### 配置决策模型

要让模型判断一段内容是否符合条件、选择类别或评分，添加 `decision` 模型。根据端点选择协议，`base_url` 填到版本路径即可。

- **System One** 选 `openai-compatible`。TypeSafe 填 `https://api.typesafe.ai/v1`，OpenRouter 填 `https://openrouter.ai/api/v1`。例如使用 `jev-latest` 时，Agent 向 `systemone` 发送 `state` 和按名称索引的 `questions`，是非题用 `noul`，选项或评分级别用 `criteria`。
- **OpenAI Decisions** 选 `openai` 或 `openai-responses`。Agent 向 `decisions` 发送 `input` 和带名称的 `questions` 数组，是非题用 `predicate`，单选和评分分别用 `choices` 和 `levels`。回答须按问题顺序回显名称。
- **Gemini Decisions** 选 `gemini-generate-content`，`base_url` 填 `https://generativelanguage.googleapis.com/v1beta`，模型 ID 例如 `gemini-decision-2`。Agent 向 `decisions` 发送 `input` 和按名称索引的 `questions`。Gemini 要求问题名只含 `[A-Za-z0-9_-]`，最多 64 个字符。

在支持图片的 `decision` 模型上启用 `decision_image_input`，默认关闭。Gemini Decisions（如 `gemini-decision-2`）通过 `input` 发送文本和带 MIME 的图片数据。System One（如 `jev-1.13-free`）通过 `state` 发送文本和 `image_url` 数据 URI。模型测试会发送 512 × 512 的红色 PNG 并检查选择结果。部分端点会拒绝小图。仅支持文本的端点请保持关闭。通过对话接口做图文判断时，选择 `chat` 并设置 `input_modalities` 为 `["image"]`。

System One 和 OpenAI Decisions 允许单题拒答。Gemini 的安全策略拦截输入时返回 HTTP 400。单选返回最高概率选项，评分级别从 0 开始，分数为按概率加权的平均值。若插件选用对话模型来估计概率，这些数值由模型自行估计，未经校准。
