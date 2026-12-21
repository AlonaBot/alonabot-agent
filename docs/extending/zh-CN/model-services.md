# 插件调用模型

[English](../en/model-services.md) · [目录](README.md)

在 llm_service_allowed_plugins 中允许插件 ID。纯生成选 llm.Generate，需要工具循环选 agent.Run。流式调用 llm.GenerateStream(ctx, request, onDelta)，按 RequestID 分组并按 Sequence 排序，避免再次追加最终 Text。

结合 [SDK 示例](../../../tests/modelservicecaller) 和[服务测试](../../../tests/agent_services_test.go)核对[契约](../../reference/zh-CN/model-services.md)。
