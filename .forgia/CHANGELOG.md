# Feature changelog

## [FD-010] Agent-driven project planning without a built-in SDD runtime — 2026-12-01

Status: SDD-001 to SDD-004 implemented, independently reviewed and accepted;
FD-level verification (Gate 2) passed before integration.

Forgia plans, validates and hands off; it no longer executes SDDs. Removed:
`forgia exec`, `batch`, `watch`, the OpenHands/Docker runtime, `internal/runner`,
`internal/sandbox`, `internal/process`, the `[runner]`, `[docker]` and `[watcher]`
config and the related `doctor`/`status` output. Added: `forgia skill` runs the
planning methods `arch-init`, `arch-update`, `fd-new`, `fd-review` and `fd-sdd`
on an explicitly configured planning profile (user config only; `claude` and
`command` adapters), with a policy-checked context, a change report under
`.forgia/`, a `--json` report and exit codes 0/1/124/130/143. A `[planning]`
table in a project file is ignored. Methods and documentation describe external
handoff and never set review fields. Breaking: `forgia skill` previously ran any embedded slash command; from the shell it now runs only `arch-init`, `arch-update`, `fd-new`, `fd-review`, `fd-sdd`. Other methods fail with "not supported from the shell" and stay usable from an agent client via `forgia mcp serve` and printable with `forgia skill show`. See `docs/release-notes/v0.8.0.md` and the
migration guide.

Verification: Go 1.25.14 build, vet and full test suite; Go 1.27.4 MCP, planning
and FD-010/FD-011 end-to-end tests; removed-command gate; site frozen install,
generate and smoke; one real shell `arch-init` run on Claude Code 2.1.333 with
hostile project settings inert (details in the v0.8.0 release notes).

## [FD-011] Native MCP bootstrap and complete project authoring — 2026-12-01

Status: SDD-001 (bootstrap contracts) and SDD-002 (architecture authoring and
integration) accepted.

`forgia mcp serve --project-root <dir> --authoring` serves the root-bound
authoring tools: `forgia_vault_init`, `forgia_vault_authoring_context`,
`forgia_vault_architecture_get/_write`, `forgia_vault_context_get/_write`,
FD and SDD create/get/list/update, and `forgia_vault_validate`. Revision-checked
writes, actual-path policy checks, no symlink following, a fixed vault lock.
Ordinary mode now fails closed on a missing or malformed deny policy and returns
`isError` result envelopes.

Retrospective: see the SDD Work Logs of FD-011.

## [FD-009] SDD validation: explicit errors when loading guardrails — 2026-12-01

SDD-001 completed: `forgia validate` stops the command if deny.toml cannot be read
or the parser rejects it; it preserves the cause and does not declare SDDs valid
without a loaded policy. Valid empty policies retain the existing semantics.
The report uses the Cobra writer and reports any write errors.

Verification: Go 1.25.14 suite, targeted tests/vet/build on Go 1.27.4, 18 CLI cases
with unchanged vaults, and independent review. The MCP suite has a Go 1.27.4
incompatibility already reproduced on the baseline and recorded separately;
the exec/MCP paths do not receive this pilot's loading fix.

Retrospective: the FD review clarified the limits before coding; Sonnet delivered
code and a list of requested checks, while the coordinator gathered evidence and
distinguished the environmental issue from the change. The future contract must
identify the environment, rule revisions, evidence, and acceptance authority.
Consider a documentation process proportionate to small changes.
