---
id: "SDD-002"
fd: "FD-011"
title: "Canonical architecture authoring and native MCP integration"
status: done
revision: 3
fd_revision: 3
agent: ""
assigned_to: ""
created: "2026-12-01"
started: ""
completed: "2026-12-01"
tags: [go, mcp, architecture, integration, documentation]
---

# SDD-002: Canonical architecture authoring and native MCP integration

> Parent FD: [[FD-011]], revision 3, independently approved by claude/Opus (AI).
> Reviewed pre-approval FD snapshot SHA-256: `92317cffdd8a87e8110b152b0b89a86ca5d8f62266183126092df1a0b0c7f2bb`.
> Dependency: accepted and integrated SDD-001; never edit its MCP/vault files concurrently.

## Scope

Complete the native flow from a brief supplied by the selected client to a
bootstrapped vault, full architecture/contexts, reviewed FD and complete SDD.
Add four fixed-scope architecture/context tools through SDD-001's safe store,
then prove readback and resumption by a second client. This is the final
integration wiring slice: registered tools, real stdio entry point, filesystem
outcomes and actual selected-client evidence must agree.

Execute in a separate coordinator-provided isolated worktree based on accepted
SDD-001. The coordinator transfers file ownership only after that integration.
Read its Work Log and verify its store signatures and baseline checks first.

Owned files/areas:

- `internal/mcp/vault_provider*.go` and small architecture/context handlers/tests.
- `internal/vault/` helpers for fixed canonical YAML shapes, raw reads and guarded
  writes using the existing root/policy/lock boundary; related tests.
- `cmd/forgia/cmd/mcp.go` only for final registration/wiring, preserving SDD-001.
- `tests/` `TestFD011...` end-to-end coverage and necessary fixture helpers.
- `docs/native-mcp-authoring.md` (new), `docs-site/content/docs/cli/mcp.md` (new),
  and narrow links from `README.md` and `docs-site/content/docs/cli/index.md`.
- This SDD's Work Log only. Coordinator owns status, acceptance and assignment.

Do not change FD-010, the constitution, canonical configuration/deny policy,
historical documents, runtime commands, provider installers, schema families,
CI/release workflows or existing architecture data. Existing embedded YAML
templates are the source format, not a request to migrate them. If a necessary
fix crosses the listed ownership or accepted contract, present evidence to the
coordinator before broadening it.

## Interfaces

### Tool contracts

Register only implemented tools and keep the standard `CallToolResult.content`
envelope and structured tool errors from SDD-001. These tools run through
`forgia mcp serve --project-root <directory> --authoring`; they never launch a
model, knowledge provider or implementation process.

| Tool | Arguments | Application result |
| --- | --- | --- |
| `forgia_vault_architecture_get` | `{}` | `{artifacts:[{path,content,revision,state}],legacy:[{path,revision}],conflict:boolean}` |
| `forgia_vault_architecture_write` | `{path,content,expected_revision,mode}` | `{path,revision,created}` |
| `forgia_vault_context_get` | optional `{name}` | Same read result, one or all contexts |
| `forgia_vault_context_write` | `{name,content,expected_revision,mode}` | Same write result |

Architecture paths are relative to `.forgia` and limited to this exact enum:

- `architecture/system-context.yaml`
- `architecture/containers.yaml`
- `architecture/technology-decisions.yaml`
- `architecture/quality-attributes.yaml`
- `architecture/constraints.yaml`
- `architecture/glossary.yaml`

Context names match `^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`, at most 80 characters,
and resolve only to `contexts/<name>.yaml`. Template filenames are excluded from
authored context lists. No arbitrary path, delete, rename, config, constitution
or policy-write API is added. Unknown or mistyped arguments fail explicitly.

The architecture read returns all six slots in fixed lexical path order; context
list uses lexical path order. A requested missing context returns its missing
slot. For missing artifacts use `content:""`, `revision:"absent"`, `state:"missing"`.
Existing revisions hash exact file bytes with lowercase SHA-256. `template`
means exact equality with the current embedded template, not matching a few
empty fields; otherwise state is `authored`. Results use relative vault paths,
while SDD-001's general document/context responses retain project-relative paths
as their own contract specifies. Document this distinction for clients.

`content` is complete UTF-8 YAML, at most 1 MiB. Parse a single mapping document,
reject duplicate mapping keys/invalid known-field shapes and preserve original
bytes, comments and unknown extension fields. Do not normalize through the
existing lossy `Architecture` struct. Validate known scaffold types:

| Artifact | Required root shape |
| --- | --- |
| System context | String `name`, string `description`, `actors` sequence of mappings |
| Containers | `containers` sequence of mappings |
| Technology decisions | `decisions` sequence of mappings |
| Quality attributes | `attributes` sequence of mappings |
| Constraints | `constraints` sequence of mappings |
| Glossary | `terms` sequence of mappings |
| Bounded context | String `name` equal to requested basename, `responsibilities` sequence; optional existing `interfaces`/`dependencies` structures |

Validate scalar/sequence/mapping types for supplied known fields using the
embedded templates; do not invent a new semantic schema or claim that a valid
shape proves a sound architecture. The meaningful E2E fixture proves actual
authored content separately from syntax validity.

Required `mode` is `initialize` or `update`. Initialize may create an absent
artifact or replace an exact embedded template only; it cannot overwrite an
authored document. Update explicitly replaces authored content. Both require the
current expected revision; an absent file requires `"absent"`. Stale revision,
invalid mode, policy denial or unsupported layout produces no write. Return
after readback with actual hash; `created` is true only for previously absent
files. The client must reconcile partial multi-artifact success, not replay
every write without checking its current revision.

### Existing data and storage ownership

Legacy `architecture/system.yaml` and `architecture/contexts/` remain untouched.
Read their permitted raw bytes only to report paths/revisions and detect authored
legacy data; `conflict:true` then blocks writes in that architecture/context
scope. Do not pick one representation, silently migrate, or treat an unfamiliar
legacy document as a disposable template. Missing legacy directories are normal;
denied/unreadable/corrupt data is an explicit failure, not evidence of absence.

All native reads/writes use SDD-001's actual-path policy, canonical root,
symlink rejection, fixed lock and revision/publication rules. Two independent
servers cannot both commit from one revision. Do not build an independent lock,
skip policy during raw reads or call the old composite `arch_init` writer.
Correcting general analysis readers/composites is outside this SDD; authoring
mode does not register them, and its own readback uses canonical raw files.

### End-to-end and client handoff

The complete public path is:

1. Start the real binary with the paired flags in a temporary project lacking
   `.forgia`; complete initialize/initialized/ping and native vault init.
2. Read constitution, policy, selected guides/templates through
   `forgia_vault_authoring_context`; record their real revisions.
3. Read template revisions and author six architecture files plus at least one
   context. Read them back and verify the fixture's system, responsibilities and
   interfaces. `authoring_context` must now return current authored YAML.
4. Create a complete FD with explicit ID and body, review the actual revision,
   then record the actual review fields with `expected_revision`. Tests use an
   expressly synthetic approval fixture; live acceptance requires a real review.
5. Create a complete SDD under the reviewed parent using body-only content
   arguments, validate it through the native tool and retain IDs/paths/hashes.
6. Close the first client cleanly; a second selected client reconnects to the
   same root, fetches actual rules/documents and continues a Work Log using the
   read revision. Prove an old revision is rejected, with no silent model switch,
   invented approval or duplicate task creation.

Forgia does not own the external session identity or implementation dispatch.
Record client/model identity only when supplied by the client or observed from
the harness; no identity guessing. Separate native document delivery from the
coordinator's external execution and final acceptance decision.

### Documentation

Write English instructions covering the paired flags, explicit fixed root,
native init/context/CRUD examples, response path conventions, body authority,
revisions, ID ambiguity and retry reconciliation. Include complete examples
with diagrams/Work Log, not metadata-only shells. Clearly distinguish future
capabilities, structural validation and externally performed review/execution.

Explain the ordinary-mode changes: missing/unreadable/malformed policy now
prevents provider startup, native reads use the safe store, duplicate identities
conflict, and list results preserve all conflicting paths. Do not say that only
authoring mode is affected. Existing valid empty policy remains valid. Explain
legacy YAML rejection for authoring without promising a migration tool.

Document fresh vault mode `0700`, unchanged permissions on existing vaults, and
the fixed lock's lifecycle. Provide an optional operator-managed Git ignore
entry `/.forgia/.authoring.lock` (or `.authoring.lock` in the vault's ignore file),
with no Git commands or automatic edits to existing ignore files. The lock must
not be committed or manually unlinked while writers may run. Crash-stage cleanup
requires identifying its owner; never advise deleting all matching directories
automatically. Do not introduce a tracker, credential flow or deployment step.

## Constraints

Use Go 1.25, existing packages and the accepted SDD-001 store. Follow
`.forgia/constitution.md`, `.forgia/dev-guide/lang/go.md`,
`coding-conventions.md`, `clean-code.md`, `solid.md` and the review process.
Keep checked/wrapped errors, context cancellation, explicit failures, raw data
preservation and bounded responsibilities. No new mutable globals/init functions,
provider fallback, source scanner, schema-family rewrite or container runtime.

Do not alter source architecture or immutable policy while testing. Use synthetic
temporary fixtures and actual disk bytes. Do not claim a unit double or scripted
protocol conversation is a real selected-agent run. Model calls, when needed for
the authorized live acceptance, are coordinated outside the product test suite.

## Best Practices

- Validate at the tool boundary; keep YAML shape checks separate from storage.
- Reuse the accepted safe store instead of duplicating concurrency/policy code.
- Keep tests meaningful: actual wrong content, paths, revisions and forbidden
  access must fail; successful listing alone is not authoring evidence.
- Document compatibility changes where users invoke MCP, not only in a Work Log.

## Test Requirements

| Level | Required behavior |
| --- | --- |
| Unit | Six exact path variants, context names, duplicate YAML keys, known-field types, exact template state and unknown-field byte preservation |
| Filesystem | Create/template initialization, authored initialize refusal, explicit update, stale revisions, legacy conflicts, denied actual paths and symlink targets |
| Concurrent processes | Two server processes attempting the same architecture revision yield one success and one conflict, with one intact final YAML document |
| Real binary/stdio | All six-step handoff operations, native catalog/envelopes, current authoring context, full document content and validation, separate stdout/stderr |
| Documentation | Examples match real interfaces, current ordinary-mode caveats, lock lifecycle/ignore and 0700 clarified; site builds and smoke checks pass |

Use one known brief for a small equipment-reservation service. It must yield a
named system, at least one reservations context, a client/API/storage boundary,
an explicit interface, a technology decision, measurable quality requirement,
constraint and glossary entry. Assert these authored facts and exact readback
hashes; no unchanged empty template counts as success. The FD and SDD fixture
include scope, diagrams, interfaces, constraints, tests, acceptance, context,
constitution check and Work Log. No synthetic review may escape as a real claim.

Reuse existing `tests` `binaryPath` and add `TestFD011...` cases. No CLI init,
runner, provisioning or actual Git command is necessary. Sentinels prove native
authoring launches no provider/tracker/installer/shell/agent. Make a separate
ordinary-mode startup/duplicate regression test so the public behavior is not
accidentally tested only through an internal helper. Every subprocess/request
has a timeout and cleanup that reaps only the test's own children.

Run the installed baseline toolchain and record exact versions. Expected
available versions are Go 1.25.14 and Go 1.27.4:

```text
GOTOOLCHAIN=go1.25.14 go test -timeout 120s ./internal/vault ./internal/mcp ./cmd/forgia/cmd
GOTOOLCHAIN=go1.25.14 go test -timeout 180s ./tests -run '^TestFD011'
GOTOOLCHAIN=go1.25.14 go test -timeout 300s ./...
GOTOOLCHAIN=go1.25.14 go vet ./...
GOTOOLCHAIN=go1.25.14 go build ./...
GOTOOLCHAIN=go1.27.4 go test -timeout 120s ./internal/mcp
```

Use existing Node 22/pnpm 10 for the documentation site; in `docs-site`, run
`pnpm install --frozen-lockfile`, `pnpm generate`, and `pnpm smoke`. Do not change
lockfiles or install system toolchains to hide missing prerequisites. If the
environment cannot run a required command, report it and obtain the coordinator's
environment support; do not mark the check passed. Preserve all protocol
regression cases, including zero response to notifications and unknown-tool
classification. Record any pre-existing unrelated failure separately.

The coordinator also records a bounded real-client acceptance on an authorized
disposable project using a small brief reviewed for that run. This brief may
differ from the equipment-reservation fixture above, which remains mandatory
for automated E2E coverage. The live artifacts must contain a named system and
bounded context, a concrete public interface, a technology decision, measurable
quality requirement, constraint and glossary entry appropriate to that project;
a pure library must not invent network or storage components. Exercise the same
complete native flow and handoff to a second selected client. Evidence must
include the live brief's exact text or its SHA-256 and stored location, plus the
review attribution and time recorded before materializing the live authored
artifacts. Also record client/harness version, requested and observed model
identity when available, the actual review outcome, native IDs, source
context/document revisions, artifact hashes, validation outcome and unresolved
points. This step
is mandatory before claiming the integration ready; neither `go test` nor Forgia
runs it automatically. External implementation execution is coordinated
separately, with evidence linked rather than a new Forgia runner.

## Acceptance Criteria

- [ ] Four tools registered with exact scoped schemas and standard MCP results.
- [ ] Meaningful architecture/context artifacts authored and read back as bytes.
- [ ] Existing authored/legacy data preserved; stale/unsafe writes rejected.
- [ ] Shared policy/lock/root enforcement proven across two server processes.
- [ ] Complete real-binary bootstrap → architecture → FD → SDD → second-client
  continuation passes without optional integrations or direct client file writes.
- [ ] English product documentation matches the implemented public behavior.
- [ ] Go baseline/regression, full suite, vet/build and site checks recorded.
- [ ] Real selected-client handoff evidence and actual review retained.
- [ ] Work Log complete, independent review resolved, coordinator verifies FD
  Gate 2; no merge/tag/publication follows from process idle or this file alone.

## Context

- [ ] `.forgia/fd/FD-011-native-mcp-project-authoring.md`
- [ ] `.forgia/sdd/FD-011/SDD-001-native-mcp-bootstrap-contracts.md` and accepted Work Log
- [ ] `AGENTS.md`, `CLAUDE.md`, `.forgia/constitution.md`
- [ ] `.forgia/guardrails/deny.toml` and the guides named in Constraints
- [ ] `internal/mcp/vault_provider.go`, `internal/mcp/vault_provider_write.go`
- [ ] `internal/vault/architecture.go`, `internal/vault/file_vault.go` and new accepted store helpers
- [ ] `modules/vault-template/architecture/`, `modules/vault-template/contexts/_template.yaml`
- [ ] `tests/e2e_go_test.go`, `tests/integration_mcp_test.go` and SDD-001 tests
- [ ] `docs-site/package.json`, `docs-site/content/docs/cli/index.md`

## Constitution Check

- [x] Approved parent FD revision and AI review provenance recorded.
- [ ] SDD-001 accepted/integrated and isolated successor worktree assigned.
- [ ] Existing policies, history and artifacts preserved; no credentials accessed.
- [ ] Integration tests, real handoff evidence and mandatory Work Log completed.

## Work Log

### Agent

- Executor: Claude Code (Sonnet 5.5), coordinator-assigned; status/assignment fields untouched.
- Started: 2026-12-01 (contract SHA-256 `4e68926d...06091e` verified before any change).
- Completed: Go implementation and tests delivered frozen for independent review; documentation checks recorded below. NOT accepted; SDD not marked done.
- Duration: not recorded.

### Decisions

- **Storage helpers** (`internal/vault/artifacts.go`, `artifact_yaml.go`): `Artifacts` wraps the accepted `Store` only (ReadFile/ReadDir/WithLock/Tx.Create/Tx.Replace); no second lock, no `arch_init`, no lossy `Architecture` struct. Content is stored byte for byte; validation parses a single YAML document (decoder, second document rejected), rejects duplicate/non-scalar keys at any depth (alias-safe), and type-checks only known scaffold fields (shape tables mirror the embedded templates). Context `name` must equal the requested name.
- **State/revision**: `missing` (`absent`), `template` = exact equality with the embedded template bytes, otherwise `authored`; revision = SHA-256 of exact bytes; write result is the post-readback hash; `created` only for a previously absent file.
- **Mode semantics**: `initialize` creates absent or replaces an exact template, refuses authored content; `update` replaces existing content. Both require the current revision; interpreting "both require expected revision, absent requires `absent`", `update` with `absent` on a missing file creates it (flag for reviewer).
- **Legacy**: `architecture/system.yaml` and files in `architecture/contexts/` are read through the policy-checked store and reported (path/revision). `conflict:true` when any legacy file has non-whitespace bytes (a comment-only file counts as authored: fail-closed); it blocks all four writes (checked again under the lock). Interpretation: the conflict scope covers both architecture and context tools. Denied/unreadable/symlink/non-regular legacy entries fail explicitly. Missing directories are normal.
- **Provider**: four tools added to the authoring catalog only (ordinary mode neither lists nor serves them); strict arguments; `cmd/forgia/cmd/mcp.go` needed no change (registration flows through `Tools()`). `authoring_context` (kind `architecture`) additionally lists authored contexts so a second client sees current YAML (small extension of SDD-001 output).
- **Test edits to SDD-001 assertions** (owned test files): catalog test now expects exactly the 15 tools (it had forbidden the `architecture_`/`context_write` names); the e2e catalog check bans `arch_init`/`code_` instead of `architecture_`.
- **Docs**: `docs/native-mcp-authoring.md`, `docs-site/content/docs/cli/mcp.md`, links in `README.md` and `docs-site/content/docs/cli/index.md`.

### Output

- New: `internal/vault/{artifacts,artifact_yaml,artifacts_test}.go`, `internal/mcp/{vault_provider_arch,vault_provider_arch_test}.go`, `tests/fd011_architecture_test.go`, docs above. Edited: `internal/mcp/vault_provider.go`, `vault_provider_native.go`, `vault_provider_test.go`, `tests/fd011_authoring_test.go` (request/response helpers split into send/read; response ids now asserted), README, cli index, this Work Log.
- Tests: unit (six paths, context names, duplicate keys, known types, template equality, unknown-field/comment/unicode byte preservation), filesystem (create/initialize/authored refusal/update/stale, legacy conflicts incl. empty legacy, denied read/write/malformed policy, symlinked file and directory), provider (exact schemas, strict args, ordinary exclusion, envelope), real binary: `TestFD011ArchitectureHandoffEndToEnd` (init/initialized/ping, six steps, equipment-reservation fixture with asserted authored facts and disk hashes, second client, stale rejection, no duplicate SDD, sentinels, no writes outside vault), `TestFD011ConcurrentProcessesSingleWinner` (two server processes, 6 rounds + context create race, one winner each, intact YAML), `TestFD011ArchitectureSafetyOverBinary`, `TestFD011OrdinaryModeDuplicateIdentitiesThroughBinary`.
- Go 1.25.14 (`GOTOOLCHAIN=local`, isolated caches, minimal PATH): `go test ./internal/vault ./internal/mcp ./cmd/forgia/cmd` PASS; `go test ./tests -run '^TestFD011'` PASS (also -count=3); full `go test ./...` PASS; `go vet ./...` clean; `go build ./...` OK; `go test -race ./internal/vault ./internal/mcp` PASS. Go 1.27.4 `go test ./internal/mcp` PASS.
- Site (Node 22.23.5, pnpm 10.33.0 from the mise install; `pnpm install --frozen-lockfile --offline` used the existing local store, lockfile unchanged): `pnpm generate` exit 0, `pnpm smoke` PASS (9 pages). Note: the smoke script's page list does not include the new `docs/cli/mcp` page (script not owned), and the default `pnpm` shim in this environment resolves to v11, so the v10 binary was invoked directly.
- Frozen Go source manifest: `/private/tmp/claude-501/sdd002-go-freeze.sha256` (manifest SHA-256 `c439509f96f30f5dcf2a2fa4384ecaa85b025756c9a4dff17116c412a1add1a4`).
- Selected-client acceptance (real client, real independent review, second-client handoff): **PENDING, owned by the coordinator; no live evidence is claimed.** The automated fixture uses an explicitly synthetic reviewer string.
- Independent review and coordinator acceptance: pending. No Git operation was performed.

### Independent review round 1 — corrections

Report: `operations/forgia/fd011-sdd002-independent-review.md` (three confirmed findings, two wording fixes). Fixes only within SDD-002 ownership; no Git operation.

1. **Alias traversal work** (`artifact_yaml.go`): `checkShape` carries a shared visit budget (100,000; every alias occurrence counted) and fails deterministically with `invalid_input` ("alias reuse limit exceeded"); benign shared anchors still validate. Cancellation is unnecessary: validation is pure and now bounded by the budget.
2. **Merge keys**: any `<<` key (tag `!!merge`) anywhere in authored content is rejected with `invalid_input` ("YAML merge keys (<<) are not supported"), so merged fields cannot bypass known-field types. Documented in the guide and site page.
3. **Corrupt legacy YAML** (`artifacts.go`): legacy files with content are checked for UTF-8 and parsed document by document (decode only; bytes untouched). Invalid data returns `unsupported_format` from `architecture_get`, `context_get` and both write tools; valid unfamiliar legacy YAML (any shape) is still `conflict:true`.
4. **Docs**: "all four write tools" corrected to both architecture/context write tools (guide and site); "in authoring mode" qualifier added to the no-provider statement; merge/alias/corrupt-legacy rules documented.

Regression tests: `TestAliasExpansionIsBoundedButBenignAliasesWork`, `TestMergeKeysCannotBypassKnownFieldTypes`, `TestCorruptLegacyIsAnErrorValidUnfamiliarLegacyIsConflict` (internal/vault); `TestFD011ArchitectureReviewRegressionsOverBinary` (real binary: merge bypass, hostile alias document, corrupt legacy read/write for unterminated YAML and invalid UTF-8, valid legacy still conflict; asserts error codes, unchanged bytes, no sentinel calls).

Verification (Go 1.25.14, minimal PATH, isolated caches, `-count=1`): vault/mcp/cmd packages, `^TestFD011`, full `go test ./...`, `go vet ./...`, `go build ./...` and `go test -race ./internal/vault ./internal/mcp` PASS (log `/private/tmp/claude-501/sdd002-r2-go.log`); Go 1.27.4 `go test ./internal/mcp` PASS; site `pnpm generate` exit 0, `pnpm smoke` PASS (9 pages). Revised frozen manifest `/private/tmp/claude-501/sdd002-go-freeze-r2.sha256`, SHA-256 `be80c6168035092d5cbc16704b940a7c063a615d5656ec93bd8995aa66d16780`. Real selected-client acceptance remains pending with the coordinator; SDD not accepted.

### Independent review round 2 — residual total-work accounting

Finding: wide shared mappings (1000 unknown keys reused 200 times) cost ~200k key scans but only ~404 shape visits, so the visit budget never tripped. Fix (`artifact_yaml.go`): the same 100,000 budget now also charges every actual mapping key scan (`len(keys) * (1 + required lookups)` per mapping occurrence, alias references included). Benign aliases and raw unknown extensions remain accepted (a 1000-key extension referenced 5 times passes).

Regression tests: `TestWideMappingReuseIsBounded` (vault; asserts `invalid_input` "alias reuse", no file change, benign control) and the wide case added to `TestFD011ArchitectureReviewRegressionsOverBinary` (real binary, error code and unchanged bytes). No latency threshold is asserted.

Verification (Go 1.25.14, minimal PATH, isolated caches, `-count=1`): vault/mcp/cmd packages, `^TestFD011`, full `go test ./...`, `go vet ./...`, `go build ./...` PASS (`/private/tmp/claude-501/sdd002-r3-go.log`); site `pnpm generate` exit 0, `pnpm smoke` PASS (9 pages); docs unchanged in this round. Final frozen manifest `/private/tmp/claude-501/sdd002-go-freeze-r3.sha256`, SHA-256 `e90f5b8efffce7b854cd5ddf71d2245b0b69963cad762b99c019d31cbf6e47a2`. Not accepted; real-client evidence remains with the coordinator.

### Retrospective

- What worked: reusing the SDD-001 store kept policy/lock/symlink behaviour identical across tools; cross-process race test is cheap because each server is a separate process.
- What did not: site tooling needed the pnpm 10 binary directly; the first concurrency design needed send/read split in the test client.
- Remaining limitations: lock protects cooperating writers only; Darwin runtime evidence only (Linux compiles); Windows unsupported; structural validation only; legacy conflict is all-or-nothing across both tool families; `update` may create when `absent` (reviewer to confirm); gofmt reports pre-existing unrelated files, not owned ones; smoke list lacks the new page.


### Coordinator acceptance — actual selected-client integration

Accepted locally on 2026-12-01 by the Codex AI coordinator, after independent
technical review of the third candidate and an actual selected-client trial.
All 17 independent native probes, native FD011 integration tests and targeted
Go 1.25/1.27 protocol checks passed; the coordinator also verified the complete
Go 1.25 suite and vet. Earlier rejected candidates remain preserved.

The actual trial used an independently reviewed small Python library brief,
recorded before materialization with reviewer identity, timestamp and exact
input hashes. The client initialized a vault, read its real constitution/rules/
templates, authored and read back six architecture documents and one context,
created the reviewed FD and complete SDD, and passed native validation. Repeating
materialization preserved all vault bytes and created no duplicate documents.
An external executor implemented the task; its 15 tests and six independently
prepared behavior groups passed. The coordinator accepted the frozen result
only after the separate review. An initially omitted context read was detected,
completed and documented rather than retroactively claimed as performed.

A fresh Claude/Opus client reconstructed the actual state from persistent files
and MCP reads, verified the accepted evidence, and updated only Work Log/status
through native revision-guarded SDD update. Native readback and the coordinator's
idempotent finalization check preserved the consumed contract and implementation.
The authored architecture correctly superseded historical scaffold receipts;
those historical receipts remained intact. All participants were AI agents;
no human approval, deployment, release or Git integration is claimed.

The local source acceptance is separate from integration/publication gates.
The verified candidate SHA-256 is
`21e14abd5827e27be6f3ac058fd1d006daa6209c2fda52ff937715c475637b6e`.
