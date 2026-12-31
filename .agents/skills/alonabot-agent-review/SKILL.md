---
name: alonabot-agent-review
description: 审查 Agent 分支或 PR 时使用。
---

# 审查 Agent 分支或 PR

1. 先读[审查重点](../../../REVIEW.md)和[仓库约定](../../../AGENTS.md)，确认目标、比较基线和实际改动范围。
2. 从[模块地图](../../../docs/architecture/modules.md)定位受影响的入口。通读调用方与完整实现，对照[状态归属](../../../docs/architecture/state-ownership.md)追踪成功、失败、取消和恢复。按[编码规范](../../../docs/standards/README.md)核实注释中的并发、顺序和错误保证。
3. 按[测试规范](../../../docs/standards/tests.md)核对每种故障的独立验证和实际跳过项。按严重性给出文件位置、触发条件、影响和修复建议。
