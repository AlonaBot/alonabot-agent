[English](README.md) · 简体中文

<p align="center">
  <img src="assets/icons/agent.svg" alt="AlonaBot Agent" width="96">
</p>

<h1 align="center">AlonaBot Agent</h1>

<p align="center">
  AlonaBot 官方 AI Agent。<br>
  支持多模型提供商、人设、记忆、MCP、技能、多模态图片理解、定时任务与工具调用。
</p>

## 核心特性

- **多模型接入与容灾**：支持 OpenAI、OpenAI 兼容、Anthropic、Gemini、DeepSeek 与 Ollama 协议，内置重试与备用模型回退机制。
- **人设与长期记忆**：支持按配置文件切换人设提示词，提供会话笔记、用户档案与可选的群成员独立上下文。
- **MCP、技能与工具扩展**：支持 `stdio` 与 `streamable-http` MCP 服务器、热重载 Markdown 技能（Skills）、跨插件工具调用与受策略管控的 `agent/shell` 工具。
- **多模态与引用转发理解**：递归读取引用与合并转发消息链，为识图模型直传图片，或为纯文本模型提供图像转述。
- **用户定时任务**：提供独立管理页，集中管理人设、MCP、技能、记忆、会话记录与用户定时任务。

## 快速使用

使用 Core v0.3.0 或更高版本，在运行 Core 的机器上执行：

```fish
alonabot install --source AlonaBot/alonabot-agent --yes
```

配置 Provider 与聊天模型后，发送 `/ask 你好`。

向 Agent 发送 `/new`（别名 `/reset`）清空当前会话。

管理员可使用 `agent/shell` 工具在 Core 主机的 Agent 数据目录中运行命令，获取完整 stdout、stderr 和退出码。在 WebUI 工具设置中可将策略改为 allow、confirm 或 deny。

## 文档

- [使用与配置](docs/usage.zh-CN.md)
- [开发与检查](docs/development.zh-CN.md)
- [打包与发布](docs/releasing.zh-CN.md)
- [AlonaBot 文档](https://alonabot.github.io/)

## 贡献

[贡献指南](CONTRIBUTING.zh-CN.md)

## 许可

[MIT](LICENSE)
