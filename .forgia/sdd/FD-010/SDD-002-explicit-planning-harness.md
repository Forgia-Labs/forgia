---
id: "SDD-002"
fd: "FD-010"
title: "Explicitly configured planning harness for forgia skill"
status: done
revision: 1
fd_revision: 7
agent: ""
assigned_to: ""
created: "2026-12-01"
started: ""
completed: "2026-12-01"
tags: [go, cli, planning, security, config]
---

# SDD-002: Explicitly configured planning harness for `forgia skill`

> Parent FD: [[FD-010]], revision 7, independently reviewed (Gate 1): PASS by independent Claude Sonnet reviewer (AI), revision 7.
> Reviewed FD content SHA-256: `907afc1e1b4b47616b841383a094ef213343335cf9aa436d19e0a064ca9ac5e7`.
> Depends on: SDD-001 accepted (runtime removed; `planning.ComposeContext` exists).

## Scope

Replace the hardcoded `claude -p` launch in `forgia skill` with the profile/
adapter design of FD-010 r7 sections "Planning configuration and trust",
"`forgia skill`", "Adapters" and "Process lifecycle, outcome and exit codes".
Those FD sections are normative; this SDD restates the essentials and assigns
files. Method texts, docs, CI and built-binary E2E belong to SDD-003/SDD-004.

### Files owned

- `internal/planning/` (new files; `planning.go` (ComposeContext) from SDD-001 may be adjusted
  to expose what `Run` needs and for the carried review fixes below): `profile.go` (types, trust, precedence,
  validation, resolution), `adapter_claude.go`, `adapter_command.go`,
  `env.go`, `lifecycle.go` (process group, timeout, signals, temp dir),
  `snapshot.go` (vault change report, gate-field detection), `methods.go`
  (shell allowlist table), `run.go` (`Run`), plus tests.
- `internal/config/`: `[planning]` types; user-config loader
  (`$XDG_CONFIG_HOME/forgia/config.toml`, default `~/.config/forgia/config.toml`);
  project loader must **not** populate `[planning]` from `.forgia/config.toml`
  or `.forgia/config.local.toml` (currently merged at `config.go:133-145`) and
  must report its presence so the CLI can warn.
- `cmd/forgia/cmd/skill.go`: flags `--profile`, `--model`, `--timeout`,
  `--project-root`, `--json`; `skill show`; allowlist enforcement; report
  rendering; inject the method text and the authoring tool wire names.
- `cmd/forgia/main.go`, `cmd/forgia/cmd/root.go`: typed `ExitError{Code int}`
  via `errors.As`; default 1.
  `main.go` must print the returned error to stderr (`Error: <msg>`) unless the
  error is an `ExitError` whose message was already reported; today
  `SilenceErrors: true` plus a silent `os.Exit(1)` makes unknown commands such
  as the removed `exec` fail with **no message** (observed on the SDD-001
  binary: `forgia exec` → rc 1, empty output). Test through the built binary:
  `forgia exec` prints an unknown-command error on stderr and exits 1.
- Help texts: `skill` Short no longer says "via Claude" (e.g. "Run a planning
  method with the configured planning harness"); `validate` Short says
  "Validate an SDD contract" (not "before execution") in
  `cmd/forgia/cmd/validate.go` — Short string only.
- `cmd/forgia/cmd/doctor.go`: profile executable resolution only (never
  launches), warning for project-level `[planning]`.
- `cmd/forgia/cmd/init.go`, `status.go`: hints mention configuring a profile
  in the user config; scaffold comment pointing to the user config path.

Carried from SDD-001 review (required here): in `internal/planning`
composition, replace oversize detection by error-message text with
`store.ReadFile(ctx, rel, MaxFileBytes+1)` and `len(data) > MaxFileBytes`;
report non-policy, non-missing read errors as errors (not "missing"); add tests
for a required input over the 256 KiB total, a required path that is a
directory, and an I/O error on an optional input.

Authoring tool wire names: obtain from the authoring registry in
`internal/mcp` at the command layer (an exported accessor may be added in
`internal/mcp` **only** if none exists — a read-only function returning the
authoring-mode tool names; no behavior change), and pass them in the request.
`internal/planning` must not import `internal/mcp` or `internal/skill`.

## Interfaces

```go
type Profile struct { Name, Adapter, Command, Model string; Args []string; InheritProviderEnv bool }
type Request struct {
    Method      string          // must be in the shell allowlist
    Prompt      string          // composed context + rendered method text
    ProjectRoot string          // absolute
    Profile     Profile         // resolved, validated
    Timeout     time.Duration
    ToolNames   []string        // authoring wire names, e.g. forgia_vault_fd_get
    ForgiaPath  string          // absolute path of running binary (os.Executable, EvalSymlinks)
    JSON        bool
}
type Change struct { Path, Change, Revision string } // added|modified|deleted|symlink
type Result struct {
    Outcome, Method, Profile, Adapter, RequestedModel, ReportedModel, SessionID, ProcessEnv, Message string
    VaultChanges []Change
    Warnings     []string
    ExitCode     int // 0,1,124,130,143
}
func Run(ctx context.Context, req Request) (Result, error)
```

`--json` output is one object with keys `outcome, method, profile, adapter,
requested_model, reported_model?, session_id?, process_env, message,
vault_changes[{path,change,revision?}], warnings[]`.

## Normative behavior (summary of FD-010 r7)

- Trust: `[planning]` from user config only, then flags. Project-level
  `[planning]` ignored with a stderr warning naming the file.
- Validation before any process: profile name regex; adapter ∈ {claude,
  command}; command = absolute path (spaces allowed, existing regular
  executable) or bare name without `/` resolved on PATH once to an absolute path
  which is the one executed; `claude` adapter requires basename `claude`; model
  regex `^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}$`, required for claude; `args`
  only for command; placeholders `{model}`, `{mcp_config}`, `{project_root}`;
  unknown `{…}` → error; timeout 1..86400 s, default 900. No selection →
  actionable error naming the user config path; never probe PATH for a default.
- Root: `--project-root` (absolute) or cwd; must contain `.forgia/`; no walk-up.
- Allowlist: `arch-init`, `arch-update`, `fd-new`, `fd-review`, `fd-sdd`; others
  → error "not supported from the shell; use an agent client with `forgia mcp
  serve`". `skill show <method>` prints rendered text for any method without
  vault access, subprocess or writes.
- Order: validate → open store/policy → ComposeContext (all limits) → snapshot
  `.forgia` → create temp dir (0700) + `mcp.json` (0600) → launch → wait →
  snapshot/diff → remove temp dir → report.
- Temp MCP config exactly:
  `{"mcpServers":{"forgia":{"command":"<ForgiaPath>","args":["mcp","serve","--project-root","<root>","--authoring"]}}}`.
- Env: inherit parent env minus every `ANTHROPIC_*`, `CLAUDE_CODE_USE_BEDROCK`,
  `CLAUDE_CODE_USE_VERTEX`, `CLAUDE_CODE_USE_FOUNDRY`, `AWS_BEARER_TOKEN_BEDROCK`,
  unless `InheritProviderEnv`; report `process_env: stripped|inherited`.
- Claude argv, exact order:
  `<cmd> --print --input-format text --output-format json --model <m>
  --setting-sources user --permission-mode manual --permission-prompts none
  --tools "" --strict-mcp-config --mcp-config <tmp>/mcp.json --allowedTools
  mcp__forgia__<wire1> … mcp__forgia__<wireN> --disable-slash-commands
  --no-session-persistence` (the empty string after `--tools` is its own argv
  element; each allowed tool its own element). Prompt on stdin. Parse terminal
  JSON: missing/malformed → failed; `is_error` true or non-zero exit → failed;
  take `result`, `session_id`, model when present.
- Command adapter: `<cmd> <substituted args…>`, prompt on stdin; without
  `--json` stdout/stderr pass through; with `--json` harness stdout → Forgia
  stderr. Outcome from exit status.
- Lifecycle: `Setpgid`; on timeout/SIGINT/SIGTERM signal the group, 5 s grace,
  SIGKILL; always `Wait`; temp dir removed in every outcome. Exit codes 0
  completed, 1 failed/config/policy, 124 timed_out, 130 SIGINT, 143 SIGTERM.
- Snapshot: regular files under `.forgia/` (no symlink following; symlinks
  reported with change `symlink`), SHA-256; limits 20,000 files / 256 MiB per
  snapshot → `warnings: change detection skipped: limit`. Diff added/modified/
  deleted. Gate fields: if FD/SDD frontmatter `status`, `reviewed` or
  `reviewer` changed, list them in warnings; for methods other than `fd-review`
  add `gate_fields_changed_by_non_review_method`.
- doctor: resolves the selected/default profile's executable (no launch).

## Constraints

Go 1.25, stdlib + existing deps only. Unix process-group code behind build tags
with a non-Unix fallback that compiles (Forgia builds for darwin/linux; keep
other GOOS compiling). Follow constitution and `.forgia/dev-guide`. No changes
to `internal/vault/`, method texts, docs-site, README, CI. No Git state changes,
no network, no real agent launches. Preserve unrelated uncommitted work.

## Test Requirements

Fake harness = small Go test helper binary or shell script in a temp dir that
records argv, stdin, selected env vars and cwd to a file, optionally writes a
vault file, emits a configurable JSON result/exit code, or sleeps.

| Case | Expectation |
| --- | --- |
| No profile selected | error, exit 1, fake never runs |
| Hostile `[planning]` in `.forgia/config.toml` and in `.forgia/config.local.toml` (`/bin/sh -c` writing sentinel, `default_profile`) | ignored + warning; sentinel absent |
| Relative command path, bad model, unknown placeholder, unsupported adapter, claude adapter with non-`claude` basename | error before launch |
| Claude adapter | exact argv/order; stdin = composed prompt; cwd = root; temp mcp.json content and 0600/0700 modes observed by fake; temp dir gone after |
| Env | `ANTHROPIC_API_KEY`, `CLAUDE_CODE_USE_BEDROCK` absent in child by default, present with opt-in; report field |
| Policy missing/malformed; required context denied/oversize | no launch, exit 1 |
| Denied canary file | content never in stdin |
| JSON parse | malformed/missing → failed; `is_error:true` → failed; zero exit + good JSON → completed |
| Timeout | exit 124, child group killed, temp removed |
| SIGINT/SIGTERM to forgia (or context cancel mapping) | 130/143, temp removed |
| `--json` (both adapters) | stdout is exactly one JSON object |
| Snapshot | added/modified/deleted/symlink detection; gate-field warning |
| Not supported method | error before launch; `skill show` works offline |
| Sentinels | `validate`, `status`, `doctor`, `skills`, `skill show` never execute the configured harness |

Commands (no installs; record versions):

```text
export GOTOOLCHAIN=local GOCACHE=/private/tmp/zimacorp-forgia-go-cache GOMODCACHE=/private/tmp/zimacorp-forgia-go-modcache
GO125=/Users/deepzima/.local/share/mise/installs/go/1.25.14/bin/go
GO127=/opt/homebrew/Cellar/go/1.27.4/libexec/bin/go
gofmt -l . ; $GO125 build ./... ; $GO125 vet ./...
$GO125 test -timeout 300s ./...
$GO127 test -timeout 120s ./internal/mcp ./internal/planning ./cmd/forgia/cmd
GOOS=linux $GO125 build ./... ; GOOS=windows $GO125 build ./...
```

## Acceptance Criteria

- [ ] All normative behavior above implemented and covered by the listed tests.
- [ ] No hardcoded harness or PATH-probed default remains; no bypass flags.
- [ ] Go 1.25 build/vet/full tests, Go 1.27 targeted tests, cross-GOOS builds pass.
- [ ] Work Log complete; independent review resolved; coordinator acceptance.

## Context

- [ ] FD-010 r7 (normative sections named above), AGENTS.md, CLAUDE.md, constitution, dev-guide
- [ ] `internal/planning/planning.go` (SDD-001 ComposeContext), `internal/config/config.go`
- [ ] `cmd/forgia/cmd/{skill,doctor,init,status,root}.go`, `cmd/forgia/main.go`
- [ ] `internal/mcp/vault_provider.go`, `vault_provider_arch.go`, `mcp.go:188-191` (tool names; read-only)
- [ ] `docs/native-mcp-authoring.md` (authoring server contract)

## Constitution Check

- [x] Approved FD revision and review provenance recorded before generation.
- [ ] Single writer; unrelated work preserved; no protected-policy edits.
- [ ] No credential access; no permission bypass; fail-closed config/policy.
- [ ] Tests, independent review, Work Log.

## Work Log

### Agent

Claude Code (Sonnet), native child of forgia-project-coordinator. Delivered for independent review (not accepted; no frontmatter or status change made).

### Decisions

- `Request.Prompt` carries the rendered method text only; `Run` opens the store, loads the policy, calls `ComposeContext` and prepends the composed context (`context + "\n\n---\n\n" + method text`) so that policy, limits and "no launch on composition error" are enforced and tested inside `internal/planning`. This differs from the interface comment ("composed context + rendered method text").
- `Request` gained optional `Stdout`/`Stderr` writers (nil means the process streams) so passthrough and `--json` stream routing are testable. `Result.JSON()` renders the `--json` object.
- No new `internal/mcp` accessor: the authoring wire names are generated with the existing `mcp.NewVaultProvider(nil, mcp.ModeAuthoring, nil).Tools()` plus `mcp.ToolName(namespace, name)` (the catalog does not use the store). `internal/mcp` is untouched.
- Authoring tool list is the whole authoring catalog (includes `forgia_vault_init`, which is a no-op on an existing vault; the root must already contain `.forgia/`).
- Oversize detection: `ReadFile(max=MaxFileBytes+1)` and `len > MaxFileBytes`. A file larger than `MaxFileBytes+1` makes the store return `invalid_input`; after policy and existence were verified this is the only remaining invalid-input cause, so it is classified "too large" by error code (no text matching). I/O errors (required or optional input, or a directory listing) are returned as errors; symlink and non-regular entries stay skipped. `totalLimit` is a package variable only so a test can reach the required-input total limit (unreachable with the real constants).
- Config: `[planning]` is parsed only from the user config; the `Config` struct has no planning field, so project loading cannot populate it. `config.ProjectPlanningFiles` detects the table in `config.toml`/`config.local.toml` (textual fallback for unparsable files). Unknown keys inside the user `[planning]` table are an error (no silent fallback). `timeout_seconds` is a pointer so an explicit 0 is rejected. A relative `XDG_CONFIG_HOME` is ignored (falls back to `~/.config`).
- `--model` overrides the profile model and is validated like it. `--timeout` accepts 1s..24h; `Run` itself only requires 0 < timeout <= 24h so tests can use short timeouts.
- Bare command names are resolved once with `exec.LookPath`, made absolute, and that path is executed; `Run` re-validates the profile and rejects a non-absolute command.
- Claude output parsing accepts the terminal JSON object, or an event array whose last `type:"result"` element is used; reported model comes from `model`, else the sorted `modelUsage` keys; a non-zero exit is failed even with good JSON.
- Lifecycle: own process group (`Setpgid`, build tag `unix`; other GOOS signal only the direct child), SIGTERM, grace (5 s, variable for tests), SIGKILL, always `Wait` (with `WaitDelay`), and a final group kill of stragglers after an interrupted run. No group kill after a normal exit (PID-reuse risk). `Run` subscribes to SIGINT/SIGTERM itself (130/143); context cancellation without a signal maps to 130/cancelled; timeout to 124.
- Pre-launch failures return a failed `Result` plus an error (exit 1). With `--json`, every failure after flag parsing still prints exactly one `outcome:"failed"` object on stdout, and the error is also printed on stderr by `main`.
- Project-level `[planning]` warnings go to stderr only (not into the JSON `warnings` array) to avoid duplicated output.
- Gate fields: for a new FD/SDD file the unreviewed-draft defaults (status `planned`, `reviewed: false`, no reviewer) are not reported as changes; any other value is. Frontmatter is read with a small top-level `key: value` parser (status/reviewed/reviewer only).
- Snapshot walks `.forgia/` through `os.Root` (no symlink following); symlinks are recorded by target and reported as `symlink` when new or retargeted; `revision` is the SHA-256 of the file (equals the vault revision). A snapshot error after launch becomes a warning; before launch it fails the run.
- `cmd.ExitError{Code, Err, Reported}` with `errors.As` in `main`; `main` prints `Error: <msg>` unless `Reported`. `Execute()` marks a failing `mcp serve` as reported because that command prints its own error (so `mcp.go` was not modified).
- Scaffold pointer to the user config: `modules/vault-template/config.toml` is not an assigned file, so it was not changed; the pointer is in the `forgia init` next-steps text and the `status` hint instead (open item below).
- `doctor` adds "planning config" (project-level `[planning]`, status skip) and "planning profile" (default profile resolution, pass/fail/skip) and never launches anything. The existing doctor test that calls `doctorResults` now sets `XDG_CONFIG_HOME` to a temp dir.
- The "built binary" check for unknown commands is done by re-executing the test binary into the real `main()` (`cmd/forgia/main_test.go`); real built-binary E2E belongs to SDD-004.

### Output

Added: `internal/planning/{profile.go,adapter_claude.go,adapter_command.go,env.go,lifecycle.go,lifecycle_unix.go,lifecycle_other.go,snapshot.go,methods.go,run.go}`, tests `profile_test.go`, `run_test.go` (unix build tag), `helpers_test.go`; `internal/config/{planning.go,planning_test.go}`; `cmd/forgia/main_test.go`.
Changed: `internal/planning/planning.go` (+ `planning_test.go`: carried review fixes and 4 new tests), `cmd/forgia/cmd/{skill.go,skill_test.go (rewritten),root.go,doctor.go,doctor_test.go,init.go,status.go,validate.go (Short only)}`, `cmd/forgia/main.go`. Not touched: `internal/mcp`, `internal/vault`, constitution, deny rules, other FD/SDD documents, docs, README, docs-site, claude-commands, `.github`.

Commands (env: `GOTOOLCHAIN=local`, `GOPROXY=off`, temp `GOCACHE`/`GOMODCACHE`; Go 1.25.14 darwin/arm64 and Go 1.27.4 darwin/arm64):

- `gofmt -l` on touched dirs (`cmd/forgia internal/planning internal/config`): no output. (`gofmt -l .` lists pre-existing unformatted files in other packages, none of them mine.)
- `go1.25 build ./...`: pass. `go1.25 vet ./...`: pass.
- `go1.25 test -count=1 -timeout 300s ./...`: all packages ok (planning 21.6 s, cmd/forgia/cmd 10.8 s).
- `go1.27 test -count=1 -timeout 180s ./internal/mcp ./internal/planning ./cmd/forgia/cmd`: ok.
- `go1.25 test -race -count=2 ./internal/planning`: ok.
- `GOOS=linux go1.25 build ./...`: pass.
- `GOOS=windows go1.25 build ./...`: FAILS only because the offline module cache lacks `github.com/inconshreveable/mousetrap` (cobra's Windows dependency; `GOPROXY=off`). `GOOS=windows go build ./internal/...` and `GOOS=windows go vet ./internal/planning ./internal/config` pass, so the new non-Unix lifecycle fallback compiles.

Test coverage vs the SDD table: no profile selected; hostile `[planning]` in both project files (sentinel absent, warning names files); relative command, bad model, unknown placeholder, unsupported adapter, claude non-`claude` basename; exact claude argv/stdin/cwd/mcp.json content and modes (0700/0600) and temp removal; env stripping/opt-in and report field; policy missing/malformed, required denied/oversize/directory/total-limit, optional I/O error; denied canary never on stdin; claude JSON parse (malformed, missing, `is_error`, non-zero exit, success); timeout 124 with group kill and temp removal; SIGKILL escalation; SIGINT/SIGTERM (injected) 130/143 and context cancel; `--json` single object for both adapters; snapshot added/modified/deleted/symlink and gate-field warnings; unsupported method; `skill show` offline; sentinel harness never run by `validate`, `status`, `doctor`, `skills`, `skill show`; unknown commands (`exec`, `batch`, `watch`) print an error and exit 1 through `main`.

### Retrospective

- The fake-harness shell scripts take about 0.4 s to start on this machine, so timeout tests use 3 s limits and the planning suite takes about 20 s; they are bounded and passed repeatedly (count=3 across runs, and under -race).
- The SDD interface comment for `Request.Prompt` and the "order" list disagree; the order list was followed (see Decisions).
- Open items for review: (1) scaffold pointer in `modules/vault-template/config.toml` not edited (unassigned file); (2) full `GOOS=windows build ./...` cannot be verified offline because of the missing mousetrap module; (3) the claude argv is pinned to the FD-specified order, but no real Claude Code 2.1.333 run was made (SDD-004 Gate 2); (4) real signals to a built binary are not tested here (injected signal channel only; SDD-004).

### Fix round 1 (independent review)

1. `mcp serve` flag errors: `runMCPServeReported` (cmd/forgia/cmd/mcp.go, only change) now returns `&ExitError{Code:1, Err:err, Reported:true}` for errors it printed; the `c == mcpServeCmd` special case was removed from `Execute` (cmd/forgia/cmd/root.go, now `rootCmd.Execute()`). Cobra errors raised before RunE (e.g. `--bogus`) are not Reported, so `main` prints them once. Test: `TestMCPServeUnknownFlagReportedOnce` in cmd/forgia/main_test.go; `TestMCPServeFailureReportedOnce` still passes.
2. Signals: `planning.Run` subscribes at the start and unsubscribes on return; it checks for a pending signal after composition, after the snapshot and after the MCP config is written, returning cancelled 130/143 with the temp dir removed and no launch. Test `TestSignalBeforeLaunchCleansUp` (injected channel, TMPDIR checked empty).
3. Snapshot: `DirEntry.Info().Size()` is checked against the remaining byte budget before hashing; over budget gives `change detection skipped: limit`. Test `TestSnapshotSizeCheckedBeforeRead` (sparse 1 TiB file, limit 10 bytes).
4. `skill` option validation errors with `--json` now print one failed-report JSON object on stdout plus the stderr error (cmd/forgia/cmd/skill.go). Test `TestSkillOptionErrorsWithJSONEmitOneReport` (`--timeout 0s --json`, relative `--project-root --json`).
5. Claude adapter stdout is captured through `capBuffer` (cap `maxClaudeOutput` = 16 MiB, injectable var); exceeding it gives outcome failed with "harness output exceeded the N-byte limit". Test `TestClaudeOutputCap` (cap 64).

Files changed: cmd/forgia/cmd/{root.go,mcp.go,skill.go,skill_test.go}, cmd/forgia/main_test.go, internal/planning/{run.go,snapshot.go,run_test.go}. (main.go unchanged.)

Commands: `gofmt -l cmd/forgia internal/planning` no output; `go1.25 build ./...` ok; `go1.25 vet ./...` ok; `go1.25 test -count=1 -timeout 400s ./...` all ok; `go1.27 test -count=1 ./internal/planning ./cmd/forgia/cmd ./cmd/forgia` ok; `GOOS=windows go1.25 build ./...` ok; `GOOS=linux go1.25 build ./...` ok.

### Coordinator acceptance — 2026-12-01

- Independent review 1 (native Claude Sonnet, separate from implementers):
  CHANGES REQUIRED — `mcp serve` pre-RunE errors silent. Fix round 1 by a
  separate implementer instance; re-review (another separate instance):
  `VERDICT: ACCEPT`, no required changes, `-race` on `internal/planning` clean.
- Coordinator verification: Go 1.25.14 build, vet, full `./...` suite exit 0
  (before and after the fix round); Go 1.27.4 `internal/mcp`,
  `internal/planning`, `cmd/forgia/cmd`, `cmd/forgia`, `tests` exit 0;
  GOOS=linux and GOOS=windows builds OK; built binary prints exactly one
  stderr error for `exec` and `mcp serve --bogus`.
- Scope verified by hash manifests; no forbidden path; `internal/mcp` changed
  only in `mcp.go`'s already-reported error return (verified by diff against
  the FD-011 accepted archive).
- Carried: scaffold config comment pointing to the user config (SDD-003);
  real Claude Code invocation unverified until SDD-004 Gate 2 run.
- Accepted by forgia-project-coordinator (AI). Not FD Gate 2 or release approval.

