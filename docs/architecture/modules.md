# 模块与状态所有者

[架构](README.md) · [依赖方向](dependencies.md) · [状态归属](state-ownership.md)

[`agent.New()`](../../agent.go) 从嵌入资源创建插件，调用 [`handler.Register`](../../internal/handler/register.go) 装配每个实例共享的队列、轮次服务、任务登记表、模型目录和业务存储。下文的包名相对 `internal/`。

## 从注册入口定位

| 入口 | 注册位置 | 处理职责 |
| --- | --- | --- |
| 16 个命令 | [handler/commands.go](../../internal/handler/commands.go) | 菜单条件、权限及处理函数，控制命令由 `registerControls` 登记 |
| 3 个事件、1 个任务 | [handler/events.go](../../internal/handler/events.go) | 消息、群内追补、按钮和定时触发 |
| 20 个 RPC（含 3 个流式） | [api/turn.go](../../internal/api/turn.go)、[api/run.go](../../internal/api/run.go)、[api/model_rpc.go](../../internal/api/model_rpc.go) | 轮次与在途任务、独立 Run 与上下文、模型服务 |
| 2 个配置选项服务 | [handler/register.go](../../internal/handler/register.go) | `ConfigOptions` 分别绑定模型和人格查询 |
| 36 个 HTTP 路由 | [api](../../internal/api/) 的 `Register…HTTP` 函数 | 绑定管理操作、权限和响应。页面脚本与部分成功处理见[开发管理页面](../development/pages.md) |
| 迁移与生命周期 | [migration](../../internal/migration/)、[lifecycle](../../internal/lifecycle/) | 已发布迁移的顺序与内容、[启动、激活和停止](lifecycle.md) |

## 四个执行入口

入口提供 `execution.Request`，由 [execution.Machine.Execute](../../internal/execution/execute.go) 按需收集输入、等待执行槽并准备 `Round`。[阶段转换](../../internal/execution/transition.go)决定下一步，`Round` 驱动生成、正文投递和工具调用。收尾次序见[状态归属](state-ownership.md#执行与收尾)。

| 入口 | 从哪里开始 | 特有职责 |
| --- | --- | --- |
| 交互对话 | [conversation](../../internal/conversation/interactive.go) | 接纳消息、处理追补和用户反馈。`Responses` 与插件轮次共享请求准备，另提供[只读上下文查询](../../internal/conversation/context.go) |
| 插件轮次 | [turn](../../internal/turn/submission.go) | 校验提交身份，登记延续，等待前驱，提供控制、事件订阅和结果读取 |
| 定时任务 | [tasks/scheduled](../../internal/tasks/scheduled/trigger.go) | 解析目标，按任务历史键排队，处理投递与通知 |
| 独立 Run | [run](../../internal/run/run.go) | 限定工具范围，为 `RunStream` 事件编号，不读写会话历史 |

[装配入口](../../internal/handler/register.go)将 [turn.CheckSession](../../internal/turn/target.go) 注入上下文查询和定时执行，供它们核对未由 Core 入站事件确定的目标。

## 领域包

| 包 | 职责 |
| --- | --- |
| `dispatch` | 按发起人维护输入顺序，按历史键分配执行槽 |
| `config`、`models` | 配置迁移和校验、模型目录与能力快照、连接选择和重试 |
| `generation`、`modelservice` | 前者处理生成、流式生成与媒体准备，后者处理向量、语音、重排与决策的准入和选型 |
| `provider` | 共享请求、结果和错误分类。各协议子包负责转换与流解析，内部 `transport` 和 `decision` 分别处理传输与决策编解码 |
| `tools`、`tools/builtin`、`tools/approval` | 工具目录、发现与调用，内置工具声明与绑定，审批模型与人工确认策略 |
| `messaging`、`reply` | `InputReader` 按调用权限读取消息与媒体，`Round` 处理分段投递与回执，`reply` 发送 Markdown 回复 |
| `memory`、`compression` | 会话历史、图片、重置代次与工作区，上下文窗口、摘要和检查点 |
| `hooks`、`records` | 钩子快照与派发，运行记录、脱敏和用量上报 |
| `tasks`、`personas` | 任务触发规则、调度与取消，人格存储和 Profile 引用 |
| `skills`、`mcp`、`environment` | 技能目录与资源、MCP 连接与发现、子进程可见的环境变量 |
| `httpapi`、根目录 `i18n` | HTTP 与工具共用的严格 JSON 解码，按语言读取组件翻译 |
