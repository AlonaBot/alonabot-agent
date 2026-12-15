# Development

[简体中文](../zh-CN/development.md)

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

Type `/new` to see `Conversation cleared.` in the terminal. Press Ctrl-C to stop. Core stores local state in `data/` under the working directory. To use `/ask hello`, create `data/plugins/alonabot-agent-official/config.json` before startup. Use [the Agent schema](../../../plugin_config_schema.json) to configure a Provider in `providers`, add a chat model in `models`, and set its name as `chat_model`.

The command starts Core and the Agent in one process with `embedded.New().Plugin(agent.New()).Console().Run()`. A Go host can register the same `agent.New()` with `embedded.New().Plugin(agent.New()).Start(ctx)`. Both load the embedded manifest, configuration schema, translations, and assets through `component.FromFS`. For release packages, `alonabot pack` generates a component entry point and gives CLI-injected project resources precedence.

## SDK callback types

Commands use `sdk.CommandContext`, new-message handlers use `sdk.MessageContext` via `p.OnMessage()`, scheduled tasks use `sdk.TaskContext`, and conversations use `sdk.ContinuationContext`. Register model RPCs with `p.RPC` or `p.RPCStream` and AI hooks with `p.AgentHook` or `p.AgentObserver`. Register tools with `p.Tool(name).Description(description).Handle(handler)` and routes with `p.HTTP(method, path).Handle(handler)`. The memory tool and private RPC share trusted identity checks and transaction handling. Build gopls with Go 1.27 or newer so it recognizes generic methods.

In integration tests, register the plugin and its configuration with `plugintest.New(t).Plugin(p).Config(p, configuration).Start()`. For a named optional command argument, declare the name in `.Args(...)` before calling `.Optional(...)` so the usage text works with ordinary Go builds.

These source interfaces require Core SDK and `alonabot` CLI version `v0.6.0-dev.0.0.20261208190134-f84a3c6945e3`.

## Verify a change

The root [`.pre-commit-config.yaml`](../../../.pre-commit-config.yaml) runs `gofmt -w` and Core's [comment check](https://github.com/AlonaBot/AlonaBot/blob/main/scripts/commentcheck/main.go) on staged Go files at commit time (`-fix` corrects blank lines around step comments and reports numbering and doc-comment wording problems), then `golangci-lint run`. After installing [pre-commit](https://pre-commit.com/) and golangci-lint, run `pre-commit install` once in the repository root. When a hook modifies files the commit stops; review the changes, stage them and commit again. CI runs the same checks.

Replace `/path/to/AlonaBot` with the local Core checkout; passing `main.go` runs its checker from the component module.

Select checks by the affected behavior. CI runs the following Go checks for Go, dependency, and CI gate changes; component resources and checking workflows also trigger `alonabot check .`.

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

The WebUI fetches management-page HTML, injects its chosen shared scripts and styles, and loads it into a sandboxed iframe. The Agent provides page HTML, `assets/pages.js`, `assets/pages.css`, and business endpoints, using `window.AlonaBot` for shared APIs. Pages identify their original path through `document.baseURI`. Deploy a WebUI supporting page assembly before these pages.

This repository has no `go:generate` entry; edit the owned resources directly.

For documentation and GitHub metadata, check the changed links, YAML and scripts, plus `git diff --check`. In CI, Repository compares the event base SHA with HEAD; docs-only changes skip Go checks. Record actual commands, platform, failures, and unrun checks in the PR.

## Source map

- `agent.go`: public construction entry
- `internal/handler/`: component assembly; see the [module map](../zh-CN/architecture/modules.md) for domain packages
- `docs/agent/`: maintenance entry, glossary, module dependencies and coding standards
- `plugin.yaml`: component identity and packaging
- `internal/provider/`: provider interfaces, protocol strategies, and shared HTTP transport
- `mcptest/`: MCP simulator

[Core development](https://github.com/AlonaBot/AlonaBot/blob/main/docs/en/development/README.md) · [Component developer docs](https://alonabot.github.io/en/docs/tutorial/project)
