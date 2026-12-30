# Contributing

[简体中文](CONTRIBUTING.zh-CN.md)

Follow the current [Core contribution process and coding rules](https://github.com/AlonaBot/AlonaBot/blob/main/CONTRIBUTING.md). Submit changes to this component here; larger changes need maintainer agreement on an Issue, and new dependencies need explicit approval.

Use Simplified Chinese for code comments, internal maintenance notes, and commit messages; keep logs, errors, identifiers, and CLI output in English. Provide public usage and developer guides in English and Simplified Chinese.

Follow Core rules for naming, boundary validation, errors and compatibility. Follow the Agent [testing rules](docs/standards/tests.md) for submissions. Commit integration tests for main flows and keep unit and focused regression checks local. State added test lines and local results in the PR. Redact credentials and real user data; use the [private security channel](https://github.com/AlonaBot/AlonaBot/security/advisories/new) for vulnerabilities and [Discussions](https://github.com/AlonaBot/AlonaBot/discussions) for usage questions.

## Submit a PR

Commit messages, PR titles, and final squash messages follow the [Core contribution rules](https://github.com/AlonaBot/AlonaBot/blob/main/CONTRIBUTING.md).

1. Use `type(scope): 中文摘要`, for example `fix(config): 修复配置读取`. Use a Conventional Commits type supported by Core. Name the actual module with lowercase English letters or digits, optionally joined by hyphens. Describe the technical change in Simplified Chinese and omit task numbers, model names, and tool attribution.
2. For breaking changes, use `type(scope)!: 中文摘要` and a separate, non-empty `BREAKING CHANGE: impact and migration` line in the commit body, the PR compatibility section, and the final squash body.
3. Target `main` and complete the [PR template](.github/PULL_REQUEST_TEMPLATE.md) with reasons, actual verification, compatibility, risks, and confirmations. State added committed test lines and local uncommitted test results. Link issues with `Closes #number`.
4. [PR metadata](.github/workflows/pr-metadata.yml) validates the title, body, and every commit added relative to the base. It reads the trusted base and treats PR content and head Git objects only as data. Maintainers verify that confirmations match the changes.
5. Validate the final squash message with `go run github.com/AlonaBot/AlonaBot/scripts/commitcheck <message-file>`. Merging to `main` requires current-head checks, an up-to-date branch, and resolved discussions. Squash is the only merge method, and protection also applies to administrators.

Run `git config --local core.hooksPath .githooks` at the repository root to enable commit message validation for this repository and its linked worktrees. Dependabot continues daily SDK updates; its commits and PRs follow the same rules.

## Component differences

Preserve the public import path for [agent.New()](agent.go). Start at [app.Setup](internal/app/setup.go) and use the [module map](docs/architecture/modules.md) to locate the domain packages under `internal/`. Check the affected entry points against the [review checklist](REVIEW.md).

The SDK version is pinned in `go.mod`; Dependabot checks daily and opens `build(deps): 升级 AlonaBot SDK` PRs to upgrade it.

See [development](#development) for the exact toolchain, generator, frontend, and component commands. CI always checks the commit range for whitespace, then selects Go, frontend, and component checks from changed paths.

Coordinate cross-component behavior changes with the Core maintainers for the component lock and integration checks. [Packaging and releases](#packaging-and-releases) describes the maintainer workflow.

Contributions use the [MIT License](LICENSE).

## Development

Run these commands from this repository root. Use the Go version declared in `go.mod` and ensure it is on PATH; the SDK stays pinned there. Build the CLI with the same component toolchain:

```fish
go mod download github.com/AlonaBot/AlonaBot
env GOTOOLCHAIN=(go env GOVERSION) go -C (go list -m -f '{{.Dir}}' github.com/AlonaBot/AlonaBot) install ./cmd/alonabot
```

Keep the Go bin directory on PATH. For cross-repository development, a local `go.work` may select the corresponding Core checkout; verify releases using the locked SDK.

The existing GORM dependency uses upstream releases pinned in `go.mod`.

## Run in a terminal

```fish
go run ./cmd/alonabot-agent
```

Type `/new` to see `Conversation cleared.` in the terminal. Press Ctrl-C to stop. Core stores local state in `data/` under the working directory. To use `/ask hello`, create `data/plugins/alonabot-agent-official/config.json` before startup. Use [the Agent schema](plugin_config_schema.json) to configure a Provider in `providers`, add a chat model in `models`, and set its name as `chat_model`.

The command starts Core and the Agent in one process with `embedded.New().Plugin(agent.New()).Console().Run()`. A Go host can register the same `agent.New()` with `embedded.New().Plugin(agent.New()).Start(ctx)`. For plain Go builds, [resources.go](resources.go) binds the manifest, configuration schema, translations, assets, and extension pages to the Agent package. The SDK resolves these files for `sdk.NewPlugin()` without reading the source directory. `alonabot build` and `alonabot pack` use the CLI-generated binding first.

## SDK callback types

Commands use `sdk.CommandContext`, new-message handlers use `sdk.MessageContext` via `p.OnMessage()`, scheduled tasks use `sdk.TaskContext`, and conversations use `sdk.ContinuationContext`. Register model RPCs with `p.RPC` or `p.RPCStream` and AI hooks with the phase-specific methods such as `p.BeforeAgentRequest()` and `p.AfterAgentRun()`. Register tools with `p.Tool(name).Description(description).Handle(handler)` and routes with `p.HTTP(method, path).Handle(handler)`. Build gopls with Go 1.27 or newer so it recognizes generic methods.

Use the [shared test harness](tests/harness_test.go) to drive `agent.New()` through Core and the SDK Session. Keep `tests/` independent of Agent internal packages. In a command argument struct, use a pointer for an optional value and an `arg` tag for its usage name, such as `arg:"name"` on `Name *string`.

## Verify a change

The root [`.pre-commit-config.yaml`](.pre-commit-config.yaml) runs `gofmt -w` and Core's [comment check](https://github.com/AlonaBot/AlonaBot/blob/main/scripts/commentcheck/main.go) on staged Go files at commit time (`-fix` corrects blank lines around step comments and reports numbering and doc-comment wording problems), then `golangci-lint run`. After installing [pre-commit](https://pre-commit.com/) and golangci-lint, run `pre-commit install` once in the repository root. When a hook modifies files the commit stops; review the changes, stage them and commit again. CI runs the same checks.

Replace `/path/to/AlonaBot` with the local Core checkout; passing `main.go` runs its checker from the component module.

Select checks by the affected behavior. CI runs the following Go checks for Go, dependency, and CI gate changes; component resources and checking workflows also trigger `alonabot check .`. PR runs omit race detection and five-target builds. Release and manual runs enable race detection; release packaging builds the five targets.

```fish
gofmt -l .
go run /path/to/AlonaBot/scripts/commentcheck/main.go .
go vet ./...
golangci-lint run
go test -race ./...
for target in linux/amd64 linux/arm64 windows/amd64 darwin/amd64 darwin/arm64
    set -l parts (string split / $target)
    env GOOS=$parts[1] GOARCH=$parts[2] CGO_ENABLED=0 go build ./...
end
alonabot check .
```

Core serves the static entries declared in `plugin.yaml` from `internal/pages/assets`. Check HTTP routes and permissions in the [API package](internal/api/). WebUI passes the selected page ID to `pages.js` through `data-page`. Check relative assets and `window.AlonaBot` requests in the WebUI sandbox.

This repository has no `go:generate` entry; edit the owned resources directly.

For documentation and GitHub metadata, check the changed links, YAML and scripts, plus `git diff --check`. In CI, Repository compares the event base SHA with HEAD; docs-only changes skip Go checks. Record actual commands, platform, failures, and unrun checks in the PR.

## Source map

- `agent.go`: public construction entry
- `internal/app/` wires each instance. `internal/handler/` registers commands and `internal/event/` handles messages and buttons. See the [module map](docs/architecture/modules.md).
- `CONTEXT.md` and `docs/`: glossary, architecture, concepts, development guide and coding standards (in Chinese)
- `plugin.yaml`: component identity and packaging
- `internal/provider/`: provider interfaces, protocol strategies, and shared HTTP transport
- [tests/](tests/): run `go test ./tests` from the module root. `tests/modelservicecaller/` embeds its plugin manifest. Start the standalone MCP simulator with `go run ./tests/mcptest` and keep stdin open through initialization and tool discovery.

[Core development](https://github.com/AlonaBot/AlonaBot/blob/main/docs/development/environment.md) · [Component developer docs](https://alonabot.github.io/en/docs/tutorial/project)

## Packaging and releases

Prepare the locked SDK CLI following [development](#development). The five supported targets are linux/amd64, linux/arm64, windows/amd64, darwin/amd64, and darwin/arm64.

```fish
alonabot check .
alonabot pack . --target linux/amd64 --out bin
```

Maintainers prepare `plugin.yaml` and `changelog/<version>/en-US.md` plus `zh-CN.md`. Follow the [AlonaBot changelog guide](https://github.com/AlonaBot/AlonaBot/blob/main/changelog/README.md): describe outcomes, put linked PR numbers in parentheses, and mention only actions readers need to take. After review, publish the matching `v<version>` tag. The release workflow first runs the full component checks with race detection, then checks the version, builds five archives, verifies their LICENSE, and publishes notes under `## English` and `## 简体中文`. It removes the first version heading and uses `###` for category headings while retaining body text and fenced code.

Release assets contain platform `.tar.gz` archives; GitHub provides source downloads. Core reads component identity and version from the packaged `plugin.yaml` and binds the repository source. Agent v0.4.0 requires Core v0.5.0 or later; stop the component and back up its data before replacement, retaining its ID, source, and data directory.

[Core release maintenance](https://github.com/AlonaBot/AlonaBot/blob/main/docs/development/releasing.md)
