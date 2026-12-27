# Unreleased

## Added

- `DeleteMessage` can retract one or more verified messages in the current chat. `EditMessage` changes one message’s text in place. `agent/delete_message` defaults to `confirm` and `agent/edit_message` defaults to `allow`. Administrators can change or disable each operation. Platform support and bot permissions still apply.
- `SendMessage` accepts `terminate`. When every call in a batch succeeds and requests termination, the Agent skips the next model request. An image-only reply can end with the image. Partial delivery, rejection and unknown outcomes return to the model for handling.

## Changed

- The model chooses mentions and quotes for AI text and rich messages. Core no longer adds automatic mentions, quotes or prefixes to these replies. Interactive replies keep the long-message forwarding threshold. Command feedback can still use configured decorations.
