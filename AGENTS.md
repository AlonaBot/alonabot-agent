# Agent 官方组件 开发约定

## 项目背景

本仓是 AlonaBot 官方组件，作为独立进程经 SDK 与 Core 通信；协议、SDK 接口与可调参数由 Core 定义，本仓只使用，不另起别名或常量副本。

## 硬规则

以下摘自 [Core 编码规范](https://github.com/AlonaBot/AlonaBot/blob/main/docs/zh-CN/standards/README.md)，写代码时直接遵守，细节以原文为准；Core 修改规范时同步本节。工具已检查的规则（gofmt、注释检查、golangci-lint）不在此列。

1. 校验只放在信任边界（协议输入、插件数据、用户配置、文件系统、外部响应）；包内与包间调用不重复判空，不为不可能的情况写兜底分支。
2. 限额、超时、重试、截断、降级要有契约或可复现故障依据；新依赖先说明必要性并取得维护者批准。
3. 错误用 `%w` 保留原因，只在有处理权的一层记录；部分成功与错误一起返回，不伪造空成功。
4. 日志、错误字符串、CLI 输出用英文，错误小写开头、不加句号；面向用户的文字走 i18n；代码注释用简体中文。
5. 日志正文写成能独立读懂的句子（组件、动作、结果、原因）；用 `slog` 包函数记录，不为日志新增构造参数、结构字段或 context 值。
6. 命名不用 `Kind`、`Info`、`Data`、`Item`、`Manager`、`Helper`、`Util`、`Common` 等泛词，字段与导出符号不缩写（`Cfg`、`Mgr`、`Msg`、`Req`）；包名不用 `util`、`common`、`types`。
7. 有含义的数值和字符串写成命名常量，同一个值只定义一次。
8. 导出符号写文档注释，以标识符开头；函数写它做什么、保证什么，不写「X 是……」，任何声明都不以「用于」开头；多阶段函数用 `// 1. ...` step 注释；注释只写现状，不写计划或进度。
9. 修改内部签名或语义时同步全部调用方；已发布的状态库迁移和公开接口按[版本与兼容性](https://github.com/AlonaBot/AlonaBot/blob/main/docs/zh-CN/standards/compatibility.md#版本与兼容性)维护。
10. 只提交覆盖主路径的集成测试，单元与回归测试写在 `*_local_test.go`，不提交。

## 开发入口

- 贡献、编码与测试提交规则：[本仓指南](CONTRIBUTING.zh-CN.md)及其引用的 Core 现行贡献指南。
- 改实现前读受影响代码、调用方和当前 diff，保留其他维护者改动；Git 写操作在独立 worktree，提交与远端操作按明确授权执行。
- 使用与能力：[使用指南](docs/usage.zh-CN.md)；环境、生成器和检查：[开发指南](docs/development.zh-CN.md)；打包：[发布指南](docs/releasing.zh-CN.md)。
- 文档与 GitHub 变更检查链接、YAML、脚本及 `git diff --check`；代码按开发指南运行 gofmt、vet、golangci-lint、race、五平台 pure-Go 构建和 `alonabot check .`。
- 新维护说明和代码注释用简体中文，日志与错误用英文；公开文档中英同步，依赖变更先获批准。
