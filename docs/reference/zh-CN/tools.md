# 工具与 MCP

[English](../en/tools.md) · [目录](README.md)

每轮默认不限工具调用次数。设置 `tool_call_limit` 后，只有已知工具占用次数，追补共用余额。同批调用按顺序执行，超出部分跳过，Agent 再请模型总结进展和待办。

相同工具和参数连续返回相同结果时，第 3 次起提醒模型换方法，第 5 次起跳过。由 2 至 4 次调用组成的循环按完整圈数判断，圈内至少有两种不同的工具或参数组合。单次调用的结果交替变化时仍可继续轮询，`view_image` 也会比较图片内容。

同一工具连续失败或因重复被跳过累计 8 次，Agent 请求总结并提示停止。未知工具共用一个失败计数。已知工具成功后清零自身和未知工具的计数。用户拒绝确认和命令非零退出码不计失败。

`execute_shell` 和技能脚本从进程启动起默认限时 180 秒，等待确认不计时。超时或取消时，Agent 终止进程组（Windows 上为 Job Object）并停止等待已脱离进程组的子进程输出。超时时模型收到已读输出和超时说明，可继续处理。将 `command_timeout_seconds` 设为 0 可取消时限。

工具搜索默认开启，可在 WebUI「配置文件 → AI → 工具」或 Agent 配置中关闭 `tool_search`，各 Profile 可分别覆盖或跟随默认。交互使用会话 Profile，定时任务沿用调度调用的默认 Profile。开启时，execute_shell、write_memory、send_message、delete_message、edit_message、get_message_format、render_image、view_image、read_file、apply_patch、list_skill、load_skill 和三个任务工具在可用时始终直接提供。插件可用 `Visible()` 声明工具常驻，或用 `Visible(check)` 仅对符合条件的调用者常驻。管理员仍可通过工具策略禁用这些工具。对于延迟加载的工具，系统提示只列名称与简短说明。模型通过 `search_tool` 使用 `select:Name1,Name2` 精确加载、中英文关键词（支持 `+必须词`）搜索，或以 `*` / 空查询分页浏览；可用 `cursor` 和 `max_results` 控制分页。下一轮会按仍保留的历史恢复已加载或调用的工具、已查看的消息格式，并重新检查当前 Profile 和目标。不会把完整 Schema 写进会话；压缩会移除较旧的历史，`/new` 清空工作集。关闭后一次提供全部定义。第三方名称采用 `plugin__<plugin>__<tool>`、`mcp__<server>__<tool>` 或 `adapter__<qualified_action>`，权限仍使用原 Core 操作键。

Agent 只为当前会话或定时任务配置的目标发现平台动作。同名动作只向模型提供最高可用版本。包括账号类、管理类和未声明副作用的动作，平台动作的缺省均为**允许**。在「配置文件 → 工具」按平台和动作设为**确认**或**拒绝**可收紧权限。确认需要可信的交互用户，后台任务无法完成确认；Core 的实例、会话准入与平台权限仍然生效。

普通多行回复直接在正文中使用实际换行。send_message 负责媒体、按钮、引用或转发等组合内容，相邻 text 片段沿用平台的行内拼接规则。执行任何工具前，Agent 先完成当前正文投递，再继续工具和后续正文。会话历史保存执行状态、耗时及脱敏的调用摘要。

搜索忽略大小写，在可读名称、原始名称和描述中匹配，支持中文词片段；名称命中权重更高，同分按可读名称排序。例如 `search_tool({"query":"calendar event"})` 每页返回并加载最多 5 个工具及完整描述；使用同一查询和返回的 `next_cursor` 继续翻页。无匹配时可换词重搜。每条新消息和每次定时执行重新建立目录。搜索计入现有工具调用步数，首次发现工具会增加一次模型往返。

`search_tool` 在工具结果中返回完整 `input_schema`，系统目录和供应商工具列表保持固定。模型通过常驻的 `call_tool({"name":"mcp__echo__echo","arguments":"{\"text\":\"hello\"}"})` 调用已加载工具。`arguments` 是 JSON 对象字符串，代价是多一层转义，换来固定的函数名和参数结构，适用于只接受已声明函数的接口。Agent 同时校验转发入口和目标的可见性，按实际目标执行权限检查、记录摘要。历史恢复的定义随本轮输入发送。

`get_message_format` 查询当前目标的格式、限制和组合。图片、视频、语音、文件、提及、引用、合并转发、按钮和 Adapter 扩展按展示顺序放在同一逻辑消息中，交给 `send_message`。工具只提交一次，由 Core 在投递前检查格式与组合，并返回拒绝原因或部分投递回执。

媒体来源可用 HTTPS URL、已上传的 `media_ref`，或本轮附件路径（例如 `message[0]`、`message[1].nodes[0].chain[2]`）。交互会话中的 Core 管理员还可用绝对 `local_path`：Agent 展示完整路径和目标，获得确认后才读取并上传。即使发送工具策略为 allow，本地文件也需要确认；定时任务和其他用户使用前三种来源，定时任务没有输入附件，但可发送本次生成的图片。

Core 管理员在对话中发送、引用或转发的图片、文件、视频和语音会保存到 Agent 数据目录的 `workspace`，消息中注明本地路径，模型可用 `execute_shell` 和主机上已安装的程序读取。管理员还可让 `view_image` 用 `path` 查看主机上的图片，例如视频截图。当前 Profile 禁用 `agent/shell`、Unix 主机没有 `sh`或发送者不是管理员时不保存附件。`workspace` 也是 `execute_shell` 的工作目录，其中的附件和临时文件 24 小时未变动后删除，每小时检查一次；`/new` 和清空会话会立即删除该会话的附件。文件下载失败时，消息中写明原因，对话继续。

`render_image` 和 `view_image` 分别由 Profile 的 `agent/render_image` 和 `agent/view_image` 控制，默认允许。只有全局渲染已开启、地址已配置且服务支持受限 Chromium 时，模型才能使用 `render_image`。传入 `html`（可含 CSS、SVG）或 `markdown`，二选一；可用 `width` 指定正整数像素宽度。脚本和外部资源已禁用。用 `<img src="attachment:message[0]">` 或 CSS `url(attachment:message[0])` 引用本轮授权图片，Agent 会嵌入原图。无效引用会让整次渲染失败。

渲染只返回 `attachment`、`width` 和 `height`，不会自动发送。视觉模型可用 `view_image({"attachment":"image_1"})` 查看成图或其他本轮授权图片。查看沿用图片缩放设置，消耗视觉 Token，查看副本不写入长期历史。若修改排版后得到 `image_2`，调用 `send_message({"parts":[{"type":"image","source":{"attachment":"image_2"}}]})` 即可只发送第二版。纯文本模型可跳过查看直接发送。引用在本轮结束时失效。

扩展按用途查询，例如 `get_message_format({"query":"music"})`，有 `next_cursor` 时继续翻页；选中名称后用 `{"type":"名称"}` 读取各声明版本、字段和可发送示例。组合查询可用 `{"type":"buttons","combine_with":["image"]}`。平台会决定相册、转发与按钮如何投递。

定时正文按运行时查询到的文本限额分块。历史依次保存已投递的正文和富消息文字摘要，富消息摘要仅含格式、说明、按钮标签和回执。回执保留物理投递的片段下标、句柄、错误与状态；只有 `rejected`、`not_attempted` 标记 `resend_safe`。结果为 `unknown` 时提示模型说明结果未知并停止补发。已发内容提示模型避免在正文复述。

AI 正文（包括流式和缓冲输出）及 `send_message` 由模型决定是否提及或引用，Core 不自动添加提及、引用或前缀。交互回复仍沿用长消息转发阈值。命令反馈仍可按配置自动修饰首条回复。

`send_message` 的 `terminate` 与 `parts` 同级，省略时默认为 `false`。例如只发一张本轮图片并结束，可调用 `send_message({"parts":[{"type":"image","source":{"attachment":"image_1"}}],"terminate":true})`。同批工具仍依次执行。只有每项调用都成功且都请求结束，Agent 才跳过下一次模型请求。中间进度、混入查询、拒绝、部分成功或结果未知都会让模型继续处理结果。已经发出的正文会保留，收尾时收到的追补仍会处理。

`delete_message` 用非空的 `message_refs` 数组撤回一条或多条消息，引用须互不重复。逐项核对 `items` 中的 `accepted`、`rejected`、`not_attempted` 或 `unknown`。`edit_message` 用单个 `message_ref` 和非空 `text` 原地替换正文。平台不支持编辑时，Agent 会说明限制，避免撤回重发。结果未知时先核实，避免重复操作。

两个工具要求当前会话和机器人账号匹配。完整引用取自入站消息、可读引用、已确认的发送回执或成功的会话动作（Chat scope）。

Adapter Action 的结果 Schema 须在顶层 `properties` 中显式声明 `alonabot_message_refs` 为字符串数组（支持 SDK 为 `[]string` 生成的可空数组）。Agent 只登记当前机器人账号和会话下的完整句柄，保留动作原始结果。失败回执、嵌套字段、未声明字段和裸消息 ID 均不提供操作依据。

目标不清时先查历史，再向用户确认。`agent/delete_message` 属于破坏性操作，默认 `confirm`。`agent/send_message` 和 `agent/edit_message` 属于写操作，默认 `allow`。管理员可在 Profile 中分别设置 `allow`、`confirm` 或 `deny`。确认需要可信交互用户，平台仍须支持该操作并授予机器人相应权限，尤其是撤回其他成员的消息。

富消息发送保留原始 `parts` 下标。`BeforeSend` Hook 改变消息链时，Core 在平台投递前以 `FAILED_PRECONDITION` 拒绝发送；工具结果和 rich 历史保留 rejected 回执及错误。正文流沿用原有 Hook 行为。

链接按钮直接打开 URL；选项按钮把可见标签作为点击者的新一轮输入，使用点击者当前的权限与正常工具确认。`/new` 后点击旧选项仍按普通文字处理。

`agent/shell` 向交互会话中的管理员开放，在 Core 主机的 `workspace` 临时目录中执行 shell 命令，需要长期保留的文件应写到别处：Unix 使用 `sh -c`，Windows 使用 Windows PowerShell 5.1，以 JSON 返回完整 stdout、stderr 和退出码，并随调用上下文取消或到期。在 WebUI 工具设置中可选择 allow、confirm 或 deny 策略。工具说明会告诉模型主机的操作系统和架构。

`agent/load_skill`（模型看到的名称是 load_skill）读取技能正文和附属文件，也能执行技能目录中的脚本，对所有用户和定时任务开放。运行方式和限制见[技能格式](skills.md)。

`list_skill` 列出本轮已启用且当前 Profile 可见的技能，`load_skill` 从同一快照读取正文。没有可用技能时，两项工具和技能简述都会隐藏。

交互式 Core 管理员可用 `read_file` 读取 UTF-8 文本，或用 `apply_patch` 将现有文件中唯一匹配的非空 `old_string` 替换为 `new_string`。`path` 支持绝对路径，相对路径从 `workspace` 解析。两项操作分别使用 `agent/read_file`（默认允许）和 `agent/apply_patch`（默认确认）。工具会检查原路径和符号链接目标，拒绝 `.env`、`.ssh`、Core 配置等敏感路径。文件内容会发送给模型。替换通过同目录重命名完成，保留权限位，文件所有者、扩展属性及硬链接关系可能变化。

官方工具使用 `search_store`、`list_packages`、`search_web`、`get_chat_administrators` 等模型名。Core 操作键和已有钩子筛选名保持原值。

Agent 启动后向 Core 上报内置工具，并连接已配置的 MCP 服务器、上报其工具；MCP 配置变化或重新连接后更新目录。因此首次调用前即可在 WebUI 工具设置中选择策略。`deny` 的工具不提供给模型，`confirm` 的工具在执行前请求确认。连接失败的服务器不影响其他工具，下一轮对话或手动重连成功后补充上报。定时任务没有可确认的用户，不能调用 MCP 工具。

MCP 服务器统一保存在 Agent 插件数据目录的 `mcp.json`（`<plugin_data>/<agent>/mcp.json`）。可在 MCP 管理页增删改，或直接编辑文件后点击重新读取。支持 `stdio`、`streamable-http` 和 `sse`：stdio 配置 command、args 和 env，服务器进程只能看到 `PATH`、`HOME` 等基本环境变量和 env 中的变量，HTTP/SSE 配置 URL 和 headers。env / headers 中的密钥以明文保存；Agent 写入时将文件权限设为 `0600`（仅文件所有者可读写）。请勿将该文件提交到版本库或分享给他人。只配置可信服务并按实际权限开放工具。Agent 启动时若文件缺失，自动迁移旧 `mcp_servers` 配置及 SQLite 托管记录，同名以 SQLite 为准；旧数据保留，之后以 `mcp.json` 为准。

## 工具自动审批

将 Profile 的 `tool_approval_model` 设为一个 `decision` 或 `chat` 模型的配置名，留空保持人工确认。仅交互调用的 `confirm` 策略会送审。`allow` 直接执行，`deny` 直接阻止，`RequireConfirmation` 始终要求人工确认。

审批模型接收用户和会话标识、本轮文字和图片或转述、工具名称、描述、副作用及脱敏参数摘要。图片内容会发给所选供应商。参数摘要被截断时直接请用户确认。模型选择 `allow` 时继续由 Core 校验权限，选择 `deny` 时立即阻止本次调用。`unknown`、并列、拒答、格式错误或模型调用失败时回到人工确认。父调用取消或到期后终止。日志记录模型、选择、选项说明和概率，放行不设概率阈值。

Telegram 点击允许或拒绝按钮。OneBot 11 在原会话发送 `允许 编号` 或 `拒绝 编号`，编号只对原发起人有效且只用一次。
