---
name: alonabot-agent-develop
description: 开发或修改 Agent 组件时使用。
---

# 开发或修改 Agent 组件

1. 先读[仓库约定](../../../AGENTS.md)、[模块与状态所有者](../../../docs/agent/architecture/modules.md)、[依赖方向](../../../docs/agent/architecture/dependencies.md)、[状态归属](../../../docs/agent/architecture/state-ownership.md)、[环境准备](../../../docs/agent/development/environment.md)。
2. 追踪入口与调用方，按模块地图选择领域包。对照依赖方向修改实现及调用方，按开发指南同步资源。
3. 核对状态所有者、依赖边及受影响入口的运行结果。
