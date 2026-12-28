# Request construction

[简体中文](../zh-CN/principles.md) · [Index](README.md)

`image_caption_model` selects a chat model that accepts images; leave it empty to retain image placeholders. `image_caption_prompt` supplies caption instructions. Fields marked `profile` in the schema support Profile overrides.

## Context compression

Set each chat model's context capacity in **Models → Edit model** using the provider's published token capacity. It must exceed the maximum output tokens. Zero means unknown: the Agent keeps the existing `history_entries` limit (default 20), warns in logs and WebUI, and requires capacity before manual compression.

In **Profiles → AI → Context compression**, choose `summary` (default) to preserve older context in a rolling summary, or `truncate` to remove older complete turns from model input. `history_entries` also limits truncate mode. `compression_model` may name another chat model; leaving it empty uses the actual model selected for this request, including a fallback. Set that compression model's capacity too. `compression_prompt` replaces the built-in summary prompt when set, and falls back to the built-in prompt when empty.

The input budget is context capacity minus this request's maximum output tokens. Automatic processing checks each model request, including tool iterations and fallback attempts, at `compression_threshold` (default 80%, range 51–99), aiming for 50% of the input budget. Fixed instructions, chat memory, the speaker’s user memory, and current user input stay intact; when they occupy more than the target, the Agent uses half the remaining budget for older context. Token estimates include tool schemas, results, protocol replay and images, and rise when actual usage exceeds the estimate. If a request still exceeds the budget after compression, each vision model receives as many images from the latest `ViewImage` batch as fit, in order of success, with a note about any omissions. If HTTP 413 rejects user images before their first successful delivery, including follow-up images, the Agent keeps all images in that entry but skips them on replay.

The Agent combines adjacent text records with their source numbers and splits them to fit the compression model. Text that fits takes one request. Each subsequent batch includes the previous summary. Vision models process images one at a time.

If an automatic summary request fails, returns empty or truncated output, or fails to shorten the context, the Agent logs a warning and continues answering when the input still fits. It saves the last shorter history summary as a checkpoint, or keeps the original history if no step helped. Later requests in this turn retry compression only when over budget. The usual threshold applies again next turn.

The turn stops if the last usable input exceeds the budget or `BeforeAgentCompact` fails. Manual `/compact` reports failures directly.

Core retains original conversation entries alongside separate compression checkpoints, which later turns and process restarts reuse. The conversation page labels checkpoints with their mode and covered sequence. Raw tool results stay in the current run; their compressed view preserves call/result pairing and avoids repeating executed tools. `/new` clears original entries and checkpoints and invalidates compression already in progress. Scheduled conversations use the same mechanism.

See [fallback](../../reference/en/providers.md) for replay limits and [hooks](../../reference/en/hooks.md) for prompt assembly.
