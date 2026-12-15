# Plugin model services and built-in memory

[简体中文](../zh-CN/model-services.md) · [Reference index](../README.md)

Plugins can call the Agent task services `agent.Run` (`@agent/agent.run`) and `agent.RunStream` (`@agent/agent.run.stream`), plus the no-tool-loop services `llm.Generate` (`@agent/llm.generate`), `llm.GenerateStream` (`@agent/llm.generate.stream`), and `llm.Embed` (`@agent/llm.embed`) through the SDK. These services support reentrant calls. Agent tasks use the caller's accessible tool catalog; a nil `Tools` uses the full catalog and an empty names list disables tools. Independent model-service access shares `llm_service_allowed_plugins`, including `*`.

Pass ordered tokens and MIME types in `llm.Message.Media`. Use incoming tokens or upload with `media.Upload`; the SDK grants access. Images precede text in each message. Captioning adds one `image_caption_model` call per image. Missing required caption models and file, video or audio inputs return `FailedPrecondition` naming the model and modality.

Generation uses `chat_model` when `Model` is empty. Stream callbacks receive the same `RequestID` and a `Sequence` starting at zero. On success, response `Text` concatenates delivered deltas. A callback error cancels the request and returns delivered text with the error.

Select an `embedding` model as the global `embedding_model`, then call `llm.Embed(ctx, llm.EmbedRequest{Inputs: []string{"first", "second"}})`. Response `Vectors` follow input order, `Model` names the actual configured model, and `InputTokens` is present when the provider reports usage. Requests may explicitly set `Model`; an empty model without a configured default returns `FailedPrecondition`. `embedding_model` is global only. Calling plugins must rebuild their vector index after changing models.

`memory_enabled` defaults to true and supports Profile overrides. When false, the round's tool catalog hides memory and direct calls return `FailedPrecondition` (`built-in memory is disabled`). Conversations and `/compact` skip user profiles and existing memory snapshots, and stop writing new snapshots. Stored data stays intact and becomes available again when memory is enabled.
