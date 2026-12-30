# AI hooks and prompt sections

[简体中文](../zh-CN/hooks.md) · [Index](README.md)

`BeforeRun` and `BeforeRequest` expose only modality, MIME, size and filename. Keep media message positions and roles when replacing messages. Agent retains the original grants.

Automatic compaction (`auto`) and `/compact` (`manual`, Session only, no RunID) invoke registered compaction hooks. Each batch calls `BeforeAgentCompact` synchronously. `compression_prompt` replaces the built-in summary prompt when set (falling back to the built-in prompt when empty), followed by user focus and plugin-labeled contributions visible to later hooks. `trim` ignores priorities; `summary` uses them. `AfterAgentCompact` runs synchronously after publication and before sending the request, with an empty summary for trimming. A reset or superseding checkpoint suppresses notification.

Both stages receive speaker, role and text with media placeholders and concise tool summaries. A smaller fallback window can trigger another batch with distinct records, while `BeforeRequest` runs once per request. In-turn tool summaries skip compaction hooks. Internal summary requests skip `BeforeRequest`, `OnResponse` and the modifying hooks.

Installed plugins can take part in `BeforeRun`, `BeforeRequest`, `OnResponse`, and `AfterRun` for conversations and scheduled Agent tasks. Services are discovered once per run and ordered by priority, plugin ID, and route ID. Independent `ai.generate.v2` and `ai.generate.v2.stream` calls run only `BeforeRequest`, `OnResponse` and the matching [text rewriting hook](#modifying-hooks). Reentrant calls into Agent skip hooks.

The system prompt keeps the persona, `skills`, runtime instructions and default plugin injections. `alonabot-agent-official` places `memory` (chat memory) and `profile` (user memory visible for the current speaker) after the current input and before tool exchanges. Chat memory and user memory are labeled by source as reference material. Each inference appends a fresh `datetime` (date, time, weekday and time zone) at the end of the request, after all tool results. Retries and fallback models reuse that timestamp. These sections stay out of chat history. Agent sections use Request scope and an empty RouteID. Disabling `memory_enabled` omits `memory` and `profile`. A chat without chat memory has an empty `memory` section. Empty skills and user memory are omitted. Compression counts the persona and Agent sections as fixed content.

`InjectionChange.Position` selects placement independently of `Scope`. Omit it or use `hook.System` for system instructions. Combine `hook.Run` with `hook.Turn` for retrieval results shared across a turn, after the input. Combine `hook.Request` with `hook.RequestEnd` for live context after tool results and before the clock. Restored `known_formats` follow the current input. Independent generation appends both sections in that order. `SystemText()` joins only the persona and system sections.

Check `in.Meta.InjectionPositions` before using the new positions. On older Agents the SDK's `BeforeAgentRun` and `BeforeAgentRequest` hooks return `FailedPrecondition` for non-system upserts to avoid promoting reference text to system instructions. Plugins may skip unsupported placements. Updates and deletions still match plugin, scope and key. Changing system text, tools or history can shorten the reusable prefix.

Anthropic Messages requests enable automatic caching with top-level `cache_control: {"type":"ephemeral"}`. Cache hits depend on matching prefixes and the model’s minimum cacheable length.

`datetime_prompt` defaults to true for new configurations and preserves explicitly saved values. Each Profile can set `timezone` to an IANA timezone such as `Asia/Shanghai`; an empty value uses the host timezone. When the model creates a cron task with `ScheduleTask` without a timezone, the task uses `timezone`, or UTC if it is empty. Invalid timezones return a configuration error.

`BeforeRun` returns a `*hook.RunRequestPatch` in `RunPatch.Request`. Each of `Messages`, `System`, `Model`, `MaxOutputTokens`, `Fallback` and `Tools` changes only when supplied. Omitted fields retain earlier values. An empty tool selection disables tools. Replacement messages must preserve media positions and roles.

Hooks read the original persona through `RequestView.Persona` and named sections through `Injection(pluginID, key)`. `RequestPatch.Persona` replaces only the current request's persona. Plugins can update their own injections. Run injections last for the run; Request injections last for one request and override matching Run keys for that request. Injections and patches stay in runtime state; history retains the original user input. Retries and fallback models reuse the patched request, with one BeforeRequest and one OnResponse per model request.

A required modifying hook failure ends the operation; conversation replies include its error code. Optional hooks log and skip Unavailable, DeadlineExceeded, and NotFound failures; other failures end the operation. Observer failures log warnings and allow subsequent observers to run. AfterRun receives inputs, ordered model and tool steps, delivery text and message references, and the history-write outcome. An interactive conversation reset through `/new` reports cancellation while retaining delivery facts.

## Modifying hooks

| Hook | When it runs | What it can change |
| --- | --- | --- |
| `RewriteStream` | Before text delivery in conversations, plugin turns, scheduled tasks, `agent.Run` and `ai.generate.v2.stream` | Text |
| `RewriteResponse` | After `ai.generate.v2` succeeds, before `OnResponse` | Text |
| `BeforeToolCall` | Before argument validation, tool policy, user confirmation and execution | Arguments, or block the call |
| `AfterToolCall` | After a tool succeeds or fails, before the model receives the result | Text shown to the model and the history summary |

The admission, ordering and failure rules above apply to all four hooks. Internal requests such as summaries and image descriptions skip them.

For each request that produces text, `RewriteStream` receives one `Start`, `Delta` calls and one `End`. Requests without text skip it. The Agent merges chunks before calling the hooks. Chats that cannot edit messages and scheduled tasks get a single `Delta` with the complete text. Elsewhere the first text is processed at once, then at most once per second, and remaining text is processed as soon as the model requests a tool or finishes. On failure, cancellation or interruption by follow-up input, unprocessed text is discarded and started hooks that have not received `End` receive one `Abort` instead. The Agent stores `State` per hook and request. The joined output of one hook becomes a single `Delta` for the next, or none if it is empty. To handle a word split across batches, keep the trailing fragment in `State` and emit it at `End`. Text from `End` arrives before any tool runs. Model retries and fallbacks happen before rewriting, so output is never repeated. History, later requests and `OnResponse` use the rewritten text, while execution traces keep the original. Removing all text ends the turn silently without an empty-reply notice. Each call crosses a process boundary.

`BeforeToolCall` covers plugin tools, MCP, built-in tools and platform actions. `CallDeferred` triggers it for the actual target. Each hook reads arguments edited by the previous one, and the result still goes through the usual validation, policy and confirmation. The first `Block` wins. The model receives `PERMISSION_DENIED` with `Reason`, and the call counts toward the per-turn tool limit. With `Terminate`, the remaining calls in the batch are skipped and no further model request is made, unless follow-up input is pending.

`AfterToolCall` replaces only `Text`. `Raw`, `Failure`, delivery receipts, images and execution traces stay unchanged (`Raw` may be empty for built-in and MCP tools), and blocked or skipped calls do not trigger it. If the hook fails, the turn ends and history keeps a short note instead of the unfiltered result. Tool definitions returned by `ToolSearch` come from the trusted catalog. To hide a tool, narrow `Tools` in `BeforeRun`.

## Ending the turn from a tool

A tool that has already delivered its result to the user, such as one that posts a picture, can call `ToolContext.Terminate()` on success to save a model request. Query tools should let the model interpret the result. Every call in the batch must succeed and request termination, and pending follow-up input is still processed. Ending this way shows no empty-reply notice. History records when nothing was delivered.

`Content` preserves part order. Media metadata is read-only and excludes tokens. Keep media positions and roles when editing messages. `Replay` is keyed by tool call ID.
