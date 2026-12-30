# Providers and fallback

[简体中文](../zh-CN/providers.md) · [Index](README.md)

After installation, add a provider in the WebUI model settings with a name, protocol, base URL, and API key (if the endpoint requires one). Add a chat model referencing that provider and select it as `chat_model`. Provider protocols are `openai`, `openai-compatible`, `anthropic-messages`, `openai-responses`, `gemini-generate-content`, and `ollama-chat`. [plugin_config_schema.json](../../../plugin_config_schema.json) defines the configuration. For `gemini-generate-content`, `/v1beta` is appended when the base URL has no version segment.

Add keys to each provider's `api_keys` in priority order, for example `[{"key":"primary"},{"key":"backup"}]`. Leave the list empty for endpoints that need no authentication, such as self-hosted vLLM or LM Studio; requests then carry no authentication header. Every key you add must be nonempty. The default `key_order` is `ordered`, starting with the first available key. With `round_robin`, requests to the same provider rotate their starting key. Retryable failures advance to the next key. Each chat model shares its provider's `max_attempts` across all keys (default 3, minimum 1, including the first call). With two available keys and three attempts, ordered mode tries 1, 2, 1.

Global `cooldown_enabled` defaults to true. Each provider's `cooldown` can `inherit` this setting (default) or override it with `enabled` or `disabled`. When enabled, an HTTP 429 with a recovery time suspends that provider, key and model combination until then. Without a recovery time, key switching only affects the current request. Rotation and cooldown state reset on restart.

When all keys are cooling down or retryable failures exhaust the budget, Agent tries `fallback_chat_models` in order, using each model's own budget and context window. Conversation fallback checks attachments for each model and skips models that lack required image support. Delivery of text or a tool call stops automatic replay. For `llm.Generate`, `agent.Run` and their streaming variants, leaving `Model` empty enables fallback. An explicit `Model` requires `Fallback: true` to enable it.

Agent stores the models.dev catalog and its ETag together in `models.dev.json.gz` in the plugin data directory. On activation, Agent downloads the catalog only if the local copy is missing or damaged. Opening the model list checks for updates in the background. A manual sync (`POST /models/capabilities/sync`) checks for updates before matching all configured models. If an update fails, Agent keeps using the local copy. `GET /models/catalog/search?q=model` searches the local copy. If no usable copy exists, search waits for a download and shares any download already in progress. To resolve an ambiguous match, set `catalog_entry` to a full ID from the results and sync again.

To suggest a model type, Agent compares the full model ID with catalog IDs and `canonical_model_id` values, then tries the last path segment. Matching ignores case. Providers that omit the type are skipped. If the remaining providers disagree, no type is available, or the catalog is still downloading, Agent infers the type from the name. When the first download finishes, the WebUI appends newly matching models without moving the ones already shown.

On activation, Agent syncs capabilities in the background for new models and models without a valid sync record. Opening a configured provider’s model list also refreshes its capabilities. You can use a model immediately after saving. Subsequent requests pick up the synced values as they become available. `GET /models/capabilities` shows effective values and their sources. Manual settings take precedence over provider declarations, followed by models.dev.

- `context_window` and `max_output_tokens` default to `0` for automatic resolution. An unknown window uses the history entry count. An unknown output limit uses 2048 tokens. Set `max_output_tokens: 2048` to pin that limit. Migration removes `max_tokens`, copying its value only when it differs from 2048 and the new key is absent.
- `tool_call` and `structured_output` are for display only. The default `auto` uses synced values. Choose `supported` or `unsupported` to override them.
- `reasoning_levels` and `reasoning_default` declare the discrete thinking levels and the default one; the default requires levels and must be one of them. `GET /models/capabilities` reports the effective `reasoning` value and its source: manual values win over provider declarations, and models.dev declares no thinking levels. Levels pass through unchanged to OpenAI `reasoning_effort` and Anthropic `output_config.effort`. Gemini writes them to `thinkingLevel`, so it accepts `minimal`, `low`, `medium`, `high`, or `xhigh` only; Gemini 2.5 models use `thinkingBudget` instead and do not support thinking levels yet. Levels declared for protocols that cannot pass one (`ollama-chat`) are ignored, and `/think` reports the reason.

`models[].input_modalities` defaults to `[]` for automatic resolution. Use `["text"]` alone for text only, or combine `image`, `file`, `video`, and `audio` with implicit text support. An explicit `text` alongside other types is ignored. Legacy `image_input: true` becomes `["image"]`.

Conversations send direct and quoted audio, video, and PDF attachments only during the current turn, up to 14 MiB combined with images. `gemini-generate-content` supports all three (use `file` for PDF). Official Gemini endpoints use models.dev declarations automatically. For gateways, select the corresponding `input_modalities` manually. `openai` and `openai-compatible` Chat accept only MP3 and WAV with `audio` selected manually. Other protocols, forwarded bundles, and later turns keep only text placeholders for these attachments.

Set `image_max_edge` in pixels to resize only oversized request copies. The default of 0 disables resizing. History retains originals. Fallback and caption models use their own settings. `image_format` accepts `jpeg`, `png`, or the default `keep`. With `keep`, JPEG and PNG retain their format; WebP and the first frame of a GIF become PNG with transparency or JPEG otherwise. `image_quality` applies only to JPEG (1–100, default 85).

## Choose a protocol by task

Set `models[].type` to a task the model supports. Every protocol supports `chat`. The table lists additional model types and their paths relative to `base_url`.

| Protocol | Additional types and endpoints |
| --- | --- |
| `openai`, `openai-responses` | `embedding` → `embeddings`, `speech_to_text` → `audio/transcriptions`, `text_to_speech` → `audio/speech`, `rerank` → `rerank`, `decision` → `decisions` |
| `openai-compatible` | Same embedding, speech and reranking paths as above, `decision` → `systemone` |
| `gemini-generate-content` | `embedding` → `models/{id}:embedContent` for a single input and `models/{id}:batchEmbedContents` for several (falls back to one request per input on HTTP 404), `speech_to_text` and `text_to_speech` → `models/{id}:generateContent`, `decision` → `decisions` |
| `ollama-chat` | `embedding` → `api/embed` |
| `anthropic-messages` | Chat only |

You can specify a model when testing provider keys. Otherwise, Agent uses the provider’s first chat model or, if there is none, its first configured model. Embedding tests check the requested vector length. Speech synthesis tests use the configured voice. See [Configuration](configuration.md).

### Configure a decision model

Add a `decision` model to answer yes/no questions, choose a category or score the same input. Choose the protocol for your endpoint and end `base_url` at the version path.

- **System One** uses `openai-compatible`. Set `base_url` to `https://api.typesafe.ai/v1` for TypeSafe or `https://openrouter.ai/api/v1` for OpenRouter. For a model such as `jev-latest`, Agent sends `state` and a `questions` object keyed by name to `systemone`. Yes/no questions use `noul`. Choices and score levels use `criteria`.
- **OpenAI Decisions** uses `openai` or `openai-responses`. Agent sends `input` and an array of named `questions` to `decisions`. Yes/no questions use `predicate`. Choice and score questions use `choices` and `levels`, respectively. Answers must echo the names in request order.
- **Gemini Decisions** uses `gemini-generate-content`. Set `base_url` to `https://generativelanguage.googleapis.com/v1beta` and choose a model such as `gemini-decision-2`. Agent posts `input` and a `questions` object to `decisions`. Gemini accepts question names of up to 64 characters using only `[A-Za-z0-9_-]`.

Enable `decision_image_input` only for a `decision` model with image support. It defaults to off. Gemini Decisions (e.g. `gemini-decision-2`) takes text and MIME-tagged image data in `input`. System One (e.g. `jev-1.13-free`) takes text and `image_url` data URIs in `state`. The model test checks the answer for a red 512 × 512 PNG. Some endpoints reject thumbnails. For vision chat models, select `chat` and set `input_modalities` to `["image"]`.

System One and OpenAI Decisions allow individual refusals. Gemini returns HTTP 400 if its safety policy blocks the input. A choice reports the most likely option. A score is the probability-weighted mean of levels numbered from zero. If a plugin uses a chat model to estimate probabilities, those estimates are self-reported and uncalibrated.
