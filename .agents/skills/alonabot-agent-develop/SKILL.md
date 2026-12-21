---
name: alonabot-agent-develop
description: 开发或修改 Agent 组件时使用。
---

# 开发或修改 Agent 组件

1. 先读[仓库约定](../../../AGENTS.md)、[模块与状态所有者](../../../docs/agent/architecture/modules.md)、[依赖方向](../../../docs/agent/architecture/dependencies.md)、[状态归属](../../../docs/agent/architecture/state-ownership.md)、[环境准备](../../../docs/agent/development/environment.md)。
2. 追踪入口与调用方，按模块地图选择领域包。对照依赖方向修改实现及调用方，按开发指南同步资源。
3. 按[编码规范](../../../docs/agent/standards/README.md)通读受影响的函数和文件。分清长期依赖、本轮状态与单次输入，定位重复决策和多层转发的来源。主流程保持同一抽象层级。
4. 写齐包文档和导出声明注释。私有函数和方法补足签名未表达的契约，省去简单复述。按编号复述阶段顺序，对照调用方核实关键约束。
5. 核对状态所有者、依赖边及受影响入口的运行结果。
