# Contributing to Forgia

## Getting started

```bash
git clone git@github.com:forgia-labs/forgia.git
cd forgia
mise trust
mise run go:build     # builds build/forgia
mise run go:test
```

### Prerequisites

| Tool | Required | Notes |
|------|----------|-------|
| Go 1.25+ | Yes | Install it yourself ([go.dev/dl](https://go.dev/dl/)); `mise.toml` does not install Go |
| mise | Yes | Task runner, [mise.jdx.dev](https://mise.jdx.dev) |
| Node 22 and pnpm 10 | Only for `docs-site/` | See `docs-site/README.md` |
| Docker | Optional | Only for building the CLI container image |

Optional tools (`yq`, Beads) are installed with `mise run tools:install` and
`mise run bd:install`. Forgia works without them.

## Development workflow

### Branches

- `main`: stable, protected
- `feat/<name>`: new features
- `fix/<name>`: bug fixes
- `chore/<name>`: maintenance, CI, docs

### Making changes

1. Create a branch from `main`.
2. Write code and tests.
3. Run the checks CI runs (below).
4. Open a PR against `main`.

### Checks

CI (`.github/workflows/ci.yml`) runs:

| Check | Command |
|-------|---------|
| Unit and E2E tests | `mise run go:test` (`go test ./...`) |
| Static analysis | `mise run go:lint` (`go vet ./...`) |
| Build | `mise run go:build` |
| Removed-commands gate | `bash scripts/check-removed-commands.sh` |
| Docs site | in `docs-site/`: `pnpm install --frozen-lockfile`, `pnpm run generate`, `pnpm run smoke` |
| Newer Go toolchain | a subset of tests (`./internal/mcp`, `./internal/planning`, and the `FD010`/`FD011` E2E tests) on Go 1.27 |

The removed-commands gate fails if user-facing documentation (README, `CLAUDE.md`,
this file, `install.sh`, `docs/` except `docs/history/` and `docs/release-notes/`,
`docs-site/content`, `modules/claude-commands`) mentions a command removed in 0.8
(listed in the migration page) or the removed agent runtime.
Removed features belong only in the migration page, the release notes and the
archived history.

### PR requirements

- CI must pass
- At least one reviewer approval
- Commits logically grouped (squash if noisy)

## Code conventions

### Go

- **Go 1.25+**: use `slog`, `iter.Seq` and `testing/synctest` where appropriate.
- **Context propagation**: I/O functions take `ctx context.Context` as the first
  parameter.
- **Structured logging**: prefer `slog.InfoContext(ctx, ...)` and the other
  `*Context` variants; no `log.Printf`.
- **Error wrapping**: `fmt.Errorf("context: %w", err)`, never `%v` for a wrapped error.
- **Interface checks**: add `var _ Interface = (*Struct)(nil)` for implementations
  (for example `ToolProvider`).
- **Type assertions**: use the comma-ok form, `v, ok := x.(Type)`.
- **No `init()` in `internal/` packages.** The only `init()` functions are the Cobra
  command registrations in `cmd/forgia/cmd/`.
- **Signals and shutdown**: long-running commands (`forgia mcp serve`) derive their
  context from `signal.NotifyContext` and stop providers on cancellation.
- **Fail closed**: the deny policy is loaded before any read or write; a missing or
  malformed policy is an error, never an empty policy.

### Package dependencies

Interfaces are defined where they are consumed, and dependencies point inward.
The current internal imports are:

```
vault       -> guardrails
planning    -> config, vault
mcp         -> board, config, vault
boardsync   -> board, vault
skill       -> guardrails, mcp, vault
beads, board, config, guardrails, knowledge, scm   (no internal imports)
cmd/forgia/cmd -> all of the above except scm, which nothing imports (wiring only)
```

Keep it acyclic. Put new domain logic in an `internal/` package and keep `cmd/` to
flag parsing, wiring and output. See [docs/architecture.md](docs/architecture.md).

### YAML / TOML / JSON

2-space indent.

## Project structure

```
cmd/forgia/           # CLI entry point (Cobra); commands in cmd/forgia/cmd/
internal/
  vault/              # Store/FileVault: safe .forgia/ read/write, revisions, locking
  guardrails/         # deny.toml policy
  config/             # TOML config loading, planning profiles
  planning/           # planning harness launcher and context composition
  mcp/                # MCP server, vault/board providers, subprocess providers
  skill/              # embedded method (slash command) texts
  board/              # project board interface (GitHub Projects)
  boardsync/          # vault <-> board adapter
  knowledge/          # optional codebase-memory-mcp client
  beads/              # optional Beads (bd) client
  scm/                # Git/GitHub/GitLab abstraction
modules/
  claude-commands/    # method texts / Claude Code slash commands
  vault-template/     # template for forgia init
tests/                # E2E tests (Go)
docs/                 # architecture, MCP reference, release notes, history/
docs-site/            # documentation site (Nuxt)
scripts/              # repository checks
```

## Testing

```bash
go test ./...              # all packages, including E2E
go test ./internal/vault/  # a single package
go test -count=1 ./...     # skip the cache
go vet ./...               # static analysis
go test ./tests/           # E2E suite only
```

E2E tests are Go tests in the `tests/` package. They build the `forgia` binary into
a temporary directory and run commands against temporary projects.

### Writing tests

- Put tests in `*_test.go` next to the code; use table-driven tests and
  `t.Helper()` in helpers.
- Use `t.TempDir()` for filesystem tests. Never write to the repository, and set a
  temporary `HOME`/`XDG_CONFIG_HOME` when a test reads user config.
- Mock external dependencies; no real GitHub API calls.
- For MCP subprocess tests use the `TestMain` mock-server pattern in
  `internal/mcp/subprocess_test.go`.
- Skip, do not fail, when an optional external tool is missing.

## Documentation

- User documentation lives in `docs-site/content/docs/` (see `docs-site/README.md`);
  it is the canonical place for installation and command usage.
- `docs/native-mcp-authoring.md` is the exhaustive MCP reference;
  `docs/architecture.md` describes the current design;
  `docs/history/` holds archived design documents and is not maintained.
- Public documentation is written in English.

## Review process

### For humans

1. Check that CI passes.
2. Verify Go conventions (context propagation, error wrapping, logging).
3. Look for security issues (path traversal, symlinks, injection, bare type assertions).
4. Check test coverage for new code paths.

### For AI agents

Agents implementing a Forgia SDD handed off to them must:

1. Follow the SDD scope strictly; no out-of-scope changes.
2. Update the Work Log in the SDD file when done.
3. Commit with a message referencing the SDD ID: `feat(FD-xxxx): SDD-xxx - description`.
4. Run `go build ./...` and `go test ./...` before committing.
5. Never modify `.forgia/` meta files (`config.toml`, `constitution.md`) unless the SDD
   explicitly requires it.

## Security

- Never commit secrets, API keys or credentials.
- Never read files in `~/.gnupg/`, `~/.ssh/`, `~/.password-store/`.
- Use `deny.toml` for project-level guardrails.
- Pin all CI action versions by commit SHA.
- Pin Dockerfile base images by digest.

## License

MIT. See [LICENSE](LICENSE).
