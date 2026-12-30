---
name: alonabot-agent-test
description: 选择验证范围或复现故障时使用。
---

# 选择验证范围或复现故障

1. 先读[仓库约定](../../../AGENTS.md)和[测试规范](../../../docs/standards/tests.md)，确定要观察的行为和能触发故障的输入。
2. 按[集成场景](../../../docs/development/verification.md#集成场景)选择测试，先单独复现，再检查受影响的入口。会话问题可用[CLI 终端](../../../docs/development/cli.md)核对实际回复。MCP stdio 另验握手与发现。
3. 兼容 SDK 升级按[对照要求](../../../docs/standards/tests.md#兼容-sdk-升级)核对两次运行。并发路径加 `-race`，平台相关改动核对构建标签和跳过原因。
4. 按[构建与检查](../../../docs/development/verification.md#构建与检查)补齐验证。记录命令、平台和结果，区分本地集成、模拟响应、交叉编译与真实平台验证。
