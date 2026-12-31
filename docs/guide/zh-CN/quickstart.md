# 首次对话

[English](../en/quickstart.md) · [目录](README.md)

按[环境准备](../../development/environment.md)安装 AlonaBot CLI，然后在仓库根目录运行以下命令。

```fish
alonabot run . --console
```

在同一终端输入 `/new`，默认会收到 `Conversation cleared.`。按 Ctrl-C 停止。Core 将本地状态写入工作目录下的 `data/`。要使用 `/ask 你好`，请在启动前创建 `data/plugins/alonabot-agent-official/config.json`，按 [Agent 配置 Schema](../../../plugin_config_schema.json) 在 `providers` 中配置 Provider，在 `models` 中添加聊天模型，并将模型名称设为 `chat_model`。

安装后，在 WebUI 的模型设置中添加 Provider，填写名称、协议、地址及 API key（无需鉴权时不填），再添加引用该 Provider 的聊天模型并选择 `chat_model`。Provider 协议支持 `openai`、`openai-compatible`、`anthropic-messages`、`openai-responses`、`gemini-generate-content` 与 `ollama-chat`，以 [plugin_config_schema.json](../../../plugin_config_schema.json) 为配置依据。

保存配置并重启，发送 /ask 你好 验证模型连通性。
