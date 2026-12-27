# Agent 官方组件 开发约定

## 项目背景

本仓是 AlonaBot 官方组件，作为独立进程经 SDK 与 Core 通信；协议、SDK 接口与可调参数由 Core 定义，本仓只使用，不另起别名或常量副本。

## 硬规则

以下摘自 [Core 编码规范](https://github.com/AlonaBot/AlonaBot/blob/main/docs/agent/standards/README.md)，写代码时直接遵守，细节以原文为准；Core 修改规范时同步本节。工具已检查的规则（gofmt、注释检查、golangci-lint）不在此列。

1. 校验只放在信任边界（协议输入、插件数据、用户配置、文件系统、外部响应）；包内与包间调用不重复判空，不为不可能的情况写兜底分支。
2. 限额、超时、重试、截断、降级要有契约或可复现故障依据；新依赖先说明必要性并取得维护者批准。
3. 错误用 `%w` 保留原因，只在有处理权的一层记录；部分成功与错误一起返回，不伪造空成功。
4. 日志、错误字符串、CLI 输出用英文，错误小写开头、不加句号；面向用户的文字走 i18n；代码注释用简体中文。
5. 日志正文写成能独立读懂的句子（组件、动作、结果、原因）；用 `slog` 包函数记录，不为日志新增构造参数、结构字段或 context 值。
6. 命名不用 `Kind`、`Info`、`Data`、`Item`、`Manager`、`Helper`、`Util`、`Common` 等泛词，字段与导出符号不缩写（`Cfg`、`Mgr`、`Msg`、`Req`）；包名不用 `util`、`common`、`types`。
7. 有含义的数值和字符串写成命名常量，同一个值只定义一次。
8. 每包保留一份包文档，多文件包列“包的组成”。导出声明必写文档注释。私有函数和方法须写明名称与签名未表达的调用责任、状态归属、并发、顺序、错误语义或业务约束，简单且无额外约束时可省略。声明注释以标识符开头，多阶段流程用平铺编号说明目的，分支原因写在对应代码旁。
9. 修改内部签名或语义时同步全部调用方；已发布的状态库迁移和公开接口按[版本与兼容性](https://github.com/AlonaBot/AlonaBot/blob/main/docs/agent/standards/compatibility.md#版本与兼容性)维护。
10. 主路径集成测试及专用设施放在同一模块的 `tests/`，包内测试留在所属包。只提交覆盖主路径的集成测试，单元与回归测试写在 `*_local_test.go`，不提交。
11. 工具可见性使用 `VisibilityAlways` / `VisibilityDeferred`；模型名称采用共享契约规定的可读形式，Core 操作策略键保持原值。
12. 所有工具通过统一执行入口记录安全摘要与实际状态；参数摘要最多 200 rune，结果摘要最多 300 rune；协议私有重放载荷只保留在当前轮次。
13. 审查受影响的完整函数和文件。主流程保持同一抽象层级，分开长期依赖、本轮状态与单次输入。按状态归属和决策职责处理过多参数、重复判断与多层转发，复杂度指标只用于定位问题。

## 先读什么

| 任务 | 阅读入口 | 完成前检查 |
| --- | --- | --- |
| 开发或修改 Agent 组件 | [alonabot-agent-develop](.agents/skills/alonabot-agent-develop/SKILL.md) | 核对状态所有者、依赖边及受影响入口的运行结果 |
| 选择验证范围或复现故障 | [alonabot-agent-test](.agents/skills/alonabot-agent-test/SKILL.md) | 列出已运行命令、平台和未覆盖的外部行为 |
| 用真实模型检查功能与记忆、重跑失败场景 | [alonabot-agent-live-test](.agents/skills/alonabot-agent-live-test/SKILL.md) | 核实隔离与预算，逐项复核对话原文 |
| 评测后台人格的长聊、群聊与办事表现 | [alonabot-agent-roleplay-eval](.agents/skills/alonabot-agent-roleplay-eval/SKILL.md) | 核对不同供应商、费用、原文引用与默认人格对照 |
| 审查 Agent 分支或 PR | [alonabot-agent-review](.agents/skills/alonabot-agent-review/SKILL.md) | 按严重性给出文件位置、触发条件、影响和修复建议 |
| 维护双语文档和项目技能 | [alonabot-agent-docs](.agents/skills/alonabot-agent-docs/SKILL.md) | 检查双语对应、相对链接、锚点、图片及技能入口 |
| 准备提交、PR 或发行检查 | [alonabot-agent-pr](.agents/skills/alonabot-agent-pr/SKILL.md) | 记录检查结果和未运行项，按明确授权执行远程操作 |
| 了解项目与状态所有者 | [维护导读](docs/agent/README.md)、[模块地图](docs/agent/architecture/modules.md) | 改动归属明确，锁与连接有唯一所有者 |
| 新增或调整跨包调用 | [依赖方向](docs/agent/architecture/dependencies.md) | 依赖表与实际 import 一致，无循环依赖 |
| 工具、提示词与历史 | [术语表](docs/agent/concepts/glossary.md) | 常驻可见性、操作键及序列化兼容 |
| 编码与注释 | [编码规范](docs/agent/standards/README.md)、[Core 注释规范](https://github.com/AlonaBot/AlonaBot/blob/main/docs/agent/standards/comments.md) | 对照实现与调用方核实注释中的保证，commentcheck 零错误 |
| 修改测试与构建 | [开发指南](docs/agent/development/verification.md) | 集成主路径及所需平台验证有实际结果 |
| 修改公开文档 | [使用指南](docs/README.zh-CN.md)及英文对应页 | 中英行为同步，维护知识单一来源 |

## 开发入口

两套评测共用 [evals.sh](.agents/skills/alonabot-agent-live-test/evals.sh) 的仓库与提交。仅主动执行评测时取用该版本，按对应提交的 `AGENTS.md` 和同名 Skill 操作。本地联调在 Agent 根目录设置 `set -lx AGENT_EVALS_DIR (realpath ../evals)`，读取 `$AGENT_EVALS_DIR/AGENTS.md`。

- 提交消息、PR 标题和 squash 消息采用 `type(scope): 中文摘要`；破坏性变更用 `!` 与独立 `BREAKING CHANGE:` 说明。按 [贡献指南](CONTRIBUTING.zh-CN.md)运行提交校验并完成 PR 模板。
- 贡献、编码与测试提交规则：[本仓指南](CONTRIBUTING.zh-CN.md)及其引用的 Core 现行贡献指南。
- 改实现前读受影响代码、调用方和当前 diff，保留其他维护者改动；Git 写操作在独立 worktree，提交与远端操作按明确授权执行。
- 使用与能力：[使用指南](docs/README.zh-CN.md)；环境、生成器和检查：[开发指南](docs/agent/development/verification.md)；打包：[发布指南](docs/agent/releasing.md)。
- 文档与 GitHub 变更检查链接、YAML、脚本及 `git diff --check`；代码按开发指南运行 gofmt、vet、golangci-lint、race、五平台 pure-Go 构建和 `alonabot check .`。
- 新维护说明和代码注释用简体中文，日志与错误用英文；公开文档中英同步，依赖变更先获批准。
