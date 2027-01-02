# Conversation flow

[简体中文](../zh-CN/workflow.md) · [Index](README.md)

## Conversations and models

The Agent is enabled by default. Administrators can use `/agent off` and `/agent on` or the **Enable Agent** switch in **Profiles → AI** for all chats using the current profile. Turning it off stops `/ask`, automatic replies, button follow-ups, and scheduled turns for those chats.

Send `/ask Hello` to start a conversation, and `/new` (aliases `/reset`) to clear the current conversation. The current Profile's `triggers` controls free conversation: `mention`, `wake_word`, and `private`; the default is `["private", "mention"]` (private chats and group mentions or replies). Explicitly saved values are preserved, including `[]` to stop automatic replies while keeping `/ask` available. `wake_words` supplies wake words. Administrators can use `/provider` to list or choose a chat model, `/persona` to list or choose a persona, and `/profile` to view or select a configuration profile.

Use `/think` to show the thinking level of the current chat model and the levels it declares, `/think high` to select one, and `/think reset` to restore the model default. A level that the model does not declare is rejected with the available options. The choice is stored per conversation and model, so `/new` keeps it and a fallback model uses its own level or default. Only reasoning strength changes; thinking output is never shown. Models that declare no levels, and protocols that cannot pass one, reply with the reason instead of applying a level.

Groups share a conversation by default (`member_sessions: false`). Only bot administrators can reset it with `/new` (aliases `/reset`), manually compact it with `/compact`, or change the thinking level with `/think`. For other members, `/help` hides these commands. If they send either command or the alias directly, Core rejects it without replying. Group owner or moderator roles alone do not grant these permissions. Users can reset, compact, or change the thinking level of their own private and per-member conversations.

Free conversations follow path commands, registered regex and text commands, the Agent, Raw handlers, and remaining message events. Once the Agent accepts a conversation, it stops further propagation to avoid duplicate replies from repeaters or other listeners. If triggers do not match or no default chat model is available, later plugins continue. Model failures after acceptance are reported by the Agent. Use a Core build containing this dispatch-order fix as well.

The Agent responds to a bare group mention by default. Set `respond_to_bare_mention` to `false` in a Profile to skip it before a run starts or history is written. Mentions with text, images, attachments or references still follow `triggers`. Blank private messages are ignored. The model receives the event speaker ID, display name and timestamp. Enable `show_group_name` to include the group title as well (off by default).

In the header of a quoted or forwarded message, `self=true` means this bot account sent the message. Other plugins can send messages from the same account, so the marker alone does not establish whether the Agent generated the content.

With `member_sessions` enabled, each member has separate history (including summaries) and user memory. **Chat memory remains shared across the group.**

## Choosing a reply format and changing messages

Try “Send the image Sam just posted once more, image only.” The AI chooses the reply content, mentions and quotes. Even when you start with `/ask`, AI replies have no automatic mention, quote or prefix. Interactive replies keep the long-message forwarding threshold. Command feedback still follows the configured reply settings. When a rich message completes the request, the model can use `terminate` to finish after confirmed delivery without an extra “Sent” message.

To correct or retract a message, quote it and describe the change, for example “Change the time in this message to Friday at 3 pm.” `edit_message` edits one text message in place. `delete_message` can retract several messages. The Agent checks history or asks you to clarify ambiguous targets. Retraction requires confirmation by default. Editing is allowed by default. Administrators can change either policy. Platform support and bot permissions also apply. Check each retraction separately and review the chat if the outcome is unknown. See [message tools and permissions](../../reference/en/tools.md).

## When a task stops or returns no reply

If the model returns an empty response and nothing was delivered during the turn, the Agent sends a notice. You won’t get this notice after a progress update or a `send_message` delivery, after a plugin tool posts to the current chat, when a tool or hook ends the turn, or when a plugin requests silence. You still get it if the plugin’s message failed, has an unknown outcome or went to another chat. An internal error before the first reply triggers a short failure message. If it says some actions may already have been performed, check the results before starting the task again.

After `/stop`, you can still refer to your request in a follow-up. History distinguishes a user stop, a plugin cancellation, a failed model request and an empty response. It includes only confirmed output. `/new` clears the conversation and discards any later results from older turns.

If a reload interrupts a task, the Agent temporarily stores your input and confirmed delivery records locally, excluding unsent drafts. At startup, the new instance adds your input, confirmed output and the reason for the interruption to history. It sends a notice only if you received no messages during the turn. It deletes the local record on success and retries unfinished cleanup at the next startup. It won’t rerun the task.

If you cancel a running scheduled task, its history records the request, any delivered messages and your cancellation. You won’t receive a failure or reload notice. When a scheduled task fails, its target chat receives a notice with the task ID. If permission is denied, the chat is missing or the notice fails to send, administrators can check the logs for that ID.

## Upgrade note: 15 seconds for group follow-ups by default

For 15 seconds from execution start, the initiator can add “Send it to Lee instead” without another mention. Set `follow_up_seconds` to `0` to disable this. Platforms that only deliver mentions still require one. Normal triggers apply outside the window, to other members and in private chats. Shared histories run serially; `member_sessions` lets different members run in parallel.

With `merge_messages` enabled, mention the bot, then send text, a picture and a question. The Agent preserves quotes, mentions and attachments in message order. Only the same sender in the same instance and chat restarts the quiet timer. The maximum starts at the first message. Bare mentions are evaluated after collection. Control commands stay separate.

By default, `auto` resubmits a pending request with your extra input. If a spreadsheet is being built, the Agent keeps it, skips sending to the old recipient and reassesses authorization. If a reply has started, it stops the old output and carries forward only confirmed text and delivery status. See [controls](../../reference/en/commands.md).

## Quoted nodes and images

Reply to a message with `/ask What is in this image?`, or ask through free conversation, to give the model both the current question and the quoted text and images. `/ask` takes its question from command arguments and its reference from the original event. Ordinary triggers and forwarded nodes share the same input reader, preserving authors, timestamps, and image source paths. Quoted authors identify content sources; permissions continue to use the current initiating user.

Telegram uses a reply snapshot from the same chat and topic. OneBot 11 queries the original message through Core and verifies its message ID and conversation. Quoted images are opened through `media.Open`; attachment paths such as `message[1].reference.nodes[0].chain[0]` can be reused as `attachment` sources in this round's `send_message`.

Models configured for image input receive the actual images and their source mapping. Text models receive captions with node paths. History retains node text and image ownership; expired image caches retain the original paths with an unavailable marker.

At compression checkpoints the Agent removes covered images and keeps available originals within the latest three image numbers. Between checkpoints it keeps up to six historical originals. If a new upload would exceed six, the Agent keeps the three newest originals, including the new images, and replays older ones as placeholders with source paths. The next request rebuilds the affected prefix, which stays stable until the next eviction or compression.

When you send a GIF, the model sees one PNG up to 1024 pixels per side. For animations, the Agent composites frames using their offsets, transparency and disposal methods. It keeps all decoded frames if there are 9 or fewer. For longer sequences, it samples 4 evenly spaced frames including the first and last, removes duplicate thumbnails, then adds the frame most different from its nearest match in the selection until it has 9 frames or no distinct thumbnails remain. The grid reads chronologically from left to right, then top to bottom. Vision models, `image_caption_model` and history replay treat the GIF as one image. The legend gives the total frame count and reading order. Older cached GIFs are converted on replay.

Each GIF may be up to 32 MiB with a canvas of up to 16,777,216 pixels. Decoding starts at the beginning and stops at 1,024 frames or 67,108,864 cumulative frame pixels, whichever comes first. If frames remain, the legend identifies the decoded portion. Corrupt files and oversized files or canvases produce a media error.

Partial reference reads retain the current question, readable content, and missing-content details with paths in the model input. The Agent reads each direct quote and leaves quotes inside it unopened. If the Agent cannot read a directly attached image or merged forward, it reports the error and skips the model call.

## Scheduled task targets

Tasks can have a name so you can recognize them in the list; the Agent names tasks it creates in chat. When creating or editing a task in WebUI, enter a complete SID as the target, such as `tg1:group:-100123#45`, including the optional topic in the same field. Existing schedules remain in place. Positive legacy Telegram IDs identify private chats. For negative IDs, the Agent asks Telegram whether the target is a group or channel when the task runs, before sending. The list and editor show the saved instance, chat ID, and any topic. The editor leaves the SID blank until you enter the complete target. The Agent continues to use its existing internal keys for history, images, and chat memory.

If the lookup fails, the Agent returns and logs the original error. Recurring tasks keep their schedules and try the lookup again at the next run. Core consumes a one-time task when it fires, so a failed lookup ends the task without a retry.

## Plugin model services and built-in memory

[Plugin model services and built-in memory](../../reference/en/model-services.md)
