---
id: "SDD-001"
fd: "FD-010"
title: "Remove the built-in SDD execution runtime"
status: done
revision: 1
fd_revision: 7
agent: ""
assigned_to: ""
created: "2026-12-01"
started: ""
completed: "2026-12-01"
tags: [go, cli, removal, config, breaking-change]
---

# SDD-001: Remove the built-in SDD execution runtime

> Parent FD: [[FD-010]], revision 7, independently reviewed (Gate 1): PASS by independent Claude Sonnet reviewer (AI), revision 7.
> Reviewed FD content SHA-256: `907afc1e1b4b47616b841383a094ef213343335cf9aa436d19e0a064ca9ac5e7`.

## Scope

Remove Forgia's SDD execution runtime from the integration checkout while
keeping every retained command working. Move planning context composition out
of `internal/runner` into a new policy-checked `internal/planning` function and
make `forgia skill` propagate its errors. Do **not** change how `forgia skill`
launches the agent in this SDD (still `claude` with the composed context) —
SDD-002 replaces that. Do not touch `internal/mcp/`, `internal/vault/` (except
reading its API), docs-site, README or method texts (SDD-003), or CI (SDD-004).

### Delete

- `cmd/forgia/cmd/{exec,batch,watch,report}.go` and `{exec,batch,report}_test.go`
  (and any other test exclusively covering them).
- `internal/runner/`, `internal/sandbox/`, `internal/process/` (whole packages).
- `modules/openhands/`, `CONTINUATION_SANDBOX.md`.

### Edit

- `internal/config/config.go` (+ tests): remove `RunnerConfig`,
  `ClaudeRunnerConfig`, `OpenHandsConfig`, `DockerConfig`, `WatcherConfig`,
  Beads `AutoCloseTasks`, `AutoCreateTasks`, `DependencyAwareBatch`, and their
  defaults. Keep `Board`, `MCP`, `Knowledge`, remaining Beads fields. Add an
  exported helper listing obsolete top-level keys/tables found in a config
  file (`ObsoleteKeys(path string) ([]string, error)`) for doctor.
- `modules/vault-template/config.toml` and `.forgia/config.toml`: remove runtime
  sections (`[runner]`, `[runner.claude]`, `[runner.openhands]`, `[docker]`,
  `[watcher]`, Beads runtime keys). Preserve everything else byte-for-byte.
- `cmd/forgia/cmd/doctor.go` (+ `doctor_test.go`): remove Docker, OpenHands
  image/container and fswatch checks and their tests; `claude` is no longer
  checked as required; add an informational report of obsolete runtime keys in
  `.forgia/config.toml` and `.forgia/config.local.toml` ("obsolete, ignored").
- `cmd/forgia/cmd/status.go` (+ tests): remove `printExecLogs`/`ExecLog`
  display; never read or delete `.forgia/logs/`.
- `cmd/forgia/cmd/skill.go`: replace `runner.BuildSystemContext` with
  `planning.ComposeContext`; a composition error aborts with a non-zero exit
  before launching anything. Keep the existing invocation otherwise.
- `tests/e2e_go_test.go`: remove/adjust runtime cases (around lines 522-535,
  602, 764-767, 883-890, 924) so they assert the new state (removed commands are
  unknown, scaffold has no runtime sections).
- `mise.toml`: remove `sdd:exec`, `sdd:batch`, `sdd:watch`, `openhands:*` tasks
  and fswatch/docker/openhands references in remaining tasks (e.g. `doctor`
  description). Keep `sdd:validate` and others.
- `.gitignore`: remove OpenHands-only entries.
- `modules/vault-template/guardrails/deny.toml`: comment wording only ("Loaded
  by runners" → loaded by validation and MCP); **no rule change**.
- `modules/vault-template/sdd/_templates/sdd-template.md`: executor comment no
  longer suggests OpenHands; field kept.
- `go.mod`/`go.sum`: `go mod tidy` (drops `fsnotify`).

## Interfaces

New package `internal/planning` (imports only `config`, `guardrails`, `vault`,
stdlib; never `mcp` or `skill`):

```go
// MethodContext names the planning method and its extra context inputs.
type MethodContext struct {
    Name        string
    Overview    bool // arch-init: include project overview files
    Architecture bool // arch-update, fd-*: include architecture/contexts
}

// Composed is the deterministic composed context.
type Composed struct {
    Text     string
    Inputs   []string // project-relative paths included, in order
    Warnings []string // permitted optional inputs omitted for size, by path
}

func ComposeContext(ctx context.Context, store *vault.Store, m MethodContext) (Composed, error)
```

Rules (FD-010 r7 "Context composition"): `store.Policy()` first (error → fail);
required `.forgia/constitution.md` and `.forgia/guardrails/deny.toml`; optional
`.forgia/dev-guide/principles/*.md`, `.forgia/dev-guide/lang/*.md`; with
`Architecture`: `.forgia/architecture/*.yaml`, `.forgia/contexts/*.yaml`; with
`Overview`: `README.md`, `ARCHITECTURE.md`, `docs/ARCHITECTURE.md`, `go.mod`,
`package.json`, `Cargo.toml`, `pyproject.toml`, `requirements.txt`, `pom.xml`,
`build.gradle`. Enumeration via `store.ReadDir`, `CheckRead` per entry,
symlinks/non-regular skipped, sorted. Reads via `store.ReadFile`. Denied or
missing required → error naming only the role; denied optional → silently
omitted. Limits 64 KiB/file, 256 KiB total, fixed priority order (required,
dev-guide, architecture/contexts, overview); required over limit → error;
optional over limit → omitted whole and listed in `Warnings`. Never truncate.
Inputs are considered one by one in priority order; after an optional input is
omitted for the total cap, later smaller inputs that still fit **are** added.
Fixed-name optional files (overview, constitution is required) that are
symlinks or non-regular are skipped (optional) or an error (required) — check
the entry type first; do not let `ReadFile`'s symlink error abort an optional
input. `ReadFile` errors above its `max`: read with a cap just above 64 KiB (or
stat first) so oversize optional inputs are omitted with a warning while
oversize required inputs are errors; test both.
Pure: no process launch, no writes. `skill.go` derives `MethodContext` for the
five shell methods (`arch-init` Overview; `arch-update`, `fd-new`, `fd-review`,
`fd-sdd` Architecture); other methods compose the base set only (the shell
allowlist itself is SDD-002).

Verify the exact `vault.Store` API signatures in `internal/vault/store.go`
(`OpenStore` :92, `Policy` :219, `ReadFile` :304, `ReadDir` :326, `CheckRead`
:397) and adapt call shapes, not semantics.

## Constraints

- Go 1.25 baseline; no new dependencies. Follow `.forgia/constitution.md`,
  `.forgia/dev-guide/lang/go.md` and other dev-guide files (wrapped errors,
  contexts, gofmt, table tests). No global mutable state or `init()`.
- Do not modify `internal/mcp/`, `internal/vault/`, `.forgia/constitution.md`,
  `.forgia/guardrails/deny.toml` rules, FD/SDD documents other than this SDD's
  Work Log, docs-site, README, `docs/`, `modules/claude-commands/`, CI.
- No Git commands that change state (no add/commit/stash/checkout/worktree).
- Do not delete `.forgia/logs/` or any user data. Preserve unrelated changes in
  the working tree (it contains accepted uncommitted work).
- No network, no installs, no agent/container launches in tests.

## Best Practices

- Delete code rather than leaving dead stubs; no hidden aliases for removed
  commands.
- Tests assert real outcomes (CLI output/exit, file contents), not internal calls.
- Keep diffs to retained files minimal and focused.

## Test Requirements

| Level | Required behavior |
| --- | --- |
| Unit `internal/planning` | required missing/denied → error; optional denied → absent from Text and Inputs and Warnings; symlink skipped; ordering deterministic; per-file and total limits for required (error) and optional (omitted + warning); policy missing/malformed → error; denied canary content never appears in Text |
| Unit `internal/config` | defaults contain no runtime fields; old config with runtime tables still loads; `ObsoleteKeys` reports them |
| Command | `doctor` no Docker/OpenHands/fswatch/claude-required checks, reports obsolete keys; `status` no exec logs and leaves `.forgia/logs` untouched; `skill` with policy failure exits non-zero and never runs a sentinel `claude` on PATH |
| E2E (built binary, `tests/`) | `exec`, `batch`, `watch` are unknown commands; `--help` lists none; `forgia init` config has no runtime sections |

Toolchains (no installs; record exact versions):

```text
export GOTOOLCHAIN=local GOCACHE=/private/tmp/zimacorp-forgia-go-cache GOMODCACHE=/private/tmp/zimacorp-forgia-go-modcache GOFLAGS=-mod=mod
GO125=/Users/deepzima/.local/share/mise/installs/go/1.25.14/bin/go
GO127=/opt/homebrew/Cellar/go/1.27.4/libexec/bin/go
$GO125 build ./... && $GO125 vet ./...
$GO125 test -timeout 300s ./...
$GO127 test -timeout 120s ./internal/mcp ./internal/planning
```

Run the full suite once at the end (not repeatedly in parallel); unrelated
failures must be reported, not hidden.

## Acceptance Criteria

- [ ] Removed commands/packages/assets gone; `go mod tidy` clean; no reference
      to `internal/runner|sandbox|process` remains in Go code.
- [ ] Retained commands (`init`, `validate`, `status`, `doctor`, `sync`,
      `mcp serve`, `skills`, `skill`, `version`) build and their tests pass.
- [ ] `ComposeContext` meets every rule above with tests; `skill.go` propagates
      its errors.
- [ ] Config/scaffold have no runtime sections; old files still load; doctor
      reports obsolete keys.
- [ ] Go 1.25 build/vet/full test and Go 1.27 `internal/mcp`+`internal/planning`
      tests pass; exact outputs summarized in the Work Log.
- [ ] Work Log complete; independent review resolved; coordinator acceptance.
      Not FD Gate 2 or release approval.

## Context

- [ ] `.forgia/fd/FD-010-project-contract-core.md` (r7)
- [ ] `AGENTS.md`, `CLAUDE.md`, `.forgia/constitution.md`, `.forgia/dev-guide/`
- [ ] `internal/runner/claude.go:112-157` (code being moved), `cmd/forgia/cmd/skill.go`
- [ ] `internal/vault/store.go`, `internal/config/config.go`
- [ ] `cmd/forgia/cmd/{doctor,status,init}.go`, `tests/e2e_go_test.go`, `mise.toml`

## Constitution Check

- [x] Approved FD revision and review provenance recorded before generation.
- [ ] Single writer in the coordinator-assigned checkout; unrelated work preserved.
- [ ] No credential access, no protected-policy modification.
- [ ] Meaningful tests, independent review and mandatory Work Log completed.

## Work Log

### Agent

Claude Code (Sonnet), native child of forgia-project-coordinator.

The deletions in the Delete list were performed by a prior run of the same
assignment, which stopped on a mode restriction before editing anything else.
This run (a continuation) verified the build was broken only by those deletions
and completed the Edit list, `internal/planning`, tests and verification.

### Decisions

- `skill` with no vault, missing required input or malformed policy now aborts
  with a non-zero exit before launching `claude` (previously it ran without
  context). This is the most conservative reading of "a composition error
  aborts"; any `vault.OpenStore` failure is also an abort.
- `skill` prints a stderr warning for each optional input omitted for size.
- `ComposeContext` section format keeps the former `BuildSystemContext` headings
  for the constitution and deny policy (`## Constitution`,
  `## Security Guardrails — MANDATORY` + the NEVER line); other inputs get a
  `## <path>` heading. Total cap counts input bytes, not headings.
- Fixed-name optional files are checked with `CheckRead`, `Exists` (symlink or
  unreadable entry -> skipped) and a `ReadFile` capped at 64 KiB; oversize is
  detected from the store's "document exceeds" `invalid_input` error (the store
  exposes no distinct code). Directory inputs use `ReadDir` kinds and skip
  non-`file` entries. Missing/denied/symlink/oversize required input is an
  error naming only the role.
- `config.DefaultConfig()` is now the zero `Config` (no runtime defaults).
  `ObsoleteKeys` reports `docker`, `runner`, `watcher` and
  `beads.{auto_close_tasks,auto_create_tasks,dependency_aware_batch}`, sorted;
  a missing file yields nil. Doctor shows one informational "skip"-status line
  per file ("obsolete, ignored"); unparsable files are left to the config check.
- Doctor keeps `git` as the only required tool; `bd`, `yq` remain optional.
- Config templates: removed `[runner*]`, `[watcher]` and the three Beads runtime
  keys with their comments; the file header comment ("controls how SDDs are
  executed") and everything else is unchanged byte-for-byte per the SDD.
- `mise.toml`: also removed the fswatch install block from `tools:install`.
- `go mod tidy` cannot run offline (needs mousetrap/check.v1 lookups); `go.mod`
  and `go.sum` were edited minimally instead: removed `fsnotify` lines, kept the
  accepted `golang.org/x/sys v0.23.0` direct requirement. The older
  `golang.org/x/sys v0.13.0` go.sum lines were left in place (tidy might drop
  them); `go build`, `go vet` and `go list -m all` (readonly) succeed.
- `.forgia/guardrails/deny.toml` (project policy) untouched; only the template
  comment changed.

### Output

Deleted (by the prior run): `cmd/forgia/cmd/{exec,batch,watch,report}.go`,
`{exec,batch,report}_test.go`, `internal/runner/`, `internal/sandbox/`,
`internal/process/`, `modules/openhands/`, `CONTINUATION_SANDBOX.md`.

Added: `internal/planning/planning.go`, `internal/planning/planning_test.go`,
`cmd/forgia/cmd/skill_test.go`.

Modified: `internal/config/config.go`, `internal/config/config_test.go`,
`cmd/forgia/cmd/skill.go`, `cmd/forgia/cmd/doctor.go`, `doctor_test.go`,
`cmd/forgia/cmd/status.go`, `status_test.go`, `status_enrichment_test.go`,
`tests/e2e_go_test.go`, `.forgia/config.toml`,
`modules/vault-template/config.toml`,
`modules/vault-template/guardrails/deny.toml` (comment only),
`modules/vault-template/sdd/_templates/sdd-template.md`, `mise.toml`,
`.gitignore`, `go.mod`, `go.sum`, and this Work Log.

Commands and results (GOTOOLCHAIN=local, GOROOT unset, caches under
/private/tmp/zimacorp-forgia-go-*; Go 1.25.14 darwin/arm64, Go 1.27.4
darwin/arm64):

- `GOFLAGS=-mod=mod GOPROXY=off $GO125 mod tidy`: failed (offline lookups); no
  file change; go.mod/go.sum edited by hand as described.
- `gofmt -l .`: lists only pre-existing, unmodified-by-this-SDD files
  (`internal/board/{github,sync_test}.go`, `internal/guardrails/*.go`,
  `internal/mcp/{mcp,mcp_test,server_test,subprocess,wiring_integration_test}.go`,
  `internal/skill/*.go`, `internal/vault/{architecture,fd,sdd}.go`); none of the
  files written by this SDD are listed. Not reformatted (forbidden or out of
  scope).
- `$GO125 build ./...`: OK. `$GO125 vet ./...`: OK.
- `$GO125 test -timeout 300s ./...`: all packages ok (cmd/forgia/cmd, config,
  planning, mcp, vault, skill, board, boardsync, knowledge, beads, guardrails,
  root, tests e2e).
- `$GO127 test -timeout 120s ./internal/mcp ./internal/planning`: both ok.
- `grep` for `internal/runner|sandbox|process` and `fsnotify` in Go files: none.

### Retrospective

The unit-test-first approach worked: the vault `Store` already enforces policy
and symlink rules, so `ComposeContext` is thin. Friction: the store reports
oversize files only through an error message, so detection keys on its text;
a dedicated error code in `internal/vault` would be sturdier (out of scope
here). `go mod tidy` is not runnable offline; the coordinator should re-run it
with network access before release. Several pre-existing files are not
gofmt-clean. Delivered for independent review.

### Coordinator acceptance — 2026-12-01

- Independent review: native Claude Sonnet reviewer (AI), separate from the
  implementer — `VERDICT: ACCEPT`, no required changes.
- Coordinator verification (Go 1.25.14): `go build ./...`, `go vet ./...`,
  `go test -count=1 -timeout 300s ./...` exit 0; Go 1.27.4:
  `./internal/mcp ./internal/planning ./cmd/forgia/cmd ./tests` exit 0. Built
  binary: help lists no `exec`/`batch`/`watch`; they exit 1.
- Scope verified against before/after hash manifests: 31 deleted, 3 added,
  18 modified; no forbidden path changed.
- Carried forward, not blocking this slice: oversize detection keyed on store
  error text and non-policy read errors reported as missing (to SDD-002, which
  owns `internal/planning`); unknown-command errors silent (pre-existing; to
  SDD-002 via `main.go`); `install.sh` fswatch and docs mentions (SDD-003);
  `go mod tidy` with network before release.
- Accepted by forgia-project-coordinator (AI). Not FD Gate 2 or release approval.

