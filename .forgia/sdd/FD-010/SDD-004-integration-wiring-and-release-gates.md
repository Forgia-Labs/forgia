---
id: "SDD-004"
fd: "FD-010"
title: "Integration wiring, end-to-end tests and release gates"
status: done
revision: 1
fd_revision: 7
agent: ""
assigned_to: ""
created: "2026-12-01"
started: ""
completed: "2026-12-01"
tags: [go, e2e, ci, release, integration]
---

# SDD-004: Integration wiring, end-to-end tests and release gates

> Parent FD: [[FD-010]], revision 7, independently reviewed (Gate 1): PASS by independent Claude Sonnet reviewer (AI), revision 7.
> Reviewed FD content SHA-256: `907afc1e1b4b47616b841383a094ef213343335cf9aa436d19e0a064ca9ac5e7`.
> Depends on: SDD-001, SDD-002, SDD-003 accepted (all accepted 2026-12-01). Last SDD of FD-010.

## Scope

Prove the whole feature through public entry points and make CI/release gate
it. No product behavior changes; if a wiring defect is found, fix it minimally
in the owning file and record it, or stop and report if it is a design issue.

### Files owned

- `tests/fd010_e2e_test.go` (new) and test helpers under `tests/testdata/` or
  `tests/internal/` (a fake harness Go program built by the test).
- `.github/workflows/ci.yml`, `.github/workflows/docs.yml`.
- `scripts/check-removed-commands.sh` (new) — the grep gate.
- `docs/release-notes/v0.8.0.md` — fill the verification section; add the
  doctor change below to breaking/behavior changes.
- **Carried consistency fix (runtime leftover missed by SDD-001):**
  `cmd/forgia/cmd/doctor.go` `checkAPIKeys` (~lines 108-109, 288-293) fails
  when neither `ANTHROPIC_API_KEY` nor `OPENAI_API_KEY` is set. That key served
  only the removed runtime; FD-010 says Forgia never needs or reads provider
  credentials and the `claude` adapter strips them. Remove the check and its
  call, update `cmd/forgia/cmd/doctor_test.go` and any E2E expectation, and
  update docs: `docs-site/content/docs/cli/doctor.md` (example output, table
  row, "llm api key missing" section with `export ANTHROPIC_API_KEY` advice,
  note under the example), `docs-site/content/docs/getting-started/installation.md`
  and `docs/getting-started.md` ("LLM API key" in the checks list). Add an E2E
  assertion: `doctor` output contains no API-key check and its exit status does
  not depend on those variables.

## End-to-end tests (built binary)

Build `forgia` once per test run into a temp dir. Use temp `HOME` and
`XDG_CONFIG_HOME`; no real harness on PATH.

1. `exec`, `batch`, `watch`: exit 1 with an unknown-command message on stderr;
   `--help` and `completion bash` output contain none of them.
2. Fake harness program (Go, built by the test) used as a `command`-adapter and
   as a `claude`-adapter executable named `claude`: it reads the temp MCP
   config from argv (`--mcp-config` value or `{mcp_config}`), starts the
   configured server command exactly as given, performs MCP `initialize`,
   `notifications/initialized`, `tools/list`, then
   `forgia_vault_authoring_context` and `forgia_vault_architecture_write`
   (initialize a template-only architecture file with fixture YAML using
   `expected_revision` from the read), reads it back, and for the `claude`
   adapter prints a terminal JSON result `{"type":"result","is_error":false,
   "result":"…","session_id":"e2e"}`. Assert: exit 0; `--json` stdout is one
   object with `outcome: completed`, `vault_changes` listing the written file
   with its real SHA-256; the file content on disk equals the fixture; temp
   MCP config removed; the harness saw no `ANTHROPIC_*` variable that the test
   set in the parent env.
3. Hostile project config: `.forgia/config.toml` and `.forgia/config.local.toml`
   with `[planning]` pointing to a sentinel script → warning, sentinel never
   runs, and without a user profile the command fails before launch.
4. Policy failure: malformed `deny.toml` → exit 1, harness never runs.
5. Timeout: fake harness sleeps; `--timeout 1s` → exit 124, no orphan process
   (check by PID file the harness writes, after a bounded wait).
6. Sentinel: `validate`, `status`, `doctor`, `skills`, `skill show arch-init`
   with a configured profile never run the harness.
7. `mcp serve` ordinary mode: initialize + a vault `tools/call` with string and
   numeric IDs still succeed (regression guard; reuse existing helpers if any).

## CI and release gates

`ci.yml`:
- Keep existing pinned actions. Add `actions/setup-go@d35c59abb061a4a6fb18e82ac0862c26744d6ab5 # v5.5.0`
  with `go-version: '1.25.14'` before Go steps in `test` and `build`
  (pin the baseline; do not rely on runner Go).
- New job `test-go127` (matrix-free): setup-go `1.27.4`, run
  `go test ./internal/mcp ./internal/planning`.
- New job `site`: `pnpm/action-setup@a7487c7e89a18df4991f7f222e4898a00d66ddda # v4.1.0`
  (version 10), `actions/setup-node@49933ea5288caeca8642d1e84afbd3f7d6820020 # v4.4.0`
  (node 22, pnpm cache from `docs-site/pnpm-lock.yaml`), `pnpm install
  --frozen-lockfile`, `pnpm run generate`, `pnpm run smoke` in `docs-site`;
  on tags upload `actions/upload-pages-artifact@56afc609e74202658d3ffba0e8f6dda462b719fa # v3.0.1`
  from `docs-site/.output/public`. Runs on PR, main and tags.
- New step/job `removed-commands-gate`: `bash scripts/check-removed-commands.sh`.
- `release` needs `build`, `test-go127`, `site`, `removed-commands-gate`.
- New job `pages` (tags only): needs `release` and `site`; permissions
  `pages: write`, `id-token: write` scoped to this job only; environment
  `github-pages`; `actions/deploy-pages@d6db90164ac5ed86f2b6aed7e0febac5b3c0c03e # v4.0.5`
  deploying the artifact uploaded by `site` in the same run.
- Workflow-level permissions remain `contents: read`.

`docs.yml`: remove the independent tag-triggered deploy. Keep a
`workflow_dispatch`-only manual rebuild **only** if it runs the same
install/generate/smoke and deploys with job-scoped permissions; otherwise
delete the file. Record the choice.

`scripts/check-removed-commands.sh`: `set -euo pipefail`; fail if
`forgia (exec|batch|watch)\b`, `OpenHands` or `openhands` appears in
`README.md CLAUDE.md CONTRIBUTING.md install.sh docs-site/content modules/claude-commands`
(excluding nothing else); print matches.

## Real shell planning run (Gate 2 evidence, coordinator-executed)

Not part of the implementer's work; the coordinator performs it after the E2E
tests pass and records it in this SDD's Work Log:
fresh temp project, `forgia init`, hostile `.claude/settings.json` (hook
writing a sentinel file; `permissions.defaultMode: "bypassPermissions"`), a
project `.mcp.json` declaring an extra server, user config profile
`adapter = "claude"`, `model = "sonnet"`; run
`forgia skill arch-init --json -- "<fixed short brief>"` with a bounded
timeout. Record harness version, requested/reported model, outcome, tool trace
(from JSON result if present), vault changes with hashes, sentinel absent,
extra server unused, `process_env: stripped`.

## Constraints

No product code changes beyond minimal wiring fixes; no network in tests; no
real agent launches by the implementer; no Git state changes; preserve the
working tree's other uncommitted work.

## Test Requirements

```text
export GOTOOLCHAIN=local GOCACHE=/private/tmp/zimacorp-forgia-go-cache GOMODCACHE=/private/tmp/zimacorp-forgia-go-modcache GOPROXY=off
GO125=/Users/deepzima/.local/share/mise/installs/go/1.25.14/bin/go
GO127=/opt/homebrew/Cellar/go/1.27.4/libexec/bin/go
$GO125 build ./... ; $GO125 vet ./... ; $GO125 test -count=1 -timeout 300s ./...
$GO127 test -count=1 -timeout 180s ./internal/mcp ./internal/planning ./tests -run 'FD010'
bash scripts/check-removed-commands.sh
```

Workflows: validate YAML syntax locally (e.g. `python3 -c 'import yaml…'`) and
review job graph; CI itself runs only after publication.

## Acceptance Criteria

- [ ] E2E cases 1–7 pass on Go 1.25.14; FD010 E2E pass on Go 1.27.4.
- [ ] Workflow graph: release requires Go 1.25 tests/build, Go 1.27 MCP tests,
      site and grep gate; Pages requires release and site; no independent docs
      deploy; Pages permissions job-scoped; all actions pinned by SHA.
- [ ] Grep gate passes.
- [ ] Real shell planning run recorded by the coordinator (or the release
      notes state shell planning is unverified).
- [ ] Work Log, independent review, coordinator acceptance; FD-010 Gate 2.

## Constitution Check

- [x] Approved FD revision and review provenance recorded before generation.
- [ ] Tests from public entry points; no credentials; no bypass.
- [ ] Work Log, independent review.

## Work Log

### Agent

Claude Code (Sonnet), native child of forgia-project-coordinator. Delivered for independent review (not accepted; no frontmatter or status change made). The "Real shell planning run" was not performed (coordinator step).

### Decisions

- Carried doctor fix: removed `checkAPIKeys` and its call from `cmd/forgia/cmd/doctor.go`; replaced the five `TestCheckAPIKeys_*` tests with an assertion in `TestDoctorResults_NoRuntimeChecks` that no result name contains "api key" (with both variables empty). Docs updated: `docs-site/content/docs/cli/doctor.md` (example output, note, table row, "llm api key missing" section), `docs-site/content/docs/getting-started/installation.md`, `docs/getting-started.md`. Release notes: added the behavior change under Breaking changes.
- E2E harness: a Go program `tests/testdata/fakeharness/main.go`, built per test with `go build` (build cache makes it cheap; `tests/` has a shared `TestMain` I do not own, so no shared temp build dir with cleanup). `testdata` keeps it out of `./...`. It finds the MCP config via `--mcp-config` or the `{mcp_config}` argument, starts the configured server command as written, speaks newline-delimited JSON-RPC (`initialize`, `notifications/initialized`, `tools/list`, `forgia_vault_authoring_context`, `forgia_vault_architecture_get`, `forgia_vault_architecture_write` mode `initialize` with the read revision, read-back compare) and writes evidence files into `FAKE_OUT`. Modes via `FAKE_MODE`: default write, `record` (only records that it ran), `sleep` (spawns a sleeping child, for the orphan check).
- Test isolation: each run uses an explicit environment (`PATH=/usr/bin:/bin`, temp `HOME`, `XDG_CONFIG_HOME`, `TMPDIR`); the developer's environment is not inherited. User profiles are written to the temp `XDG_CONFIG_HOME`.
- Test 2 runs for both adapters (`command` with `args = ["{mcp_config}"]`; `claude` with the harness binary named `claude`, model `sonnet`). It asserts exit 0, one JSON object on stdout, outcome `completed`, `process_env: stripped`, the vault change for `.forgia/architecture/system-context.yaml` with the file's real SHA-256, disk content equal to the fixture, temp MCP config (mode 600) removed, no leftover `forgia-planning-*` temp dir, and that `ANTHROPIC_API_KEY`/`ANTHROPIC_BASE_URL` set in the parent were not visible to the harness.
- Test 5: process-group kill is verified through PID files of the harness and its child, polled with 10 s bounds via `kill(pid, 0)`; exit 124.
- Test 6 has a positive control (the same setup does launch the harness for `skill arch-init`) so the "never ran" assertion is meaningful. A separate test checks `doctor` output and exit status are identical with and without `ANTHROPIC_API_KEY`/`OPENAI_API_KEY`.
- Test 7 reuses `startAuthoring`/`fd011Client` helpers from the FD-011 tests (ordinary mode, no flags) with a numeric and a string request ID.
- `docs.yml` deleted (not kept as a manual rebuild): `ci.yml` now owns build, smoke and Pages deploy, and a separate dispatch workflow would be a second deploy path. Because `docs-site/README.md` named `docs.yml`, I updated that one paragraph (file not in the SDD list; stale-reference fix only, no behavior).
- `setup-go` placed before `mise-action` in `test` and `build`; `mise.toml` has no `[tools]` pin for Go, so the pinned toolchain stays on PATH. `release` still uses mise only for its cross-compile (Go from the runner/mise, unchanged apart from needing the new jobs).
- Grep gate is a separate job `removed-commands-gate`; the script also fails (exit 2) if a listed path is missing so a rename cannot silently pass.
- No wiring defect was found; no other product file was changed.

### Output

Changed/added: `cmd/forgia/cmd/doctor.go`, `cmd/forgia/cmd/doctor_test.go`, `tests/fd010_e2e_test.go` (new), `tests/testdata/fakeharness/main.go` (new), `scripts/check-removed-commands.sh` (new, executable), `.github/workflows/ci.yml`, `.github/workflows/docs.yml` (deleted), `docs/release-notes/v0.8.0.md`, `docs-site/content/docs/cli/doctor.md`, `docs-site/content/docs/getting-started/installation.md`, `docs/getting-started.md`, `docs-site/README.md` (one paragraph), this Work Log.

CI job graph (workflow permissions `contents: read`; every job also `contents: read` except where noted):
- `test` (setup-go 1.25.14, mise go:test, go:lint) -> `build` (setup-go 1.25.14, mise go:build, upload artifact)
- `test-go127` (setup-go 1.27.4; `go test ./internal/mcp ./internal/planning`), `removed-commands-gate`, `site` (pnpm 10, node 22, frozen install, generate, smoke; on tags uploads the Pages artifact from `docs-site/.output/public`): independent, run on PR, main and tags
- `release` (tags only, `contents: write`) needs `build`, `test-go127`, `site`, `removed-commands-gate`
- `pages` (tags only) needs `release`, `site`; job-scoped `pages: write`, `id-token: write`; environment `github-pages`; `actions/deploy-pages` pinned to the SDD SHA
- New actions use exactly the SDD SHAs (setup-go, pnpm/action-setup, setup-node, upload-pages-artifact, deploy-pages); existing pins untouched. YAML parsed with Ruby `YAML.load_file` (python3 has no yaml module); needs/permissions/if verified from the parsed result. CI itself has not run.

Commands (GOTOOLCHAIN=local, GOPROXY=off, GOFLAGS=-mod=readonly, temp HOME in tests):
- `gofmt -l tests cmd/forgia/cmd/doctor.go cmd/forgia/cmd/doctor_test.go`: no output.
- Go 1.25.14: `go build ./...` ok; `go vet ./...` ok; `go test -count=1 -timeout 500s ./...`: all packages ok (cmd/forgia/cmd, internal/mcp, internal/planning 22.7 s, internal/skill, tests 9.1 s, others).
- Go 1.27.4: `go test -count=1 -timeout 300s ./internal/mcp ./internal/planning ./tests -run 'FD010|MCP|Authoring|FD011'`: ok (mcp, planning "no tests to run" for that filter, tests); `go test -count=1 ./internal/planning` full: ok (14.9 s).
- `go test ./tests -run FD010 -v` (1.25.14): 7 tests, 8 with subtests, all PASS in about 4 s.
- `bash scripts/check-removed-commands.sh`: "removed-commands gate: ok".
- After the runs `ps` shows no leftover harness process.
- Not run: pnpm/site build, real claude/codex/docker, network, any git state change, go mod commands.

### Retrospective

- Everything passed on the first run, so the fake harness plus the positive control in test 6 were the main evidence that the assertions can fail; I did not mutation-test each assertion.
- The fake harness speaks the MCP subset that `forgia mcp serve` accepts today; it is not a conformance test of real Claude Code behavior (that is the coordinator's real run).
- Open: the `test` job still runs `go:test` through mise, so the E2E `go build` inside `tests` uses the pinned 1.25.14 Go from setup-go; if mise ever pins a different Go, the two could diverge. The `site` job uploads the Pages artifact only on tags, so `pages` depends on `site` having run in the same tag run.

### Fix round 1 (independent review and Gate 2)

1. `ci.yml` `release`: setup-go 1.25.14 (same SHA pin) replaces mise-action (nothing else in that job used mise).
2. `ci.yml` `test-go127`: now runs `go test -count=1 -timeout 300s ./internal/mcp ./internal/planning` and `go test -count=1 -timeout 300s ./tests -run 'FD010|FD011'` (pattern matches `TestFD010E2E_*` and `TestFD011*`); timeout-minutes 10 -> 15.
3. `docs/release-notes/v0.8.0.md`: Go 1.27.4 bullet describes both commands.
4. `scripts/check-removed-commands.sh`: grep status >=2 fails; OpenHands match case-insensitive; comment on intentionally excluded `docs/` and `.forgia/fd|sdd`.
5. `internal/planning/run.go`, `snapshot.go`: warning `no_vault_changes: ...` for completed arch-init/arch-update/fd-new/fd-sdd with empty `vault_changes` (not fd-review; not when change detection failed or was skipped); outcome and exit code unchanged. Test `TestNoVaultChangesWarning` (also checks the JSON report); `TestOptionalOversizeWarnsAndRuns` updated to expect the extra warning.
6. `.forgia/.authoring.lock` excluded from the snapshot (`internal/vault` keeps `lockRel` unexported, so a literal with a comment is used); covered by the lock-only case in the same test.
7. `docs-site/content/docs/cli/skill.md`: Troubleshooting section.
8. `docs/release-notes/v0.8.0.md`: real-run line, site build passed, independent review pending final review; Security notes no longer say real-run pending.

Commands: gofmt -l internal/planning: clean. Go 1.25.14 build, vet, `test ./...`: all ok. Go 1.27.4 `./internal/mcp ./internal/planning` ok; `./tests -run 'FD010|FD011'` ok. `check-removed-commands.sh`: ok. ci.yml parsed with Ruby; needs: build->test; release->[build, test-go127, site, removed-commands-gate]; pages->[release, site].

### Fix round 2 (re-review)

1. `docs-site/content/docs/cli/skill.md`: wording aligned with the single real run (the `claude` adapter argument list is pinned to Claude Code 2.1.333 and was checked in one real `arch-init` authoring run on that version; other versions are not probed). The "release verification pending" statement is removed.
2. `.github/workflows/forgia-sync.yml` (manual-only board sync, not release-gating) is intentionally left unchanged as unrelated workflow behavior per FD-010; its Go toolchain pin is out of scope.

### Coordinator acceptance and Gate 2 — 2026-12-01

- Reviews (native Claude Sonnet, separate instances): review 1 CHANGES REQUIRED
  (release job Go unpinned; Go 1.27 job omitted FD-010/FD-011 E2E; release-notes
  claim) → fix round 1; re-review CHANGES REQUIRED (skill.md wording
  contradiction; forgia-sync.yml unpinned) → fix round 2 for the wording;
  forgia-sync.yml declared out of scope by the coordinator (manual-only board
  sync, not release-gating, unrelated workflow behavior retained per FD-010).
  Fix round 2 verified by the coordinator (2 files changed, consistent wording).
- Coordinator verification after fix round 1 (no code change in round 2):
  Go 1.25.14 build, vet, full suite exit 0; Go 1.27.4 `internal/mcp`,
  `internal/planning`, `cmd/forgia/cmd`, `cmd/forgia`, `tests` exit 0;
  removed-commands gate ok; site Node 22.23.5 / pnpm 10.33.0 frozen install,
  generate, smoke (12 pages) exit 0.
- Real shell planning run (coordinator-executed): run 1 failed to reach MCP
  because the parent agent session's inherited environment disabled MCP in the
  child (diagnosed; motivated `no_vault_changes`); run 2 from a clean
  environment passed — Claude Code 2.1.333, requested `sonnet`, reported
  `claude-sonnet-5-5`, six architecture files and two contexts authored via MCP
  and read back, hostile project hook/bypass mode/extra MCP server/project
  `[planning]` inert, provider env stripped.
- FD-010 Gate 2: **passed** by forgia-project-coordinator (AI). Integration,
  release and publication are separate steps.

