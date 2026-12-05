---
id: "SDD-001"
fd: "FD-011"
title: "Root-bound native MCP bootstrap and complete contracts"
status: done
revision: 1
fd_revision: 3
agent: ""
assigned_to: ""
created: "2026-12-01"
started: ""
completed: "2026-12-01"
tags: [go, mcp, vault, guardrails, concurrency]
---

# SDD-001: Root-bound native MCP bootstrap and complete contracts

> Parent FD: [[FD-011]], revision 3, independently approved by claude/Opus (AI).
> Reviewed FD content SHA-256: `92317cffdd8a87e8110b152b0b89a86ca5d8f62266183126092df1a0b0c7f2bb`.

## Scope

Implement the first native authoring slice in the coordinator-provided isolated
worktree containing the reviewed MCP protocol candidate. Preserve that candidate
and unrelated changes. A client must bootstrap a missing vault and create/read/
update a complete FD and SDD through MCP, with a second client able to resume
using native IDs and actual file revisions. Fix ordinary-mode policy startup
and native vault access in the same storage boundary. No architecture/context
write tools yet: SDD-002 owns those after this slice is accepted and integrated.

Owned files/areas:

- `cmd/forgia/cmd/mcp.go` and focused command tests: paired flags, explicit root,
  startup ordering, authoring registration and contextual failures.
- `internal/mcp/vault_provider*.go` and focused tests, including small new native
  bootstrap/context/validation handlers under this namespace.
- `internal/vault/` storage and root/policy/lock/scaffold helpers and their tests;
  small platform-specific helpers may live here. Reuse existing dependencies.
- `tests/` native stdio tests named with `TestFD011` and minimal fixture/helper
  adjustments needed for valid policy startup; reuse the existing binary build.
- This SDD's Work Log only. Coordinator owns status, acceptance and assignment.

Do not modify FD-010, the constitution, canonical configuration/deny file, runtime
commands, trackers, provider installation, CLI `init` behavior, historical data or
unrelated transport logic. Read embedded templates through `VaultTemplateFS()`;
do not reuse either init entry point with its side effects. An additional file
or dependency change requires a concrete scope proposal to the coordinator.

## Interfaces

### Startup

`forgia mcp serve --project-root <existing-directory> --authoring` binds exactly
one canonical project root for the process. Both flags are required together;
either lone flag or an empty root fails before writes/providers. Neither flag
keeps ordinary cwd mode. Reject filesystem root, nonexistent targets and replaced
root/vault symlinks. No parent-vault or Git-root discovery.

For an existing vault, both modes must load and parse its actual deny policy
before `WireProviders`, composite registration or exposure of vault tools.
Missing/unreadable/malformed policy is an error with its cause; preserve FD-009
semantics for valid empty/comment-only policy. Authoring bypasses provider wiring,
composite tools, enrichment and every optional process entirely. Ordinary native
get/list/create/update/validate/status/threat-model operations use the same safe
store; provider behavior outside that boundary is not a sandbox guarantee.

Before a vault exists, expose protocol operations and a stable catalog for the
tools implemented by this slice, but only init can succeed. Other calls return
`vault_not_initialized` without opening project content. Keep standard MCP
content envelopes and protocol errors from the accepted transport candidate.
Tool errors have `isError:true` and JSON text `{error:{code,message}}`, with codes
`vault_not_initialized`, `invalid_input`, `invalid_policy`, `policy_denied`,
`conflict`, `unsupported_format`, `io_error`. Diagnostics use stderr only.

### Initialization and fixed context

`forgia_vault_init({project_name,document_language})` returns
`{created,path:".forgia",ready:true,warnings?:[]}`. Name: nonempty single-line
UTF-8, no control characters, at most 120 characters. Language: at most 35 ASCII
characters matching `^[a-z]{2,3}(?:-[A-Za-z0-9]{2,8})*$`; preserve its spelling.

Only `Lstat`-confirmed absence permits creation. Stage the embedded scaffold in
an exclusive `0700` `.forgia-init-<random>` directory inside the bound project;
record the two labels in the new constitution frontmatter without changing its
embedded body. Validate the full embedded policy and required templates/config.
This is the narrowly authorized initial creation of protected metadata, never a
permission to repair/replace an existing vault or weaken a policy.

Use atomic no-replace publication on macOS and Linux; no pre-init lock. The final
`.forgia` directory must remain **0700**, independently verified after publication.
Do not chmod existing vaults. Failure cleans only the current invocation's stage;
a losing initializer cleans its stage and validates the winner as an existing
vault. Crash stages warn without being read/resumed/deleted. Success leaves no
owned artifact outside `.forgia`. Do not call Git, Beads, knowledge tooling,
shells, installers, agents, `.mcp.json` creation or CODEOWNERS generation.

Existing valid init preserves every document/config/policy byte and never fills
missing templates. Missing/unreadable/malformed policy, incomplete directories,
symlinks or non-directory vault entries fail without repair. Known stored
name/language mismatches conflict; legacy metadata absence yields unchanged
success with an explicit warning. Parse configuration if present without using
it to start integrations.

`forgia_vault_authoring_context({kind:"architecture"|"fd"|"sdd"})` returns
`{documents:[{path,content,revision}],project_name:string|null,document_language:string|null}`.
Return the actual constitution/policy, existing top-level dev-guide Markdown and
principles/lang Markdown, plus relevant template documents. Architecture means
the six current canonical architecture files and the context template, not
pristine embedded copies after authoring. FD/SDD select their `_templates` files.
Required inputs denied/missing/unreadable fail; optional guide folders may be
absent. Reject symlinks and duplicate YAML metadata. Total response maximum is
2 MiB; never silently truncate rules. No arbitrary path argument or model call.

### Complete contract tools

| Tool | Authoring arguments |
| --- | --- |
| `forgia_vault_fd_create` | `title`, `body`; optional `id`, `author`, `priority`, `tags`, `upstream_issue` |
| `forgia_vault_fd_get` | `id` |
| `forgia_vault_fd_list` | optional `status` |
| `forgia_vault_fd_update` | `id`, `expected_revision`, at least one existing metadata update field or `body` |
| `forgia_vault_sdd_create` | `fd`, `title`, `body`; optional `id`, `tags` |
| `forgia_vault_sdd_get` | `fd`, `id` |
| `forgia_vault_sdd_list` | `fd`, optional `status` |
| `forgia_vault_sdd_update` | `fd`, `id`, `expected_revision`, at least one existing metadata update field or `body` |

Reject `status`, `reviewed`, `reviewer` on either authoring create tool. Also
reject legacy SDD-create `scope`, `constraints`, `acceptance_criteria` arguments
in authoring mode, even alongside `body`: Markdown is the single content
authority for this path. Ordinary-mode existing metadata calls retain their
documented shape; they still use policy-aware storage and safe resolution.
Create FD as planned/unreviewed, SDD as planned. Parent resolution must yield
exactly one reviewed FD in approved/in-progress status before SDD creation.
Review metadata updates record actual caller-supplied evidence, not an invented
human approval. The client must perform the project review before claiming it.

Get/create/update return existing top-level metadata plus
`{id,fd?,path,frontmatter,body,revision}`. Path is project-relative, frontmatter
is parsed YAML preserving nested/unknown data, body is exact Markdown after the
delimiter, revision is lowercase SHA-256 of the entire stored file. Return only
after readback. Nonempty UTF-8 body is at most 1 MiB; reject first significant
line `---` after optional BOM/whitespace, do not silently strip frontmatter.

Validate explicit kind-prefixed FD/SDD IDs with the existing bounded suffix.
Recommend explicit IDs for resumable clients. Existing automatic FD IDs are
time/hash-derived four hex characters, not deterministic title identities;
automatic SDD IDs remain sequential. Under one lock, scan actual candidates,
check occupancy/ambiguity, allocate and create-only publish. Occupied IDs conflict
without retries under invented IDs. Get/update/create and SDD-parent resolution
must reject duplicate declared IDs. Lists retain each actual path/revision and
mark duplicate entries `ambiguous_id:true`, including with status filters.
Never merge by ID, skip denied/corrupt candidates, or choose the first file.

Every authoring update requires the expected current revision, including
metadata-only changes. Body updates outside authoring also require it. Resolve,
compare, patch and atomically replace under the common lock. Preserve identity,
parent and unknown/nested metadata. Body-only changes preserve exact frontmatter
bytes; metadata-only changes preserve exact body bytes. Reject stale updates
without altering any byte. Authoring get/list/mutation of YAML SDDs returns
`unsupported_format`; any YAML candidate in a parent's directory also blocks
allocation/create rather than reusing its ID. No automatic format migration.

### Safe store and native validation

After a valid vault exists, use a fixed owner-only regular
`.forgia/.authoring.lock`, created exclusively if absent and never unlinked.
Reject symlinks/non-regular locks, acquire with bounded context-aware OS advisory
locking, and retain the same inode across invocations. No lock outside the vault.
It is internal bookkeeping, not a document to commit. Do not edit Git settings
or existing ignore files; SDD-002 documents an optional ignore entry.

Reload policy for every native operation and immediately before mutation. Check
the actual project-relative path, including slugged files, before open/parse/
aggregate; read rules apply to reads. Reject traversal/absolute request paths,
symlink components/targets and root escapes using root-relative operations.
Denied content/metadata must not enter results or errors. Create-only and
revisioned publication must not rely on Stat-then-WriteFile or lexical Join.
The lock protects cooperating writers, not hostile processes sharing the OS
identity or a transaction across all documents. Keep partial-success receipts.

Own `forgia_vault_validate` in this slice. Accept an FD selector or canonical
project-relative Markdown SDD path. Check policy/containment before reading the
document, parent and referenced paths. Reuse required frontmatter/section,
parent-existence and context-path checks; report limitations honestly. No
knowledge-provider call or fallback, no inferred semantic approval, no execution.

The internal interface handed to SDD-002 is scoped read of exact bytes/revision,
create-only publication and revision-guarded replacement through this common
root/policy/lock boundary. Keep interfaces small and document signatures in the
Work Log; do not make a parallel architecture writer with separate rules.

## Constraints

Use Go 1.25 baseline and existing Cobra, YAML/TOML parsers and dependencies.
Preserve the accepted protocol candidate and all seven FD regression categories.
Follow `.forgia/constitution.md` (spec first, fail closed, isolation, Work Log),
`dev-guide/lang/go.md` (checked/wrapped errors, contexts, gofmt, table tests),
`coding-conventions.md`, `clean-code.md` and `solid.md` (bounded responsibilities,
small consumed interfaces). No new global mutable state or init functions.
Do not replace immutable project rules to satisfy tests; synthetic policies and
canary data belong only in temporary test directories. No secrets or real login.

## Best Practices

- Error handling: typed expected failures, `%w` for filesystem/parser causes,
  sanitized user messages; never lose a failed write, cleanup or startup error.
- Storage: preserve raw complementary bytes and unknown YAML nodes, keep lock
  lifetime separate from document publication, verify actual returned hashes.
- Tests: exercise public registration/startup and actual disk outcomes; avoid
  tests that merely assert a helper called itself or mirror implementation.

## Test Requirements

| Level | Required behavior |
| --- | --- |
| Unit | Input types/limits, body/frontmatter boundary, revision hashing, raw-byte preservation, correct ID prefixes, duplicate candidate index, supported YAML handling |
| Filesystem integration | Init no-replace race, final 0700, existing-vault byte stability, policy reload, real slugged path, symlink rejection, fixed lock inode, two-process create/CAS conflicts |
| Command/stdio | All four flag combinations, absent/existing vault, ordinary policy failure before provider launch, native catalog/envelopes, full contract round trip, validation without provider, reconnect with native IDs |

Use real temporary directories; unreadable policy should be a directory/synthetic
I/O failure, not only chmod, which may pass as root. Capture stdout and stderr
separately. Bound every process and request; close stdin and reap children on
success/failure. Test native startup with a sentinel provider executable: missing,
unreadable, malformed/wrong-type policies must fail before it runs; valid empty
policy retains parser semantics. Both native modes must deny actual forbidden
get/list/metadata paths, not only authored writes.

Use the existing `tests` binary path for new `TestFD011...` tests; do not call
the existing `initVault` helper, which invokes side-effectful CLI init. Build
fixtures directly or use the new native init. No runner/container/installer
tests or remote access. No real Git operations are needed. Sentinels for Git,
tracker, provider, shell and agent commands must remain untouched in authoring.

Include two FD-006 documents with distinct filenames, duplicate SDDs, denied
candidates, YAML SDDs during allocation, conflicting init labels, missing
required context, oversized rules, leading frontmatter, and forbidden SDD-create
content arguments. Create/read an FD containing diagrams, Unicode and trailing
whitespace; record an explicitly simulated review in the fixture, create/read a
complete SDD including Work Log, reconnect, update with the current revision,
then prove the older revision fails without file changes. Simulated review is
test data only, never evidence of a real project approval.

Before implementation and again after changes, use the installed baseline
toolchain; record exact patch versions. Expected available versions are Go
1.25.14 and Go 1.27.4. Do not silently substitute the latter for baseline checks.

```text
GOTOOLCHAIN=go1.25.14 go test -timeout 120s ./internal/vault ./internal/mcp ./cmd/forgia/cmd
GOTOOLCHAIN=go1.25.14 go test -timeout 180s ./tests -run '^TestFD011'
GOTOOLCHAIN=go1.25.14 go vet ./...
GOTOOLCHAIN=go1.25.14 go build ./...
GOTOOLCHAIN=go1.27.4 go test -timeout 120s ./internal/mcp
```

No toolchain installation is part of this SDD. If unavailable, report it and
have the coordinator supply the toolchain. The coordinator runs the complete
test suite before final acceptance; do not hide unrelated baseline failures.

## Acceptance Criteria

- [ ] Public command follows paired-root flags and fail-closed startup in both modes.
- [ ] Native init is idempotent and private; concurrent publication cannot overwrite.
- [ ] Actual project context and complete FD/SDD bodies round-trip without loss.
- [ ] Duplicate identities, denied actual paths, unsafe formats and stale revisions fail.
- [ ] Native validation and second-client resume work without optional processes.
- [ ] Cross-process lock/ID/CAS tests prove actual filesystem outcomes.
- [ ] Baseline Go checks and Go 1.27 MCP regression pass with recorded evidence.
- [ ] Work Log complete; independent review resolved; coordinator accepts this slice
  before SDD-002 starts. Passing this slice is not FD Gate 2 or release approval.

## Context

- [ ] `.forgia/fd/FD-011-native-mcp-project-authoring.md`
- [ ] `AGENTS.md`, `CLAUDE.md`, `.forgia/constitution.md`
- [ ] `.forgia/guardrails/deny.toml` and the guides named in Constraints
- [ ] `cmd/forgia/cmd/mcp.go`, `cmd/forgia/cmd/init.go` (read-only reference)
- [ ] `embedded.go`, `modules/vault-template/`
- [ ] `internal/mcp/vault_provider.go`, `internal/mcp/vault_provider_write.go`
- [ ] `internal/vault/file_vault.go`, `internal/vault/vault.go`
- [ ] `tests/e2e_go_test.go`, `tests/integration_mcp_test.go`

## Constitution Check

- [x] Approved FD revision and AI review provenance recorded before generation.
- [ ] Execute in the assigned isolated worktree; preserve unrelated candidate work.
- [ ] No credential access, runtime delegation or protected-policy modification.
- [ ] Meaningful tests, independent review and mandatory Work Log completed.

## Work Log

### Agent

- Executor: Claude Code (Sonnet 5.5), coordinator-assigned; status/assignment fields untouched.
- Started: 2026-12-01.
- Completed: implementation and local verification complete; delivered for independent review (not accepted).
- Duration: not recorded.

### Decisions

- **Store boundary** (`internal/vault/store*.go`): `Store` binds one canonical root (`filepath.EvalSymlinks` once, filesystem root rejected) using `os.Root` plus a directory handle. Every path is project-relative, `fs.ValidPath`-checked, and every component is `Lstat`ed (symlinks rejected). The deny policy is reloaded on every read, list, mutation and again right before publication; read rules for reads, write+read rules for mutations (every mutation is read back). Typed `vault.Error` carries the seven client codes; causes go to stderr only.
- **Lock**: fixed `.forgia/.authoring.lock`, exclusive-create `0600`, `Lstat`/`SameFile` validated, `flock` polling with context and a 15 s bound, never unlinked. Create-only publication = temp file + hard link (atomic, fails with EEXIST); guarded replace = revision compare under lock + temp + `Root.Rename`; both verify readback hash.
- **Init** (`scaffold.go`): `Lstat`-confirmed absence only; scaffold staged in exclusive `0700` `.forgia-init-<random>` from `VaultTemplateFS()` (not `runInit`/`FileVault.Init`), constitution gets `project_name`/`document_language` frontmatter prepended to the unchanged embedded body, full validation of embedded files/policy/config before publication, then atomic no-replace rename on the project directory handle. Loser removes only its own stage and validates the winner. Final mode verified `0700`. Stale `.forgia-init-*` entries only produce warnings. Existing vault: byte-for-byte no-op; conflict on known label mismatch; legacy metadata absence = `created:false` + warning; incomplete/symlink/non-directory/bad policy fail without repair.
- **Dependency (coordinator-approved)**: `golang.org/x/sys` v0.13.0 -> **v0.23.0** (first release exporting Darwin `unix.RenameatxNp`; declares Go 1.18). Only this module changed (`go.mod`, `go.sum`); it is now a direct requirement. Darwin uses `unix.RenameatxNp(fd, stage, fd, ".forgia", RENAME_EXCL)`, Linux `unix.Renameat2(..., RENAME_NOREPLACE)`, other platforms fail without publishing (no replacing fallback). No unsafe pointers or syscall numbers in our code.
- **Documents** (`document.go`): body = exact bytes after the closing delimiter; revision = SHA-256 of whole file; frontmatter parsed to JSON-safe values (nested/unknown preserved, duplicate keys rejected). Updates edit the YAML mapping node in place (comments/unknown keys kept); body-only copies original head bytes, metadata-only copies original body bytes. Candidate scans fail closed on denied/corrupt/non-regular entries; duplicate declared IDs conflict on get/update/create/parent resolution and are listed individually with `ambiguous_id:true` (ambiguity computed before status filtering). FD threat-model files (`*-threat-model.md`) are not FD candidates. YAML SDDs: `unsupported_format` for authoring list/get/update/create (no ID reuse); ordinary mode reads them via the legacy `meta` wrapper and counts them for numbering, never mutates them.
- **Provider** (`internal/mcp/vault_provider*.go`): the legacy `VaultProvider` (direct `os` reads, mock-vault tests) was replaced in place by a store-backed provider with two modes. Authoring: 11 tools, strict arguments, forbidden create arguments rejected, review gate on parent (reviewed + approved/in-progress), no registry/enrichment. Ordinary: the 11 existing tool names and result shapes (plus `path`/`revision`/`frontmatter`/`body`), metadata-only updates without revision still allowed, body updates require `expected_revision`, optional KG enrichment retained. Both return MCP envelopes with `{error:{code,message}}` on failure (ordinary error text changed from plain text to that JSON). The old test files were removed because they asserted the unsafe mock path; copies are in the session scratchpad.
- **Startup** (`cmd/forgia/cmd/mcp.go`): paired flags enforced before any filesystem access; authoring bypasses providers/skills entirely; ordinary mode now loads and parses the actual policy via `Store.State` before config/`WireProviders`, failing with its cause. Serve functions take `io.Reader/Writer` for testing.
- **Fixtures**: `setupMinimalVault` now writes a comment-only `deny.toml` (valid empty policy; required for fail-closed startup). `extractToolResult` unwraps the standard MCP text envelope (two older vault tests were already failing against the accepted envelope).

### Output

- Files: new `internal/vault/{store,store_errors,store_lock_unix,store_lock_other,store_eintr_unix,store_rename_darwin,store_rename_linux,store_rename_other,document,scaffold}.go` + `store_test.go`; rewritten `internal/mcp/vault_provider.go`, new `vault_provider_docs.go`, `vault_provider_native.go`, rewritten `vault_provider_test.go`; removed `vault_provider_write.go`, `vault_provider_write_test.go`; `cmd/forgia/cmd/mcp.go`, new `mcp_test.go`; `tests/fd011_authoring_test.go`, edits to `tests/e2e_go_test.go`, `tests/integration_vault_mcp_test.go`; `go.mod`, `go.sum`. The 12 pre-existing protocol changes, FD-010, SDD-002 and unrelated files were not modified.
- Commands (Go 1.25.14, `GOTOOLCHAIN=local`, isolated caches, PATH limited to the Go toolchain + system bins): `go test ./internal/vault ./internal/mcp ./cmd/forgia/cmd` PASS; `go test ./tests -run '^TestFD011'` PASS; `go vet ./...` clean; `go build ./...` OK (also GOOS=linux/arm64 and darwin/amd64); full `go test ./...` PASS; `go test -race ./internal/vault ./internal/mcp` PASS. Go 1.27.4: `go test ./internal/mcp` PASS. Read-only smoke against this repository's real vault listed 11 FDs and flagged both FD-006 files `ambiguous_id:true` without writing.
- Evidence for SDD tests: real concurrent initializers (exactly one creator), existing empty/file/symlink/bad-policy vault untouched, cross-process create/CAS/ID-allocation races via re-exec'd helper processes, fixed lock inode, policy reload and slugged-path denial in both modes, sentinel provider NOT launched on missing/malformed/wrong-type policy (with a launched positive control for a valid empty policy), sentinel git/bd/sh/etc. untouched in the stdio round trip, stdout protocol-only, reconnect with native IDs and stale-revision failure.
- Not run / limitations: shell-script syntax checks are not applicable (no shell scripts changed). No real-client run (belongs to SDD-002/FD acceptance). Windows is not supported for init/lock (stubs fail explicitly). The lock protects cooperating writers only. `forgia_vault_validate` in ordinary mode keeps the optional KG path check; authoring never calls providers. `x/sys` remains the only dependency change.
- Independent review and coordinator acceptance: pending.

### Independent review round 1 — corrections (2026-12-01)

Five confirmed findings from `operations/forgia/fd011-independent-review.md`, all fixed inside SDD-001 scope (no Git operations, no new dependencies, accepted transport/FD-010/SDD-002 untouched):

1. **Nested YAML duplicates / alias cycles** (`internal/vault/document.go`): duplicate-key and non-scalar-key checks now walk every mapping at any depth (anchors visited once so cycles terminate); `nodeToValue` returns an error and enforces depth <= 64, a 100,000-node visit budget (alias expansion counts) and cyclic/dangling alias rejection. Benign anchors/aliases and nested unknown metadata still convert with their values. Errors surface as `invalid_input` from get/list/update/validate.
2. **FIFO blocks startup** (`store.go`): `readRaw` now `Lstat`s and rejects non-regular entries before any open; the open adds `O_NONBLOCK` and verifies the opened object is the same regular file (`SameFile`). `ReadDir` rejects non-directories before open; the lock open also uses `O_NONBLOCK`.
3. **Existing init parsed a denied config** (`scaffold.go`): `existingInit` applies the read policy to `.forgia/config.toml` before reading/parsing it (`policy_denied`).
4. **Replaced root pathname** (`store.go`): the store keeps the bound directory identity; `verifyRoot` (EvalSymlinks must equal the canonical path, `Lstat` must be a directory and `SameFile` with the bound handle) runs on every `State`/`Policy` call (so every read, list and mutation), and again after the lock is acquired, before the mutation scope runs, followed by a vault-state recheck. Failure is `conflict`.
5. **Lock mode** (`store.go`): an existing `.authoring.lock` with any group/other permission bit is rejected (`conflict`, mode in the message); it is never chmod-ed or rewritten. A new lock is still created exclusively with `0600`.

Regression tests (all in fresh temp directories; bounded by `within(...)`/process timeouts):

- `internal/vault/store_review_test.go` (unix): `TestYAMLNestedDuplicatesAndAliasLimits`, `TestFIFOIsRejectedBeforeOpen`, `TestExistingInitHonoursConfigReadPolicy` (with a readable-config control), `TestReplacedRootPathnameIsRejected` (rename, then symlink substitution), `TestRootReplacedWhileWaitingForLock`, `TestExistingLockMustBeOwnerOnly` (modes 0644/0640/0604/0666 rejected, bytes/mode unchanged, 0600 accepted).
- `internal/mcp/vault_provider_test.go`: `TestReviewRegressionsThroughNativeTools` (nested duplicate and alias-cycle FD through `fd_get`; 0644 lock through `fd_create` leaves mode untouched), plus `TestOrdinaryEnrichmentOpsLogsAndKnowledge` restoring coverage for KG enrichment, ops tasks, newest-first logs, knowledge stats and denied-ops omission that the reviewer noted was lost with the legacy tests.
- `tests/fd011_authoring_test.go`: `TestFD011FIFOPolicyFailsStartupWithoutBlocking` (real binary, FIFO `deny.toml`, 5 s bound, non-zero exit, empty stdout, no sentinel calls).

Verification of the revised candidate (Go 1.25.14, `GOTOOLCHAIN=local`, isolated caches, PATH limited to the Go toolchain and system bins): `go test ./internal/vault ./internal/mcp ./cmd/forgia/cmd` PASS; `go test ./tests -run '^TestFD011'` PASS; full `go test ./...` PASS; `go vet ./...` clean; `go build ./...` plus linux/amd64 build and windows `go vet ./internal/vault` OK; `go test -race ./internal/vault` PASS. Go 1.27.4: `go test ./internal/mcp` PASS. Independent rerun command set is the SDD Test Requirements list plus `go test -run 'TestYAMLNested|TestFIFO|TestExistingInit|TestReplacedRoot|TestRootReplaced|TestExistingLock' ./internal/vault`.

Known limits unchanged: the lock/identity checks are cooperating-writer protections (a hostile same-identity process can still race between a check and an operation); acceptance remains with the coordinator.

### Independent review round 2 — startup diagnostics (2026-12-01)

Finding: `mcp serve` startup failures exited 1 without any cause because the root command sets `SilenceErrors` and `main` discards the error. Fix, limited to the MCP serve command (`cmd/forgia/cmd/mcp.go`): `mcpServeCmd` now runs `runMCPServeReported`, which writes `forgia: <contextual error with cause>` exactly once to `cmd.ErrOrStderr()` and still returns the error (exit 1). Stdout is untouched (protocol frames only); the root command and every other command are unchanged. Paired-flag misuse is handled by the same wrapper and is therefore reported too.

Regression tests (`tests/fd011_authoring_test.go`, real binary, bounded to 5 s, stdin closed, fresh temp dirs, sentinel provider in config and sentinel executables on PATH): `TestFD011StartupDiagnostics` covers authoring and ordinary x missing / malformed / FIFO deny.toml, asserting empty stdout, exactly one `forgia:` line containing "policy" and the specific cause ("cannot be read", "is malformed", "not a regular file"), non-zero prompt exit and zero provider/sentinel launches; `TestFD011PairedFlagMisuseIsDiagnosable` covers `--authoring` alone, `--project-root` alone and an empty root (message asserted, no files written). Existing tests were not weakened (the earlier FIFO startup test remains).

Verification (Go 1.25.14, restricted PATH, isolated caches): `go test ./...` PASS, `go vet ./...` clean, `go build ./...` OK; Go 1.27.4 `go test ./internal/mcp` PASS. Rerun: `go test ./tests -run '^TestFD011'`.

### Retrospective

- What worked: one root/policy/lock boundary reused by both modes; real-process race tests exposed no flakiness; the sentinel positive control proves the startup-ordering test is meaningful.
- What did not: the first rename approach (hand-written syscalls) was superseded by the approved `x/sys` upgrade; an accidental `git rm --cached` was attempted once and denied, no Git state was changed.
- Follow-up for SDD-002: use `Store.ReadFile(ctx, rel, max)` (exact bytes + `Revision`), `Store.WithLock(ctx, func(*Tx) error)` with `Tx.Create(ctx, rel, data)` (create-only, EEXIST -> `conflict`) and `Tx.Replace(ctx, rel, expectedRevision, data)` (stale -> `conflict`, no change); `Store.State`, `Store.Policy`, `Store.Exists`, `Store.ReadDir` for scans; errors are `*vault.Error` with `vault.CodeOf`. `VaultProvider` registers tools in `authoringTools()`; add the four architecture/context tools there and in `dispatch`. Architecture state `template` comparison should use `VaultTemplateFS()` bytes; add the optional lock-ignore documentation. Legacy `architecture/system.yaml`/`contexts/` detection is untouched. Consider `go mod tidy` in CI (x/sys is now direct).

### Coordinator acceptance — 2026-12-01

Accepted after independent revision-3 review: all five initial findings and the
public startup-diagnostics finding are resolved. Independent public, adversarial,
protocol and native-command checks pass. The coordinator independently reran the
complete Go 1.25.14 suite and go vet successfully. The original consumed contract,
three candidate binaries, source hashes and review evidence are preserved.

This accepts SDD-001 only. Architecture writing, real selected-client handoff,
FD Gate 2 and release approval remain pending under SDD-002. Darwin publication
has runtime evidence; Linux support has cross-compilation evidence, not a Linux
runtime acceptance claim. No Git operation or publication follows from acceptance.
