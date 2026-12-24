# Agent 术语表

[领域概念](README.md) · [维护入口](../README.md)

| 名称 | 含义与代码所有者 |
| --- | --- |
| Built-in Tool（内置工具） | Shell、Memory、SendMessage、GetMessageFormat、Skill、ScheduleTask、ListTasks、CancelTask。可用时采用 `VisibilityAlways`。 |
| 常驻工具 | 插件用 `Visible()` 声明常驻（如 Memory），或用 `Visible(check)` 按调用身份设置条件。Core 返回 `AlwaysVisible=true` 时，`ListTools` 和 `RunCatalog` 均采用 `VisibilityAlways`。管理员仍可通过工具策略禁用工具。 |
| Deferred Tool（延迟工具） | Core 返回 `AlwaysVisible=false` 的工具及 MCP 工具采用 `VisibilityDeferred`；搜索开启时按需加载。 |
| Tool Catalog（工具目录） | `tools.Catalog` 保存本轮有效工具、可读名称、策略与加载状态。 |
| Tool Operation Key（工具操作键） | Core 权限与确认使用的稳定键，如 `agent/shell`、`alonabot-agent-official/memory`、`mcp/server/tool`。 |
| ToolSearch | 按 `select:` 精确名称、英文或中文关键词、`*` 或空查询分页浏览加载延迟工具的元工具。 |
| Readable Tool Name（可读工具名） | 模型使用的 `plugin__builtin__commands_list` 或 `mcp__server__tool` 名称。过长或碰撞时才追加八位确定性短哈希。 |
| Provider（模型提供方） | `models.Provider` 持有具名连接及共用策略；每个模型请求携带实际远端模型 ID。 |
| Round（轮次） | 一次输入引发的模型请求、工具执行与投递过程，转向输入与工具结果进入同一消息序列，工具调用额度与已加载工具持续到该轮结束。 |
| Turn（插件轮次） | `turn.Service` 持有的 `@agent/agent.turn.*` 任务：提交时绑定会话重置代次，在 Core 服务延续中串行执行并自动投递，终态从轮次结束起保留，原插件可在保留期内重复读取。 |
| Turn Skip（轮次跳过） | BeforeRun 返回 `RunPatch.Skip` 的状态；本轮不调用模型、不投递也不写历史，终态为 `silent`。 |
| Body Stream（正文流） | 一段直接回复正文。执行任意工具前结束当前流并取得回执，后续正文开启新流。 |
| Tool Call Record（工具调用记录） | `memory.ToolCallRecord` 保存工具名、操作键、状态、耗时及脱敏摘要，JSON 字段为 `tool_calls`。 |
| Conversation Entry（会话条目） | `memory.Entry` 保存正文、图片引用、压缩检查点或旧版冻结笔记（重放时跳过），Go 字段 `Category` 沿用 `kind` JSON 键。 |
| Reset Generation（重置代次） | 会话 reset 时递增的状态；追加前核对它，避免已清空的历史重新出现。 |
| Thinking Level（思考等级） | 模型声明的离散推理强度及默认值，来自手工配置或上游声明。选择按会话与模型保存在 `memory.Settings.ReasoningLevels`，reset 不清除。 |
| Compression Checkpoint（压缩检查点） | 记录同一模式已覆盖的历史序号，后续请求使用其后的历史及滚动摘要。 |
| EMA（指数移动平均） | 按实际用量校准估算，观测比值限制在 0.5～4，权重 0.2；正常样本可降低高估。 |
| MCP Connection（MCP 连接） | `mcp.Peer` 拥有单服务器生命周期，配置收敛到组件数据目录的 `mcp.json`。 |
| Imported Skill（导入的技能） | 技能目录中指向原目录的符号链接，编辑会改到原文件，删除只移除链接。 |
| Persona（人格） | 用户配置的系统提示词，基础排版规则以独立运行时段落注入。 |
