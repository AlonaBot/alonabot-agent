# Commands

[简体中文](commands.zh-CN.md) · [Index](../README.md)

Send `/ask Hello` to start a conversation, and `/new` (alias `/reset`) to clear the current conversation. The current Profile's `triggers` controls free conversation: `mention`, `wake_word`, and `private`; the default is `["private", "mention"]` (private chats and group mentions or replies). Explicitly saved values are preserved, including `[]` to disable free conversation. `wake_words` supplies wake words. Administrators can use `/agent on` and `/agent off` to toggle free conversation, `/provider` to list or choose a chat model, `/persona` to list or choose a persona, and `/profile` to view or select a configuration profile.

Groups share a conversation by default (`member_sessions: false`). Only bot administrators can reset it with `/new` (alias `/reset`) or manually compact it with `/compact`. For other members, `/help` hides both commands. If they send either command or the alias directly, Core rejects it without replying. Group owner or moderator roles alone do not grant these permissions. Users can reset or compact their own private and per-member conversations.

Send `/compact` to process the current conversation manually, or `/compact preserve file paths and delivery receipts` to add priorities for that summary. The reply shows the mode and estimated before/after input tokens. Small compression models process the source in batches. If a summary fails, is empty or truncated, or does not reduce the context, the round stops with a specific reason and retains the last effective state. A fixed input that exhausts the budget also stops the request.
