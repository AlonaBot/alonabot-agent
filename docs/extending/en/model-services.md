# Call a model

[简体中文](../zh-CN/model-services.md) · [Index](README.md)

Choose llm.Generate for text alone or agent.Run for a tool loop. Call llm.GenerateStream(ctx, request, onDelta) for streaming. Group deltas by RequestID, order by Sequence and avoid appending final Text twice.

Compare the [SDK caller](../../../tests/modelservicecaller) and [TestModelServices](../../../tests/models_test.go) with the [contract](../../reference/en/model-services.md).
