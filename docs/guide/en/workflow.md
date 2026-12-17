# Conversation flow

[简体中文](../zh-CN/workflow.md) · [Index](README.md)

## Conversations and models

Send `/ask Hello` to start a conversation, and `/new` (alias `/reset`) to clear the current conversation. The current Profile's `triggers` controls free conversation: `mention`, `wake_word`, and `private`; the default is `["private", "mention"]` (private chats and group mentions or replies). Explicitly saved values are preserved, including `[]` to disable free conversation. `wake_words` supplies wake words. Administrators can use `/agent on` and `/agent off` to toggle free conversation, `/provider` to list or choose a chat model, `/persona` to list or choose a persona, and `/profile` to view or select a configuration profile.

Groups share a conversation by default (`member_sessions: false`). Only bot administrators can reset it with `/new` (alias `/reset`) or manually compact it with `/compact`. For other members, `/help` hides both commands. If they send either command or the alias directly, Core rejects it without replying. Group owner or moderator roles alone do not grant these permissions. Users can reset or compact their own private and per-member conversations.

Free conversations follow path commands, registered regex and text commands, the Agent, Raw handlers, and remaining message events. Once the Agent accepts a conversation, it stops further propagation to avoid duplicate replies from repeaters or other listeners. If triggers do not match or no default chat model is available, later plugins continue. Model failures after acceptance are reported by the Agent. Use a Core build containing this dispatch-order fix as well.

## Quoted nodes and images

Reply to a message with `/ask What is in this image?`, or ask through free conversation, to give the model both the current question and the quoted text and images. `/ask` takes its question from command arguments and its reference from the original event. Ordinary triggers and forwarded nodes share the same input reader, preserving authors, timestamps, and image source paths. Quoted authors identify content sources; permissions continue to use the current initiating user.

Telegram uses a reply snapshot from the same chat and topic. OneBot 11 queries the original message through Core and verifies its message ID and conversation. Quoted images are opened through `media.Open`; attachment paths such as `message[1].reference.nodes[0].chain[0]` can be reused as `attachment` sources in this round's `SendMessage`.

Models configured for image input receive the actual images and their source mapping. Text models receive captions with node paths. History retains node text and image ownership; expired image caches retain the original paths with an unavailable marker.

List supported inputs in `models[].input_modalities`: `image`, `file`, `video`, or `audio`. Text is implicit. On load, `image_input: true` becomes `["image"]` and `false` becomes `[]`. An explicit new list wins and the old key is removed. Providers currently accept user images directly. Conversations retain text placeholders for files, video and audio.

Send a static or animated GIF just like any other image. Static GIFs are converted to PNG; animated GIFs are composited with frame offsets, transparency and disposal, then sampled evenly from first to last into a grid of up to four keyframes, ordered left to right and top to bottom. The PNG stays within 1024 pixels per side. Each GIF remains one image for vision models, `image_caption_model` and history replay, including older cached GIFs. GIF inputs are limited to 32 MiB, 16,777,216 canvas pixels, 256 frames and 67,108,864 total decoded frame pixels; malformed or oversized inputs return a media error.

Partial reference reads retain the current question, readable content, and missing-content details with paths in the model input. The Agent reads each direct quote and leaves quotes inside it unopened. If the Agent cannot read a directly attached image or merged forward, it reports the error and skips the model call.

## Scheduled task targets

When creating or editing a task in WebUI, enter a complete SID such as `tg1:group:-100123#45`, including the optional topic in the same field. Existing schedules remain in place. Positive legacy Telegram IDs identify private chats. For negative IDs, the Agent asks Telegram whether the target is a group or channel when the task runs, before sending. The list and editor show the saved instance, chat ID, and any topic. The editor leaves the SID blank until you enter the complete target. The Agent continues to use its existing internal keys for history, images, and chat notes.

If the lookup fails, the Agent returns and logs the original error. Recurring tasks keep their schedules and try the lookup again at the next run. Core consumes a one-time task when it fires, so a failed lookup ends the task without a retry.

## Plugin model services and built-in memory

[Plugin model services and built-in memory](../../reference/en/model-services.md)
