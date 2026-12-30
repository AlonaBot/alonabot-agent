# 模型服务与记忆

[English](../en/model-services.md) · [目录](README.md)

插件可通过 SDK 调用 Agent 任务 `agent.Run`（`@agent/agent.run.v2`）与 `agent.RunStream`（`@agent/agent.run.v2.stream`），以及无工具循环的 `llm.Generate`（`@agent/ai.generate.v2`）、`llm.GenerateStream`（`@agent/ai.generate.v2.stream`）和 `embed.Text`（`@agent/ai.embed`）。这些服务支持可重入调用；Agent 任务使用开放给 Agent 的工具，`Tools` 为空时使用全部目录，空名称列表表示禁用工具。Agent 校验 Core 认证的调用插件身份。

钩子拦截和未知工具仍会产生 `ToolStarted`、`ToolFinished` 和失败步骤。因次数上限、重复检测或连续失败而跳过的调用只记录 `skipped`。总结请求失败时，运行错误保留停止原因和总结错误。

管理端可通过 Core 的 `GET /api/v1/usage` 查询对话、语音识别、语音合成、向量、重排和决策用量。对话的重试、回退和中断按实际请求计数，使用对话模型做决策时沿用对话记录。Gemini 批量向量接口返回 404 后，逐条请求合计为一次调用，累加已报告的输入用量。模型测试和发送前的校验失败不计入统计。

`llm.Response` 与 `agent.RunResult` 分别汇总本次生成和整轮运行的用量。`InputTokens` 已含 `CacheReadTokens` 和 `CacheWriteTokens`，`OutputTokens` 已含 `ReasoningTokens`。每项单独汇总：任一请求缺报该项时返回 `nil`，明确报告的 `0` 会保留。例如，首次请求限流且未返回用量，即使回退成功，合计也留空；可在 Core 执行记录中查看成功请求的用量。

`agent.GetContext`（`@agent/agent.context.v2`）只读取一个会话，不启动轮次也不写入历史。`Session` 留空时沿用调用方当前会话；调用方没有会话且未指定 `Session` 时返回 `FailedPrecondition`。缺少调用插件身份时返回 `PermissionDenied`。返回内容包含人格标识与提示、配置模型、最近一次成功使用的模型，以及当前会话的有效思考等级（跨会话或未知时为空）。人格与模型字段取自调用方所在 Profile，而非 `Session` 指定会话所属的 Profile。

`RecentMessages` 与 `Summary` 是下一轮发给模型的内容的文本视图：图片替换为占位文字，媒体凭据不向插件暴露；聊天模型未配置 `context_window` 时该轮不发送摘要，`Summary` 也为空。指定其他会话的 `Session` 时仅支持群聊，私聊或其他非群聊 SID 返回 `Unsupported`。历史与摘要只从调用方自身会话读取；开启 `member_sessions` 时成员身份取自可信调用上下文。

## 插件轮次与结果读取

`turn.Run`、`FollowUp` 和 `Steer` 均要求调用插件身份。

`turn.Run` 返回带 ID 的 `turn.Handle`，Agent 自动投递回复。`Input` 放真实事件内容，`Instruction` 只在本轮生效且不记为成员发言，`Metadata` 只交给 BeforeRun 钩子。`Session` 默认取调用方会话。显式目标须与调用方在同一适配器实例，Agent 才能解析历史键。定时任务须指定目标；调用上下文缺少可信实例或平台时，即使指定了 `Session`，提交也会返回 `FailedPrecondition`。

`turn.Run` 和 `FollowUp` 在提交时读取并保存已授权的图片。文件、视频和语音暂不支持，转发和引用快照中的这些片段也会使提交返回 `FailedPrecondition`，错误中包含片段路径和类型。`BeforeRequest` 替换消息后，Agent 按实际模型能力恢复图片或转述。调用链重入 Agent 时跳过钩子。

`turn.Run` 和 `FollowUp` 分别在 Core 服务延续中排队和执行。每次延续沿用本次调用的插件链、Scopes、发送限制、Profile、Actor、默认目标和会话类型，`Event()` 为空。工具授权和交互确认以父调用为准；缺少 Actor 或默认目标时，Core 拒绝需要相应身份或交互确认的操作。每次提交（含 `FollowUp`）都按本次调用身份判断：仅在当前会话或能确认属于发起人本人的私聊中读取其用户记忆，其他私聊、频道和群聊只读取目标公共前文。成员专属历史键发生变化时，`FollowUp` 返回 `FailedPrecondition`。显式目标不改变确认会话。当前 Core 对跨会话投递检查目标会话准入及 Agent 的实例许可，工具目录和调用也按 Agent 的插件身份检查访问权，并未额外核对提交插件的相同许可。

同一历史键的对话、任务和插件轮次串行执行。`FollowUp` 先等原轮次结束，再申请会话执行槽。两段等待都计入本次延续的 `CONTINUATION_TIMEOUT`（默认 15 分钟），超时或延续被取消时轮次进入 `interrupted`，`Failure` 记录原因。达到 Core 的 `CONTINUATION_MAX`（默认 128）时，提交返回 `ResourceExhausted`，不生成可查询的轮次。

在管理页清空会话或执行 `/new` 会取消该会话的在途和排队轮次，清除历史、图片和目录记录。清空定时任务会话后，本次运行停止投递，后续计划照常执行。出队、请求、工具调用、投递和写回均核对代次，已生效的操作仍保留。对保留中的旧句柄调用 `FollowUp` 返回 `FailedPrecondition`，`Steer` 返回 `rejected`。

轮次服务使用 `@agent/agent.turn.` 前缀：

- `Status` 查询 `queued`、`running` 或终态 `completed`、`silent`、`failed`、`cancelled`、`interrupted`。`Events` 只订阅实时增量、工具、`output_ready`、`sent` 和 `ended`，不回放事件。正文和富消息的每次投递尝试都产生 `sent`，`ended` 沿用同一轮的事件序号递增。
- `Steer` 按序接收文本、引用快照、有权读取的图片和附件，返回 `accepted` 或 `rejected`。不支持图片时返回原因。与平台追补共用调度：取消未输出的生成、作废等待中的确认、保留执行中的工具结果并按调用 ID 跳过剩余操作。每条追补只消费一次，沿用 RunID、已加载目录和本轮 `tool_call_limit` 预算。
- `Cancel` 在每次投递前检查取消状态。已发出的平台请求无法中途撤回；取消在当前请求返回后生效，已确认的部分投递结果和已生效的操作仍保留。主动取消优先于中断。`Events` 和 `Cancel` 均返回 `(turn.Status, error)`。
- `Result` 等待并读取终态结果，包含候选输出、实际模型、用量、步骤和分段投递回执。保留期内，读取结果后仍可调用 `FollowUp` 取得新 ID。

`turn.Result.Run.Text()` 按请求顺序拼接正文。`Steer` 作废的未投递部分只保留在对应的 `Run.Steps` 中。若追补发生在分段发送期间，已尝试发送的前缀仍计入 `Run.Text()`。

`Deliveries` 按顺序保留每次投递：`Text` 是尝试发送的正文，`Accepted` 是平台最后确认的前缀，`Messages` 是已确认的消息句柄，`Failure` 是失败原因；最后一次请求结果未知时 `Unknown` 为真。聊天历史只记平台确认接受的内容，即使平台未返回消息 ID。正文未完整送达或结果未知时，历史在已确认正文后附一句状态说明。部分成功时按物理回执筛选；同一片段拆分后只有部分操作成功，无法确定送达的子串时，历史略去该片段。执行遇到 panic 时，轮次以 `failed` 结束，保留已有结果并在 `Failure` 中记录 `Internal` 和原始原因。

只有原调用插件能访问保留中的轮次，其他插件收到 `PermissionDenied`。插件重载后可用 `turn.Get(ctx, id)` 重新关联。`turn_result_retention_seconds` 从轮次结束时开始计时（正整数，默认 3600 秒）。保留期内可重复读取 `Result`，到期后 Agent 删除轮次。Core 接受延续后未能送达回调（例如延续名额或期限耗尽）时，轮次在提交后经过同一时长仍未开始，就以 `interrupted` 结束，失败原因写明延续未开始。查询状态、订阅事件或取消等待均不消耗结果。删除后，`turn.Get` 及旧句柄上的查询、订阅和控制调用（包括 `Result` 和 `FollowUp`）均返回 `NotFound`。Agent 服务中断时可能返回 `Unavailable`。

BeforeRun 返回 `RunPatch.Skip` 时本轮不调用模型也不写聊天历史，终态为 `silent`；异常空响应按 `failed` 处理。插件工具在返回前通过工具上下文（如 `c.SendTo`）把消息送达当前会话时，空响应属于正常结束；这些消息不列入 `Deliveries`。`sdk/send` 的包级函数发起独立调用，不计入判断。`Run` 不携带对话历史，跳过语义只适用于对话轮次；`Skip` 生效后同一 Patch 的其余字段不再校验。

## 转写、合成、重排与决策

下列服务均公开、可重入。缺少调用插件身份时返回 `PermissionDenied`。每次调用都要在 `Model` 填写模型配置名。留空、模型不存在或类型不符会返回 `InvalidArgument`。供应商调用失败返回 `Unavailable`。用量上报失败时，Agent 记录警告，调用方仍收到原始调用结果。

| SDK 与服务地址 | 模型类型 | 输入与结果 |
| --- | --- | --- |
| `speech.Transcribe` · `@agent/ai.transcribe` | `speech_to_text` | `Audio` 须有令牌和 `audio/*` MIME，可带 `Filename`。SDK 向 Agent 授予读取权限，返回转写正文 `Text`。 |
| `speech.Synthesize` · `@agent/ai.synthesize` | `text_to_speech` | 提供非空 `Text`。依次使用请求的 `Voice`、模型的 `voice`、协议默认声音。`Audio` 包含 `Token`、`MIME`、`Size`（字节）。 |
| `rerank.Documents` · `@agent/ai.rerank` | `rerank` | `Query` 和 `Documents` 必填，每篇文档都要有正文。`Results` 按 `Score` 降序排列，`Index` 是原文档从 0 开始的下标。 |
| `decide.Ask` · `@agent/ai.decide.v2` | `decision` 或 `chat` | 提供 `State`，以及至少一道具名 `Questions`，每题填写 `Instructions`。`Answers` 与问题同键，拒答时 `Refused` 为真。上游报告输入用量时返回 `InputTokens`。 |

合成音频只授权给直接调用插件。传入带会话的处理器上下文后，插件可用 `message.Voice(message.MediaSource{MediaRef: response.Audio.Token})` 在该会话发送，仍需正常发送权限。其他会话无权使用该令牌发送。无会话时仅可用 `media.Open` 读取。授权沿用上传令牌的到期时间，在接收插件会话结束时失效，无法再次转授。上传插件会话结束不会提前撤销授权。

`decide.Request.State` 接收字符串、编码为 JSON 对象的结构体、JSON 对象、`[]ai.Part` 或 `message.Chain`。仅显式媒体片段和消息链附件获得读取授权。

`yes_no` 返回肯定概率。`choice` 的 `Choices` 至少有两个具名选项，说明可留空。`score` 的 `Levels` 从低到高列出至少两个非空级别，分值从 0 开始。插件可用 `options_from.filter.type` 的 `"chat,decision"` 同时列出两类模型。[专用决策模型](providers.md)直接返回答案。对话模型使用所选模型的密钥轮换与重试，不切换到备用模型。**对话模型自行估计的概率未经校准。** Agent 将选项或级别概率归一化，单选取概率最高者，并列时取名称排序最前者，评分取加权平均。缺题、多题、键不匹配、概率超出 0～1 或分布总和为零均返回 `Unavailable`。

## 媒体、生成、向量与记忆

`llm.Generate` 和 `GenerateStream` 接受文字、`[]ai.Part`、`message.Chain` 或 `llm.Request`。`llm.User` 和 `llm.Assistant` 支持前三种。Agent 按候选模型核对输入格式，按需调用 `image_caption_model` 或 `audio_transcription_model`，缺少处理能力时返回 `FailedPrecondition`。`resp.Text()` 提取文字，`c.Send(resp.Chain())` 发送整链。流式回调读取 `delta.Part` 或 `agent.ContentDelta` 的 `event.Part`。完整媒体引用仅授权给调用插件，并限制在原目标发送。

生成请求的 `Model` 留空使用 `chat_model`。流式回调收到同一 `RequestID` 和从 0 递增的 `Sequence`；成功结果的 `Text` 为已交付增量的拼接。回调返回错误时取消请求，并返回已交付文本与错误。

在全局配置中选择类型为 `embedding` 的 `embedding_model`，然后用 `embed.Text(ctx, embed.Request{Inputs: []string{"第一条", "第二条"}})` 批量生成向量。响应的 `Vectors` 与输入同序，`Model` 为实际模型配置名，`InputTokens` 在 Provider 提供用量时返回。请求可显式指定 `Model`；留空且未配置时返回 `FailedPrecondition`。`embedding_model` 仅支持全局配置，换模型后由调用插件重建向量索引。

聊天中保存或修改的记忆从下一轮生效。`memory` 保存当前聊天的会话记忆，只在该聊天带入。`user` 保存当前发言人的用户记忆。管理员用 `memory_profile_scope` 为整个机器人实例选择用户记忆范围。

- `global`（全局共享，默认）在本人发言的所有聊天中带入全部用户记忆，包括旧版本写入的条目。
- `per_chat`（按聊天隔开）在群聊中只带入最初在该群写入的用户记忆。本人私聊带入全部用户记忆，包括旧版本和管理页新增的无来源条目。

修改条目保留最初的来源。切换范围只影响读取，切回后恢复原来的可见范围。

模型在对话中调用 `Memory`，记录明确要求记住的内容、发言人的长期情况与偏好、聊天约定的长期安排，并按要求更正或删除记录。工具说明要求跳过一次性要求、提问、猜测、关于他人的说法、角色扮演内容、密码和密钥。模型可能误存或漏存，程序不检查内容。请勿在对话中发送密码或密钥。

`memory_enabled` 默认为 false，可按 Profile 覆盖。关闭后，工具目录隐藏 `Memory`，直接调用返回 `FailedPrecondition`（`built-in memory is disabled`）。对话和 `/compact` 跳过会话记忆与用户记忆，已有数据保留，重新开启后继续使用。
