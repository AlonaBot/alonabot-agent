# Model services and memory

[简体中文](../zh-CN/model-services.md) · [Index](README.md)

Plugins can call the Agent task services `agent.Run` (`@agent/agent.run.v2`) and `agent.RunStream` (`@agent/agent.run.v2.stream`), plus the no-tool-loop services `llm.Generate` (`@agent/ai.generate.v2`), `llm.GenerateStream` (`@agent/ai.generate.v2.stream`), and `embed.Text` (`@agent/ai.embed`) through the SDK. These services support reentrant calls. Agent tasks use the tools available to the Agent; a nil `Tools` uses the full catalog and an empty names list disables tools. The Agent checks the plugin identity supplied by Core.

Hook denials and unknown tools still produce `ToolStarted`, `ToolFinished` and a failed step. Calls skipped because of the call limit, repetition or consecutive failures are recorded as `skipped` without those events or steps. If the summary request fails, the run error retains both the stop reason and the summary error.

Administrators can query Core’s `GET /api/v1/usage` for chat, speech recognition, speech synthesis, embedding, reranking and decision usage. Core counts each chat attempt, including retries, fallbacks and interrupted streams. Decisions made by chat models use those same records. If Gemini’s batch embedding endpoint returns 404, the individual requests count as one call with the sum of reported input tokens. Model tests and validation failures before dispatch are excluded.

`llm.Response` totals usage for one generation and `agent.RunResult` for the entire run. `InputTokens` includes `CacheReadTokens` and `CacheWriteTokens`; `OutputTokens` includes `ReasoningTokens`. Each total is `nil` if any request omitted that count. An explicit `0` is preserved. For example, if a rate-limited request reports no usage, the totals stay empty even when fallback succeeds. Core records the successful request’s usage separately.

`agent.GetContext` (`@agent/agent.context.v2`) reads one conversation without starting a run or writing history. An empty `Session` inherits the caller's chat, and a caller without a chat receives `FailedPrecondition`. Missing caller identity returns `PermissionDenied`. The result carries the persona identifier and prompt, the configured model, the last model that served a request, and the effective thinking level for the current conversation (empty for other sessions or when unknown). Persona and model fields come from the calling profile, not from the profile of a session named in `Session`.

`RecentMessages` and `Summary` are a text view of what the next round sends to the model. Images become placeholder text, so media credentials never reach plugins, and `Summary` stays empty when the chat model has no configured `context_window`, matching the round that then sends history without a summary. For a different `Session`, only group chats are supported. A private-chat or other non-group session returns `Unsupported`. History and summaries are read only from the caller's own chat, and with `member_sessions` the member identity comes from the trusted call context.

## Plugin turns and result retrieval

`turn.Run`, `FollowUp` and `Steer` require a plugin identity.

`turn.Run` returns a `turn.Handle` handle with an ID. The Agent delivers replies automatically. Use `Input` for event content and `Instruction` for one-turn guidance that is never attributed to a chat member. Only BeforeRun hooks see `Metadata`. `Session` defaults to the caller’s chat. An explicit target must use the same adapter instance so the Agent can resolve the history key. Scheduled calls must specify a target; if the call lacks a trusted instance or platform, submission returns `FailedPrecondition` even with an explicit `Session`.

`turn.Run` and `FollowUp` read and retain authorized images at submission. Files, videos and voice messages, including those in forwards and quote snapshots, cause submission to fail with `FailedPrecondition` and the segment path and type. When `BeforeRequest` replaces messages, the Agent restores images or captions according to the model used. Calls that reenter the Agent skip hooks.

Each turn queues and runs in its own Core service continuation with the submitting call’s plugin chain, scopes, send restrictions, profile, actor, default target and chat type. `Event()` is nil. Core uses the parent call for authorization and confirmation, rejecting operations that require a missing actor or interactive target. Each submission, including `FollowUp`, uses the caller’s profile only in the current chat or a private chat verified to belong to that caller. Other private chats, channels and groups use only the target’s public context. If the member-specific history key would change, `FollowUp` returns `FailedPrecondition`. An explicit target does not redirect confirmation prompts. For cross-chat delivery, Core currently checks target chat admission and the Agent’s instance grant. Tool discovery and invocation also check access as the Agent. Core does not separately check the submitting plugin’s corresponding grants.

Chats, scheduled tasks and plugin turns run serially per history key. `FollowUp` waits for the original turn to end before requesting a conversation slot. Both waits count toward the new continuation’s `CONTINUATION_TIMEOUT` (15 minutes by default). Expiry or cancellation of the continuation ends the turn as `interrupted` with the reason in `Failure`. At `CONTINUATION_MAX` (128 by default), submission returns `ResourceExhausted` without registering a turn.

Clearing a conversation on the admin page or running `/new` cancels active and queued turns and removes the history, images and directory entry. Clearing a scheduled task’s conversation stops delivery for the current run. Future runs stay scheduled. Generation checks guard dequeue, requests, tools, delivery and writes. Prior effects remain. On a retained handle from before the reset, `FollowUp` returns `FailedPrecondition` and `Steer` returns `rejected`.

Turn services use the `@agent/agent.turn.` prefix:

- `Status` reports `queued`, `running` or a terminal phase: `completed`, `silent`, `failed`, `cancelled` or `interrupted`. `Events` streams live deltas, tool events, `output_ready`, `sent` and `ended` without replay. Each body or rich-message delivery attempt produces a `sent` event. `ended` takes the next sequence number for the turn.
- `Steer` accepts text, quoted snapshots, authorized images and attachments in order and returns `accepted` or `rejected`. Unsupported images produce a reason. As with chat edits, pending generation is cancelled, outstanding confirmations expire, running tools finish and remaining calls are skipped by ID. The Agent applies each input once with the same RunID, loaded catalog and per-turn `tool_call_limit` budget.
- `Cancel` is checked before each delivery. A platform request already in flight cannot be withdrawn. Cancellation takes effect when that request returns, preserving confirmed partial deliveries and prior effects. Explicit cancellation takes precedence over interruption. Both `Events` and `Cancel` return `(turn.Status, error)`.
- `Result` waits for and returns the terminal outcome, including candidate output, actual model, usage, steps and per-segment delivery receipts. You can call `FollowUp` after reading the result while the turn is retained.

`turn.Result.Run.Text()` concatenates model output in request order. Text discarded by `Steer` before delivery remains in the corresponding `Run.Steps` entry. If `Steer` arrives between chunks, `Run.Text()` retains the prefix already submitted for delivery.

`Deliveries` lists each delivery in send order: `Text` is the attempted body, `Accepted` is the prefix the platform last confirmed, `Messages` holds confirmed message handles, and `Failure` gives the reason for a failure. `Unknown` is true when the outcome of the last request is unknown. Chat history includes only content the platform accepted, even when it returned no message ID. When body text was not fully delivered or its outcome is unknown, history adds a short status note after the confirmed text. For partial delivery, the Agent matches physical receipts to input segments. If only part of a segment succeeded and the delivered substring is unknown, history omits that segment. A panic ends the turn as `failed`, preserving partial results and recording `Internal` and the original cause in `Failure`.

Only the original plugin can access a retained turn. Other plugins receive `PermissionDenied`. After a plugin reload, reconnect with `turn.Get(ctx, id)`. The retention period starts when the turn ends. The original plugin can read `Result` repeatedly until the Agent deletes the turn after `turn_result_retention_seconds`. Set this to a positive integer (default: 3600 seconds, or one hour). If Core accepts the continuation but never delivers the callback (for example, when the continuation limit or deadline is exhausted), a turn that still has not started this long after submission ends as `interrupted`, with a failure saying the continuation did not start. Checking status, subscribing to events or cancelling a wait leaves the result available. After deletion, `turn.Get` and all queries, subscriptions and controls on the old handle, including `Result` and `FollowUp`, return `NotFound`. A service interruption may return `Unavailable`.

When BeforeRun returns `RunPatch.Skip`, the turn calls no model and writes no chat history, ending as `silent`; an unexpected empty response is reported as `failed`. An empty response is a normal ending if a plugin tool used its context (for example, `c.SendTo`) to deliver a message to the current chat before returning; `Deliveries` does not list those messages. Package-level functions in `sdk/send` start independent calls and do not count. `Run` carries no chat history, so skipping applies to conversation turns only. Once `Skip` is set, the rest of that patch is no longer validated.

## Transcription, synthesis, reranking and decisions

These public, reentrant services return `PermissionDenied` if the caller has no plugin identity. Each call requires a model configuration name in `Model`. An empty name, unknown model or incorrect type returns `InvalidArgument`. Provider failures return `Unavailable`. If usage reporting fails, Agent logs a warning and returns the original call outcome.

| SDK and service address | Model type | Input and result |
| --- | --- | --- |
| `speech.Transcribe` · `@agent/ai.transcribe` | `speech_to_text` | Supply `Audio` with a token, an `audio/*` MIME type and an optional `Filename`. The SDK grants the Agent read access. `Text` contains the transcript. |
| `speech.Synthesize` · `@agent/ai.synthesize` | `text_to_speech` | Supply nonempty `Text`. The request's `Voice` takes precedence over the model's `voice`, then the protocol default. `Audio` contains `Token`, `MIME` and `Size` in bytes. |
| `rerank.Documents` · `@agent/ai.rerank` | `rerank` | Supply a nonempty `Query` and at least one nonempty document in `Documents`. `Results` are sorted by descending `Score`. `Index` is the original zero-based document position. |
| `decide.Ask` · `@agent/ai.decide.v2` | `decision` or `chat` | Supply `State`, and at least one named question in `Questions`, each with `Instructions`. `Answers` uses the same keys. A refusal sets `Refused`. `InputTokens` is present when reported. |

Only the direct caller receives the synthesized audio grant. Pass a handler context with a chat to send `message.Voice(message.MediaSource{MediaRef: response.Audio.Token})` to that chat only. Normal send permissions apply. Without a chat, the token grants read access only via `media.Open`. The grant expires with the original upload or when the recipient plugin session ends, whichever comes first. It survives the uploader's session ending and cannot be granted again.

`decide.Request.State` accepts a string, a struct that encodes as a JSON object, a JSON object, `[]ai.Part` or a `message.Chain`. Only explicit media parts and chain attachments receive read grants.

`yes_no` returns the probability of yes. `choice` requires at least two named `Choices` with optional descriptions. `score` requires at least two nonempty `Levels` ordered from lowest to highest, starting at zero. Set `options_from.filter.type` to `"chat,decision"` to list both model types. [Dedicated decision models](providers.md) supply answers directly. Chat models use the selected model's key rotation and retries without switching models. **Chat models estimate their own probabilities and these estimates are uncalibrated.** The Agent normalizes each distribution, chooses the most likely option with ties broken by ascending name, and computes scores as weighted averages. Missing or extra answers, mismatched keys, probabilities outside 0–1 and distributions that do not sum to one return `Unavailable`.

## Media, generation, embeddings and memory

`llm.Generate` and `GenerateStream` accept text, `[]ai.Part`, `message.Chain` or `llm.Request`. `llm.User` and `llm.Assistant` accept the first three. The Agent checks each candidate’s input formats, using `image_caption_model` or `audio_transcription_model` when needed. Unsupported input returns `FailedPrecondition`. Use `resp.Text()` for text and `c.Send(resp.Chain())` for the ordered reply. Stream callbacks receive `delta.Part` or `event.Part` with `agent.ContentDelta`. A completed media reference is scoped to the caller and the original target.

Generation uses `chat_model` when `Model` is empty. Stream callbacks receive the same `RequestID` and a `Sequence` starting at zero. On success, response `Text` concatenates delivered deltas. A callback error cancels the request and returns delivered text with the error.

Select an `embedding` model as the global `embedding_model`, then call `embed.Text(ctx, embed.Request{Inputs: []string{"first", "second"}})`. Response `Vectors` follow input order, `Model` names the actual configured model, and `InputTokens` is present when the provider reports usage. Requests may explicitly set `Model`; an empty model without a configured default returns `FailedPrecondition`. `embedding_model` is global only. Calling plugins must rebuild their vector index after changing models.

Saved changes take effect on the next turn. `memory` holds chat memory for this chat only. `user` holds the current speaker’s user memory. Administrators set `memory_profile_scope` for the entire bot instance.

- `global` (default) includes all user memory wherever the speaker participates, including entries saved by earlier versions.
- `per_chat` includes only entries first saved in the current group. The speaker’s own private chat includes every entry, including those without a source from earlier versions or the admin page.

Editing an entry keeps its original source. Switching scope changes only what is read. Switching back restores the previous visibility.

During a conversation the model calls `Memory` to remember explicit requests, lasting facts or preferences about the speaker, and ongoing arrangements agreed on in the chat. It can correct or remove saved facts. The tool instructs the model to skip one-off requests, questions, guesses, claims about others, role-play, passwords and keys. The model can make mistakes and the program does not inspect the content. Avoid sending passwords or keys in chat.

`memory_enabled` defaults to false and supports Profile overrides. When disabled, the tool catalog hides `Memory` and direct calls return `FailedPrecondition` (`built-in memory is disabled`). Conversations and `/compact` skip chat memory and user memory. Stored data remains available when memory is re-enabled.
