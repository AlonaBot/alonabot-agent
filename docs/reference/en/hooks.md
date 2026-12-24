# AI hooks and prompt sections

[简体中文](../zh-CN/hooks.md) · [Index](README.md)

`BeforeRun` and `BeforeRequest` expose only modality, MIME, size and filename. Keep media message positions and roles when replacing messages. Agent retains the original grants.

Automatic compaction (`auto`) and `/compact` (`manual`, Session only, no RunID) follow `hook_allowed_plugins`. Each batch calls `compact.Before` synchronously. Summary priorities follow `compression_prompt`, user focus, then plugin-labeled contributions visible to later hooks. `trim` ignores priorities; `summary` uses them. `compact.After` runs synchronously after publication and before sending the request, with an empty summary for trimming. A reset or superseding checkpoint suppresses notification.

Both stages receive speaker, role and text with media placeholders and concise tool summaries. A smaller fallback window can trigger another batch with distinct records, while `BeforeRequest` runs once per request. In-turn tool summaries skip compaction hooks. Internal summary requests skip `BeforeRequest` and `OnResponse`.

Installed plugins can take part in `BeforeRun`, `BeforeRequest`, `OnResponse`, and `AfterRun` for conversations and scheduled Agent tasks. `hook_allowed_plugins` lists the admitted plugins and defaults to `["*"]`, which admits all of them. List specific plugin IDs to restrict access, or clear the list to turn AI hooks off. Services are discovered once per run and ordered by priority, plugin ID, and route ID. Independent `ai.generate` and `ai.generate.stream` calls run only BeforeRequest and OnResponse. Reentrant calls into Agent skip hooks.

The system prompt keeps the persona, `skills`, runtime instructions and plugin injections. `alonabot-agent-official` places `memory` (chat memory), `profile` (user memory visible for the current speaker) and `datetime` (date, time, weekday and time zone) after the current input and before tool exchanges. Chat memory and user memory are labeled by source as reference material. These request-only sections are read once per turn and reused across retries and tool calls. Agent sections use Request scope and an empty RouteID. Disabling `memory_enabled` omits `memory` and `profile`. A chat without chat memory has an empty `memory` section. Empty skills and user memory are omitted. Compression counts the persona and Agent sections as fixed content.

Anthropic Messages requests enable automatic caching with top-level `cache_control: {"type":"ephemeral"}`. Cache hits depend on matching prefixes and the model’s minimum cacheable length.

`datetime_prompt` defaults to true for new configurations and preserves explicitly saved values. Each Profile can set `timezone` to an IANA timezone such as `Asia/Shanghai`; an empty value uses the host timezone. When the model creates a cron task with `ScheduleTask` without a timezone, the task uses `timezone`, or UTC if it is empty. Invalid timezones return a configuration error.

`BeforeRun` returns a `*hook.RunRequestPatch` in `RunPatch.Request`. Each of `Messages`, `System`, `Model`, `MaxOutputTokens`, `Fallback` and `Tools` changes only when supplied. Omitted fields retain earlier values. An empty tool selection disables tools. Replacement messages must preserve media positions and roles.

Hooks read the original persona through `RequestView.Persona` and named sections through `Injection(pluginID, key)`. `RequestPatch.Persona` replaces only the current request's persona. Plugins can update their own injections. Run injections last for the run; Request injections last for one request and override matching Run keys for that request. Injections and patches stay in runtime state; history retains the original user input. Retries and fallback models reuse the patched request, with one BeforeRequest and one OnResponse per model request.

A required modifying hook failure ends the operation; conversation replies include its error code. Optional hooks log and skip Unavailable, DeadlineExceeded, and NotFound failures; other failures end the operation. Observer failures log warnings and allow subsequent observers to run. AfterRun receives inputs, ordered model and tool steps, delivery text and message references, and the history-write outcome. An interactive conversation reset through `/new` reports cancellation while retaining delivery facts.
