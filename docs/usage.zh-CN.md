# Agent 使用

[English](usage.md)

安装后，在 WebUI 的模型设置中添加 Provider，填写名称、协议、地址及 API key，再添加引用该 Provider 的聊天模型并选择 `chat_model`。Provider 协议支持 `openai`、`openai-compatible`、`anthropic-messages`、`openai-responses`、`gemini-generate-content` 与 `ollama-chat`，以 [plugin_config_schema.json](../plugin_config_schema.json) 为配置依据。

## 对话与模型

发送 `/ask 你好` 发起对话，发送 `/new`（别名 `/reset`）清空当前会话。自由对话由当前 Profile 的 `triggers` 控制：`mention`、`wake_word`、`private`，默认为 `["private", "mention"]`（私聊与群聊提及或回复），已保存的显式值保持不变，设为 `[]` 可关闭自由对话；`wake_words` 提供唤醒词。管理员可用 `/agent on`、`/agent off` 切换自由对话，`/provider` 查看或选择聊天模型，`/persona` 查看或选择人设，`/profile` 查看或选择配置文件。

`/think` 查看当前聊天模型的思考等级及其可选项，`/think high` 选择等级，`/think reset` 恢复模型默认。未声明的等级会被拒绝并列出可选项。选择按会话与模型分别保存，`/new` 后仍然保留；回退到其他模型时使用该模型自己的选择或默认值。思考等级只调整推理强度，不展示思考过程。模型未声明等级、或协议无法传递等级时，回复会说明原因而不套用等级。

群聊默认共享会话（`member_sessions: false`）。只有机器人管理员可以用 `/new`（别名 `/reset`）重置共享会话、用 `/compact` 手动压缩共享会话，或用 `/think` 调整思考等级。其他成员在 `/help` 中看不到这些命令，直接发送命令或别名时，Core 会拒绝执行且不回复。平台群主或群管理员身份本身不授予这些权限。私聊和群内独立会话可由本人重置、压缩或调整思考等级。

在供应商的 `api_keys` 中按主备顺序添加密钥，例如 `[{"key":"主密钥"},{"key":"备用密钥"}]`。除 Ollama 外至少填一个非空密钥。`key_order` 默认 `ordered`，每次从第一个可用密钥开始；设为 `round_robin` 后，同一供应商的请求轮流选择起始密钥。可恢复失败时依次换密钥。每个对话模型的所有密钥共用供应商的 `max_attempts`（默认 3，最小 1，含首次）。例如两个密钥、三次尝试，主备顺序为 1、2、1。

全局 `cooldown_enabled` 默认开启。供应商的 `cooldown` 默认 `inherit`，可选 `enabled` 或 `disabled` 覆盖全局设置。开启时，HTTP 429 给出恢复时间就跳过对应供应商、密钥和模型的组合，直到到期；未给出时间时仅在本次请求内换密钥。轮询和冷却状态在重启后清空。

所有密钥都在冷却或可恢复失败耗尽预算时，按 `fallback_chat_models` 的顺序切换，使用目标模型自己的预算和上下文窗口。跳过 `input_modalities` 未覆盖请求媒体的模型。交付增量或工具调用后停止重放。插件调用 `llm.Generate`、`agent.Run` 及其流式版本时，留空 `Model` 会使用回退链；显式指定 `Model` 时须设置 `Fallback: true` 才会回退。

`image_caption_model` 选择支持图片的聊天模型，留空保留图片占位；`image_caption_prompt` 指定转述提示。Profile 可覆盖的字段以 Schema 中的 `profile` 标记为准。

自由对话按路径命令、已注册的正则与文本命令、Agent、Raw 和其余消息事件的顺序处理。Agent 成功接纳对话后停止后续传播，避免同一条消息又被复读或其他监听器回复；未命中触发条件或缺少默认聊天模型时，后续插件继续处理。已接纳对话的模型错误由 Agent 反馈。需要同时使用包含此分发顺序修复的 Core。

## 上下文压缩

在「模型 → 编辑模型」中按 Provider 公布的 token 容量填写每个聊天模型的上下文容量，数值须大于最大输出 token。0 表示未知：Agent 沿用 `history_entries` 条数限制（默认 20），在日志与 WebUI 提示补齐；手动压缩需要先设置容量。

在「配置文件 → AI → 上下文压缩」选择默认的 `summary`，通过滚动摘要保留较早上下文，或选择 `truncate`，从模型输入中移除较早完整轮次。裁剪模式同时遵守 `history_entries`。`compression_model` 可选择另一聊天模型，留空沿用本次实际选用的模型（含备用模型）；独立压缩模型也需要设置容量。`compression_prompt` 追加摘要保留重点。

输入预算为上下文容量减去本次最大输出 token。每次模型请求（含工具迭代及备用模型尝试）都会检查预算；占用达到 `compression_threshold`（默认 80%，范围 51～99）时触发，目标为输入预算的 50%。固定提示、记忆快照与本轮用户输入完整携带；固定内容超过目标时，较早上下文使用剩余预算的一半。估算计入工具定义、结果、协议回放与图片，实际用量更高时向上校准。

发送 `/compact` 手动处理当前会话，或发送 `/compact 保留文件路径和投递回执` 追加本次摘要重点。回复显示方式及估算前后 token 占用。小容量压缩模型分批读取原文。摘要请求失败、为空、截断或未缩小上下文时，本轮结束并返回具体原因，保留上一份有效状态；固定输入耗尽预算时也会停止请求。

Core 在原始正文之外保存压缩检查点，后续轮次与进程重启后可继续复用；会话页面显示检查点的方式和覆盖序号。工具原始结果保留在本轮，压缩视图维持调用与结果对应，已经执行的工具继续使用原有结果。`/new` 清除原文与检查点，使在途压缩失效。定时对话使用同一机制。

## 引用节点与图片

回复一条消息后发送 `/ask 这张图是什么`，或在自由对话中直接提问，Agent 会把本轮问题与引用正文、图片一起交给模型。`/ask` 的问题取自命令参数，引用取自原事件；普通触发和合并转发沿用同一输入读取链，保留作者、时间及图片来源路径。引用作者作为当前用户提供的内容来源，权限继续使用本轮发起者身份。

Telegram 读取同一聊天、同一话题的回复快照；OneBot 11 经 Core 查询原消息并核实消息 ID 和会话归属。引用图片经 `media.Open` 取件，附件路径如 `message[1].reference.nodes[0].chain[0]`，可在本轮 `SendMessage` 中作为 `attachment` 复用。

支持图片输入的模型收到实际图片与来源对应关系；文本模型沿用图片转述，转述附节点路径。历史保存节点文字及图片归属，图片缓存过期时保留原路径并标明不可用。

发现已配置供应商的模型时会同步能力，也可用 `POST /models/capabilities/sync` 同步全部模型。`GET /models/capabilities` 显示各字段的有效值与来源。手工值优先，其次是上游、models.dev。目录匹配有歧义时，用 `GET /models/catalog/search?q=模型名` 查找完整 ID，填写 `catalog_entry` 后重新同步。

- `context_window` 和 `max_output_tokens` 默认均为 `0`，表示自动。窗口未知时按历史条数重放，输出上限未知时使用 2048。显式填写 `max_output_tokens: 2048` 可固定上限。升级时删除旧键 `max_tokens`，仅当旧值与 2048 不同且新键缺失时才转移旧值。
- `tool_call` 和 `structured_output` 仅供展示，默认 `auto` 使用同步值，也可手工选择 `supported`（支持）或 `unsupported`（不支持）。
- `reasoning_levels` 和 `reasoning_default` 声明离散的思考等级及其默认值；默认值必须与等级一起填写，且属于该集合。`GET /models/capabilities` 显示有效的 `reasoning` 值与来源：手工值优先于上游声明，models.dev 不提供思考等级。等级原样传给 OpenAI 的 `reasoning_effort` 和 Anthropic 的 `output_config.effort`。Gemini 写入 `thinkingLevel`，因此只接受 `minimal`、`low`、`medium`、`high`、`xhigh`；Gemini 2.5 系列使用 `thinkingBudget`，暂不支持思考等级。无法传递等级的协议（如 `ollama-chat`）会忽略该设置，由 `/think` 说明原因。

`models[].input_modalities` 默认 `[]`，表示自动。仅文本请填写 `["text"]`，`text` 必须单独使用。其他输入可组合填写 `image`、`file`、`video`、`audio`，文本始终可用。旧 `image_input: true` 迁移为 `["image"]`。目前 Provider 直接接收用户图片，文件、视频和音频在对话中保留文字占位。

将 `image_max_edge` 设为像素上限后，Agent 只缩小超限的请求副本，历史原图保持不变。默认 0 关闭缩放。回退和图片描述使用各自模型的设置。`image_format` 可选 `jpeg`、`png` 或默认的 `keep`；`keep` 保留 JPEG、PNG，WebP 和 GIF 首帧有透明时转 PNG，否则转 JPEG。`image_quality` 仅用于 JPEG，范围 1–100，默认 85。

静态或动态 GIF 均可直接作为图片发送。静态 GIF 转为 PNG；动态 GIF 按帧偏移、透明度和处置方式完整合成，再从首帧至末帧均匀选取最多四个关键帧，按从左到右、从上到下的顺序排列成一张 PNG，输出每边最多 1024 像素。每张 GIF 在视觉模型、`image_caption_model` 和历史回放中均保留一个图片编号，旧缓存中的 GIF 也会在回放时转换。GIF 输入上限为 32 MiB、画布 16,777,216 像素、256 帧及累计解码帧 67,108,864 像素；损坏或超限时回复媒体读取错误。

引用只读到一部分时，本轮问题、已读内容和带路径的缺失说明一起进入模型。Agent 只展开直接引用。直接附带的图片或合并转发读取失败时，Agent 回复错误并跳过模型调用。

## 定时任务目标

在 WebUI 新建或编辑定时任务时，填写完整 SID，例如 `tg1:group:-100123#45`。有话题时直接写在 SID 中。已有任务保持原触发时间。旧 Telegram 目标的正数 ID 对应私聊，负数 ID 由 Agent 在任务运行时向 Telegram 查询，确认是群聊还是频道后再发送。列表和编辑弹窗会显示这类旧目标的原实例、聊天 ID 和话题（如有）。编辑时 SID 输入框为空，请填写完整 SID 后保存。Agent 的历史、图片和会话笔记继续使用原内部存储键。

查询失败时，Agent 返回并记录原错误。周期任务保留原计划，下次触发时再查。Core 在一次性任务触发时消耗任务定义，查询失败后该任务结束，不再重试。

## 工具与扩展

工具搜索默认开启，可在 WebUI「配置文件 → AI → 工具」或 Agent 配置中关闭 `tool_search`，各 Profile 可分别覆盖或跟随默认。交互使用会话 Profile，定时任务沿用调度调用的默认 Profile。开启时，Shell、Memory、SendMessage、GetMessageFormat、Skill 和三个任务工具在可用时始终直接提供。插件可用 `Visible()` 声明工具常驻，或用 `Visible(check)` 仅对符合条件的调用者常驻。管理员仍可通过工具策略禁用这些工具。对于延迟加载的工具，系统提示只列名称与简短说明。模型通过 `ToolSearch` 使用 `select:Name1,Name2` 精确加载、中英文关键词（支持 `+必须词`）搜索，或以 `*` / 空查询分页浏览；可用 `cursor` 和 `max_results` 控制分页。下一轮会按仍保留的历史恢复已加载或调用的工具、已查看的消息格式，并重新检查当前 Profile 和目标。不会把完整 Schema 写进会话；压缩会移除较旧的历史，`/new` 清空工作集。关闭后一次提供全部定义。外部名称采用 `plugin__<plugin>__<tool>`、`mcp__<server>__<tool>` 或 `adapter__<qualified_action>__v<version>`，权限仍使用原 Core 操作键。

Agent 只为当前会话或定时任务配置的目标发现平台动作。包括账号类、管理类和未声明副作用的动作，平台动作的缺省均为**允许**。在「配置文件 → 工具」按平台、动作和版本设为**确认**或**拒绝**可收紧权限。确认需要可信的交互用户，后台任务无法完成确认；Core 的实例、会话准入与平台权限仍然生效。

普通多行回复直接在正文中使用实际换行。SendMessage 负责媒体、按钮、引用或转发等组合内容，相邻 text 片段沿用平台的行内拼接规则。执行任何工具前，Agent 先完成当前正文投递，再继续工具和后续正文。会话历史保存执行状态、耗时及脱敏的调用摘要。

搜索忽略大小写，在可读名称、原始名称和描述中匹配，支持中文词片段；名称命中权重更高，同分按可读名称排序。例如 `ToolSearch({"query":"calendar event"})` 每页返回并加载最多 5 个工具及完整描述；使用同一查询和返回的 `next_cursor` 继续翻页。模型使用结果中的 `name` 调用工具，无匹配时可换词重搜。每条新消息和每次定时执行重新建立目录。搜索计入现有工具调用步数，首次发现工具会增加一次模型往返。

`GetMessageFormat` 查询当前目标的格式、限制和组合。图片、视频、语音、文件、提及、引用、合并转发、按钮和 Adapter 扩展按展示顺序放在同一逻辑消息中，交给 `SendMessage`。工具只提交一次，由 Core 在投递前检查格式与组合，并返回拒绝原因或部分投递回执。

媒体来源可用 HTTPS URL、已上传的 `media_ref`，或本轮附件路径（例如 `message[0]`、`message[1].nodes[0].chain[2]`）。交互会话中的 Core 管理员还可用绝对 `local_path`：Agent 展示完整路径和目标，获得确认后才读取并上传。即使发送工具策略为 allow，本地文件也需要确认；定时任务和其他用户使用前三种来源，定时任务没有本轮附件。

扩展按用途查询，例如 `GetMessageFormat({"query":"music"})`，有 `next_cursor` 时继续翻页；选中名称后用 `{"type":"名称"}` 读取各声明版本、字段和可发送示例。组合查询可用 `{"type":"buttons","combine_with":["image"]}`。平台会决定相册、转发与按钮如何投递。

定时正文按运行时查询到的文本限额分块。历史依次保存已投递的正文和富消息文字摘要，富消息摘要仅含格式、说明、按钮标签和回执。回执保留物理投递的片段下标、句柄、错误与状态；只有 `rejected`、`not_attempted` 标记 `resend_safe`。结果为 `unknown` 时提示模型说明结果未知并停止补发。已发内容提示模型避免在正文复述。

交互富消息沿用配置中的提及、引用、前缀和转发阈值。富消息发送保留原始 `parts` 下标。`BeforeSend` Hook 改变消息链时，Core 在平台投递前以 `FAILED_PRECONDITION` 拒绝发送；工具结果和 rich 历史保留 rejected 回执及错误。正文流沿用原有 Hook 行为。

链接按钮直接打开 URL；选项按钮把可见标签作为点击者的新一轮输入，使用点击者当前的权限与正常工具确认。`/new` 后点击旧选项仍按普通文字处理。

`agent/shell` 向交互会话中的管理员开放，在 Core 主机的 Agent 数据目录中执行 shell 命令：Unix 使用 `sh -c`，Windows 使用 `cmd /C`，以 JSON 返回完整 stdout、stderr 和退出码，并随调用上下文取消或到期。在 WebUI 工具设置中可选择 allow、confirm 或 deny 策略。

Agent 启动后向 Core 上报内置工具，并连接已配置的 MCP 服务器、上报其工具；MCP 配置变化或重新连接后更新目录。因此首次调用前即可在 WebUI 工具设置中选择策略。`deny` 的工具不提供给模型，`confirm` 的工具在执行前请求确认。连接失败的服务器不影响其他工具，下一轮对话或手动重连成功后补充上报。定时任务没有可确认的用户，不能调用 MCP 工具。

MCP 服务器统一保存在 Agent 插件数据目录的 `mcp.json`（`<plugin_data>/<agent>/mcp.json`）。可在 MCP 管理页增删改，或直接编辑文件后点击重新读取。支持 `stdio`、`streamable-http` 和 `sse`：stdio 配置 command、args 和 env，HTTP/SSE 配置 URL 和 headers。env / headers 中的密钥以明文保存；Agent 写入时将文件权限设为 `0600`（仅文件所有者可读写）。请勿将该文件提交到版本库或分享给他人。只配置可信服务并按实际权限开放工具。Agent 启动时若文件缺失，自动迁移旧 `mcp_servers` 配置及 SQLite 托管记录，同名以 SQLite 为准；旧数据保留，之后以 `mcp.json` 为准。

`skills_dir` 指定可选的外部技能目录，托管技能目录始终可用；相对路径基于插件工作目录。技能管理页支持编辑与删除两类目录中的技能，手动编辑文件后使用 Reload skills。`llm_service_allowed_plugins` 指定可调用模型服务的插件，默认 `["*"]`。

管理页面提供人设、记忆、会话及用量等入口。协议策略位于 `internal/provider/`，模型目录由 `internal/config/` 管理，对话由 `internal/runtime/` 编排。开发入口见[开发指南](development.zh-CN.md)。

## 插件模型服务与内置记忆

插件可通过 SDK 调用 Agent 任务 `agent.Run`（`@agent/agent.run`）与 `agent.RunStream`（`@agent/agent.run.stream`），以及无工具循环的 `llm.Generate`（`@agent/llm.generate`）、`llm.GenerateStream`（`@agent/llm.generate.stream`）和 `llm.Embed`（`@agent/llm.embed`）。这些服务支持可重入调用；Agent 任务复用调用方可访问的工具目录，`Tools` 为空时使用全部目录，空名称列表表示禁用工具。独立模型服务准入共用 `llm_service_allowed_plugins`，支持 `*`。

`agent.GetContext`（`@agent/agent.context`）只读取一个会话，不启动轮次也不写入历史。`Session` 留空时沿用调用方当前会话；调用方没有会话且未指定 `Session` 时返回 `FailedPrecondition`。`hook_allowed_plugins` 控制准入：不在名单内的插件收到 `PermissionDenied`，清空名单后所有插件都无法读取，没有调用方的 Core 直接调用同样被拒。返回内容包含人格标识与提示、配置模型、最近一次成功使用的模型，以及当前会话的有效思考等级（跨会话或未知时为空）。人格与模型字段取自调用方所在 Profile，而非 `Session` 指定会话所属的 Profile。

`RecentMessages` 与 `Summary` 是下一轮发给模型的内容的文本视图：图片替换为占位文字，媒体凭据不向插件暴露；聊天模型未配置 `context_window` 时该轮不发送摘要，`Summary` 也为空。`ArchiveAvailable` 表示该会话的 Core 消息归档是否开启，归档消息沿用公开群聊前文的时间窗口与去重规则，归档关闭时不返回记录。指定其他会话的 `Session` 只在它是群聊时被接受，并且只读取该会话的归档窗口；私聊或其他非群聊 SID 返回 `Unsupported`。历史与摘要只从调用方自身会话读取；开启 `member_sessions` 时成员身份取自可信调用上下文。

### 插件轮次与结果领取

`agent.RunTurn` 返回带 ID 的 `Turn`，Agent 自动投递回复。`Input` 放真实事件内容，`Instruction` 只在本轮生效且不记为成员发言，`Metadata` 只交给 BeforeRun 钩子。`Session` 默认取调用方会话。显式目标须与调用方在同一适配器实例，Agent 才能解析历史键。定时任务须指定目标；调用上下文缺少可信实例或平台时，即使指定了 `Session`，提交也会返回 `FailedPrecondition`。

`RunTurn` 和 `FollowUp` 在提交时读取并保存已授权的图片。文件、视频和语音暂不支持，转发和引用快照中的这些片段也会使提交返回 `FailedPrecondition`，错误中包含片段路径和类型。`BeforeRequest` 替换消息后，Agent 按实际模型能力恢复图片或转述。调用链重入 Agent 时跳过钩子。

`RunTurn` 和 `FollowUp` 分别在 Core 服务延续中排队和执行。每次延续沿用本次调用的插件链、Scopes、发送限制、Profile、Actor、默认目标和会话类型，`Event()` 为空。工具授权和交互确认以父调用为准；缺少 Actor 或默认目标时，Core 拒绝需要相应身份或交互确认的操作。每次提交（含 `FollowUp`）都按本次调用身份判断：仅在当前会话或能确认属于发起人本人的私聊中读取其档案，其他私聊、频道和群聊只读取目标公共前文。成员专属历史键发生变化时，`FollowUp` 返回 `FailedPrecondition`。显式目标不改变确认会话。当前 Core 对跨会话投递检查目标会话准入及 Agent 的实例许可，工具目录和调用也按 Agent 的插件身份检查访问权，并未额外核对提交插件的相同许可。

同一会话的对话、任务和插件轮次串行执行。`FollowUp` 先等原轮次结束，再申请会话执行槽。两段等待都计入本次延续的 `CONTINUATION_TIMEOUT`（默认 15 分钟），超时或延续被取消时轮次进入 `interrupted`，`Failure` 记录原因。达到 Core 的 `CONTINUATION_MAX`（默认 128）时，提交返回 `ResourceExhausted`，不生成可查询的轮次。

`/new` 重置会话后，旧轮次在出队、请求模型、执行每个工具、投递和写入历史前核对提交时的会话代次。代次失效的轮次以 `failed` 结束，`Failure` 记录 `FailedPrecondition`，已生效的操作仍保留。对保留中的旧句柄调用 `FollowUp` 返回 `FailedPrecondition`，`Steer` 返回 `rejected`。

轮次服务使用 `@agent/agent.turn.` 前缀：

- `Status` 查询 `queued`、`running` 或终态 `completed`、`silent`、`failed`、`cancelled`、`interrupted`。`Events` 只订阅实时增量、工具、`output_ready`、`sent` 和 `ended`，不回放事件。正文和富消息的每次投递尝试都产生 `sent`，`ended` 沿用同一轮的事件序号递增。
- `Steer` 只接受文本类片段，返回 `accepted` 或 `rejected`。下一次模型请求前，Agent 按接收顺序把转向追加到本轮消息中。压缩时保留转向和最新一组工具调用及其结果。投递期间收到的转向也沿用已加载的工具和整轮 20 次工具调用上限。
- `Cancel` 在每次投递前检查取消状态。已发出的平台请求无法中途撤回；取消在当前请求返回后生效，已确认的部分投递结果和已生效的操作仍保留。主动取消优先于中断。暂不支持手动交付或 `pending_delivery` 相位。
- `Result` 等待并领取终态结果，包含候选输出、实际模型、用量、步骤和分段投递回执。**如需继续同一会话，先调用 `FollowUp` 取得新 ID，再领取原轮次结果。**

`Deliveries` 按顺序保留尝试投递的内容、已确认的消息句柄和失败原因。聊天历史只记平台确认接受的内容，即使平台未返回消息 ID。部分成功时按物理回执筛选；同一片段拆分后只有部分操作成功，无法确定送达的子串时，历史略去该片段。执行遇到 panic 时，轮次以 `failed` 结束，保留已有结果并在 `Failure` 中记录 `Internal` 和原始原因。

只有原调用插件能访问保留中的轮次，其他插件收到 `PermissionDenied`。插件重载后可用 `agent.GetTurn(ctx, id)` 重新关联。原插件首次成功领取终态结果，或轮次结束后经过 `turn_result_retention_seconds`（正整数，默认 3600 秒，即 1 小时），以先到者为准，Agent 立即删除该轮次。Core 接受延续后未能送达回调（例如延续名额或期限耗尽）时，轮次在提交后经过同一时长仍未开始，就以 `interrupted` 结束，失败原因写明延续未开始。查询状态、订阅事件或取消等待均不消耗结果。删除后，`GetTurn` 及旧句柄上的查询、订阅和控制调用（包括 `Result` 和 `FollowUp`）均返回 `NotFound`。Agent 服务中断时可能返回 `Unavailable`。

BeforeRun 返回 `RunPatch.Skip` 时本轮不调用模型也不写聊天历史，终态为 `silent`；异常空响应按 `failed` 处理。`Run` 不携带对话历史，跳过语义只适用于对话轮次；`Skip` 生效后同一 Patch 的其余字段不再校验。

### 媒体、生成、向量与记忆

在 `llm.Message.Media` 中按顺序传入 token 和 MIME。使用入站令牌或先用 `media.Upload` 上传，SDK 负责授权。图片排在同条消息的文本前。需要转述时，每张图片额外调用一次 `image_caption_model`；缺少转述模型或传入文件、视频、音频时返回 `FailedPrecondition`，错误包含模型和模态。

生成请求的 `Model` 留空使用 `chat_model`。流式回调收到同一 `RequestID` 和从 0 递增的 `Sequence`；成功结果的 `Text` 为已交付增量的拼接。回调返回错误时取消请求，并返回已交付文本与错误。

在全局配置中选择类型为 `embedding` 的 `embedding_model`，然后用 `llm.Embed(ctx, llm.EmbedRequest{Inputs: []string{"第一条", "第二条"}})` 批量生成向量。响应的 `Vectors` 与输入同序，`Model` 为实际模型配置名，`InputTokens` 在 Provider 提供用量时返回。请求可显式指定 `Model`；留空且未配置时返回 `FailedPrecondition`。`embedding_model` 仅支持全局配置，换模型后由调用插件重建向量索引。

`memory_enabled` 默认为 true，可按 Profile 覆盖。设为 false 时，本轮工具目录隐藏 memory，直接调用其服务返回 `FailedPrecondition`（`built-in memory is disabled`）；对话和 `/compact` 跳过用户档案及已有记忆快照，也停止新快照写入。已有数据保留，重新开启后继续使用。

## 运行日志

INFO 记录模型请求、完成耗时与用量，以及工具调用开始和完成摘要；请求正文、模型输出、工具参数与结果均省略。失败记录保留错误分类或具体错误，MCP 错误沿用凭据脱敏。可在 Core 日志页展开「详情」查看结构化字段，并用 Trace 串联事件、模型、工具与发送记录。

## AI 钩子与提示词段落

`BeforeRun` 和 `BeforeRequest` 只提供媒体模态、MIME、大小和文件名。替换消息时保持媒体所在位置和角色，Agent 沿用原授权。

自动压缩（`auto`）和 `/compact`（`manual`，有 Session、无 RunID）沿用 `hook_allowed_plugins`。每批移出记录先同步调用 `BeforeCompact`，按 `compression_prompt`、用户重点、带插件 ID 的追加段落排列。后续插件可读前序贡献。裁剪（`trim`）忽略重点，摘要（`summary`）使用重点。检查点发布后、模型请求发出前同步调用 `AfterCompact`，裁剪时摘要为空；重置或更大检查点使本次发布作废时跳过通知。

两个阶段只接收发言人、角色和带媒体占位及工具摘要的文本。小窗口回退可能再次压缩不同记录，同一请求仍只调用一次 `BeforeRequest`。本轮工具活动摘要跳过压缩钩子，内部摘要请求跳过 `BeforeRequest` 和 `OnResponse`。

已安装的插件可在对话和定时 Agent 任务的 `BeforeRun`、`BeforeRequest`、`OnResponse`、`AfterRun` 阶段参与处理。`hook_allowed_plugins` 指定准入的插件，默认 `["*"]` 允许所有插件；填写具体插件 ID 可收紧范围，清空列表则关闭 AI 钩子。每轮只发现一次，按优先级、插件 ID、路由 ID 排序。独立 `llm.generate` 和 `llm.generate.stream` 只运行请求前与响应后的钩子；调用链重入 Agent 时跳过钩子。

系统提示词依次包含人格原文，以及官方 Agent（`alonabot-agent-official`）拥有的 `skills`（技能说明）、`memory`（当前历史键首轮冻结的内置记忆快照）、`profile`（本轮用户档案），然后是插件注入，最后是 `datetime`（当前日期、时间、星期和时区）。这些 Agent 段落使用 Request 作用域，RouteID 为空；关闭 `memory_enabled` 时省略 `memory`，空技能和档案省略。快照条目保留在历史存储中，模型通过系统段落读取。压缩将人格与 Agent 段落计入固定内容。

新配置的 `datetime_prompt` 默认开启，已显式保存的值保持不变。`timezone` 可按 Profile 设置 IANA 时区，如 `Asia/Shanghai`，留空使用主机时区。非法时区会返回配置错误。

群聊中只 @ 机器人时默认响应。将 Profile 的 `respond_to_bare_mention` 设为 `false`，纯点名会在创建轮次前跳过，历史保持不变。带正文、图片、附件或引用的提及仍按 `triggers` 处理。空白私聊会被忽略。模型按事件中的发言人 ID、显示名和时间区分消息；`show_group_name` 可额外显示群名，默认关闭。

开启 Profile 的 `group_context`（默认关闭）后，群聊和群定时任务可带入同一会话近 10 分钟内的群聊归档消息，最多 10 条、共 2048 个字符，优先保留最近的完整记录。这些消息只随当轮请求发送，需开启 Core 消息归档。`/new` 同时重置当前会话的群聊归档消息起点。开启 `member_sessions` 后，成员各自保留历史（含压缩摘要）和用户档案，**会话笔记仍由全群共享**。

插件通过 `RequestView.Persona` 读取人格原文，通过 `Injection(pluginID, key)` 读取指定段落。`RequestPatch.Persona` 只替换当前请求的人格。插件仅能更新自己的注入；Run 注入持续整轮，Request 注入持续一次请求，同名 Request 内容覆盖该请求的 Run 内容。注入及请求 Patch 保留在运行态，历史继续保存用户原文。重试与备用模型沿用已修改请求，每个模型请求只运行一次请求前与响应后钩子。

必需的修改钩子失败会结束操作，对话回复包含错误码。Optional 钩子遇到 Unavailable、DeadlineExceeded、NotFound 时记录警告并跳过；其他错误结束操作。观察钩子错误记录警告后继续。AfterRun 接收输入、模型与工具步骤、投递文本及消息句柄、历史写入结果。普通交互会话被 `/new` 重置时报告取消并保留已投递事实。
