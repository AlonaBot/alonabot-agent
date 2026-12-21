---
name: alonabot-agent-review
description: 审查 Agent 分支或 PR时使用。
---

# 审查 Agent 分支或 PR

1. 先读[仓库约定](../../../AGENTS.md)、[状态归属](../../../docs/agent/architecture/state-ownership.md)、[上下文与历史重放](../../../docs/agent/concepts/context.md)、[工具发现与执行](../../../docs/agent/concepts/tools.md)、[Agent 编码规范](../../../docs/agent/standards/README.md)。
2. 按基线逐项追踪配置、历史兼容、模型回退及权限。核对交付后中断、重置并发和连接退出路径，再检查命名和测试范围。
3. 通读受影响的完整函数和文件，检查主流程层级、状态归属、参数关系、重复判断和多层转发。用复杂度指标定位代码，结合具体维护问题和行为验证给出判断。
4. 检查包文档与导出声明注释。对照实现及调用方核实私有函数和方法的隐含责任、并发、顺序与失败语义。简单函数无额外约束时可省略注释。按编号复述流程，核对分支原因是否紧邻对应代码。
5. 按严重性给出文件位置、触发条件、影响和修复建议。
