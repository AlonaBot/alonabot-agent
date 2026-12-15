# 参与贡献

[English](CONTRIBUTING.md)

遵循现行 [Core 贡献流程与编码规范](https://github.com/AlonaBot/AlonaBot/blob/main/CONTRIBUTING.zh-CN.md)。本组件变更提交到本仓；较大改动先在 Issue 确认方向，新增依赖先取得维护者明确批准。

代码注释、内部维护说明与 commit message 使用简体中文；日志、错误、标识符和 CLI 输出使用英文。公开使用与开发指南提供中英版本。

命名、边界校验、错误、兼容性和测试提交范围同样遵循 Core。提交覆盖真实入口的集成测试，临时单元与 SDK 边界检查留本地；PR 写明新增测试行数与本地结果。分享资料先移除凭据和真实用户数据；漏洞走[私密安全报告](https://github.com/AlonaBot/AlonaBot/security/advisories/new)，使用求助走[讨论区](https://github.com/AlonaBot/AlonaBot/discussions)。

## 提交 PR

提交消息、PR 标题与最终 squash 消息统一遵循 [Core 贡献规范](https://github.com/AlonaBot/AlonaBot/blob/main/CONTRIBUTING.zh-CN.md)。

1. 使用 `type(scope): 中文摘要`，例如 `fix(config): 修复配置读取`。类型采用 Core 支持的 Conventional Commits 类型；scope 为实际修改的模块名，使用小写英文字母或数字，可用连字符连接。摘要说明技术变化，省略任务编号、模型与执行工具署名。
2. 破坏性变更使用 `type(scope)!: 中文摘要`，并在提交正文、PR 的兼容性段落及最终 squash 正文中独立写一行 `BREAKING CHANGE: 具体影响及迁移方式`。
3. PR 指向 `main`，按 [PR 模板](.github/PULL_REQUEST_TEMPLATE.md)填写变更原因、实际验证、兼容性与风险，并完成清单。写明提交的测试新增行数与本地未提交测试结果，关联 Issue 使用 `Closes #编号`。
4. [PR metadata](.github/workflows/pr-metadata.yml) 校验标题、正文及相对 base 的全部新增提交；工作流读取受信 base，PR 内容与 head Git 对象仅作为数据校验。维护者核对确认项与实际改动。
5. 合并前用 `go run github.com/AlonaBot/AlonaBot/scripts/commitcheck <消息文件>` 校验最终 squash 消息。`main` 要求当前 head 的必需检查通过、同步主分支并解决讨论；仅开放 squash merge，规则同样约束管理员。

在仓库根执行 `git config --local core.hooksPath scripts/hooks` 启用提交消息校验；该设置对本仓库及关联 worktree 生效。Dependabot 保持每日 SDK 升级，生成的提交与 PR 同样遵循上述规范。

## 本仓差异

公开入口为 `agent.go`，实现位于 `internal/agent/`。保留公共导入路径，生成资源先改生成源再重新生成。

SDK 版本固定在 `go.mod`，由 Dependabot 每天检查并开 `build(deps): 升级 AlonaBot SDK` PR 升级。

具体工具链、生成器、前端和组件命令见[开发指南](docs/agent/zh-CN/development.md)。CI 始终检查实际提交范围空白，再按路径选择 Go、前端与组件检查。

涉及跨组件行为时，与 Core 维护者协调组件锁文件与整合验证。[打包与发布](docs/agent/zh-CN/releasing.md)说明维护者流程。

贡献采用 [MIT License](LICENSE)。
