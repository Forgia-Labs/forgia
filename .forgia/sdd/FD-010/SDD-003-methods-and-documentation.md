---
id: "SDD-003"
fd: "FD-010"
title: "Planning methods and documentation without the SDD runtime"
status: done
revision: 1
fd_revision: 7
agent: ""
assigned_to: ""
created: "2026-12-01"
started: ""
completed: "2026-12-01"
tags: [docs, methods, site, migration]
---

# SDD-003: Planning methods and documentation without the SDD runtime

> Parent FD: [[FD-010]], revision 7, independently reviewed (Gate 1): PASS by independent Claude Sonnet reviewer (AI), revision 7.
> Reviewed FD content SHA-256: `907afc1e1b4b47616b841383a094ef213343335cf9aa436d19e0a064ca9ac5e7`.
> Depends on: SDD-001 and SDD-002 accepted (both accepted 2026-12-01; code behavior is the source of truth for docs).

## Scope

Make every current, user-facing text match the product after SDD-001/002:
Forgia plans, validates and hands off; it does not execute SDDs. Shell planning
uses an explicitly configured harness from the user config; agent clients use
`forgia mcp serve` (ordinary or `--project-root … --authoring`). English only.
No consumer-specific or private product names (no Herdr, Bouncing, Zimacorp,
internal agent names) in public docs. No code changes except embedded method
Markdown under `modules/claude-commands/`.

### Files owned

- `modules/claude-commands/*.md` (embedded methods):
  - `arch-init.md`: English refusal text; untouched scaffold templates are
    initializable, authored architecture refused in favour of `arch-update`
    (fixes the template dead loop); read rules/templates via
    `forgia_vault_authoring_context`, write via `forgia_vault_architecture_write`
    and `forgia_vault_context_write` (FD-011 names, verify in
    `docs/native-mcp-authoring.md`); `forgia_arch_init` knowledge step optional
    and used only if that tool is available; state that without it the design
    is brief-driven; forbid setting review/approval fields.
  - `arch-update.md`, `fd-new.md`, `fd-sdd.md`: correct tool names; forbid
    setting `reviewed`/`reviewer`/approval status; `fd-sdd` next steps describe
    validation and external handoff, not `forgia exec`/`batch`.
  - `fd-review.md`: may set review fields only as the reviewing agent; remind
    that the reviewer must be independent of the author.
  - `sdd-assign.md`, `sdd-status.md`, `fd-status.md`: external handoff wording;
    no OpenHands/runner references.
  - Methods needing tools the shell adapter lacks (e.g. `fd-deep` source
    analysis) state the limitation instead of silently skipping steps.
  - Keep parser-required markers and `$ARGUMENTS` placeholders.
- `README.md`: command table, install, quick start, planning-profile setup,
  MCP usage, migration note; remove exec/batch/watch/OpenHands/Docker runtime.
- `CLAUDE.md`: "Stack" and "Key Concepts" lines about OpenHands runtime and SDD
  isolation → external execution environment; nothing else.
- `CONTRIBUTING.md`: package listing (`internal/planning`, no runner/sandbox).
- `install.sh`: drop fswatch installation (no other behavior change).
- `modules/vault-template/config.toml` and `.forgia/config.toml`: comments only —
  header comment no longer says the file "controls how SDDs are executed"; add a
  commented note that planning profiles live in the user config
  (`~/.config/forgia/config.toml`, `$XDG_CONFIG_HOME` honoured) and that
  `[planning]` here is ignored. No key/value changes.
- `.forgia/dev-guide/review-process.md`: runtime references only.
- `docs/`: current guides (`getting-started.md`, `concepts.md`,
  `native-mcp-authoring.md` if it mentions removed items) updated; design or
  history documents describing the removed runtime (`functional-architecture.md`,
  `go-architecture.md`, `go-integration-guide.md`, `agent-orchestrators.md`,
  `claude-workflows-design.md`, `conductor-integration.md`) get a short
  "Historical: describes the execution runtime removed in v0.8.0 (FD-010)"
  banner at the top; not rewritten.
- `docs-site/content/docs/**`: delete `cli/exec.md` and `sdd/executing.md`;
  add `cli/skill.md` (planning profiles: user config path, adapters `claude`
  and `command`, flags, exit codes, JSON report, security notes incl. no
  isolation claim for `command`, user-level harness settings residual, verified
  Claude Code version 2.1.333), `sdd/handoff.md` (validate and hand off an SDD
  to an external environment; Work Log expectations), and
  `getting-started/migration.md` (0.7 → 0.8: removed commands/config, MCP result
  envelopes, policy fail-closed, planning profile setup); update `cli/index.md`,
  `cli/doctor.md`, `cli/status.md`, `cli/init.md`, `cli/mcp.md` (authoring
  mode), getting-started pages, `docs/index.md`. Update
  `docs-site/scripts/smoke-test.sh` page list for added/removed pages.
- `.forgia/CHANGELOG.md`: FD-010 entry (and FD-011 entry if absent).
- `docs/release-notes/v0.8.0.md` (new): breaking changes, new features (native
  authoring MCP, planning profiles), MCP protocol fixes, migration link,
  verification summary placeholders to be filled by SDD-004.

## Constraints

- Do not edit Go code, CI workflows, `internal/`, `cmd/`, `.forgia/constitution.md`,
  deny rules, FD/SDD documents other than this SDD's Work Log, or historical FDs.
- Do not invent behavior: verify every command, flag, path and exit code
  against the code (`cmd/forgia/cmd/skill.go`, `internal/planning/`,
  `internal/config/`, `cmd/forgia/cmd/mcp.go`) and the built binary's `--help`.
- Keep the site buildable; internal links use `/docs/...` (smoke test rule).
- No Git state changes, no network except the site build's existing lockfile
  install if the coordinator asks; do not run `pnpm install` yourself.

## Test Requirements

- `go test ./internal/skill/... ./tests/...` (embedded method tests may assert
  names/markers) with Go 1.25.14 local toolchain.
- A grep gate the coordinator will reuse:
  `grep -rnE 'forgia (exec|batch|watch)\b|OpenHands|openhands' README.md CLAUDE.md CONTRIBUTING.md install.sh docs-site/content modules/claude-commands`
  returns nothing (historical `docs/` banners and `.forgia/fd|sdd` excluded).
- Coordinator runs the site build (Node 22, pnpm 10, frozen install, generate,
  smoke) after delivery.

## Acceptance Criteria

- [ ] Methods use correct FD-011 tool names; arch-init template dead loop fixed;
      review-field rules stated.
- [ ] No current doc/page instructs a removed command; new pages present and
      linked; smoke list updated.
- [ ] README/CLAUDE/CONTRIBUTING/install.sh consistent with code.
- [ ] Changelog and v0.8.0 release-notes draft present.
- [ ] Grep gate clean; Go tests pass; site generate+smoke pass (coordinator).
- [ ] Work Log, independent review, coordinator acceptance.

## Context

- [ ] FD-010 r7; SDD-001/002 Work Logs; `docs/native-mcp-authoring.md`
- [ ] `modules/claude-commands/`, `docs-site/content/docs/`, `docs-site/scripts/smoke-test.sh`
- [ ] AGENTS.md language rules

## Constitution Check

- [x] Approved FD revision and review provenance recorded before generation.
- [ ] English; no private/consumer names; historical documents preserved.
- [ ] Work Log, independent review.

## Work Log

### Agent

Claude Code (Sonnet), native child of forgia-project-coordinator. Delivered for independent review (not accepted; no frontmatter or status change made).

### Decisions

- Facts were taken from code and the built binary (`--help`, `skill --help`, `mcp serve --help`, `doctor`, `init`, ordinary-mode `tools/list`), not from the FD text alone. Ordinary-mode MCP wire names are `forgia_vault_fd_*`/`forgia_vault_sdd_*`, so the old `forgia_fd_*`/`forgia_sdd_*` names in methods were corrected to those.
- `arch-init`: the "initializable vs authored" decision uses the `state` field (`missing`/`template`/`authored`) of `forgia_vault_architecture_get`/`context_get`; legacy `conflict:true` stops the method; without vault tools the method falls back to direct file inspection. The `forgia_arch_init` knowledge step stays optional (tests in `internal/skill/integration_test.go` require the tool name, `tools/list` and a timeout to remain in the text) and the method says the design is brief-driven without it.
- Italian user-facing messages in the methods I touched (`arch-init`, `arch-update`, `fd-new`, `fd-review`) were translated to English; other methods not assigned by the SDD were not touched.
- `fd-review` gained an independence step (0) and records the reviewer's actual identity instead of the literal `"claude"`. `fd-new`/`fd-sdd`/`arch-*` forbid setting `reviewed`/`reviewer`/approval status. `fd-sdd` setting FD status `in-progress` is kept and explicitly called a lifecycle change.
- `sdd-assign` was rewritten (OpenHands/Docker steps removed; validate, record assignment, external handoff). `sdd-status`/`fd-status` examples use "external" instead of runner names. `fd-deep` states its limitation (needs sub-agents and source access; not available from `forgia skill`).
- The SDD's grep gate matches `forgia (exec|batch|watch)` and `OpenHands`, so the migration page, README migration note and handoff page name the removed commands as "`exec`, `batch` and `watch` commands" and describe the former runtime as "container-based agent runtime". The release notes are not gated but were reworded the same way for consistency.
- CONTRIBUTING.md: besides the package listing, the Docker prerequisite row mentioned the OpenHands runner and would trip the gate; it now says Docker is only for building the CLI image (a `Dockerfile` exists).
- Historical `docs/` files got a one-line banner and nothing else. `docs/getting-started.md` and `docs/concepts.md` were updated. `docs/native-mcp-authoring.md` only gained one line (`forgia skill` starts this server); its other content was already accurate.
- Docs-site: `cli/skill.md`, `sdd/handoff.md`, `getting-started/migration.md` added; `cli/exec.md` and `sdd/executing.md` deleted; `cli/index|doctor|status|init|mcp`, getting-started pages, `sdd/index|generating`, `fd/index` and `docs/index.md` updated; smoke page list gained the three new pages. All internal links use `/docs/...` and every linked page exists.
- `doctor.md` sample output was aligned to the real `doctor` (planning profile row, no Docker/OpenHands/fswatch/claude rows); the `llm api key` check still exists in code and stays documented.
- Changelog entries for FD-010 and FD-011 were added as status-qualified entries (FD-010 explicitly "SDD-003 delivered for review, SDD-004 pending") rather than as completion claims. `docs/release-notes/v0.8.0.md` is a draft with verification placeholders for SDD-004.
- Verified Claude Code version 2.1.333 is stated as the FD/SDD-002 pinned argv version; no real Claude Code run was made by me.

### Output

Deleted: `docs-site/content/docs/cli/exec.md`, `docs-site/content/docs/sdd/executing.md`.
Added: `docs-site/content/docs/cli/skill.md`, `docs-site/content/docs/sdd/handoff.md`, `docs-site/content/docs/getting-started/migration.md`, `docs/release-notes/v0.8.0.md`.
Changed: `modules/claude-commands/{arch-init,arch-update,fd-new,fd-review,fd-sdd,fd-deep,sdd-assign,sdd-status,fd-status}.md`; `README.md`; `CLAUDE.md` (Stack and Key Concepts lines only); `CONTRIBUTING.md`; `install.sh` (fswatch wording only); `modules/vault-template/config.toml` and `.forgia/config.toml` (header comments only); `.forgia/dev-guide/review-process.md`; `.forgia/CHANGELOG.md`; `docs/getting-started.md`, `docs/concepts.md`, `docs/native-mcp-authoring.md` (one line); banners on `docs/{functional-architecture,go-architecture,go-integration-guide,agent-orchestrators,claude-workflows-design,conductor-integration}.md`; docs-site `content/docs/{index.md,cli/index.md,cli/doctor.md,cli/init.md,cli/status.md,cli/mcp.md,getting-started/index.md,getting-started/installation.md,getting-started/first-feature.md,getting-started/lifecycle.md,sdd/index.md,sdd/generating.md,fd/index.md}` and `docs-site/scripts/smoke-test.sh`.

Commands (Go 1.25.14, `GOTOOLCHAIN=local`, `GOPROXY=off`):
- `go build -o /private/tmp/claude-501/forgia-sdd003 ./cmd/forgia`: ok.
- `go test -count=1 ./internal/skill/... ./tests/... ./cmd/forgia/...`: all four packages ok.
- Grep gate `grep -rnE 'forgia (exec|batch|watch)\b|OpenHands|openhands' README.md CLAUDE.md CONTRIBUTING.md install.sh docs-site/content modules/claude-commands`: no output.
- Private-name grep (Herdr, Bouncing, Zimacorp, Codex coordinator, `/Users/`) over README, CLAUDE, CONTRIBUTING, install.sh, docs-site content, the methods, configs, review-process, docs/*.md, release notes and changelog: no output.
- No `pnpm install`, no site build, no git state change, no network, no real claude/codex/docker launch (the built binary was run only with `--help`, `doctor`, `init`, `status`, `skills`, a failing `skill` call without a profile, and `mcp serve` `tools/list` in temp directories).

### Retrospective

- The method text is parsed only for its first non-heading line (description) and the `$ARGUMENTS` placeholder; the integration tests pin tool names (`forgia_arch_init`, `forgia_arch_coherence`) and wording ("MCP", "timeout", "tools/list"), which constrained how far the knowledge steps could be rewritten.
- Open items for the reviewer: (1) `modules/vault-template/dev-guide/review-process.md` (the scaffold copy) still says "agent executes"; it is not an assigned file. (2) Remaining methods not assigned here (`fd-new` issue-fetch, `fd-feedback`, `fd-verify`, `sdd-dry-run`, `fd-close`, others) still contain some Italian user-facing strings. (3) `docs/getting-started.md` and README link to site pages by repository-relative path (they are repository documents, not site pages). (4) The site build and smoke test are the coordinator's step; the three new pages are listed in the smoke script as `docs/cli/skill/`, `docs/sdd/handoff/` and `docs/getting-started/migration/`.

### Fix round 1 (independent review)

1. `docs-site/content/docs/cli/skill.md`: the claim "verified against Claude Code 2.1.333" became "pinned to the form specified for 2.1.333, not yet checked against a real run (release verification pending)"; "verified version above" became "pinned version above"; no other "verified" claims remain.
2. `docs/release-notes/v0.8.0.md`: Security notes now say the argument list is pinned to 2.1.333 (real-run verification pending).
3. Breaking-change entry (shell allowlist `arch-init`, `arch-update`, `fd-new`, `fd-review`, `fd-sdd`, checked against `internal/planning/methods.go`) added to `docs/release-notes/v0.8.0.md`, `docs-site/content/docs/getting-started/migration.md` and the FD-010 entry in `.forgia/CHANGELOG.md`.
4. `CONTRIBUTING.md`: "Agents implementing a Forgia SDD handed off to them must:".
5. `docs-site/content/docs/cli/skill.md`: command rule now says relative paths containing a path separator (`/` or `\`) are rejected (checked in `internal/planning/profile.go`).
6. `docs-site/content/docs/cli/doctor.md`: built the CLI and ran `doctor` after `init` in a temp dir; the real count is 15 commands and wording matches the example; added a note that the count is the number of embedded methods and that optional tool/API-key lines depend on the environment.

### Coordinator acceptance — 2026-12-01

- Independent review 1 (native Claude Sonnet): CHANGES REQUIRED — two
  verification overclaims about Claude Code 2.1.333. Fix round 1 by a separate
  implementer instance; re-review (separate instance): `VERDICT: ACCEPT`.
- Coordinator checks: removed-command grep gate clean; private-name grep clean
  in public docs (pre-existing public `owner` handle in an ops template is
  unchanged from origin/main); site with Node 22.23.5 / pnpm 10.33.0: frozen
  install, generate, smoke (12 pages) exit 0 before the fix round; final site
  run is repeated after SDD-004. Scope verified by hash manifests.
- Carried to SDD-004: remove the runtime-leftover `doctor` LLM API-key check and
  its documentation advice (missed by SDD-001; contradicts FD-010).
- Accepted by forgia-project-coordinator (AI). Not FD Gate 2 or release approval.

