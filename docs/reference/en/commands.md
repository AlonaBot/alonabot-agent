# Commands

[简体中文](../zh-CN/commands.md) · [Index](README.md)

The Agent is enabled by default. Administrators can use `/agent off` and `/agent on` or the **Enable Agent** switch in **Profiles → AI** for all chats using the current profile. Turning it off stops `/ask`, automatic replies, button follow-ups, and scheduled turns for those chats.

Send `/ask Hello` to start a conversation, and `/new` (aliases `/reset`) to clear the current conversation. The current Profile's `triggers` controls free conversation: `mention`, `wake_word`, and `private`; the default is `["private", "mention"]` (private chats and group mentions or replies). Explicitly saved values are preserved, including `[]` to stop automatic replies while keeping `/ask` available. `wake_words` supplies wake words. Administrators can use `/provider` to list or choose a chat model, `/persona` to list or choose a persona, and `/profile` to view or select a configuration profile.

Use `/provider` to list chat models in configuration order, starting at 1. Select a model with `/provider 1`, `/provider main` or `/provider direct/main`. Check the list again after reordering models. An exact numeric name takes priority over a number. Use the full name if they conflict.

`/persona name` and `/provider name` change the Agent settings shared by profiles using the same preset. Changes to the base configuration take effect after reload. The reply shows how many profiles and chats are affected. Changes to a named preset take effect immediately. The reply shows the preset name and the number of affected chats.

Use `/think` to show the thinking level of the current chat model and the levels it declares, `/think high` to select one, and `/think reset` to restore the model default. A level that the model does not declare is rejected with the available options. The choice is stored per conversation and model, so `/new` keeps it and a fallback model uses its own level or default. Only reasoning strength changes; thinking output is never shown. Models that declare no levels, and protocols that cannot pass one, reply with the reason instead of applying a level.

Groups share a conversation by default (`member_sessions: false`). Only bot administrators can reset it with `/new` (aliases `/reset`), manually compact it with `/compact`, or change the thinking level with `/think`. For other members, `/help` hides these commands. If they send either command or the alias directly, Core rejects it without replying. Group owner or moderator roles alone do not grant these permissions. Users can reset, compact, or change the thinking level of their own private and per-member conversations.

Send `/compact` to process the current conversation manually, or `/compact preserve file paths and delivery receipts` to add priorities for that summary. The reply shows the mode and estimated before/after input tokens. Small compression models process the source in batches. If manual compression fails, the round stops with a specific reason and retains the last effective state. A fixed input that exhausts the budget also stops the request. See [context compression](../../guide/en/principles.md) for automatic fallback rules.

## Checking your task and usage

When no task is available, the command list hides `/stop`, `/queue` and `/busy`. Sending one directly tells you there is no task. `/busy` leaves your policy unchanged.

Use `/status` at any time to see the conversation status, model, persona, thinking level, estimated context usage and message count. While idle, the estimate uses retained history for the current model. Running and queued tasks also show your RunID, phase and follow-up count. Before model selection it estimates retained history; afterwards it estimates the prepared input. During automatic compression, the status shows “compressing context” and the context line shows the pre-compression input estimate. Estimates use K and M in English or 万 and 亿 in Chinese, with at most one decimal place. For example, `400K / 1M tokens (40%)`. An unknown window omits the percentage. Use `/stop` to cancel the turn and keep history, or `/new` to cancel and clear the conversation. Even in shared groups, admins see only their own tasks here.

With Core command permission, use `/usage` (today), `/usage 7d` or `/usage 30d`. The range includes today in the configured `timezone` (host time by default). Core counts your chat, speech recognition, speech synthesis, embedding, reranking and decision requests across conversations on this instance. It groups them by the provider and model used. Input includes cache reads and writes; output includes reasoning. Request and token counts use exact values with thousands separators. A fraction shows reporting coverage. Unreported counts appear separately from zero.

## Changing a task in progress

A one-off command overrides your saved choice for this chat, which overrides the Profile. Both the menu and execution check the current actor and task. Quoting someone grants no control over their work.

- `/busy` shows your policy, phase and queue size. `/busy auto|queue|steer|interrupt` saves your choice; `/busy reset` restores the Profile. Core command permissions govern access.
- `/queue` shows your queue size. `/queue text` starts a separate turn after the current task.
- `/steer Send it to Lee instead` redirects your task. A running tool finishes, pending confirmations expire and remaining calls are skipped. You can include images, quotes and attachments. The Agent explains when the model lacks image support.
- `/interrupt text` cancels and resubmits your pending request before any text or tool call appears. This can cost extra tokens. After that point use `/steer` or `/queue`.
- `/stop` requests cancellation of your task. Bot admins can also stop the current task in a shared group. The Agent waits for the tool result. Check external state if the outcome is unknown. Completed actions and deliveries stand.

`/new` and its aliases cancel old tasks for this history, clear its queue and prevent late writes.
