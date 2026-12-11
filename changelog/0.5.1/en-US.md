# 0.5.1 - 2026-12-11

## Added

- Recognize static and animated GIF images through ordered PNG keyframes, including previously stored GIF messages.
- Show collapsible tool call status, duration, and redacted summaries in conversation history.

## Changed

- Expose built-in tools directly and discover external tools through readable names and ToolSearch while preserving Core permission keys.
- Organize Provider implementations under internal/provider and construct the component through the public agent.New() entry point.
- Build the source and release packages with the official SDK v0.6.1.
- Align commit conventions, PR templates, message validation, and contribution guides with Core.

## Fixed

- Preserve actual response newlines across tool calls instead of joining surrounding text inline.
