---
name: alonabot-agent-develop
description: 开发或修改 Agent 组件时使用。
---

# 开发或修改 Agent 组件

1. 先读[仓库约定](../../../AGENTS.md)、[模块与状态所有者](../../../docs/architecture/modules.md)、[依赖方向](../../../docs/architecture/dependencies.md)、[状态归属](../../../docs/architecture/state-ownership.md)、[环境准备](../../../docs/development/environment.md)。
2. 从注册点追到消费方，核对共享状态由谁构造、谁持有。由消费方声明所需操作。改变执行流程时沿[四个入口](../../../docs/architecture/modules.md#四个执行入口)核对阶段转换和收尾。
3. 按[编码规范](../../../docs/standards/README.md)通读受影响的函数和文件。分清长期依赖、本轮状态与单次输入，定位重复决策和多层转发的来源。主流程保持同一抽象层级。
4. 写齐包文档和导出声明注释。私有函数和方法补足签名未表达的契约，省去简单复述。按编号复述阶段顺序，对照调用方核实关键约束。
5. 用 `go list` 核对直接依赖，按[验证指南](../../../docs/development/verification.md)检查受影响的入口，并对照[审查重点](../../../REVIEW.md)自查。
