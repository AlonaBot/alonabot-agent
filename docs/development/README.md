# 开发指南

[文档目录](../README.zh-CN.md)

- [环境准备](environment.md)
- [CLI 与终端开发](cli.md)
- [开发 Provider](providers.md)
- [开发工具](tools.md)
- [开发管理页面](pages.md)
- [验证改动](verification.md)
- [打包与发布](releasing.md)

## 按任务定位

修改对话行为前，从[模块地图](../architecture/modules.md)找到状态所有者，再核对[依赖方向](../architecture/dependencies.md)。[集成测试](../../tests/)通过公开入口驱动真实 Core 与协议协作方；临时验证保存在 `*_local_test.go`。

| 要做的事 | 阅读入口 | 对应实现 |
| --- | --- | --- |
| 理解工具名称、策略与搜索 | [领域词汇](../../CONTEXT.md)、[工具发现与执行](../concepts/tools.md) | `tools/builtin`、`tools` |
| 修改轮次、投递与历史 | [模块地图](../architecture/modules.md) | `runtime/turn`、`runtime/dispatch`、`runtime/toolloop`、`messaging`、`memory` |
| 调整模型、窗口与回退 | [依赖方向](../architecture/dependencies.md) | `config`、`models`、`runtime/generation`、`compression`、`provider` |
| 管理 MCP、技能、人格及任务 | [模块地图](../architecture/modules.md) | 相应领域包及 `pages` |
| 编写代码、注释和测试 | [编码规范](../standards/README.md) | [环境准备](environment.md) |

组件与 Core 共享的操作键、SDK 接口及协议值由 Core 定义。跨仓变更先与 Router 协调共享契约；持久化表名、迁移编号及历史 JSON 字段保持兼容。
