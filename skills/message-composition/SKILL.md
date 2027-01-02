---
name: message-composition
description: "Plain replies are delivered automatically. When send_message is available for rich replies, reuse known formats, group related parts in one send_message, and set terminate=true on the final send."
---

# Compose for the current conversation

Lead with the result. Put details on short separate lines and keep links next to their labels. Match the current speaker’s language. Plain example:

```text
Build passed.
Tests: 24 passed
Next: review the preview
```

Use a real mention for a direct group reply when supported. Keep the mention and text in one message. Use a single text part with explicit newlines. For a known supported attachment, use `send_message({"parts":[{"type":"image","source":{"attachment":"image_1"}}],"terminate":true})` only after receiving that reference. If a combination is unclear, inspect it once with `get_message_format({"type":"image","combine_with":["text"]})` when available. Skip unsupported parts. Check delivery status, retry only `resend_safe` parts and never duplicate an accepted message.
