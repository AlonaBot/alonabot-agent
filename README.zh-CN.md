[English](README.md) · 简体中文

<p align="center">
  <img src="assets/icons/agent.svg" alt="AlonaBot Agent" width="96">
</p>

<h1 align="center">AlonaBot Agent</h1>

<p align="center">
  AlonaBot 官方 AI Agent，为聊天接入模型对话、记忆与工具调用。
</p>

<p align="center">
  <a href="https://github.com/AlonaBot/alonabot-agent/actions/workflows/ci.yml"><img src="https://img.shields.io/github/actions/workflow/status/AlonaBot/alonabot-agent/ci.yml?branch=main&amp;label=CI" alt="CI"></a>
  <a href="https://github.com/AlonaBot/alonabot-agent/releases/latest"><img src="https://img.shields.io/github/v/release/AlonaBot/alonabot-agent" alt="最新 Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-blue" alt="许可：MIT"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/AlonaBot/alonabot-agent?label=Go" alt="go.mod 声明的 Go 版本"></a>
</p>

## 功能

- **多模型接入**：支持 OpenAI、Anthropic、Gemini、DeepSeek、Ollama 和 OpenAI 兼容服务，可配置重试与备用对话模型。
- **[插件模型服务](docs/reference/zh-CN/model-services.md)**：通过 `sdk/ai` 下的服务生成有序图文和向量、转写与合成语音、重排文档，或对同一段内容回答多道带概率的问题。
- **灵活对话**：通过 `/ask` 提问，默认支持私聊与群聊提及或回复，可另行开启唤醒词触发，并按群成员分开保存会话。
- **人设与记忆**：按配置文件选择人设，持久保存会话记忆与用户记忆。
- **图片与引用理解**：读取引用和合并转发消息链，为识图模型传入图片，或为纯文本模型配置图像转述。
- **工具、MCP 与技能**：调用插件工具，连接 `stdio` 或 `streamable-http` MCP 服务，加载带附属文件和脚本的技能。
- **定时任务**：Core 管理员可在对话中让 Agent 创建单次、固定间隔或 cron 任务，并在 WebUI 查看和取消。
- **WebUI 管理**：管理人设、MCP、技能和记忆，发现与测试模型，查看 token 用量。

## 截图

WebUI 的「模型」页管理 Agent 使用的提供商与模型，并提供模型测试和当日 token 用量。

![WebUI 模型页：提供商、对话模型、测试按钮与 token 用量](docs/assets/images/zh-CN/models.png)

## 安装

**整合发行已预装并启用 Agent**，配置对话模型后即可使用。

单独安装时，在 WebUI **「插件 → 商店」**中找到 **AlonaBot Agent** 并一键安装，或在运行 Core 的机器上执行：

```fish
alonabot plugin install alonabot-agent-official
```

组件 ID 来自 [plugin.yaml](plugin.yaml)。上述 ID 命令从发行包的 `packages/` 目录安装归档；从 GitHub Release 安装可使用：

```fish
alonabot plugin install --source AlonaBot/alonabot-agent --yes
```

## 配置

1. 在 WebUI **「模型」**页添加提供商，填写名称、协议、服务地址和 API 密钥。无需鉴权的服务可不添加 API 密钥。
2. 添加引用该提供商的对话模型，填写模型 ID；模型支持图片时在 `input_modalities` 中加入 `image`。
3. 在当前配置文件中，将 `chat_model` 设为该模型的配置名称。
4. 在已接入 AlonaBot 的会话中发送 `/ask 你好`。发送 `/new`（别名 `/reset`）清空当前会话。

主要配置项以 [plugin_config_schema.json](plugin_config_schema.json) 为准；表中「未指定」表示 Schema 未声明默认值。

| 字段 | 说明 | 默认值 |
| --- | --- | --- |
| `providers` | 提供商连接：名称、协议、服务地址和 API 密钥 | 未指定；协议与地址随模板变化 |
| `models` | 模型配置，关联提供商与远端模型 ID | 未指定 |
| `models[].type` | 模型类型；对话使用 `chat` | `chat` |
| `models[].max_output_tokens` | 最大输出 token 数，0 表示自动，未知时使用 2048 | `0` |
| `models[].context_window` | 上下文容量（token），0 表示自动，手工值应大于配置的最大输出 | `0` |
| `models[].input_modalities` | `[]` 自动同步，`["text"]` 表示仅文本 | `[]` |
| `models[].reasoning_levels` | 离散思考等级，如 `medium`、`high`、`max`；`[]` 自动同步 | `[]` |
| `models[].reasoning_default` | 会话未选择时使用的等级，必须与 `reasoning_levels` 同时填写并属于该集合 | 未指定 |
| `chat_model` | 使用的对话模型配置名称 | 未指定 |
| `default_persona` | 当前配置文件选择的人设 | 未指定 |
| `history_entries` | 裁剪模式或容量未知时的历史条数 | `20` |
| `compression_mode` | 压缩方式：`truncate` 或 `summary` | `summary` |
| `compression_model` | 压缩模型；留空沿用本次实际对话模型 | 未指定 |
| `compression_threshold` | 输入预算占用触发百分比，51～99 | `80` |
| `compression_prompt` | 自定义压缩上下文提示词（非空时替换内置摘要提示词，留空使用内置提示词） | 未指定 |
| `triggers` | 自由对话触发方式：`mention`、`wake_word`、`private` | `["private", "mention"]` |
| `wake_words` | 触发对话的唤醒词 | `[]` |
| `member_sessions` | 按群成员分开保存会话 | `false` |
| `providers[].<template>.max_attempts` | 每个对话模型的全部密钥共用的尝试次数，含首次请求，至少为 1 | `3` |
| `cooldown_enabled` | 跳过限流的密钥，直到上游指定的恢复时间 | `true` |
| `fallback_chat_models` | 可重试故障发生后，按顺序尝试的备用对话模型 | `[]` |
| `image_caption_model` | 为纯文本模型转述图片的识图对话模型；留空保留图片占位 | 未指定 |
| `image_caption_prompt` | 图像转述提示词 | 仅描述可见内容与可读文字 |
| `mcp_servers` | MCP 连接：`stdio` 配置命令、参数与秘密环境变量；`streamable-http` 配置 URL 与秘密请求头 | 未指定；传输方式默认 `stdio` |
| `conversation_service_enabled` | 允许用户直接与 Agent 对话 | `true` |

提供商协议支持 `openai`、`openai-compatible`、`anthropic-messages`、`openai-responses`、`gemini-generate-content` 和 `ollama-chat`。

Agent 默认启用。管理员用 `/agent off` 关闭当前配置文件下所有会话的 Agent，用 `/agent on` 恢复。也可以在「配置文件 → AI」切换「启用 Agent」。关闭期间，`/ask`、自动回复、按钮续聊和关联的定时任务都会停用。

管理员可通过 `/provider`、`/persona` 和 `/profile` 切换对话模型、人设和配置文件。用户可用 `/think`、`/think <等级>` 和 `/think reset` 查看、选择或恢复当前会话所用聊天模型的思考等级。自由对话默认开启私聊与群聊提及或回复，其中 `mention` 包含群聊提及和回复。已保存的显式 `triggers` 值保持不变，包括用于关闭自由对话的 `[]`。

管理员可使用 `agent/shell` 工具在 Core 主机的 Agent 数据目录中运行命令，获取完整 stdout、stderr 和退出码；在 WebUI 工具设置中可选择 `allow`、`confirm` 或 `deny` 策略。

引用消息、媒体、工具权限、MCP 与技能的详细用法见[使用指南](docs/README.zh-CN.md)。

## 开发

[安装 AlonaBot CLI](docs/development/environment.md) 后，在仓库根目录执行 `alonabot run . --console`，然后在同一终端输入 `/new`。要与模型对话，请[配置 Provider 后使用 `/ask`](docs/guide/zh-CN/quickstart.md)。

- [开发与检查](docs/development/environment.md)
- [贡献指南](CONTRIBUTING.zh-CN.md)
- [打包与发布](docs/development/releasing.md)
- [AlonaBot 文档](https://alonabot.github.io/)
- [AlonaBot Core 仓库](https://github.com/AlonaBot/AlonaBot)

许可：[MIT](LICENSE)。
