# 插件模型服务与内置记忆

[English](../en/model-services.md) · [参考索引](../README.md)

插件可通过 SDK 调用 Agent 任务 `agent.Run`（`@agent/agent.run`）与 `agent.RunStream`（`@agent/agent.run.stream`），以及无工具循环的 `llm.Generate`（`@agent/llm.generate`）、`llm.GenerateStream`（`@agent/llm.generate.stream`）和 `llm.Embed`（`@agent/llm.embed`）。这些服务支持可重入调用；Agent 任务复用调用方可访问的工具目录，`Tools` 为空时使用全部目录，空名称列表表示禁用工具。独立模型服务准入共用 `llm_service_allowed_plugins`，支持 `*`。

在 `llm.Message.Media` 中按顺序传入 token 和 MIME。使用入站令牌或先用 `media.Upload` 上传，SDK 负责授权。图片排在同条消息的文本前。需要转述时，每张图片额外调用一次 `image_caption_model`；缺少转述模型或传入文件、视频、音频时返回 `FailedPrecondition`，错误包含模型和模态。

生成请求的 `Model` 留空使用 `chat_model`。流式回调收到同一 `RequestID` 和从 0 递增的 `Sequence`；成功结果的 `Text` 为已交付增量的拼接。回调返回错误时取消请求，并返回已交付文本与错误。

在全局配置中选择类型为 `embedding` 的 `embedding_model`，然后用 `llm.Embed(ctx, llm.EmbedRequest{Inputs: []string{"第一条", "第二条"}})` 批量生成向量。响应的 `Vectors` 与输入同序，`Model` 为实际模型配置名，`InputTokens` 在 Provider 提供用量时返回。请求可显式指定 `Model`；留空且未配置时返回 `FailedPrecondition`。`embedding_model` 仅支持全局配置，换模型后由调用插件重建向量索引。

`memory_enabled` 默认为 true，可按 Profile 覆盖。设为 false 时，本轮工具目录隐藏 memory，直接调用其服务返回 `FailedPrecondition`（`built-in memory is disabled`）；对话和 `/compact` 跳过用户档案及已有记忆快照，也停止新快照写入。已有数据保留，重新开启后继续使用。
