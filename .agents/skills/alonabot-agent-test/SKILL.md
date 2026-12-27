---
name: alonabot-agent-test
description: 选择验证范围或复现故障时使用。
---

# 选择验证范围或复现故障

1. 先读[仓库约定](../../../AGENTS.md)、[验证改动](../../../docs/agent/development/verification.md)、[CLI 与终端开发](../../../docs/agent/development/cli.md)、[Agent 编码规范](../../../docs/agent/standards/README.md)。
2. Go 改动检查格式、受影响包的普通测试和构建。依赖或公共入口变化时扩大到全部受影响的包，按开发指南补充 vet 和 lint。并发路径加 `-race`，平台相关改动验证对应目标。CI 改动核对触发条件、执行脚本和实际运行结果。
3. 会话问题使用嵌入式终端复现，协议问题用 `go test ./tests` 运行集成场景，涉及 MCP 命令时按验证指南单独检查 stdio 握手与工具发现。记录输入、身份和实际输出。
4. 列出已运行命令、平台和未覆盖的外部行为。
