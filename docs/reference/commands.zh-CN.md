# 命令

[English](commands.md) · [目录](../README.zh-CN.md)

发送 `/ask 你好` 发起对话，发送 `/new`（别名 `/reset`）清空当前会话。自由对话由当前 Profile 的 `triggers` 控制：`mention`、`wake_word`、`private`，默认为 `["private", "mention"]`（私聊与群聊提及或回复），已保存的显式值保持不变，设为 `[]` 可关闭自由对话；`wake_words` 提供唤醒词。管理员可用 `/agent on`、`/agent off` 切换自由对话，`/provider` 查看或选择聊天模型，`/persona` 查看或选择人设，`/profile` 查看或选择配置文件。

群聊默认共享会话（`member_sessions: false`）。只有机器人管理员可以用 `/new`（别名 `/reset`）重置共享会话，或用 `/compact` 手动压缩共享会话。其他成员在 `/help` 中看不到这两条命令，直接发送命令或别名时，Core 会拒绝执行且不回复。平台群主或群管理员身份本身不授予这些权限。私聊和群内独立会话可由本人重置或压缩。

发送 `/compact` 手动处理当前会话，或发送 `/compact 保留文件路径和投递回执` 追加本次摘要重点。回复显示方式及估算前后 token 占用。小容量压缩模型分批读取原文。摘要请求失败、为空、截断或未缩小上下文时，本轮结束并返回具体原因，保留上一份有效状态；固定输入耗尽预算时也会停止请求。
