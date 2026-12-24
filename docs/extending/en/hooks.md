# Register a hook

[简体中文](../zh-CN/hooks.md) · [Index](README.md)

Allow the caller in hook_allowed_plugins. Register a modifier and observer during setup.

~~~go
p.AgentHook(hook.BeforeRequest, "semantic_memory").Handle(beforeRequest)
p.AgentObserver(hook.AfterRun, "capture").Handle(afterRun)
~~~

Follow [TestAgentHooks](../../../tests/agent_hooks_test.go) to inject a named section and verify delivery. Preserve media positions per [hook semantics](../../reference/en/hooks.md).

To rewrite text, edit or block tool calls and filter tool results, see [modifying hooks](../../reference/en/hooks.md#modifying-hooks).
