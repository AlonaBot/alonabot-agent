# 注册钩子

[English](../en/hooks.md) · [目录](README.md)

在 hook_allowed_plugins 中允许调用插件。初始化时注册请求修改器和投递观察器。

~~~go
p.AgentHook(hook.BeforeRequest, "semantic_memory").Handle(beforeRequest)
p.AgentObserver(hook.AfterRun, "capture").Handle(afterRun)
~~~

按 [TestAgentHooks](../../../tests/agent_hooks_test.go) 注入具名段落并核对投递结果。按[钩子语义](../../reference/zh-CN/hooks.md)保留媒体位置。

改写正文、改写或拦截工具调用、过滤工具结果见[修改钩子](../../reference/zh-CN/hooks.md#修改钩子)。
