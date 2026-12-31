---
id: "SDD-002"
fd: "FD-015"
title: "Steering recheck on CLI and ordinary MCP (Step A)"
status: done
revision: 1
fd_revision: 6
agent: ""
assigned_to: "forgia-092-contracts"
created: "2026-12-30"
started: ""
completed: "2026-12-30"
tags: [go, cli, mcp, records, steering]
---

<!-- Legacy layout, like SDD-001. Materialized from
.forgia/fd/_proposals/activation/FD-015-SDD-002-activation-draft.md with the
fixes F1 to F5 of the independent review applied. -->

# SDD-002: Steering recheck on CLI and ordinary MCP (Step A)

> Parent FD: [[FD-015]], revision 6, SHA-256
> `093f840ee54f97d6a921653d9b833b05483364268ac6df9f2acd19c63ff7b30e`.
>
> Independent Gate 1 review (vault-stream agent, not an author of FD-015 or its
> SDDs): `.forgia/fd/_proposals/activation/FD-015-ACTIVATION-REVIEW.md`,
> SHA-256 `0af5d3ae633cd781832b392e7cba9a87585158ba128fdc4d3ced218d93e52a49`.
> Verdict: pass for the addendum and for **Step A** once F1 to F5 are applied;
> **Step B is not approved to build** and waits for a reviewed FD-014 producer
> and conditions C1 and C2. The approval is conditional on these edits and on
> `forgia validate FD-015` passing. F1 to F5 are applied in this text
> (reviewed draft `00b859fc476b7e7a2ac148113e3d18412baa77c73164d44e3f2512670631b9f6`).
>
> Pins: accepted core, source manifest
> `e97e02ccafafdcce5fdf31e81a88ba8cc1275a4c173201a78a2568fe850e73f8`
> (SDD-001 `done`, file SHA-256
> `872483aa244fe3e95462496108f3a7645ac9f4daa043fe5726dbd5bdc14f4213`). Base
> `c544e1e` with the core applied.

## Scope

Wire the steering selection into the two surfaces and expose the existing
write and read of the core. Two steps, one SDD:

- **Step A (no producer needed).** The seam, the CLI command, the MCP tool, the
  roles, the read and the documentation, tested with an injected selection.
- **Step B (not approved to build; needs FD-014's `internal/steering` in this
  tree and conditions C1 and C2 of the review).** The default
  selection becomes `steering.View{}`; a conformance test runs. If the
  producer's value does not satisfy `contract.SteeringView` as it stands, stop
  and return to the coordinator: no adapter logic is written here.

Until step B the command and the tool exist and refuse with
`steering_unselected`; no view gains a member.

## Interfaces

| Surface | Name | Behaviour |
|---|---|---|
| CLI | `forgia attempt steering-recheck <FD> <SDD> --payload FILE\|- [--json]` | built with the existing `newAttemptPayloadCmd`; the actor is inside the payload; output and exit codes as `attempt review` |
| MCP, ordinary mode | `attempt_steering_recheck {fd, sdd, payload}` | same argument shape and strict schema as `attempt_review`; returns `records.ResultView` (with `sequence`) |
| Library | `RecordsOps.SteeringRecheck(ctx, fd, sdd, payload)` | one line over `records.SteeringRecheck`, shared by both surfaces |
| CLI read | `forgia attempt show <FD> <SDD> <ATTEMPT>` | `--json` carries `steering_verification` when a selection is active, with each stored recheck (file, sequence, SHA-256); the text form prints one status line. There is no new `--part` selector |
| MCP read | `attempt_get` | carries `steering_verification` when a selection is active |
| Roles | reviewer: `attempt_steering_recheck` added to its set. Coordinator: unrestricted, as today. Executor: hidden. Authoring mode: absent | a hidden tool answers exactly like an unknown tool |

Naming: the source design wrote `--record FILE`; every payload command of this
repository uses `--payload FILE|-`, so `--payload` is used.

Wiring seam (the selection is passed explicitly; there is no setter and no
replaceable function):

- `internal/mcp`: `NewVaultProvider(store, mode, registry, opts ...VaultOption)`
  with one option `WithSteering(contract.SteeringView)`. The field is set
  before the provider is returned and never afterwards; there is no setter.
  Authoring mode drops the view as it drops the registry. `env()` copies the
  field into `Env.Steering`.
- `cmd/forgia/cmd`: `newKit(store, view)` takes the view as a parameter.
  `openSurface` passes `steeringFor(ctx)`. In `recheck_wiring.go`,
  `steeringFor` returns the view carried by the command context under an
  unexported key, otherwise `defaultSteering()`. `defaultSteering` is a plain
  function, not a variable: it returns `nil` in Step A and `steering.View{}`
  in Step B. The ordinary provider in `mcp.go` is built with
  `mcp.WithSteering(defaultSteering())`.
- Tests inject per run: `root.ExecuteContext(withSteering(ctx, view))` for
  the CLI and `WithSteering(view)` for the provider. No test assigns a
  package-level variable.
- Every other caller of `newKit` states the view it passes and why.

Write scope:

- `cmd/forgia/cmd/attempt.go` (one subcommand, the status line of the text
  form), `cmd/forgia/cmd/recheck_wiring.go` (new), `cmd/forgia/cmd/derived.go`
  (`newKit`), `cmd/forgia/cmd/cmd_io.go` (`openSurface` and the other caller
  of `newKit`), `cmd/forgia/cmd/archive.go` (its caller of `newKit`),
  `cmd/forgia/cmd/mcp.go`.
- `internal/mcp/vault_provider.go` (option and field),
  `internal/mcp/vault_derived.go`, `internal/mcp/vault_provider_records.go`
  (tool, dispatch, `RecordsOps` method), `internal/mcp/vault_role.go` (one
  line).
- Tests of those packages, and by exact name:
  `tests/integration_vault_mcp_test.go` (the exact ordinary list),
  `tests/testdata/fd012-docs/coverage.json` (one command path and one tool
  name), `tests/fd012_records_test.go` (the reviewer's allowed set, the
  executor's refused set, the authoring banned list), and the golden files of
  the tests listed.
- Documentation: `docs-site/content/docs/3.mcp/2.paired-tools.md`,
  `docs/native-mcp-authoring.md`, `docs/architecture.md`,
  `docs-site/content/docs/2.cli/11.attempt.md`.

Not edited: `internal/contract/**`, `internal/records/**`, every schema,
`internal/steering/**` and every package writer, the `forgia steering`
command, `evaluate`, authoring-mode tools.

Documentation content: the tool and its roles, and the count in the three
places that state "30 ordinary vault tools"; the command, the payload fields,
the six status values and the rule names in the attempt reference page. Until
Step B lands the documentation describes the command and the tool as present
and refusing without a selection, not as usable (C4). The schema row already
exists.

## Constraints

- Every result and refusal of the core passes through unchanged: the error
  code, the rule list, `written: false` for an exact retry. No surface adds,
  renames or hides a rule.
- No selection (`nil` view or no `pins.json`): every existing golden, catalog
  listing apart from the one new tool, and attempt view is byte-identical; the
  write answers `steering_unselected`.
- A failed resolve is `steering_unresolved` and status `unknown`, on both
  surfaces.
- The role restriction stays a convenience: the record guards decide.
- Go 1.25.14, no new dependency.

## Test Requirements

Step A, with an injected `contract.StaticSteering` and real guide and artifact
files:

| ID | What |
|---|---|
| A1 | CLI: a passing recheck exits 0 and stores `steering-recheck-000001.json`; the JSON result equals the MCP result for the same payload (extends `TestJSONResultEqualsTheMCPResult`) |
| A2 | exact retry through both surfaces: `written: false`, same sequence, no new file |
| A3 | refusals, one per class, same code and rules on both surfaces and the CLI exit code of the existing table: `precondition_failed` (`recheck_guide`, `recheck_not_eligible`, `recheck_invalid`, `artifact_digest_mismatch`, `steering_unselected`, `steering_unresolved`), `policy_denied` (secret in evidence, denied artifact), `invalid_input` (schema, guide path), `conflict` (artifact is not a regular file) |
| A4 | roles: reviewer and coordinator list and call the tool; for the executor it is absent from the catalog and a call equals an unknown tool (`TestRoleHiddenToolEqualsUnknownTool`); `TestRoleToolSetsAreComputedFromTools` holds with the one added name |
| A5 | catalogs: ordinary mode gains exactly the one name `attempt_steering_recheck` (31 tools), authoring mode stays 20 and does not carry the tool; `TestToolArgumentMatrix` covers its arguments; an archived SDD is refused like the other record tools |
| A6 | read: `attempt_get` and `attempt show --json` equal `records.Show`; each of the six statuses is reachable through the surface; the text form names the status; no `--part` selector is added; `attempt_list` and `attempt list` are unchanged |
| A7 | inactive: with the default wiring and no injected view the suite of the core and the surface goldens are unchanged; In Step A `TestRecheckCoreIsInactiveInTheCLI` and `TestRecheckCoreIsInactiveInTheMCPServer` stay, changed only for the new signatures. They assert that the default wiring holds no view, that the write answers `steering_unselected` on each surface, and that `attempt show --json` and `attempt_get` carry no `steering_verification` member. Step B replaces them with the same facts for a vault without `pins.json` |
| A8 | documentation: the documented counts, tool lists and command examples pass the existing documentation tests; `scripts/check-removed-commands.sh` |

Step B, with the producer package present:

| ID | What |
|---|---|
| B1 | `var _ contract.SteeringView = steering.View{}` compiles; the default wiring of both surfaces is that value |
| B2 | the producer fixture `resolved-list.json` read through `steering.View` equals the copy in `internal/contract/testdata/steering/` field by field; `resolved-list.empty.json` (no `pins.json`) is inactive |
| B3 | each failed resolve of the producer reaches the surfaces as `steering_unresolved`; none reads as an empty selection |

Commands: `go vet ./...`; `go test -race -count=1 -timeout 25m ./internal/mcp
./cmd/forgia/cmd`; `go test -count=1 -p 1 -timeout 30m ./...` (uncached: a
cached full run stalled on the test dependency log during SDD-001).

## Acceptance Criteria

- [ ] A1 to A8 pass; no file outside the write scope changes; the core
  manifest of `internal/contract` and `internal/records` is unchanged.
- [ ] Every refusal in A3 is identical on both surfaces.
- [ ] The executor cannot see or call the tool; authoring mode is unchanged.
- [ ] Without a selection every existing golden is byte-identical.
- [ ] Step B: B1 to B3 pass, or the SDD stops at step A and reports the
  producer difference.
- [ ] An independent reviewer checks the implementation against this SDD.

## Context

The project constitution is read first; it is write-denied by the guardrails
and is therefore not listed as a path below.

- [ ] `.forgia/fd/FD-015-steering-contract-binding.md`
- [ ] `.forgia/fd/_proposals/activation/FD-015-ACTIVATION-REVIEW.md`
- [ ] `.forgia/sdd/FD-015/SDD-001-steering-recheck-core.md`
- [ ] `cmd/forgia/cmd/attempt.go`
- [ ] `cmd/forgia/cmd/cmd_io.go`
- [ ] `cmd/forgia/cmd/derived.go`
- [ ] `cmd/forgia/cmd/mcp.go`
- [ ] `internal/mcp/vault_provider.go`
- [ ] `internal/mcp/vault_derived.go`
- [ ] `internal/mcp/vault_provider_records.go`
- [ ] `internal/mcp/vault_role.go`
- [ ] `tests/integration_vault_mcp_test.go`
- [ ] `tests/fd012_records_test.go`
- [ ] `tests/testdata/fd012-docs/coverage.json`

## Escalation and out of scope

Stop and return to Gate 1 when the work needs an edit to `internal/contract/**`,
`internal/records/**` or any schema (C3), or any default wiring of a real
selection (Step B).

The PCB end-to-end scenario; `contract_validate` warnings; `guideline_list` and
the context directory; package install, upgrade, remove and `pins.json`
writers; the `forgia steering` command; any new schema or status value.

## Open points

1. **Step B dependency.** FD-014's `internal/steering` does not exist in the
   Packages worktree yet (only its FD draft). Step A can start after the gates;
   step B waits for the producer.
2. **Catalog total.** 31 is this FD alone; the documented number is coordinated
   with FD-013 and FD-014.

## Constitution Check

- [ ] Respects code standards (tests required, no silent fallback, no
  backwards-compatibility hack)
- [ ] Respects commit conventions (commit only when asked)
- [ ] No hardcoded secrets; test secrets are placeholders
- [ ] Tests defined and sufficient (A1 to A8)
- [ ] Fail-closed: no selection refuses with `steering_unselected`; a failed
  resolve is `steering_unresolved`
- [ ] Guardrails: no new read outside the store

---

## Work Log

> Step A delivered for independent code review. Not accepted: the acceptance
> criteria above are left unchecked for the reviewer. Nothing was committed,
> pushed or released; no lifecycle state was changed; Step B was not started.

### Agent

- **Executor**: contracts-stream agent (Claude, `claude-fable-5-2`), sole writer
  in `/srv/agents/workspaces/forgia-092-contracts`, branch
  `work/forgia-092-contracts`, base `c544e1e` with the accepted core applied.
- **Started**: 2026-12-30, on this SDD at SHA-256
  `cc5bb84ac83c115b608d9c9b62064137bff74589d949176b02ae22fb79c1fffc` (the text
  before this Work Log, validated with `forgia validate FD-015`: both SDDs
  valid, exit 0).
- **Completed**: 2026-12-30 (Step A only).
- **Toolchain**: Go 1.25.14 from mise.

### Decisions

1. **Selection passed explicitly (F1).** `mcp.NewVaultProvider` takes
   `opts ...VaultOption`; `WithSteering(view)` is the only option. The field is
   written inside the constructor and read by `env()`; there is no setter.
   Authoring mode drops the view with the registry. `newKit(store, view)` takes
   the view; `openSurface` passes `steeringFor(ctx)`; `steeringFor` reads an
   unexported context key and falls back to `defaultSteering()`, a plain
   function that returns `nil`. `forgia mcp serve` builds both ordinary
   providers with `WithSteering(defaultSteering())`.
2. **Other callers of `newKit` pass `nil`, with the reason in a comment:**
   `openPairedVault` (lists contracts and status only) and `archiveKitWait`
   (verifies and packs records, derives no steering status).
3. **Command.** `forgia attempt steering-recheck <FD> <SDD> --payload FILE|-
   [--json]`, built with the existing `newAttemptPayloadCmd` over the new
   `RecordsOps.SteeringRecheck`. No `--part` selector was added (F2); a test
   asserts that `--part steering-recheck-000001` is a usage error.
4. **Tool.** `attempt_steering_recheck {fd, sdd, payload}` in the records tools
   of ordinary mode, dispatched through the existing `callPayload`. The
   reviewer set gains the one name; the coordinator stays unrestricted; the
   executor does not see it; authoring mode does not carry it.
5. **Read.** No code was needed for the JSON views: `records.Show` already
   adds `steering_verification` when the kit carries a selection. The text
   form of `attempt show` prints one line, `steering verification: <status>`,
   only when the member is present.
6. **Inactive tests kept (F4).** `TestRecheckCoreIsInactiveInTheCLI` and
   `TestRecheckCoreIsInactiveInTheMCPServer` keep their names. They now assert:
   the default wiring holds no view; the write answers `steering_unselected`
   and stores nothing on each surface; `attempt show --json`, its text form and
   `attempt_get` carry no steering member; authoring mode drops a view and
   keeps 20 tools. The former assertion "no tool or command is named recheck"
   was removed because the tool and the command now exist; the CLI test still
   asserts that no root command is named `steering` (owned by the package
   stream).
7. **Argument coverage.** The draft named `TestToolArgumentMatrix`; that test
   covers the contract tools only. The record tools are covered by
   `TestRecordToolArgumentErrors`, which iterates `recordToolSet`; the new
   tool was added there (unknown key, each required argument missing, wrong
   types, payload not an object, empty payload, top-level actor).
8. **Documentation without an executed example.** The attempt page documents
   the command in prose and in the rules table. No `<!-- example: -->` block
   was added: the documented examples are run against the binary, which
   refuses every recheck in Step A, and their data files are outside the write
   scope. The text states that the command is present and refused with
   `steering_unselected` in this release (C4).
9. **Coverage entries.** One command path (`attempt steering-recheck`) and one
   tool (`forgia_vault_attempt_steering_recheck`) were added to
   `tests/testdata/fd012-docs/coverage.json`; the package stream's entries are
   left to the coordinator.

### Scope notes

- **Core preserved.** Every file of `internal/contract`, `internal/records`,
  `internal/archive` and `schemas/v1` has the digest it had in the accepted
  core candidate (`sha256sum -c` against the 25 digests recorded at
  acceptance: all identical). No existing schema was edited.
- **Files of the accepted core manifest that Step A changes, as the SDD
  allows:** `cmd/forgia/cmd/derived.go` (`newKit` signature),
  `internal/mcp/vault_provider_records.go` (tool, dispatch, `RecordsOps`
  method), `cmd/forgia/cmd/recheck_core_test.go` and
  `internal/mcp/recheck_schema_test.go` (the two inactive tests, decision 6).
- **Existing tests edited, each for the one new name or the new signature:**
  `internal/mcp/vault_provider_records_test.go` (`recordToolSet`, argument
  cases), `internal/mcp/vault_role_test.go` (reviewer set, hidden for the
  executor), `cmd/forgia/cmd/derived_archive_test.go` (`newKit(store, nil)`),
  `tests/integration_vault_mcp_test.go` (the exact ordinary list),
  `tests/fd012_records_test.go` (role sets and authoring banned list),
  `tests/testdata/fd012-docs/coverage.json`. No golden file changed.
- **Not done, by decision:** Step B (no default selection; C1 and C2 open);
  the PCB end-to-end scenario; the package stream's coverage entries.
- **Catalog numbers written:** ordinary 31, reviewer set 14, coordinator set
  31, executor set 14, authoring 20. They are true for this tree alone (C2).

### Output

- **Commit(s)**: none.
- **Files created**: `cmd/forgia/cmd/recheck_wiring.go`,
  `cmd/forgia/cmd/recheck_surface_test.go`,
  `internal/mcp/recheck_surface_test.go`.
- **Files modified** (product): `cmd/forgia/cmd/attempt.go`, `cmd_io.go`,
  `derived.go`, `archive.go`, `mcp.go`; `internal/mcp/vault_provider.go`,
  `vault_derived.go`, `vault_provider_records.go`, `vault_role.go`.
- **Files modified** (tests): `cmd/forgia/cmd/recheck_core_test.go`,
  `derived_archive_test.go`; `internal/mcp/recheck_schema_test.go`,
  `vault_provider_records_test.go`, `vault_role_test.go`;
  `tests/integration_vault_mcp_test.go`, `tests/fd012_records_test.go`,
  `tests/testdata/fd012-docs/coverage.json`.
- **Files modified** (documentation):
  `docs-site/content/docs/2.cli/11.attempt.md`,
  `docs-site/content/docs/3.mcp/2.paired-tools.md`,
  `docs/native-mcp-authoring.md`, `docs/architecture.md`.

### Test map

| SDD test | Go test |
|---|---|
| A1, A2 | `TestSteeringRecheckCommandAndMCPParity` (cmd), `TestSteeringRecheckToolWritesAndRetries` (mcp) |
| A3 | `TestSteeringRecheckRefusalsAreTheSameOnBothSurfaces` (cmd, both surfaces and exit codes), `TestSteeringRecheckToolRefusals` (mcp), `TestSteeringRecheckCommandUsage` (cmd) |
| A4 | `TestSteeringRecheckToolRoles`, `TestRoleToolSetsAreComputedFromTools`, `TestRoleHiddenToolEqualsUnknownTool` (mcp); the role test of `tests/fd012_records_test.go` through the binary |
| A5 | `TestSteeringRecheckToolCatalog`, `TestRecordCatalog`, `TestRecordToolsAreUnknownInAuthoring`, `TestRecordToolArgumentErrors` (mcp); the ordinary list of `tests/integration_vault_mcp_test.go` |
| A6 | `TestAttemptShowCarriesSteeringVerification` (cmd), `TestAttemptGetCarriesSteeringVerification` (mcp) |
| A7 | `TestRecheckCoreIsInactiveInTheCLI`, `TestRecheckCoreIsInactiveInTheMCPServer`, `TestSteeringSelectionIsPerRun`, `TestSteeringViewIsFixedAtConstruction`; the unedited goldens |
| A8 | `TestFD012DocsCommandCoverage`, `TestFD012DocsToolCounts` and the other `TestFD012Docs*` tests; `scripts/check-removed-commands.sh` |

### Evidence

All runs on the Workbench VM (Linux amd64), Go 1.25.14 from mise, on the
frozen Step A source. Source manifest (changed and new files under `internal`,
`cmd`, `schemas`, `tests`, `docs-site`; the coordinator's function):
`eef206b658f7465aca30184e225608677e9ab652836a3da757651e9c1bd8585f`. With `docs` included: `6f1b7dfbf1bd8c5b1bf3e78df236887fb01ed9f4e2c1ff74228d5e20fb854230`, which is the digest recorded in
`before.sha256` of the receipt below. No source file was edited after that
digest was taken.

Receipt: `/tmp/claude-1001/s/929576218615/scratchpad/stepA.JTTbGT/` (`run.log`, `before.sha256`; one sequential job, `-p 1`).

| Check | Result at handoff |
|---|---|
| `go vet ./...` | exit 0 |
| `go test -count=1 -p 1 -timeout 25m ./cmd/forgia/cmd` | `ok`, 43.434s |
| same, `./internal/mcp` | `ok`, 133.069s |
| same, `./tests` | `ok`, 66.960s |
| same, `./internal/records` | `ok`, 141.085s |
| same, `./internal/contract` | `ok`, 52.280s |
| same, `./internal/archive` | **still running at handoff; no result.** Step A edits no file of this package |
| `go test -race -count=1 -p 1 -timeout 25m ./internal/mcp ./cmd/forgia/cmd` | **not started at handoff**: it is the next step of the same job, after the archive package. No race result exists for Step A |
| `scripts/check-removed-commands.sh` | `removed-commands gate: ok` |
| `forgia validate FD-015 --json` | both SDDs valid, exit 0 (before the code and again with this Work Log) |
| Core digests | `sha256sum -c` of the 25 accepted digests of `internal/contract`, `internal/records`, `internal/archive` and the recheck schema: all identical |
| Goldens | `git status` shows no modified file under `cmd/forgia/cmd/testdata`, `internal/*/testdata` or `tests/testdata` except `tests/testdata/fd012-docs/coverage.json` (two added entries) |

The full suite was not run by the executor, by instruction; the coordinator's
joined gate covers it. If the background job finishes, its `run.log` gains the
archive and race lines and an `after.sha256`; they are not part of this
handoff.

Earlier targeted runs during development (same tests, before the last
documentation edits) passed: the new and edited tests of `internal/mcp`
(10.544s) and `cmd/forgia/cmd` (11.349s), and the documentation, role and
catalog tests of `tests` (6.923s).

Not run: macOS; the docs-site build; the PCB end-to-end scenario; anything
with a real resolver.

### Retrospective

- **What worked**: passing the selection through the constructor and the
  command context made every test independent of package state; comparing the
  CLI and the MCP answer for the same payload in one test caught nothing, which
  is the point of sharing `RecordsOps`.
- **What didn't**: a usage test put `--json` after an unknown flag and got the
  text form of the error; the order was fixed in the test.
- **Suggestions for future FDs**: decide with the package stream how documented
  examples of a command are run while its resolver is absent.

### Joined integration acceptance

2026-12-30. Accepted locally by the Zimacorp coordinator after independent
technical review and verification of the full Go suite and real PCB run.

Step B followed independent producer review. The final default view is steering.View{}, shared by the CLI and the ordinary MCP constructors. TestRecheckCLIWithoutPins and TestRecheckMCPWithoutPins are the joined versions of the Step A inactive tests. B1, B2 and B3 passed alongside the complete CLI, MCP and steering race suites.

Final product source manifest `7bee8792ac2a23b2ff94d0045f926ea3f27be251c310451c2ed91a7b5fb4004c`. Full receipts and the
known receipt-only status limitation are recorded in
`.forgia/fd/_proposals/activation/PCB-JOIN-ACCEPTANCE.md`. The previous
Work Log remains the historical record of the individual handoff.
