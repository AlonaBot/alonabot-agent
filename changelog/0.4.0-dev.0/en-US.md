# alonabot-agent 0.4.0-dev.0 - Unreleased

### Added

- `/ask` and free conversation read quoted text and images with source mapping, vision/caption input, and history; partial reads preserve the question, valid content, and specific missing-content details.
- Rich messaging through `send_message` and on-demand format discovery through `get_message_format`, including declared platform extensions, forwarded nodes, and visible choice buttons.
- Attachment reuse and administrator-confirmed local file uploads. Local file reads always require confirmation, including under an allow sending policy.

### Changed

- Interactive and scheduled conversations deliver body segments around rich messages and retain ordered text summaries and complete delivery receipts in history.
- Rich-message sends reject `BeforeSend` chain changes before platform delivery, preserving receipt indexes for the original `parts` and retaining the rejected result and error in history.
- Scheduled body splitting uses the target's current outbound description. This candidate requires the Core SDK outbound description, message check, required confirmation, original segment index, and inbound reference snapshot APIs.
