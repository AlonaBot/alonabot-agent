---
name: alonabot-agent-test
description: 选择验证范围或复现故障时使用。
---

# 选择验证范围或复现故障

1. 先读[仓库约定](../../../AGENTS.md)、[验证改动](../../../docs/agent/development/verification.md)、[CLI 与终端开发](../../../docs/agent/development/cli.md)、[Agent 编码规范](../../../docs/agent/standards/README.md)。
2. 按 diff 选择检查。会话问题使用嵌入式终端复现，协议问题用 `go test ./tests` 运行集成场景，涉及 MCP 命令时按验证指南单独检查 stdio 握手与工具发现。记录输入、身份和实际输出。
3. 列出已运行命令、平台和未覆盖的外部行为。
