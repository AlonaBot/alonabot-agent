# 注册钩子

[English](hooks.md) · [目录](../README.zh-CN.md)

在 hook_allowed_plugins 中允许调用插件。初始化时注册请求修改器和投递观察器。

~~~go
p.AgentHook(hook.BeforeRequest, "semantic_memory").Handle(beforeRequest)
p.AgentObserver(hook.AfterRun, "capture").Handle(afterRun)
~~~

按 [TestAgentHooks](../../agent_hooks_test.go) 注入具名段落并核对投递结果。按[钩子语义](../reference/hooks.zh-CN.md)保留媒体位置。
