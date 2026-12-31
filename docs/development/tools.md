# 开发工具

[开发指南](README.md) · [工具发现与执行](../concepts/tools.md) · [工具参考](../reference/zh-CN/tools.md)

1. 用模型工具名或 Core 操作策略键在 [tools/builtin](../../internal/tools/builtin/) 定位声明。例如 [SendMessage](../../internal/tools/builtin/send_message.go) 将名称、操作规格、模型定义、参数解码和调用入口放在一起。业务动作由对应领域实现。
2. 在 [builtin.go](../../internal/tools/builtin/builtin.go) 核对装配顺序。`Operations` 从声明提取上报规格，[Reporter](../../internal/tools/operations.go) 合并 MCP 操作并上报 Core。身份、目标和可用能力在构建本轮目录时绑定。
3. 分别用获准和被拒的身份检查实际调用与回执。核对[审批策略](../../internal/tools/approval/review.go)和 [Tool.Invoke](../../internal/tools/invoke.go) 记录的状态、耗时与脱敏摘要。延迟工具先搜索再调用，换一轮检查加载状态已清除。
