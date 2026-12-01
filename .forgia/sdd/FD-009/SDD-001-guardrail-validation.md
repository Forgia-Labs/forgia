---
id: "SDD-001"
fd: "FD-009"
title: "Stop validate when the policy cannot be loaded"
status: done
revision: 1
fd_revision: 2
agent: "claude-code"
created: "2026-12-01"
tags: [go, cli, guardrails, validation]
---

# SDD-001 — Guardrail loading without an implicit fallback

## Scope

In `runValidate`, propagate errors from `GuardrailsRaw` and `guardrails.Parse`
before selecting files to validate. A warning and replacement with an empty
policy are not allowed on error. Preserve the parser's semantics for a policy
that is present and valid, including empty or comment-only files.

Files the implementer may change:

- `cmd/forgia/cmd/validate.go`
- `cmd/forgia/cmd/validate_test.go`
- `README.md` (only the note next to the CLI table)
- This document, Work Log only; final status and acceptance belong to the coordinator.

## Interfaces

Preserve existing signatures, commands, and flags. The existing Cobra
registration provides the wiring: this single SDD includes the complete path
`validate` → `runValidate` → reading/parsing → `validateSDD`. To make output
observable in tests, consistent use of `cmd.OutOrStdout()` instead of
`fmt.Printf` is allowed; normal CLI behavior continues to use stdout.

## Constraints

The relevant rules, from baseline `4961e0e55f6f01b8a3d24f4f61729db672e08a3b`, are:

- `.forgia/constitution.md`, Code Standards: explicit errors, no silent
  fallbacks, tests defined per SDD. Do not change the constitution.
- `.forgia/dev-guide/lang/go.md`, Error Handling: check errors, contextual
  wrapping with `%w`, no `panic` for these failures.
- The same guide, Style/Testing: `gofmt`, understandable names, table-driven
  tests; no new global state, `init`, or dependency for this change.
- `.forgia/dev-guide/principles/clean-code.md`, Error Handling/Boy Scout Rule:
  understandable failures, local changes, no out-of-scope refactoring.
- `.forgia/guardrails/deny.toml`: unchanged policy. Synthetic fixtures only in
  temporary test directories, never real credentials or project files.

Do not change `internal/guardrails`, `internal/vault`, exec, batch, watch, MCP,
configuration, dependencies, or the vault layout. This SDD does not enable new
schemas. The README note must describe only the guarantee of `forgia validate`,
distinguish read/parse errors, and clarify the limitation for the exec/MCP paths.

## Test Requirements

Invoke the real `runValidate`, using a temporary vault with a valid FD and SDD.
`t.Chdir` requires tests without `t.Parallel`; use a local Cobra command with a
context and captured output (SetOut alone does not capture `fmt.Printf`).

For both modes (single SDD and FD):

1. Missing policy: read error, `errors.Is(err, fs.ErrNotExist)`, no ✓.
2. Unreadable policy: use a directory named deny.toml, not chmod.
3. Malformed TOML or wrong type: parse error, a `*toml.DecodeError` cause
   verifiable with `errors.As`, no ✓.
4. Valid policy: a forbidden path fails; an allowed path passes.
5. Empty file, comments only, and an explicitly empty list: valid behavior
   preserved. Tests also demonstrate that the loaded policy is actually used.
6. Vault files unchanged after invocation.

The coordinator runs `go test ./cmd/forgia/...`, `go test ./...`, `go vet ./...`,
`go build ./...`, and a check of the public binary with the same input classes.
Before the change, the binary reported eight false successes: four cases of
policies that could not be loaded multiplied by the two modes.

## Acceptance Criteria

- [x] Blocking read/parse errors with preserved causes and no valid result.
- [x] Both modes covered through the real path, without lost output in tests.
- [x] Valid policy applied; valid empty files retain the current semantics.
- [x] No writes to the vault during validation.
- [x] README precise about scope, diff limited to authorized files.
- [x] Tests, vet, builds, and CLI check verified by the coordinator (Go 1.27 limitation in the log).
- [x] Independent review and Work Log completed before acceptance.

## Context

Read approved FD-009 revision 2, this SDD, AGENTS.md, and CLAUDE.md;
then only the guides referenced in Constraints and the interfaces already cited.
The analogous exec/MCP defects are tracked separately as `forgia-7c9`.

## Escalation and out of scope

A test exposing a defect in the assigned code goes back to the implementer.
If an out-of-scope file must change or the policy's meaning must change, stop
and report the reason, evidence, and proposal to the coordinator.
Do not independently expand permissions or claim tests were run without
evidence. In this session the implementer has no shell: specify which checks
are requested from the coordinator. At most two correction cycles before
reassessing the contract, without pretending to have human confirmation.

## Constitution Check

- [x] FD reviewed and approved before execution.
- [x] Isolated worktree; no new permissions or secrets.
- [x] Explicit technical constraints and evidence; mandatory Work Log.

## Work Log

### Implementer (Sonnet) — 2026-12-01

**Changes**

- `cmd/forgia/cmd/validate.go`: `GuardrailsRaw` and `guardrails.Parse` now
  return errors before file selection, with `%w` wrapping:
  `validate: cannot read guardrails policy: %w` / `validate: cannot parse
  guardrails policy: %w`. Removed the warning, `_` for the error, and replacement
  with an empty policy; removed the `log/slog` import (no longer used). The report
  moves from `fmt.Printf` to `cmd.OutOrStdout()`.
- `cmd/forgia/cmd/validate_test.go`: new tests invoke the real `runValidate` in
  both modes (single SDD, FD) with a temporary vault (`t.Chdir`, no `t.Parallel`),
  a local Cobra command with `t.Context()`, and an output buffer. Cases: missing
  policy (`fs.ErrNotExist`), a directory named `deny.toml`, malformed TOML and
  wrong type (`errors.As` on `*toml.DecodeError`), a valid policy with a
  forbidden/allowed path, empty file/comments only/empty list with evidence that
  the policy is used (the same SDD fails after replacing it with a deny rule).
  Each invocation compares snapshots of `.forgia` before and after.
- `README.md`: a note below the CLI table on the scope of `forgia validate`.

**Decisions**

- The report is accumulated in a `strings.Builder` and written once to
  `cmd.OutOrStdout()`, checking the write error (avoids ignoring `Fprintf` errors,
  as required by the Go guide). Output unchanged.
- `go-toml/v2` is already a module dependency: no new dependency.
- The README note mentions exec/MCP without tracker IDs.

**Issues / deviations**

- No escalation. No out-of-scope files touched.
- This session has no shell: **no tests, `gofmt`, vet, or builds were run by
  the implementer**.

**Checks requested from the coordinator**

- `gofmt -l cmd/`, `go vet ./...`, `go build ./...`, `go test ./cmd/forgia/...`,
  `go test ./...`, and binary checks for the eight cases (4 classes × 2 modes).
- To confirm during execution: that for the wrong type (`patterns = "..."`),
  go-toml v2 returns `*toml.DecodeError` (expected, not verified), and that
  `ReadFile` on a directory does not produce `fs.ErrNotExist`.
- The `TestRunValidate_EmptyPolicyKeepsSemantics` test assumes that
  `certs/server.pem` with an empty policy produces no violations (expected).

### Coordinator — verification on 2026-12-01

- Formatting applied to both Go files; `gofmt -l` and `git diff --check` clean.
- Go 1.27.4: command tests, `go vet ./...`, `go build ./...`, and CLI build PASS.
- CLI check: 18 cases PASS (nine classes across the two modes); all synthetic
  vaults unchanged. Baseline: eight false successes for policies that could not be loaded.
- Go 1.25.14, a version in the line declared by go.mod: `go test ./...` PASS.
- Go 1.27.4: the full suite encounters a panic in MCP tests that construct a
  decoder with a nil reader. The same failure was reproduced on the previous
  checkout without the FD-009 changes. Tracked separately as `forgia-c2z`;
  no full Go 1.27 compatibility claimed and no tests excluded.
- Independent Codex static review: no blocking findings. A positive check for
  `*fs.PathError` in the directory case remains an optional refinement;
  the cause is already preserved through `%w`.
- Pilot Gate 2 passed on the Go 1.25.14 toolchain; no human signature.

### Retrospective

The relevant rules and explicit limits enabled the implementer to deliver a
focused change. The first correction cycle concerned the FD, before coding.
The full suite failure required checking the baseline and toolchain, rather
than automatically expanding the SDD. The future contract should explicitly
state the verification environment, rule provenance, responsibility for evidence,
and acceptance status, keeping acceptance distinct from delivery. For small tasks, consider
proportionately reducing documentation overhead while retaining substantive
checks. This pilot does not yet implement JSON schemas, the new vault layout,
or archive rotation.
