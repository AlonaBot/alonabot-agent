# Using the Agent

[简体中文](usage.zh-CN.md)

After installation, add a provider in the WebUI model settings with a name, protocol, base URL, and API key. Add a chat model referencing that provider and select it as `chat_model`. Provider protocols are `openai`, `openai-compatible`, `anthropic-messages`, `openai-responses`, `gemini-generate-content`, and `ollama-chat`. [plugin_config_schema.json](../plugin_config_schema.json) defines the configuration.

## Conversations and models

Send `/ask Hello` to start a conversation, and `/new` (alias `/reset`) to clear the current conversation. The current Profile's `triggers` controls free conversation: `mention`, `wake_word`, and `private`; the default is `["private", "mention"]` (private chats and group mentions or replies). Explicitly saved values are preserved, including `[]` to disable free conversation. `wake_words` supplies wake words. Administrators can use `/agent on` and `/agent off` to toggle free conversation, `/provider` to list or choose a chat model, `/persona` to list or choose a persona, and `/profile` to view or select a configuration profile.

Groups share a conversation by default (`member_sessions: false`). Only bot administrators can reset it with `/new` (alias `/reset`) or manually compact it with `/compact`. For other members, `/help` hides both commands. If they send either command or the alias directly, Core rejects it without replying. Group owner or moderator roles alone do not grant these permissions. Users can reset or compact their own private and per-member conversations.

Add keys to each provider's `api_keys` in priority order, for example `[{"key":"primary"},{"key":"backup"}]`. All providers except Ollama require at least one nonempty key. The default `key_order` is `ordered`, starting with the first available key. With `round_robin`, requests to the same provider rotate their starting key. Retryable failures advance to the next key. Each chat model shares its provider's `max_attempts` across all keys (default 3, minimum 1, including the first call). With two available keys and three attempts, ordered mode tries 1, 2, 1.

Global `cooldown_enabled` defaults to true. Each provider's `cooldown` can `inherit` this setting (default) or override it with `enabled` or `disabled`. When enabled, an HTTP 429 with a recovery time suspends that provider, key and model combination until then. Without a recovery time, key switching only affects the current request. Rotation and cooldown state reset on restart.

When all keys are cooling down or retryable failures exhaust the budget, Agent tries `fallback_chat_models` in order, using each model's own budget and context window. It skips models whose `input_modalities` do not cover the request's media. Delivery of text or a tool call stops automatic replay. For `llm.Generate`, `agent.Run` and their streaming variants, leaving `Model` empty enables fallback. An explicit `Model` requires `Fallback: true` to enable it.

`image_caption_model` selects a chat model that accepts images; leave it empty to retain image placeholders. `image_caption_prompt` supplies caption instructions. Fields marked `profile` in the schema support Profile overrides.

Free conversations follow path commands, registered regex and text commands, the Agent, Raw handlers, and remaining message events. Once the Agent accepts a conversation, it stops further propagation to avoid duplicate replies from repeaters or other listeners. If triggers do not match or no default chat model is available, later plugins continue. Model failures after acceptance are reported by the Agent. Use a Core build containing this dispatch-order fix as well.

## Context compression

Set each chat model's context capacity in **Models → Edit model** using the provider's published token capacity. It must exceed the maximum output tokens. Zero means unknown: the Agent keeps the existing `history_entries` limit (default 20), warns in logs and WebUI, and requires capacity before manual compression.

In **Profiles → AI → Context compression**, choose `summary` (default) to preserve older context in a rolling summary, or `truncate` to remove older complete turns from model input. `history_entries` also limits truncate mode. `compression_model` may name another chat model; leaving it empty uses the actual model selected for this request, including a fallback. Set that compression model's capacity too. `compression_prompt` supplies preservation priorities.

The input budget is context capacity minus this request's maximum output tokens. Automatic processing checks each model request, including tool iterations and fallback attempts, at `compression_threshold` (default 80%, range 51–99), aiming for 50% of the input budget. Fixed instructions, memory snapshots, and current user input stay intact; when they occupy more than the target, the Agent uses half the remaining budget for older context. Token estimates include tool schemas, results, protocol replay and images, and rise when actual usage exceeds the estimate.

Send `/compact` to process the current conversation manually, or `/compact preserve file paths and delivery receipts` to add priorities for that summary. The reply shows the mode and estimated before/after input tokens. Small compression models process the source in batches. If a summary fails, is empty or truncated, or does not reduce the context, the round stops with a specific reason and retains the last effective state. A fixed input that exhausts the budget also stops the request.

Core retains original conversation entries alongside separate compression checkpoints, which later turns and process restarts reuse. The conversation page labels checkpoints with their mode and covered sequence. Raw tool results stay in the current run; their compressed view preserves call/result pairing and avoids repeating executed tools. `/new` clears original entries and checkpoints and invalidates compression already in progress. Scheduled conversations use the same mechanism.

## Quoted nodes and images

Reply to a message with `/ask What is in this image?`, or ask through free conversation, to give the model both the current question and the quoted text and images. `/ask` takes its question from command arguments and its reference from the original event. Ordinary triggers and forwarded nodes share the same input reader, preserving authors, timestamps, and image source paths. Quoted authors identify content sources; permissions continue to use the current initiating user.

Telegram uses a reply snapshot from the same chat and topic. OneBot 11 queries the original message through Core and verifies its message ID and conversation. Quoted images are opened through `media.Open`; attachment paths such as `message[1].reference.nodes[0].chain[0]` can be reused as `attachment` sources in this round's `SendMessage`.

Models configured for image input receive the actual images and their source mapping. Text models receive captions with node paths. History retains node text and image ownership; expired image caches retain the original paths with an unavailable marker.

Discovering models for a configured provider syncs its capabilities. Use `POST /models/capabilities/sync` to sync all models and `GET /models/capabilities` to inspect effective values and sources. Manual settings take precedence over provider declarations, then models.dev. For ambiguous matches, use `GET /models/catalog/search?q=model` to find a full ID, set `catalog_entry`, and sync again.

- `context_window` and `max_output_tokens` default to `0` for automatic resolution. An unknown window uses the history entry count. An unknown output limit uses 2048 tokens. Set `max_output_tokens: 2048` to pin that limit. Migration removes `max_tokens`, copying its value only when it differs from 2048 and the new key is absent.
- `tool_call` and `structured_output` are for display only. The default `auto` uses synced values. Choose `supported` or `unsupported` to override them.

`models[].input_modalities` defaults to `[]` for automatic resolution. Use `["text"]` alone for text only, or combine `image`, `file`, `video`, and `audio` with implicit text support. Legacy `image_input: true` becomes `["image"]`. Providers currently accept user images directly. Conversations retain text placeholders for files, video and audio.

Set `image_max_edge` in pixels to resize only oversized request copies. The default of 0 disables resizing. History retains originals. Fallback and caption models use their own settings. `image_format` accepts `jpeg`, `png`, or the default `keep`. With `keep`, JPEG and PNG retain their format; WebP and the first frame of a GIF become PNG with transparency or JPEG otherwise. `image_quality` applies only to JPEG (1–100, default 85).

Send a static or animated GIF just like any other image. Static GIFs are converted to PNG; animated GIFs are composited with frame offsets, transparency and disposal, then sampled evenly from first to last into a grid of up to four keyframes, ordered left to right and top to bottom. The PNG stays within 1024 pixels per side. Each GIF remains one image for vision models, `image_caption_model` and history replay, including older cached GIFs. GIF inputs are limited to 32 MiB, 16,777,216 canvas pixels, 256 frames and 67,108,864 total decoded frame pixels; malformed or oversized inputs return a media error.

Partial reference reads retain the current question, readable content, and missing-content details with paths in the model input. The Agent reads each direct quote and leaves quotes inside it unopened. If the Agent cannot read a directly attached image or merged forward, it reports the error and skips the model call.

## Scheduled task targets

When creating or editing a task in WebUI, enter a complete SID such as `tg1:group:-100123#45`, including the optional topic in the same field. Existing schedules remain in place. Positive legacy Telegram IDs identify private chats. For negative IDs, the Agent asks Telegram whether the target is a group or channel when the task runs, before sending. The list and editor show the saved instance, chat ID, and any topic. The editor leaves the SID blank until you enter the complete target. The Agent continues to use its existing internal keys for history, images, and chat notes.

If the lookup fails, the Agent returns and logs the original error. Recurring tasks keep their schedules and try the lookup again at the next run. Core consumes a one-time task when it fires, so a failed lookup ends the task without a retry.

## Tools and extensions

Tool search is enabled by default. Turn off `tool_search` in **Profiles → AI → Tools** or the Agent configuration; each Profile can override it. Interactive conversations use their session Profile, while scheduled runs use the scheduler's default Profile. Available built-ins (Shell, Memory, SendMessage, GetMessageFormat, Skill and the three task tools) remain directly callable. Plugins can use `Visible()` to make a tool directly callable or `Visible(check)` to do so for matching callers. Administrators can still disable these tools through tool policies. For deferred tools, the system prompt lists only names and short descriptions. `ToolSearch` loads exact names with `select:Name1,Name2`, searches English or Chinese keywords (including `+required` terms), or browses with `*` or an empty query. Use `cursor` and `max_results` for pagination. Loaded definitions remain available until the turn ends. Turning search off provides all schemas immediately. External names use `plugin__<plugin>__<tool>` or `mcp__<server>__<tool>`; permissions retain the original Core operation keys.

Write ordinary multiline replies directly in the response body with actual newlines. Use SendMessage for media, buttons, quotes or forwards; adjacent text parts concatenate inline. Agent completes the current body delivery before any tool call and starts subsequent text separately. Conversation history retains execution status, duration and redacted tool summaries.

Search ignores case and matches readable names, original names, and descriptions, including Chinese word fragments. Name matches receive more weight; ties sort by readable name. For example, `ToolSearch({"query":"calendar event"})` returns and loads up to 5 tools per page with complete descriptions. Continue with the same query and the returned `next_cursor`. The model calls tools using each result's `name` and can try different keywords if nothing matches. Each new message and scheduled run starts a fresh catalog. Search counts toward the existing tool-call step limit, and discovering a tool adds a model round trip.

`GetMessageFormat` inspects the current target's formats, limits, and combinations. Images, video, voice, files, mentions, quotes, forwarded nodes, buttons, and declared Adapter extensions form one logical message in display order for `SendMessage`. The tool submits once. Core checks the message before delivery and returns any rejection or partial receipt.

Media sources are HTTPS URLs, uploaded `media_ref` tokens, or this round's attachment paths, such as `message[0]` or `message[1].nodes[0].chain[2]`. Interactive Core administrators can also use an absolute `local_path`: the Agent shows every full path and the destination, then reads and uploads only after confirmation. Local files require confirmation even under an allow tool policy. Scheduled tasks and other users use the first three sources; scheduled tasks have no current attachments.

Discover extensions by purpose with `GetMessageFormat({"query":"music"})` and follow `next_cursor`. Request a chosen name with `{"type":"name"}` to get every declared version, its fields, and a sendable example. Inspect combinations with `{"type":"buttons","combine_with":["image"]}`. The platform determines album, forward, and button delivery rules.

Scheduled body text uses the limits queried at runtime. History records delivered body text and readable rich summaries in order. Rich summaries contain formats, captions, button labels, and receipts. Receipts preserve each physical delivery's segment indexes, references, errors, and status; only `rejected` and `not_attempted` carry `resend_safe`. Instructions tell the model to report unknown delivery without resending, and to avoid repeating already sent content in the body.

Interactive rich messages use the configured reply behavior, including mentions, quotes, prefixes, and forwarding thresholds. Rich-message sends preserve the original `parts` indexes. If a `BeforeSend` hook changes the message chain, Core rejects the send with `FAILED_PRECONDITION` before platform delivery; the tool result and rich history retain the rejected receipt and error. Body streaming keeps its existing hook behavior.

Link buttons open their URL. Choice buttons submit the visible label as a new turn under the clicking user's current permissions and normal tool confirmation. Clicking an old choice after `/new` still submits ordinary text.

`agent/shell` is available to administrators in interactive conversations. It runs shell commands on the Core host in the Agent's data directory using `sh -c` on Unix or `cmd /C` on Windows, returning complete stdout, stderr, and the exit code as JSON. It follows the call's cancellation and deadline. The WebUI tool settings let administrators choose allow, confirm, or deny.

After starting, the Agent reports its built-in tools to Core, then connects to the configured MCP servers and reports their tools. The catalog is updated when the MCP configuration changes or a server reconnects, so policies can be set in the WebUI tool settings before the first call. Tools set to `deny` are not offered to the model; tools set to `confirm` ask before running. A server that fails to connect does not affect other tools, and its tools are reported after the next conversation turn or a manual reconnect succeeds. Scheduled tasks have no user to confirm with and cannot call MCP tools.

MCP servers are stored in `mcp.json` in the Agent plugin data directory (`<plugin_data>/<agent>/mcp.json`). Add, edit, or delete servers on the MCP page, or edit the file and click Reload. Supported transports are `stdio`, `streamable-http`, and `sse`: configure command, args, and env for stdio, or URL and headers for HTTP/SSE. Secrets in env / headers are stored in plaintext. Agent writes the file with `0600` permissions (read/write for the file owner only). Do not commit this file to a repository or share it. Use trusted services and grant the permissions they need. If the file is missing when the Agent starts, legacy `mcp_servers` configuration and SQLite-managed records are migrated automatically; SQLite wins for duplicate names. Legacy data is retained, and subsequent starts use `mcp.json`.

`skills_dir` selects an optional external skills directory; the managed skills directory is always available. Relative paths use the plugin working directory. The Skills page supports editing and deletion in both directories; use Reload skills after editing files manually. `llm_service_allowed_plugins` selects plugins allowed to call model services and defaults to `["*"]`.

Management pages expose personas, memory, conversations, and usage. Protocol strategies live in `internal/provider/`. The `internal/config/` package manages the model catalog, and `internal/runtime/` runs conversations. See [development](development.md).

## Plugin model services and built-in memory

Plugins can call the Agent task services `agent.Run` (`@agent/agent.run`) and `agent.RunStream` (`@agent/agent.run.stream`), plus the no-tool-loop services `llm.Generate` (`@agent/llm.generate`), `llm.GenerateStream` (`@agent/llm.generate.stream`), and `llm.Embed` (`@agent/llm.embed`) through the SDK. These services support reentrant calls. Agent tasks use the caller's accessible tool catalog; a nil `Tools` uses the full catalog and an empty names list disables tools. Independent model-service access shares `llm_service_allowed_plugins`, including `*`.

`agent.GetContext` (`@agent/agent.context`) reads one conversation without starting a run or writing history. An empty `Session` inherits the caller's chat, and a caller without a chat receives `FailedPrecondition`. `hook_allowed_plugins` gates the call: a plugin outside the list receives `PermissionDenied`, clearing the list disables reads for every plugin, and a Core call without a caller is denied too. The result carries the persona identifier and prompt, the configured model, the last model that served a request, and an empty reasoning effort because this Agent does not expose a thinking level. Persona and model fields come from the calling profile, not from the profile of a session named in `Session`.

`RecentMessages` and `Summary` are a text view of what the next round sends to the model. Images become placeholder text, so media credentials never reach plugins, and `Summary` stays empty when the chat model has no configured `context_window`, matching the round that then sends history without a summary. `ArchiveAvailable` reports whether Core message archiving is enabled for the chat, and archived messages follow the same recent window and deduplication as public group context, so a chat with archiving turned off returns none. Another chat's `Session` is accepted only for a group chat and reads that chat's archive window alone; a private-chat or other non-group session returns `Unsupported`. History and summaries are read only from the caller's own chat, and with `member_sessions` the member identity comes from the trusted call context.

Pass ordered tokens and MIME types in `llm.Message.Media`. Use incoming tokens or upload with `media.Upload`; the SDK grants access. Images precede text in each message. Captioning adds one `image_caption_model` call per image. Missing required caption models and file, video or audio inputs return `FailedPrecondition` naming the model and modality.

Generation uses `chat_model` when `Model` is empty. Stream callbacks receive the same `RequestID` and a `Sequence` starting at zero. On success, response `Text` concatenates delivered deltas. A callback error cancels the request and returns delivered text with the error.

Select an `embedding` model as the global `embedding_model`, then call `llm.Embed(ctx, llm.EmbedRequest{Inputs: []string{"first", "second"}})`. Response `Vectors` follow input order, `Model` names the actual configured model, and `InputTokens` is present when the provider reports usage. Requests may explicitly set `Model`; an empty model without a configured default returns `FailedPrecondition`. `embedding_model` is global only. Calling plugins must rebuild their vector index after changing models.

`memory_enabled` defaults to true and supports Profile overrides. When false, the round's tool catalog hides memory and direct calls return `FailedPrecondition` (`built-in memory is disabled`). Conversations and `/compact` skip user profiles and existing memory snapshots, and stop writing new snapshots. Stored data stays intact and becomes available again when memory is enabled.

## Runtime logs

INFO records summarize model requests, completion time and usage, and tool invocation starts and completions. Request bodies, model output, tool arguments and results are omitted. Failure records retain an error classification or specific error; MCP errors retain credential redaction. Expand **Details** in Core's log page to inspect structured fields and use Trace to connect events, model requests, tools and sends.

## AI hooks and prompt sections

`BeforeRun` and `BeforeRequest` expose only modality, MIME, size and filename. Keep media message positions and roles when replacing messages. Agent retains the original grants.

Automatic compaction (`auto`) and `/compact` (`manual`, Session only, no RunID) follow `hook_allowed_plugins`. Each batch calls `BeforeCompact` synchronously. Summary priorities follow `compression_prompt`, user focus, then plugin-labeled contributions visible to later hooks. `trim` ignores priorities; `summary` uses them. `AfterCompact` runs synchronously after publication and before sending the request, with an empty summary for trimming. A reset or superseding checkpoint suppresses notification.

Both stages receive speaker, role and text with media placeholders and concise tool summaries. A smaller fallback window can trigger another batch with distinct records, while `BeforeRequest` runs once per request. In-turn tool summaries skip compaction hooks. Internal summary requests skip `BeforeRequest` and `OnResponse`.

Installed plugins can take part in `BeforeRun`, `BeforeRequest`, `OnResponse`, and `AfterRun` for conversations and scheduled Agent tasks. `hook_allowed_plugins` lists the admitted plugins and defaults to `["*"]`, which admits all of them. List specific plugin IDs to restrict access, or clear the list to turn AI hooks off. Services are discovered once per run and ordered by priority, plugin ID, and route ID. Independent `llm.generate` and `llm.generate.stream` calls run only BeforeRequest and OnResponse. Reentrant calls into Agent skip hooks.

The system prompt contains the original persona, followed by sections owned by `alonabot-agent-official`: `skills` (skill instructions), `memory` (the built-in memory snapshot frozen on the first turn of this history key), and `profile` (the current user profile). Plugin injections follow, with `datetime` (current date, time, weekday, and timezone) last. Agent sections use Request scope and an empty RouteID. Disabling `memory_enabled` omits `memory`; empty skills and profiles are omitted. The snapshot remains stored in history and is presented to the model as a system section. Compression counts the persona and Agent sections as fixed content.

`datetime_prompt` defaults to true for new configurations and preserves explicitly saved values. Each Profile can set `timezone` to an IANA timezone such as `Asia/Shanghai`; an empty value uses the host timezone. Invalid timezones return a configuration error.

The Agent responds to a bare group mention by default. Set `respond_to_bare_mention` to `false` in a Profile to skip it before a run starts or history is written. Mentions with text, images, attachments or references still follow `triggers`. Blank private messages are ignored. The model receives the event speaker ID, display name and timestamp. Enable `show_group_name` to include the group title as well (off by default).

Enable `group_context` in a Profile (off by default) to include recent archived group messages in group conversations and scheduled group tasks. This requires Core message archiving. Each request includes up to 10 complete messages from the same session in the last 10 minutes, newest first for selection, with a total budget of 2,048 characters. This context stays out of saved history. `/new` resets the starting point for that conversation. With `member_sessions` enabled, each member has separate history (including summaries) and a user profile. **Session notes remain shared across the group.**

Hooks read the original persona through `RequestView.Persona` and named sections through `Injection(pluginID, key)`. `RequestPatch.Persona` replaces only the current request's persona. Plugins can update their own injections. Run injections last for the run; Request injections last for one request and override matching Run keys for that request. Injections and patches stay in runtime state; history retains the original user input. Retries and fallback models reuse the patched request, with one BeforeRequest and one OnResponse per model request.

A required modifying hook failure ends the operation; conversation replies include its error code. Optional hooks log and skip Unavailable, DeadlineExceeded, and NotFound failures; other failures end the operation. Observer failures log warnings and allow subsequent observers to run. AfterRun receives inputs, ordered model and tool steps, delivery text and message references, and the history-write outcome. A conversation reset through `/new` reports cancellation while retaining delivery facts.
