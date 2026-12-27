---
name: alonabot-agent-pr
description: 准备提交、PR 或发行检查时使用。
---

# 准备提交、PR 或发行检查

1. 先读[仓库约定](../../../AGENTS.md)、[验证改动](../../../docs/agent/development/verification.md)、[打包与发布](../../../docs/agent/releasing.md)。
2. 按[贡献指南](../../../CONTRIBUTING.zh-CN.md)校验标题和提交消息，填写[模板](../../../.github/PULL_REQUEST_TEMPLATE.md)。PR 中先看 `Repository` 选择了哪些路径，再核对当前 head 的 `Component checks` 及各步骤。区分成功、跳过、等待和失败，跳过的测试按未运行记录。
3. 手动运行和发布检查启用 race。获准发版后，核对同一标签的质量检查、五平台归档验证和 Release 草稿。全部通过后等待指定维护者本人在 `release-approval` 批准，公开后再核对附件。逐项核对并行打包结果与汇总后的归档清单。
