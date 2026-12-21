# Call a model

[简体中文](../zh-CN/model-services.md) · [Index](README.md)

Allow the plugin ID in llm_service_allowed_plugins. Choose llm.Generate for text alone or agent.Run for a tool loop. Call llm.GenerateStream(ctx, request, onDelta) for streaming. Group deltas by RequestID, order by Sequence and avoid appending final Text twice.

Compare the [SDK caller](../../../tests/modelservicecaller) and [tests](../../../tests/agent_services_test.go) with the [contract](../../reference/en/model-services.md).
