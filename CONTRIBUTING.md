# Contributing

[简体中文](CONTRIBUTING.zh-CN.md)

Follow the current [Core contribution process and coding rules](https://github.com/AlonaBot/AlonaBot/blob/main/CONTRIBUTING.md). Submit changes to this component here; larger changes need maintainer agreement on an Issue, and new dependencies need explicit approval.

Use Simplified Chinese for code comments, internal maintenance notes, and commit messages; keep logs, errors, identifiers, and CLI output in English. Provide public usage and developer guides in English and Simplified Chinese.

The Core rules also govern naming, boundary validation, errors, compatibility, and test submission. Commit integration tests for real entry points; keep temporary unit and SDK boundary checks local. State added test lines and local results in the PR. Redact credentials and real user data; use the [private security channel](https://github.com/AlonaBot/AlonaBot/security/advisories/new) for vulnerabilities and [Discussions](https://github.com/AlonaBot/AlonaBot/discussions) for usage questions.

## Submit a PR

Commit messages, PR titles, and final squash messages follow the [Core contribution rules](https://github.com/AlonaBot/AlonaBot/blob/main/CONTRIBUTING.md).

1. Use `type(scope): 中文摘要`, for example `fix(config): 修复配置读取`. Use a Conventional Commits type supported by Core. Name the actual module with lowercase English letters or digits, optionally joined by hyphens. Describe the technical change in Simplified Chinese and omit task numbers, model names, and tool attribution.
2. For breaking changes, use `type(scope)!: 中文摘要` and a separate, non-empty `BREAKING CHANGE: impact and migration` line in the commit body, the PR compatibility section, and the final squash body.
3. Target `main` and complete the [PR template](.github/PULL_REQUEST_TEMPLATE.md) with reasons, actual verification, compatibility, risks, and confirmations. State added committed test lines and local uncommitted test results. Link issues with `Closes #number`.
4. [PR metadata](.github/workflows/pr-metadata.yml) validates the title, body, and every commit added relative to the base. It reads the trusted base and treats PR content and head Git objects only as data. Maintainers verify that confirmations match the changes.
5. Validate the final squash message with `go run github.com/AlonaBot/AlonaBot/scripts/commitcheck <message-file>`. Merging to `main` requires current-head checks, an up-to-date branch, and resolved discussions. Squash is the only merge method, and protection also applies to administrators.

Run `git config --local core.hooksPath scripts/hooks` at the repository root to enable commit message validation for this repository and its linked worktrees. Dependabot continues daily SDK updates; its commits and PRs follow the same rules.

## Component differences

The public entry is `agent.go`; implementation lives in `internal/agent/`. Preserve public import paths and update the generator source before regenerating resources.

The SDK version is pinned in `go.mod`; Dependabot checks daily and opens `build(deps): 升级 AlonaBot SDK` PRs to upgrade it.

See [development](docs/agent/en/development.md) for the exact toolchain, generator, frontend, and component commands. CI always checks the commit range for whitespace, then selects Go, frontend, and component checks from changed paths.

Coordinate cross-component behavior changes with the Core maintainers for the component lock and integration checks. [Packaging and releases](docs/agent/en/releasing.md) describes the maintainer workflow.

Contributions use the [MIT License](LICENSE).
