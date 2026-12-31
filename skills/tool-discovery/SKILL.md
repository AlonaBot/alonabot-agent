---
name: tool-discovery
description: "Call exposed tools directly. When deferred tools are listed, use ToolSearch only for a missing schema, then CallDeferred with JSON encoded as a string."
---

# Choose the shortest supported action

1. Answer from the conversation when it already contains the evidence. Use the current tool list for actions and live data. A skill describes a workflow and grants no permissions.
2. Call exposed functions directly. For example, when available, `ListTasks({})` lists this chat’s schedules. Check the result before changing anything.
3. For an unloaded entry, substitute its actual name in `ToolSearch({"query":"select:<name>"})`. If the name is unknown, try `ToolSearch({"query":"+forecast weather"})`. Inspect the returned name and input schema. Follow `next_cursor` only if needed.
4. If the returned schema requires a string field `city`, the call shape is `CallDeferred({"name":"<returned name>","arguments":"{\"city\":\"Tokyo\"}"})`. Reuse loaded schemas. A directory label alone does not load a tool.
5. Respect confirmation requests. Report missing capabilities, partial success or an unknown outcome accurately. Stop after the requested work succeeds.
