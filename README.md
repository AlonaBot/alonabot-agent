English · [简体中文](README.zh-CN.md)

<p align="center">
  <img src="assets/icons/agent.svg" alt="AlonaBot Agent" width="96">
</p>

<h1 align="center">AlonaBot Agent</h1>

<p align="center">
  Official AI Agent for AlonaBot.<br>
  Multi-LLM providers, personas, memory, MCP servers, skills, multimodal vision, scheduled tasks, and tool calling.
</p>

## Highlights

- **Multi-Provider & Fallback**: Supports OpenAI, OpenAI-compatible, Anthropic, Gemini, DeepSeek, and Ollama protocols with configurable retries and fallback models.
- **Personas & Memory**: Customize system prompts per profile, maintain chat notes and user profiles, and optionally isolate conversations per group member.
- **MCP, Skills & Tools**: Connect `stdio` and `streamable-http` MCP servers, load Markdown-based skills dynamically, invoke plugin tools, and run policy-gated `agent/shell` commands.
- **Multimodal Context**: Recursively reads quoted and forwarded message chains with image input for vision models or automatic image captioning for text-only models.
- **Scheduled User Tasks**: Create and manage recurring or one-shot agent tasks directly through WebUI management pages.

## Quick start

Use Core v0.3.0 or later. On the machine running Core:

```fish
alonabot install --source AlonaBot/alonabot-agent --yes
```

Configure a provider and chat model, then send `/ask Hello`.

Send `/new` (alias `/reset`) to the Agent to clear the current conversation.

Administrators can use the `agent/shell` tool to run commands on the Core host in the Agent's data directory and receive complete stdout, stderr, and the exit code. Set its policy to allow, confirm, or deny in the WebUI tool settings.

## Documentation

- [Usage and configuration](docs/usage.md)
- [Development and checks](docs/development.md)
- [Packaging and releases](docs/releasing.md)
- [AlonaBot documentation](https://alonabot.github.io/)

## Contributing

[Contribution guide](CONTRIBUTING.md)

## License

[MIT](LICENSE)
