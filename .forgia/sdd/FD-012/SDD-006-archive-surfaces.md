---
id: "SDD-006"
fd: "FD-012"
title: "Archive surfaces: forgia archive commands, MCP read tools, archived-ID refusals and counts, planning snapshot for packs"
status: done
revision: 2
fd_revision: 4
agent: ""
assigned_to: ""
created: "2026-12-05"
started: ""
completed: "2026-12-06"
tags: [go, archive, cli, mcp, planning-snapshot, e2e, crash-recovery]
---

# SDD-006: Archive surfaces

> Parent FD: [[FD-012]], revision 4, Gate 1 PASS WITH NOTES by an independent
> Claude Sonnet reviewer (AI). Reviewed FD content SHA-256:
> `037a804644127cb23c0e5cc78431dd9de42b6b6b3f3c21a56e6a5906dc64779d`.
> Depends on SDD-003, SDD-004, SDD-005A and SDD-005B being accepted and integrated (it
> uses the exported names of their current drafts: SDD-003 `archiveTools()`,
> `dispatchArchive`, `precondition_failed` envelope, `cmd_io.go`, CLI conventions;
> SDD-004 `records.Kit`, roles, e2e helpers; SDD-005A Interfaces 5 including `RuleOf`,
> `EffectiveLimits`, view functions, `ArchivedIssue`, `Counts`; SDD-005B Interfaces 1;
> a small rename is absorbed in this SDD's own files, never by editing theirs).
> SDD-007 (documentation and demonstration) consumes this SDD. Review notes assigned
> here: r4 O-7 (snapshot treatment of journal and catalog files, confirmed), r2 N-3
> (`tmp/`, `quarantine/`, modification time), the 005A decision 15 ownership transfer
> (archived-ID refusals, archived counts, coordinator-recorded) and the user's release
> instruction (below), surface part.

## Scope

Expose the archive libraries of SDD-005A and SDD-005B to users and agents, and prove
the user's release instruction with the real binary. The user instruction (mandate,
"Explicit release instruction", 2026-12-05) is an acceptance condition of this SDD:
**archive acceptance must demonstrate locating and reading an archived FD or SDD by
identity and revision and through release indexes, with references valid after archive
rotation and recovery after an interrupted archival transaction, from a new client
session.** E2E-A (Test Requirements) is that demonstration through the CLI and a new
MCP process; FD acceptance 1 (archive part), 9 (planning snapshots) and 10 (gates) are
covered here.

1. `forgia archive pack|verify|resolve|extract|recover|repack` and
   `forgia archive release create|show`, all with `--json`.
2. MCP read tools `archive_resolve`, `archive_get`, `release_get` (ordinary mode only,
   no lock, no write). Archive mutation stays CLI-only.
3. "After prune" reads (FD section 8): `fd_get`, `sdd_get`, `contract_get` and the other
   contract tools and commands return `precondition_failed` for an archived ID that is no
   longer active; `forgia status` and the MCP `status` tool show archived counts.
4. Planning snapshot treatment of `archive/packs`, `retired`, `quarantine` and `tmp`
   (FD "Planning snapshots").
5. A test-only crash hook for the CLI (build tag) and the end-to-end suite.

Out of scope: library behavior (005A, 005B), documentation, methods, site pages and the
scripted demonstration (SDD-007), a new gate rule for archive files, remote storage.

### Owned files (disjoint from every other SDD except the edits named)

- `cmd/forgia/cmd/archive.go`, `archive_release.go`, `archive_errors.go`,
  `archive_crashhook.go` (`//go:build fd012crash && unix`), `archive_nocrashhook.go`
  (`//go:build !(fd012crash && unix)`), `archived.go` (the shared refusal helper), tests
  `archive_test.go`, `archive_release_test.go`, `archive_errors_test.go`,
  `archived_test.go`, `status_archived_test.go`, `testdata/archive/**` (new).
- `internal/mcp/vault_provider_archive.go` (fills `archiveTools()` and `dispatchArchive`
  of the SDD-003 seam), `vault_archived.go` (new: the shared refusal helper), tests
  `vault_provider_archive_test.go`, `vault_archived_test.go`.
- `internal/planning/snapshot.go` (edit: the packs treatment only, after SDD-003's gate
  edits are in place), `snapshot_archive_test.go` (new; `gate_test.go` is SDD-003's and is
  not edited).
- **Edits of SDD-003-created files, limited to these call sites** (coordinator decision,
  005A decision 15, recorded in the FD review state; a diff stat of exactly these files
  and lines goes to the Work Log):
  - `internal/mcp/vault_provider_docs.go` and `vault_provider_native.go`: the `fd_get`,
    `sdd_get`, `fd_update`, `sdd_update` handlers (one not-found hook each) and the
    `status` handler (one added result key).
  - `internal/mcp/vault_provider_contract.go`: the handlers of `contract_get`,
    `lifecycle_get`, `contract_validate`, `contract_export`, `contract_update`,
    `lifecycle_set`, `contract_revalidate`, `contract_repair` (one not-found hook each).
  - `internal/mcp/vault_provider.go`: **one added field** `archive archiveState` (zero
    value usable; decision 8) and nothing else.
  - `cmd/forgia/cmd/status.go` (the archived-counts line), `contract.go` and `lifecycle.go`
    (one not-found hook per subcommand of the same eight operations).
- `tests/fd012_archive_test.go`, `tests/fd012_archive_setup_test.go`,
  `tests/fd012_archive_crash_test.go`, `tests/testdata/fd012-archive/**` (new, unique
  prefix; reuse the SDD-004 e2e helpers when exported by the test package, otherwise the
  scripted setup of `fd012_archive_setup_test.go`).
- This SDD's Work Log only.

Not edited: `vault_role.go`, `vault_provider_records.go`, `cmd/.../derived.go`,
`vault_derived.go`, any `internal/archive` file, any other test of SDD-003/004/005.

**Checkpoints** (ownership unchanged; each ends with a Work Log line "<X> green"):
**A** (CLI and MCP tools, error mapping, refusals, status counts; rows tagged A),
**B** (planning snapshot and the crash hook; rows B), **C** (e2e, rows C).

### Decisions for review (FD ambiguous or silent; fail-closed choice)

1. **Active wins.** The archived-ID refusal runs **only when the active lookup finds
   nothing**, and the archive side decides "archived" only through `Resolver.Item`: a
   found item means archived; an error whose `archive.RuleOf` is `item_not_found` means
   no such item (no refusal, the handler's own not-found stands); any other error is
   returned, fail closed; an item archived without `--prune` is still active and behaves as active
   (read and update; its next archive is a new revision). After `--prune` the ID is
   absent and every read and every mutation named above returns `precondition_failed`
   (rule `archived`) with the catalog identity and revision. Nothing is written.
2. **Mutations are refused too**, not only reads: `fd_update`, `sdd_update`,
   `contract_update`, `lifecycle_set`, `contract_revalidate`, `contract_repair` on an
   archived ID (history is immutable; the FD names only reads). Record tools
   (`attempt_*`, `sdd_finalize`) live in SDD-004 files and are not edited; they report the
   SDD as absent. Hand-off below.
3. **Pins are mandatory where content or bytes are produced.** `archive_get`, `extract`
   and `release create` require `identity@revision`; `resolve` accepts an identity with
   or without a revision (005A selection rule) and prints the revision it chose.
   `pack` accepts identities **without** a revision (`invalid_input` otherwise).
4. **No `archive list` command.** The FD command set is closed; `release show` and
   `resolve` locate items. `ListItems` is not exposed (its filter type is not frozen).
   Option for review: add `archive list`; a coordinator edit, not an executor judgment.
5. **`archive_get` returns bounded text.** `offset` and `length` select a window of the
   digest-verified bytes (default and maximum 786,432 bytes, so a base64 window stays under
   1 MiB). The whole member is read and verified first (members are at most 32 MiB);
   `encoding` is `utf-8` when the window is valid UTF-8 without NUL, else `base64`.
6. **Exit codes use SDD-003's mapping function** plus the archive table of Interfaces 3.
   An error carrying a rule (`archive.RuleOf`) is `precondition_failed` unless the table
   says otherwise (fail-closed default exit 1). `repack` with nothing to do and `pack` with
   nothing selected are success (`written: false`, exit 0).
7. **Test-only crash hook is a build-tagged file**, not an environment read in the
   shipped binary. `archive_crashhook.go` is `//go:build fd012crash && unix` and uses
   `syscall.Kill(os.Getpid(), syscall.SIGKILL)`; `archive_nocrashhook.go` is
   `//go:build !(fd012crash && unix)` and returns `nil` (every platform and both tag
   variants vet and build). A binary built without `-tags fd012crash` contains neither
   the hook nor its variable name (asserted by `strings` and `go tool nm` over the
   shipped `go build ./cmd/forgia` output with no tags and over the release ldflags
   build, not a test-local build only). The hook calls `SIGKILL` on the process itself at the nth call of a named step point, a true crash
   (no deferred cleanup, locks released by the kernel).
8. **Resolver lifetime and concurrency.** A long-lived `archive.Resolver` hashes each pack
   once (005A decision 13/14). The provider needs one field for it, which is why one line
   of `vault_provider.go` is granted. `Resolver` is not safe for concurrent use (005A
   addendum), so every provider call that touches it (`Item`, `Locate`, `ReadFile`,
   `Release`, `Reload`, `Warnings`) runs under the `archiveState` mutex for its whole
   duration; the MCP server may be concurrent, and a test runs 16 parallel calls under
   `-race`. `Locate` is not cached by the library or the provider; its per-call cost
   (bounded by the 005A item limits, at most 2,000 files) is accepted. If the coordinator refuses the field edit, the fallback is a
   Resolver per call (each call re-hashes the packs it touches); tests assert behavior in
   both cases except the hash-count row.
9. **`--role` sets are SDD-004's and are not edited.** By its suffix rule `executor` and
   `reviewer` gain `archive_get` and `release_get` but **not** `archive_resolve`; the
   coordinator sees all three. The e2e asserts the computed sets. A role-complete set is a
   coordinator decision (edit of `vault_role.go`), listed as a hand-off.
10. **Archive files are not a planning gate.** Packs and catalog changes by a planning
    harness appear as ordinary `vault_changes`; no new gate warning (archive mutation has
    no authoring tool). Option for review: gate `archive/**` (a rule change in SDD-003's
    table).
11. **SDD-004 count discrepancy.** SDD-004 says "six tools" but lists seven record tools
    (`attempt_open|report|review|decide|get|list`, `sdd_finalize`). Tests here assert the
    SDD-003 formula over the per-file lists, never a literal total; `len(archiveTools())`
    is asserted equal to 3.
12. **`--lock-wait`.** `pack`, `repack`, `recover`, `verify`, `release create` accept
    `--lock-wait DURATION` (default 15s, allowed 100ms..15s) applied as a context deadline
    (005A decision 16), so tests and scripts can bound the wait. A longer value is
    `invalid_input`.
13. **Path form on the CLI.** `extract --to` accepts a relative path and makes it absolute
    against the working directory before calling the library (which requires an absolute
    path); every other rule of 005A decision 19 is the library's.

### Coordinator-acknowledged refinements of the FD

Decisions 1, 2, 3, 5, 6, 7, 12 and 13 are reading choices or additions the coordinator
records in the FD review state; none weakens an FD rule (each is stricter or fills a
silence) and each is a test row. Decision 8 is a one-line grant in a SDD-003 file.

## Interfaces

### 1. Shared helpers

```go
// cmd/forgia/cmd/archive.go
func archiveKit(ctx context.Context, store *vault.Store, lockWait time.Duration) (archive.Kit, context.Context, context.CancelFunc, error)
// internal/mcp/vault_provider_archive.go
type archiveState struct{ /* sync.Mutex serializing every use of the Resolver, *archive.Resolver, lazily built archive.Kit */ }
func (p *VaultProvider) archiveResolver(ctx context.Context) (*archive.Resolver, archive.Kit, error)
// shared by both surfaces (exported only where cmd needs it; cmd already imports mcp)
func ArchiveErrorEnvelope(err error) (code string, details []contract.Issue, ok bool)
```

The `Kit` (`records.Kit` with `contract.Env` and schemas, `archive.NewSchemas(forgia.
SchemasFS())`, `Limits` zero, `Step` nil except the crash hook, `Trace` nil) is obtained
from the construction SDD-004 and SDD-005A already perform once per process in `derived()`
(read the then-current `derived.go` and `vault_derived.go`). If neither exposes the shared
`Kit`, stop (route: designer): the fix is one exported accessor in those two files,
never a second compilation of validators in this SDD (the MCP provider and each CLI
process construct them once).

### 2. CLI (`archive.go`, `archive_release.go`)

Conventions of SDD-003 section 6 apply: project `.`, `--json` prints exactly one
canonical-JSON line `{"ok":true,"result":...}` or `{"ok":false,"error":{"code","message",
"details"?}}` on stdout and nothing else; diagnostics on stderr; text errors print
`Error: <message>` plus one `  [rule] path: message (repair: ...)` line per detail;
`cmd_io.go` supplies the clock (`Now` of every request) and the exit-code type. `archive`
is a new Cobra group; `release` is a subgroup. Inputs read through `os.Open` with limits.

| Command | Arguments and flags | Library call | `--json` result |
|---|---|---|---|
| `forgia archive pack` | identities `fd:FD-x`, `sdd:FD-x/SDD-y`, `legacy-fd:FD-x` (no `@rev`); or `--all` (not both; neither is a usage error, exit 2); `--prune` (default off); `--lock-wait` | `archive.Pack` | `PackView` |
| `forgia archive verify` | `--deep`; `--lock-wait` | `archive.Verify` | `VerifyView` |
| `forgia archive resolve <ref>` | `ref` is `identity` or `identity@rev`; or `--release NAME` instead of `ref` | `Resolver.Item`+`Locate` | `ResolveView`; with `--release`: `{release, items_resolved, items[{identity, item_revision}], warnings[]}` built from the frozen `ReleaseResolved` (`Release`, `Items[]` of `Identity`, `ItemRevision`, `Files`) |
| `forgia archive extract` | `<identity@rev> --to DIR` or `--release NAME --to DIR` | `archive.Extract` | `{to, layout:"<item_revision>/<logical_path>", items, files, bytes}` from the frozen `ExtractResult` (`Dir`, `Items`, `Files`, `Bytes`) |
| `forgia archive recover` | `--lock-wait` | `archive.Recover` | `RecoverView` |
| `forgia archive repack` | pack names `pack-YYYYMMDD-xxxxxxxx`, or `--all`; `--lock-wait` | `archive.Repack` | `RepackView` |
| `forgia archive release create <name>` | `--summary TEXT` or `--summary-file FILE\|-` (one required); items as positional `identity@rev` or `--items-file FILE\|-` (JSON array of strings, at most 2,000, 256 KiB; at most one `-`); `--lock-wait` | `archive.CreateRelease` | `ReleaseView` |
| `forgia archive release show <name>` | none | `archive.GetRelease` | `ReleaseView` |

Behavior:

- **Locks.** `pack`, `repack`, `recover`, `verify` and `release create` take the archive
  lock inside the library and wait for it up to `--lock-wait`. When the wait ends the
  command fails with code `conflict` (exit 3), message `another archive command holds
  .forgia/archive/.archive.lock`, detail `{rule:"archive_locked", repair:"wait for it to
  finish, or run 'forgia archive recover' after a crash"}`. (Only an expired wait is `archive_locked`: a
  `conflict` without a rule coming from these calls is an interrupt of the command during
  the wait, reported as `conflict`, exit 3, message `interrupted while waiting for the
  archive lock`, no rule; if 005A returns its own rule ID, that rule is kept.) `resolve`, `extract`, `release show` take no lock and never wait.
  `pack`/`repack` refuse while a journal is unfinished: `precondition_failed`,
  rule `journal_unfinished`, repair `forgia archive recover`.
- **`pack`.** Whole-request refusal on any blocker: `precondition_failed` with one detail
  per blocker (sorted, at most 50 shown, `(+N more)` in the message) and nothing written.
  With `--all` the packable items are packed and the rest listed in `skipped[]`; the exit
  is 0. `--prune` removes active files only after the 005B verification; text mode prints
  one line per item `packed|catalogued|restored <identity>@<rev> sequence N -> <pack>`
  then `pruned` counts and every `prune_kept_*`, `prune_deferred`, `prune_residue` warning.
  `written: false` (nothing to do) is exit 0.
- **`resolve`.** Prints the selected `item_revision`, `terminal`, `sequence` and every file
  with pack and member. `item_unresolved` is exit 1 with one detail per missing path.
  An identity or revision with no catalog item (`Resolver.Item` error with rule
  `item_not_found`) is `invalid_input` (exit 2, message `no archived item for
  <identity>`), as v0.8 reports a missing document; an absent item is exit 2 everywhere
  (`resolve`, `extract`, `release create`, MCP), never exit 1.
- **`extract`.** `--to` required; relative paths are made absolute against the working
  directory (decision 13). `target_exists`, `target_symlink`, `target_parent_invalid`,
  `target_in_vault` are exit 1 with that rule; nothing is created on any failure. A
  read-policy denial of any logical path is exit 4 `policy_denied` before anything is
  created. Success prints `<files> files, <bytes> bytes -> <DIR>/<item_revision>/`.
- **`verify`.** Exit 1 when `verified` is false (any error issue; warnings alone exit 0),
  text prints one line per issue. An absent `archive/` is clean (exit 0, zero counts).
- **`recover`.** Exit 0 when every journal is `done`/`aborted` afterwards; exit 1 when a
  `journal_corrupt` journal remains or a sweep was skipped (`sweep_skipped`), text lists
  them; the report is printed in both cases. A second run is a no-op (empty `actions`).
- **`repack`.** `nothing_to_do` is success with `written: false`. `source_invalid` and
  `retire_unsafe` are exit 1 with those rules.
- **`release create`.** Each item must be `identity@rev` (`invalid_input` otherwise, repair
  `forgia archive resolve <identity>` to read the revision); the library enforces
  existence, resolvability, uniqueness, name, summary scan and size. Identical repeat is
  exit 0, `written: false`; a different payload for an existing name is `conflict` (exit 3).
  `release show` prints the summary and the item table and, in `--json`, `ReleaseView`.
- Every command runs `Store` mutations only through the libraries; this file does no file
  write except `extract` (inside the library) and `--out`-less stdout/stderr printing.

**Exit-code table (typed `ExitError`, reported once; same codes as SDD-003):**

| Exit | Condition |
|---|---|
| 0 | success, idempotent repeat, no-op, `verify` with warnings only |
| 1 | `precondition_failed`; any archive rule not listed below (fail-closed); `verify` not verified; `recover` incomplete; unresolved item; ZIP, pack, index, catalog or release corruption rules |
| 2 | usage error, bad flags, unparsable input, `invalid_input` (bad identity syntax, missing `@rev` where required, rule `item_not_found` (no catalog item for the identity or revision), `--lock-wait` out of range) |
| 3 | `conflict`: lock wait expired, `catalog_conflict`, `index_conflict`, `journal_conflict`, release name reused with different content |
| 4 | `policy_denied` (read-denied path), `invalid_policy`, `vault_not_initialized`, `unsupported_format`, `io_error`, unsupported platform for a mutation |

`archive_errors.go` holds the one function that maps an error (rule from `RuleOf`, else the
`vault` code) to code, exit and details; MCP and CLI use the same function and one table
test covers (rule, MCP code, CLI exit).

### 3. MCP tools (`vault_provider_archive.go`, ordinary mode only)

Names `forgia_vault_<tool>`; `args.only` allow-lists; schemas `additionalProperties:
false`; no `actor` (read tools); no lock is taken, no write is made (a tree digest test
proves it, allowing none of the exceptions of `Verify`). The authoring catalog has none
of the three names and `Call` in authoring is `ErrUnknownTool`. Errors use SDD-003's
envelope: a library error carrying a rule becomes `precondition_failed` with
`details[{rule, path, message, repair}]` (message never echoes file content); a path or
identity outside the item or the grammar, or an item absent from the catalog (rule
`item_not_found`), is `invalid_input`; a read-policy denial is
`policy_denied`; I/O errors are `io_error`.

| Tool | Allowed arguments (required in bold) |
|---|---|
| `archive_resolve` | exactly one of **`ref`** (string, `identity` or `identity@rev`, at most 400 bytes) and **`release`** (release name) |
| `archive_get` | **ref** (`identity@rev`, revision required), **path** (logical path relative to `.forgia/`, for example `fd/FD-3fa2/sdd/SDD-001/finalization.json`), offset (integer >= 0, default 0), length (integer 1..786432, default 786432) |
| `release_get` | **name** |

Results (JSON object; keys fixed here; all built from the 005A views):

- `archive_resolve` with `ref`: `ResolveView` `{identity, item_revision, kind, id, fd?,
  sequence, terminal, contract_revision?, archived_at, files[{logical_path, sha256, size,
  pack, member}], warnings[]}`. With `release`: `{release, items_resolved, items[{identity,
  item_revision}], warnings[]}` (a per-file list is not repeated for a release; at most
  2,000 items; any unresolvable item fails the whole call, naming it, as 005A
  `Resolver.Release`).
- `archive_get`: `{identity, item_revision, path, size, sha256, pack, member, offset,
  length, truncated, encoding, content, digest_verified}`. `sha256` and `size` are those of
  the **whole** file (catalog values); `digest_verified` is always `true` (a mismatch is an
  error, never a result); `truncated` is true when `offset + length < size`; `offset` at or
  beyond `size` returns `length: 0` and empty content. Order of checks: identity and path
  grammar (`archive.ParseIdentity`, `archive.ValidLogicalPath`), the path belongs to the
  item (`invalid_input`, message `path is not a member of the item`), then
  `Resolver.Item` and `Locate` (every call, under the `archiveState` mutex; `Locate` is not
  cached and its cost is accepted, decision 8), then `Resolver.ReadFile`, which re-checks the **current** read policy on `.forgia/<path>`
  before returning any byte (`policy_denied`, no bytes) and verifies size and SHA-256 against
  the catalog (`member_mismatch`, `item_unresolved`).
- `release_get`: `ReleaseView` `{release, summary, created_at, items[{identity,
  item_revision, terminal}], written:false, view_written:false}` for a read (the two
  booleans keep the shared shape); a corrupt release is `precondition_failed`
  `release_corrupt`.

Retrying after a pack was retired under a live server needs no restart: the library
reloads its index set once (005A decision 14); the provider holds one `Resolver` per
process (decision 8).

### 4. Archived-ID refusals and archived counts

`archived.go` (cmd) and `vault_archived.go` (mcp) each hold `archivedRefusal(ctx, store,
kind, fd, id)`: only when the handler's own lookup reported "absent", it asks the catalog
(`fd:<ID>` then `legacy-fd:<ID>` for an FD id, `sdd:<FD>/<ID>` for a paired SDD, and for a
legacy SDD under an archived legacy FD the `legacy-fd:<FD>` item) through `Resolver.Item`
(catalog only, no pack read; a found item decides, an error with rule `item_not_found`
means not archived) and returns a `*contract.PreconditionError` with one detail
from `archive.ArchivedIssue(identity, item.Summary())` (`Item.Summary()` of the 005A
addendum is the only Item to ItemSummary mapping): rule `archived`, path `identity@rev`,
repair naming `archive_get` (MCP) and `forgia archive extract` (CLI) with the revision.
A catalog read error for that identity (`catalog_corrupt`) is returned instead (fail
closed). It runs for the eight operations of the owned-files list; `fd_create`, `sdd_create`
and `contract_create` already answer `conflict` through SDD-003's allocator and are not
touched. Legacy output of a vault without archive files is byte-identical (the hook runs
only on the absent path and an absent `archive/` is a no-op).

`forgia status` and MCP `status`: after the existing output, only when `archive.Counts`
reports a non-zero identity count, CLI text prints one line `Archived: <FDs> FDs, <SDDs>
SDDs, <LegacyFDs> legacy FDs (<Revisions> item revisions)` (also after the "No Feature
Designs found." text); MCP `status` adds one key `archived` with `CountsView`. A `Counts`
error never fails `status`: text prints `Archived: unavailable (<rule>); run 'forgia
archive verify'`, MCP sets `archived: {"error": {"rule","message"}}`. A vault without
archive files prints and returns exactly what it did before (compatibility goldens).

### 5. Planning snapshot (`internal/planning/snapshot.go`)

After SDD-003's gate edits, `takeSnapshot` classifies every regular file by path.
**Metadata-only:** `.forgia/archive/packs/**` (ZIPs and `.index.json`), `.forgia/archive/
retired/**`, `quarantine/**` and `tmp/**`: the entry stores path, size and
`ModTime().UnixNano()`; the file is never opened or hashed and its size does **not** count
toward `maxSnapshotBytes` (the 20,000-file limit is unchanged and still counts these files).
**Content-hashed as today (O-7 confirmed):** `.forgia/archive/journal/**`, `catalog/**`,
`releases/**`, `.archive.lock` and every other file. Symlinks keep their target entry. The
diff compares size and mtime for metadata entries: `added`, `modified` (either differs) and
`deleted` changes are reported with `Revision` empty (omitted); content-hashed entries behave
exactly as before; no archive path is gated and no warning is added. Limitation (documented
by SDD-007): a same-size, same-mtime rewrite of a pack is not detected; packs are verified
by their indexes (`archive verify`), not by planning runs. Edit surface: one added entry
kind and the classification in `takeSnapshot`/`diffSnapshots`; legacy and paired gate
behavior and the existing `maxSnapshot*` variables are unchanged.

### 6. Crash hook (`archive_crashhook.go`, `archive_nocrashhook.go`)

`func archiveStepHook() archive.StepHook`: the `!(fd012crash && unix)` file returns `nil`; the
`fd012crash && unix` file reads `FORGIA_TEST_CRASH_AT=<point>[:n]` (n >= 1, default 1) and returns
a hook that counts calls of exactly that point and, at the nth, sends `SIGKILL` to its own
pid with `syscall.Kill`. Unknown point names never match (the process runs to completion). The hook is wired
only in `archiveKit`.

## Constraints

- Go 1.25 language level; Go 1.25.14 and 1.27.4. Imports: stdlib, `internal/archive`,
  `internal/contract`, `internal/records`, `internal/vault`, the existing `mcp` and `cmd`
  edges (no new package edges, no `go.mod` change). No `init()` beyond Cobra command
  registration as in the existing `cmd` files, no package-level mutable state in `mcp`
  (the Resolver lives in `archiveState` on the provider), no network, no process spawn.
- MCP archive tools and `resolve`/`extract`/`release show` read without any lock; only the
  library takes locks (archive lock, then vault lock; never reversed).
- Archive mutation is CLI-only; the MCP catalog gains exactly three read tools.
- No file outside the owned list changes except the SDD-003 call-site edits named; the
  diff of each such file is limited to those lines and is checked in the Work Log.
- Errors never echo file content or denied paths' content; `archive_get` returns no byte
  before the current read policy and the digest checks have passed.
- Legacy behavior frozen: no legacy tool, listing, status or validate output changes in a
  vault without archive files; the two 20-tool catalogs only grow by `archiveTools()`.

## Best Practices

- One fixture builder per package using the real libraries (`archive.Pack` over legacy and
  paired features), tree digests (path, mode, SHA-256) compared before and after every read
  and every refusal; goldens only with `-update`; table tests generated from the tables
  above (a rule ID or exit code without a case fails the suite).
- CLI and MCP result key sets are compared in tests for every shared shape.
- No sleeps: process barriers use files; the crash hook replaces timing.

## Test Requirements

All tests use temp directories and a temp `HOME`; none uses a network or a model.

| Level | Required behavior |
|---|---|
| Unit CLI (A) | Every command, text and `--json`, success and failure; stdin for `--summary-file -` and `--items-file -` (two `-` is a usage error); `pack` with identities, `--all`, neither (exit 2), both (exit 2), an `@rev` (exit 2), a blocker (whole refusal, 50-detail cap, tree unchanged), `--prune` warnings; `resolve` with and without `@rev`, unknown identity (exit 2), `--release`; `extract` relative `--to`, every target rule (`target_exists`, `target_symlink`, `target_parent_invalid`, `target_in_vault`), read-denied path (exit 4, nothing created); `verify` clean, warning-only (exit 0) and error (exit 1); `recover` complete and incomplete (corrupt journal, exit 1); `repack` no-op; release create idempotent and conflicting repeat, missing `@rev`, duplicate, empty. At least 40 cases and 30 goldens. |
| Unit (exit table) | One table over (rule or code, MCP code, CLI exit): every rule named in this SDD and in 005A/005B Interfaces appears; unknown rule defaults to exit 1; lock wait gives `conflict`, exit 3 with `archive_locked` (a second handle holds the archive lock; `--lock-wait 100ms`); `--lock-wait` below 100ms or above 15s is `invalid_input`. At least 30 cases. |
| Unit MCP (A) | Each of the three tools: success, unknown key, missing required, both/neither of `ref`/`release`, wrong type, bad identity, missing `@rev` for `archive_get`, path outside the item, path outside the grammar, policy changed after archive (`policy_denied`, no bytes), tampered member (`member_mismatch`/`item_unresolved`), absent catalog, retired pack under a live server (reload succeeds). `archive_get` windows: file of 2,000,000 bytes read in three windows concatenates to the original, `truncated` flags, `offset` past the end, binary window as `base64`, window ending inside a multi-byte rune. At least 40 cases. Authoring catalog lacks the three names and `Call` is `ErrUnknownTool`; ordinary catalog equals the SDD-003 formula over the per-file lists with `len(archiveTools()) == 3` (no literal total, decision 11); catalog test of SDD-003 passes unedited. |
| Unit MCP (read-only) | Tree digest unchanged after every call of the three tools (an absent `archive/` creates nothing); `Kit.Trace` records no `vault.begin` and no `archive.begin` for any of them; 100 `archive_get` calls on one item hash each pack once (hash events counted; fallback of decision 8 asserts one per call). |
| Unit (refusals) | For each of the eight operations on MCP and on CLI: an archived and pruned paired SDD, paired FD and legacy FD give `precondition_failed` rule `archived` with identity@revision and repair text naming `archive_get` or `forgia archive extract`, exit 1 on CLI, tree unchanged; an archived **unpruned** item behaves as active (decision 1); a corrupt catalog item for that ID gives `catalog_corrupt`; a vault without archive files yields byte-identical legacy output (reuse of the SDD-003 compatibility goldens, not edited); `fd_create` of an archived ID stays `conflict`. At least 36 cases. |
| Unit (status) | CLI line and MCP `archived` key: none (byte-identical to before), counts after packing 1 FD, 2 SDDs, 1 legacy FD with 2 revisions, only archived items and no active FD (line printed after the empty-dashboard text), a corrupt catalog item (status still succeeds, `unavailable`/`error`). |
| Planning snapshot (B) | `snapshot_archive_test.go`: files under `packs/`, `retired/`, `quarantine/`, `tmp/` are never opened (a fake `fs.FS` or `os.Root` counter), size and mtime recorded; a 300 MiB sparse file in `packs/` created with `Truncate` (test skipped if the file system lacks sparse files; real `maxSnapshotBytes` 256 MiB) leaves change detection **active** and a snapshot of it takes under 2 s and grows heap under 32 MiB (`runtime.ReadMemStats` after `runtime.GC()` before and after); an append (size change) and an explicit `os.Chtimes` to a fixed distinct time (never "now", independent of file system timestamp granularity) are reported as `modified` with empty `Revision`, same size and mtime is not (the documented limitation, asserted); the same bytes under `catalog/`, `journal/`, `releases/` and `.archive.lock` are hashed and a one-byte change is `modified` with a revision; 300 MiB under a hashed path exceeds the budget and sets `skipped` as today; a file in `tmp/<txn>/` that grows during a planning run is reported `modified` (expected noise, asserted); the 20,000-file limit still counts pack files; archive changes add no gate line or warning; legacy and paired gate tests of SDD-003 pass unchanged. At least 14 cases. |
| Crash hook (B) | Built with `-tags fd012crash`, the binary dies by `SIGKILL` at the named point and call index and leaves the journal state the SDD-005B step table gives (`pack.plan.after_journal` planned, `pack.built.after_journal` built, `pack.published.after_journal` published, `pack.committed.after_journal` committed, `pack.prune.after_file`, `repack.retire.after_index_move`); an unknown point or `n` beyond the count never kills; the shipped build (`go build ./cmd/forgia`, no tags) and the release ldflags build neither contain `FORGIA_TEST_CRASH_AT` nor react to the variable (asserted with `strings` and `go tool nm` over both binaries and by running one with the variable set); both tag variants vet on `GOOS=windows|linux|darwin`; coverage of `archive_crashhook.go` is measured with `-tags fd012crash -coverpkg` and merged with the default run (which covers the stub). |
| **E2E-A (C)** | `tests/fd012_archive_test.go`, built binary, `sentinelEnv`/`assertNoSentinelCalls` clean, CLI and MCP mixed, **the release instruction**. Setup (`fd012_archive_setup_test.go`): an approved paired FD with SDD-001 driven through a failed attempt `a-1` (designer escalation), `decide rejected`, contract update, ready again, delivered attempt `a-2` with review and acceptance, finalization; SDD-002 cancelled; FD `closed`; two closed legacy FDs `L1` (with a threat model) and `L2`; four more closed legacy FDs `X1`..`X4`. **(1) Archive with prune:** `archive pack sdd:.../SDD-001 sdd:.../SDD-002 fd:... legacy-fd:L1 --prune --json` exits 0; journal `done`; the paired folder and `L1` files are gone; `forgia status` prints the archived line; MCP `fd_get`, `sdd_get`, `contract_get` of the FD and `lifecycle_get` return `precondition_failed` `archived`; `forgia contract show` exits 1; `fd_create` of the ID is `conflict`. **(2) Two releases:** `archive resolve` gives the revisions; `release create r-1` (SDD-001, FD) and `r-2` (SDD-001, `L1`) cite the same SDD-001 revision; an identical repeat is `written:false`; the release files' SHA-256 are recorded. **(3) New MCP process #1** (fresh `forgia mcp serve`, never used the vault before): `archive_resolve` by `sdd:FD/SDD-001@rev`, `archive_get` of `finalization.json`, of the FD Markdown, of the legacy `L1` file and of the **superseded consumed snapshot** `attempts/a-1/contract/SDD-001.json`, each `sha256` equal to the resolve value and to the SHA-256 of the returned content; `release_get r-1` and `r-2`, `archive_resolve release=r-1`; `--role executor` set contains `archive_get` and `release_get` and not `archive_resolve` or any mutating tool. **(4) Rotation:** pack `L2` (second pack), `archive repack --all`; old packs and indexes sit in `retired/<txn>/`, `archive verify --deep` exits 0; the release files' SHA-256 are unchanged; **new MCP process #2** repeats every read of step 3 byte for byte through `identity@rev` and through both releases; `archive extract sdd:...@rev --to` a new directory and `--release r-1 --to` another produce trees whose files equal the `archive_get` bytes and the catalog digests. **(5) Interrupted transactions, killed with the crash binary** (`-tags fd012crash`, `FORGIA_TEST_CRASH_AT`): (a) `X1` `pack --prune` killed at `pack.published.after_journal` (journal `published`, pack without index): `resolve` of `X1` exits 2 (`item_not_found`: no catalog item yet), `pack` of another item exits 1 `journal_unfinished`, `verify` exits 1, `recover` exits 0 and rolls forward (journal `done`, active files of `X1` gone), `resolve` exits 0; (b) `X2` (at least 2 active files, so work remains after the first removal) `pack --prune` killed at `pack.prune.after_file:1`: `recover` completes the prune; (c) `X3` `pack` killed at `pack.plan.after_journal` (no prune): `recover` aborts it (journal `aborted`, sources intact, `resolve` exits 2 `item_not_found`), a repeated `pack` then resolves it; (d) `repack --all` killed at `repack.retire.after_index_move:1` (an index moved without its pack): `recover` finishes, the pack follows into `retired/`, `verify --deep` exits 0; a second `recover` is a no-op (`actions` empty, tree digest unchanged). After each recovery **a new MCP process** reads `X1`..`X3`, everything of steps 1-4 by `identity@rev` and through `r-1` and `r-2`, and the release files are still byte-identical. **(6) Interruption during the build:** with a legacy FD (X4) of at least six incompressible active files of about 30 MiB each (fixed-seed generator; each below `MaxMemberBytes` 32 MiB, total below `MaxTotalBytes`), the primary row kills `pack` with the `fd012crash` hook at `pack.build.after_pack:1` and asserts the journal is still `planned`, `recover` exits 0 and aborts it, every source is intact, a retried `pack` succeeds and `resolve` exits 0. The production-binary polling row (release build, no hook; skipped under `-short`) is a secondary smoke check: `pack` is killed with `SIGKILL` as soon as polling (5 ms) sees a journal in `journal/*.json` in state `planned` AND a non-empty file in `tmp/<txn>/`; the test requires death by `SIGKILL` and asserts the recovery outcome matching the journal state seen at the kill (`planned` is aborted with every source intact; `built`, `published` and `committed` are rolled forward to `done`), then (when aborted) a retried `pack` succeeds and `resolve` exits 0. **(7) Corruption through the CLI** on copies of the finished project: (7a) tampered pack bytes of unchanged size, no other pack holds the item (`verify --deep` exit 1 with `pack_mismatch`; `resolve` exit 1 `item_unresolved`; `extract` exit 1 and the target absent); (7b) the same tamper on a copy where a second, intact pack holds the same item (`resolve` exits 0 via that pack); (7c) truncated pack (shallow `verify` exit 1), deleted pack, one catalog item with a changed digest (`resolve` exit 1 `catalog_corrupt`), a tampered release (`release show` exit 1 `release_corrupt`; `archive_get` unaffected), an existing and a symlinked `--to` (exit 1, tree unchanged), `--to` inside `.forgia` (exit 1 `target_in_vault`); each leaves the tree unchanged except for the named tamper. **(8)** Authoring server: lacks the three tools, `Call` is unknown-tool, tree unchanged. The test records every command, exit code and `--json` key set to `tests/testdata/fd012-archive/` goldens (revisions and times normalized). Runtime of the non-skipped part under 120 s on CI. |
| Unit (scale) | Surface sizes with the real libraries: an item with 2,000 files resolved through the MCP tool is under 600,000 bytes of result; a 2,000-item release `release_get` result under 400,000 bytes; `archive_get` at its maximum window is under 1,100,000 bytes including base64. |
| Regression | `go vet ./...`, `gofmt -l` clean on owned files; `go test ./...` on Go 1.25.14; `go test ./internal/mcp/ ./internal/planning/ ./cmd/...` on Go 1.27.4; `go test -race ./internal/mcp/ ./internal/planning/`; statement coverage of every new file >= 85% and of edited legacy files not lower than before; `GOOS=windows|linux|darwin go vet ./...` (a build test confirms reads work and mutating commands return the unsupported-platform error, exit 4, off darwin/linux); both build-tag variants vet and test; `go.mod`/`go.sum` unchanged; `git diff --stat` of the SDD-003-created files limited to the named call sites. |

## Acceptance Criteria

- [ ] AC-1: the eight `forgia archive` commands exist with the stated flags, JSON shapes,
  exit-code table and lock behavior (`archive_locked`, `journal_unfinished`); `pack`
  refuses whole on blockers; `--prune` and `--to DIR` follow the stated rules.
- [ ] AC-2: `archive_resolve`, `archive_get` (windowed, digest-verified, policy re-checked)
  and `release_get` exist in the ordinary catalog only, read without locks or writes, with
  the stated schemas and results; archive mutation is CLI-only.
- [ ] AC-3: archived IDs are refused with `precondition_failed` (`archived`) by the eight
  operations on both surfaces and `status` shows archived counts, with legacy output
  byte-identical for vaults without archive files.
- [ ] AC-4: the planning snapshot treats packs, retired, quarantine and tmp by path, size and
  mtime, keeps hashing for journal, catalog and releases, keeps change detection active for
  300 MiB of packs and adds no gate (FD acceptance 9; O-7; N-3).
- [ ] AC-5: E2E-A passes: locate and read an archived FD and SDD by identity and revision and
  through two release indexes from new MCP processes, after repack and retire, and after
  interrupted pack, prune and repack recovered by `archive recover` (the user's release
  instruction; FD acceptance 1 archive part and 4 on the binary), with corruption cases
  refused with precise rules and nothing written outside targets (acceptance 5 on the CLI).
- [ ] AC-6: the crash hook exists only in the tagged build; the release binary contains no
  trace of it.
- [ ] AC-7: coverage and toolchain thresholds met; no file outside the owned list changed
  except the named call-site edits; `go.mod`/`go.sum` unchanged.

## Context

- [ ] `.forgia/fd/FD-012-contracts-results-archive.md` (section 8 "After prune", ZIP safety,
  "Planning snapshots", section 9, acceptance 1, 9, 10, review state refinements)
- [ ] `operations/forgia/contracts-results-archive-mandate.md`, "Explicit release instruction"
- [ ] `operations/forgia/contracts-results-archive/reviews/fd012-r4-gate1.md` (O-7) and
  `fd012-r2-gate1.md` (N-3)
- [ ] `.forgia/sdd/FD-012/SDD-003-contract-surfaces.md` (seam, envelope, CLI conventions,
  exit codes, planning gate rules, hand-offs), `SDD-004-attempt-records.md` (roles, e2e
  helpers), `SDD-005A-archive-read.md` (Interfaces 5, views, `RuleOf`, `EffectiveLimits`,
  hand-off), `SDD-005B-archive-transactions.md` (Pack, Repack, Recover, step table)
- [ ] `cmd/forgia/cmd/*.go`, `internal/mcp/vault_provider*.go`, `internal/planning/snapshot.go`,
  `tests/fd011_authoring_test.go` (`sentinelEnv`, client helpers)

## Escalation and out of scope

- A needed change in a SDD-001..005 file beyond the granted call sites, a missing or renamed
  export (`Kit` accessor, `ListFilter`), a view function lacking a
  key named here: stop and report (route: designer). `ExtractResult` (`Dir`, `Items`, `Files`, `Bytes`), `ReleaseResolved`, `Item.Summary()`
  and the `item_not_found` rule are frozen by the 005A addendum and are used as is.
- A rule here that contradicts a library rule, or a library error without a rule that this
  mapping cannot classify: stop (route: designer); never weaken a refusal.
- Legacy output would change in a vault without archive files: stop (route: designer).
- A human decision (deleting retired or quarantined packs, publishing releases): route
  human. Forgia never deletes them.
- Out of scope: pack, journal and recovery logic (005B), documentation (SDD-007), a gate
  rule for archive files (decision 10), `archive list` (decision 4).
- At most two correction cycles after independent review before escalation.

**Hand-off to SDD-007 (documentation).** CLI reference for the eight commands (flags, JSON
shapes, exit table, `--lock-wait`, `archive_locked`, `journal_unfinished` repair), MCP
reference for the three tools (schemas, windows, base64, policy re-check, read-only),
"after prune" behavior (`archived` rule, active wins, mutation refusals), `status` line,
role sets (archive_resolve coordinator-only under `--role`), release cookbook (pin
`identity@rev`, resolve after repack), the interruption and recovery guide with the E2E-A
commands as the exercised example, the planning snapshot limitation (same size and mtime)
and the first-read cost of hashing a pack once per process, the crash hook (test-only,
tagged build), the scripted demonstration that repeats E2E-A on the release binary.

**Hand-off to the coordinator.** (a) Record the SDD-003 call-site grants and the
`vault_provider.go` field (decision 8). (b) Decide whether `archive_resolve` joins the
executor and reviewer sets (edit of SDD-004's `vault_role.go`) and whether record tools
should report archived SDDs with the `archived` rule (SDD-004 files). (c) SDD-004's "six
tools" wording versus seven listed (decision 11).

## Constitution Check

- [x] Approved FD revision and review provenance recorded (FD-012 r4, Gate 1).
- [ ] Tests specified for every behavior (Test Requirements).
- [ ] Fail-closed: pins required for content, active wins, refusals before reads, unknown rules
  exit 1, policy re-check before any byte, no hook in the release binary (tick the unticked
  boxes on acceptance).
- [ ] No hardcoded secrets; no new dependency.

---

## Work Log

> Commit identifiers in this Work Log refer to the local development and audit
> history of FD-012. The public repository carries FD-012 as one release commit,
> so these identifiers are not published and have no public link.

### Agent

- Executor: Claude Sonnet 5.5 (AI), sole implementer, checkpoints A and B
- Started: 2026-12-06
- Completed:

### Decisions

- Coordinator, before handoff (review sdd006-r2, PASS): an unknown release name
  is rule `release_not_found` (invalid_input, exit 2); E2E step 6 names X4 as
  its legacy FD; to avoid a flake in the "still planned" assertion the kill
  uses the `fd012crash` hook at `pack.build.after_pack:1` (journal still `planned`, complete pack in `tmp/<txn>/`) as the primary
  method and the production-binary polling kill only as a secondary smoke
  check that tolerates a roll-forward outcome; E2E 5a's `journal_unfinished`
  exit 1 is listed explicitly in the exit table.

- Executor, checkpoint A (decisions and deviations; fail-closed where the text was silent):
  - Archived refusal for the eight contract and lifecycle operations is an
    **absent-pair guard** (`ArchivedGuard`: the pair is absent, its folder does not
    exist and no active legacy FD/SDD has the ID), run once after the reference is
    parsed, instead of a hook on each operation's own not-found error. The eight
    operations report absence in different shapes (`PairView` "not found",
    `lifecycle_missing`, `pair_missing`), so one criterion keeps them uniform. For
    `fd_get`, `sdd_get`, `fd_update`, `sdd_update` the hook is on the handler's own
    "FD/SDD ... not found" error (`vault.FindUnique`, message suffix ` not found`,
    asserted by a test). `sdd_update` on a paired FD has one more hook (the SDD
    folder is absent and the catalog holds it), because the paired refusal comes
    first there. An archived-but-unpruned item and an unknown ID keep their
    previous answer. The `legacy-fd:<FD>` item decides for a legacy SDD only when
    the legacy FD file itself is gone.
  - The lock wait of `--lock-wait` bounds only the wait: a timer cancels the
    command context unless the archive lock was taken first (the library's
    `archive.begin` trace event stops it), so a long pack is never cut by the
    15 s default. An expired wait is `conflict`/`archive_locked`.
  - Error mapping: `mcp.ArchiveErrorEnvelope` (rule to code table) and
    `mcp.ArchiveError` (wraps a rule-carrying library error as a
    `records.IssueError`, so `ErrorBody` and the CLI `classify` keep working
    unchanged); `archive_errors.go` adds the lock-wait rule. Rules not in the table
    are `precondition_failed` (exit 1). `path_invalid` and `path_not_in_item` are
    `invalid_input`; `secret_detected` is `policy_denied`. A `catalog_corrupt` error
    (aggregate with schema findings) gets a leading detail with its own rule.
    `item_not_found` messages read `no archived item for <ref>` on both surfaces.
  - `archive_get` checks that the path belongs to the item against the catalog
    item before locating it (message `path is not a member of the item`). The
    provider reloads the Resolver once when an item is unresolved (archived after
    the index set was loaded) or a located pack no longer exists (retired).
    Resolver warnings accumulate over the process (`Reload` clears them).
  - `archiveState` also holds the lazily built Kit and a `trace` seam for tests;
    refusals and counts use a catalog-only Resolver of their own, so they never
    wait for the mutex. `status` adds `archived` (MCP) and `Archived: ...` (CLI,
    printed after the dashboard and after the empty-dashboard text; the store is
    opened only when `.forgia/archive` exists).
  - CLI: `pack --prune` text prints one line per item, `pruned N item(s)` and
    warnings; `verify` and `recover` print the report and then fail with exit 1
    (`{"ok":false,"result":...}` on stdout, as `contract validate`).
    `archive release create` reads `--summary-file`/`--items-file` through
    `readLimited` (64 KiB summary, 256 KiB items). Extra test files beyond the
    owned list: `archive_nocrashhook_test.go`, `archive_crashhook_test.go` (the
    hook's counterparts).
  - Test fixtures: `newArchWorld` (mcp) and `newArchProject` (cmd) build a real
    finished paired FD (attempt, review, decision, finalization, cancelled SDD, closed
    FD) and legacy FDs with the real libraries; pack bytes are never compared, only
    recorded digests. CLI goldens (`testdata/archive/`, 69 files, normalized: digests,
    pack and transaction names, times, sizes, project path) are deterministic over
    three runs.
  - `TestArchiveReleaseOf2000Items` (2,000 legacy FDs) takes about 55 s; it is
    skipped under `-short`.
- **Diff stat of the SDD-003-created files (call sites only)**:
  `cmd/forgia/cmd/contract.go` 26 (+20 -6: six `_ *surface` renames to `s` and the
  guard calls), `lifecycle.go` +6, `status.go` +37 -1 (`printArchivedLine` and one
  call), `internal/mcp/vault_provider.go` +2 (the `archive archiveState` field and a
  blank line), `vault_provider_contract.go` +24 (eight guard calls),
  `vault_provider_docs.go` +7 -5 (four hooks, the paired `sdd_update` hook),
  `vault_provider_native.go` +3 (the `archived` key). `go.mod` and `go.sum` unchanged.
- **BLOCKER for the A gate (needs a coordinator grant, not edited)**: three
  tests of other SDDs fail only because the catalogs grew: `tests/fd012_compat_test.go`
  (`cliExpectation` must drop the `archive` line of `help-root`, and the "extra
  tools" prefix list must accept `forgia_vault_archive_` and `forgia_vault_release_get`),
  `tests/integration_vault_mcp_test.go` (`ordinaryVaultToolNames` gains
  `forgia_vault_archive_resolve`, `forgia_vault_archive_get`, `forgia_vault_release_get`;
  this also fixes `TestIntegration_ServerE2E_ToolsList`, which counts from that list).
  Every other package and test is green. A is therefore not claimed green.

- Executor, checkpoint B (decisions and deviations):
  - Snapshot: `isMetadataOnly` (prefixes `.forgia/archive/packs/`, `retired/`,
    `quarantine/`, `tmp/`) classifies a regular file before it is opened; its entry
    stores size and `ModTime().UnixNano()`, is not counted toward
    `maxSnapshotBytes` but counts toward the 20,000-file limit; `diffSnapshots`
    compares the kind, size and mtime of such entries and reports `modified` with an
    empty revision. Journal, catalog, releases and `.archive.lock` are hashed as
    before; no gate rule or warning is added. "Never opened" is asserted with
    mode-0 files (the walk would fail on a read), not with a fake `fs.FS`, so the
    snapshot code gained no test seam.
  - Crash hook: `archive_crashhook.go` (`fd012crash && unix`, `syscall.Kill` of the
    own pid at the nth call of the exact point) and the nil stub. Process-level rows
    are in `tests/fd012_archive_crash_test.go` (a tagged binary dies by SIGKILL at
    each of the six points of the 005B table and leaves the journal state the table
    gives; `recover` of the shipped binary then finishes it; an unknown point, `:0`,
    `:x`, a count beyond the calls and a different case never kill; the plain and the
    release-ldflags builds contain neither `FORGIA_TEST_CRASH_AT` nor an
    `archiveStepHook` closure, checked with `strings` and `go tool nm` against a
    positive control, and ignore the variable when it is set). The tagged build is a
    separate build into a fresh temp directory.
  - `GOOS=windows go vet -tags fd012crash ./tests/...` fails on the existing
    `tests/fd010_e2e_test.go` (`syscall.Kill`); the required vet gates list
    `./cmd/... ./internal/mcp/... ./internal/planning/...` only and pass for both tag
    variants on linux, windows and darwin.
  - `-tags fd012crash` coverage of `archive_crashhook.go` is 94.1% (the child
    process that is killed records none); the default run covers the stub.

### Output

Commits: checkpoint A and checkpoint B (this log). Gates on the tree of B (Go
1.25.14 unless noted; logs under the session scratch directory, not committed):

| Gate | Exit | Time |
|---|---|---|
| `gofmt -l` on the changed Go files | 0 | 0 s |
| `go vet ./...` | 0 | 1 s |
| `GOOS=linux, windows, darwin go vet ./cmd/... ./internal/mcp/... ./internal/planning/...` (each; and with `-tags fd012crash`) | 0 (all six) | 1 s each |
| `bash scripts/check-removed-commands.sh` | 0 | 0 s |
| `go test -count=1 -timeout 30m ./...` | **1** | 466 s |
| Go 1.27.4 `go test -count=1 ./cmd/... ./internal/mcp/... ./internal/planning/... ./tests/...` | **1** | 105 s |
| `go test -race -count=1 ./cmd/... ./internal/mcp/... ./internal/planning/...` | 0 | 341 s |
| `go test -tags fd012crash ./cmd/forgia/cmd -run 'TestArchiveCrashHook|TestArchive'` | 0 | 15 s |

The two failing gates fail only in `./tests` (four tests of other SDDs, see the A
blocker): every other package is `ok` on both toolchains (`internal/archive` 465 s).
With the three one-line edits of the blocker applied in a scratch copy, `go test
./tests` passes, so no other defect hides behind them. Neither A nor B is claimed
green until that grant is made. The decision-7 check (strings and `go tool nm` of the
plain and the release-ldflags binaries) is part of `go test ./tests` and passes.

Coverage (statements, default run): `archive.go` 86.1, `archive_release.go` 98.5,
`archive_errors.go` 100, `archived.go` 100 after the broken-schema test,
`vault_provider_archive.go` 93.3, `vault_archived.go` 88.9, `snapshot.go` 92.9,
`archive_crashhook.go` 94.1 (tagged run). Edited legacy files: `contract.go` 90.4,
`lifecycle.go` 94.1, `vault_provider_contract.go` 91.6, `vault_provider_docs.go` 85.4,
`vault_provider_native.go` 82.4, `status.go` 65.1 (not compared with the previous
value, which was not measured).

Row status: Unit CLI (A) done (about 85 recorded steps, 69 goldens, plus the
refusal, exit-table and release-limit tables); Unit exit table done (39 rule rows,
12 rule-less rows, 8 lock-wait bounds); Unit MCP (A) done (31 error rows, windows,
policy, tamper, retire, live-server rows); Unit MCP read-only done; Unit refusals
done (38 MCP and 30 CLI cases plus unpruned, unknown, corrupt, create-conflict);
Unit status done; Unit scale done (2,000-file resolve, 2,000-item release,
maximum window); Planning snapshot (B) done (24 cases); Crash hook (B) done.
E2E-A (C): implemented in `tests/fd012_archive_test.go` and `tests/fd012_archive_setup_test.go`
(both `//go:build unix`, because they reuse the unix-only crash helpers; they add no
windows vet error), goldens in `tests/testdata/fd012-archive/` (9 files; commands, exit
codes and `--json` key sets, digests, packs, transactions and paths normalized;
`-update-archive` rewrites them).

**E2E-A (C) paragraph.** Row status (Go 1.25.14, built binary, sentinels clean after
every step): (1) archive with prune, `status` archived line, MCP `precondition_failed`
`archived` for `fd_get`, `sdd_get`, `contract_get`, `lifecycle_get`, CLI `contract show`
exit 1, `fd_create` `conflict`: pass. (2) two releases citing one SDD-001 revision,
identical repeat `written:false`, release file SHA-256 recorded: pass. (3) new MCP
process #1: `archive_resolve`, `archive_get` of every file of the four items (including
`finalization.json`, the FD Markdown, the `L1` file and the superseded consumed snapshot
`attempts/a-1/contract/SDD-001.json`) with `sha256` equal to the resolve value and to
the SHA-256 of the returned bytes, `release_get` and `archive_resolve release=` for r-1
and r-2, `--role executor` set: pass. (4) second pack, `repack --all`, `retired/<txn>/`
holds packs with their indexes, `verify --deep` exit 0, release files byte-identical,
new MCP process #2 repeats every read, `extract` by identity and by release equal to
the `archive_get` bytes and the catalog digests: pass. (5a)-(5d) with the crash binary
at `pack.published.after_journal`, `pack.prune.after_file:1`, `pack.plan.after_journal`,
`repack.retire.after_index_move:1`, recover, a new MCP process after each, second
recover a no-op with an unchanged tree digest: pass. (6) primary row with the crash
binary at `pack.build.after_pack:1` (journal `planned`, pack in `tmp/<txn>/`, recover
aborts, retry resolves; runs under `-short`) and secondary production-binary row (six
30 MiB ChaCha8 files, polling every 5 ms, `SIGKILL`; skipped under `-short`): pass. The
hook row asserts `planned`; the production row is the secondary smoke check of the
coordinator pre-handoff decision recorded under Decisions above (see the correction round
below for what it asserts). (7a)-(7c) pass on copies of the
finished project. (8) authoring server: pass.

Decisions and deviations (fail-closed readings): (a) "byte for byte" compares the
canonical JSON of every read **without the `pack` key**: `repack` moves items between
packs by design, so the pack name is the one field that must differ (a test asserts it
changed); every other key, content, digest and size must be identical. (b) New MCP
processes run with `--role coordinator`: a role-less ordinary server wires the knowledge
provider of the vault config and starts the sentinel `codebase-memory-mcp`; the
coordinator role has all three archive tools. (c) `forgia status` runs with an empty
PATH for the same reason (it probes the tracker); it is still recorded. (d) Legacy FD
IDs are `FD-L001`, `FD-L002`, `FD-X001`..`FD-X004` (`L1` is not a valid ID); extra active
files of X2 are a second SDD file and a binary file (extra `fd/FD-X002-*.md` files must
have frontmatter). (e) 7b builds the second intact pack by copying the pack and its index
under another name; (f) a truncated release is the `release_corrupt` tamper (an appended
whitespace is valid JSON and is accepted). (g) Per the coordinator pre-handoff
decision (Work Log, Decisions) the deterministic primary row of step 6 uses the hook, the
polling kill is a secondary smoke check that tolerates a roll-forward. Copies of the project keep file modes (the archive
lock file must stay owner-only; `copyTree` of the compat tests does not).

Commands (logs in the session scratch directory, not committed): `go build ./...` exit 0
1 s; `go vet ./...` exit 0 0 s; `GOOS=linux go vet ./...` with and without `-tags
fd012crash` exit 0 (2 s, 1 s); `go test -count=1 ./tests -run FD012Archive` exit 0 21 s
(full, includes the production kill row); the same with `-short` exit 0 11 s, which is
the measured runtime of the non-skipped part (about 10 s, limit 120 s); `go test -race
-count=1 -short ./tests -run FD012Archive` exit 0 13 s; `go test -count=1 -timeout 30m
./cmd/... ./internal/mcp/... ./internal/planning/... ./tests/...` exit 0 166 s; Go
1.27.4 `go test -count=1 -timeout 30m ./tests/... ./cmd/...` exit 0 68 s; `gofmt -l`
of the two files empty (exit 0); `bash scripts/check-removed-commands.sh` exit 0.
Sensitivity: four scratch-copy mutants (`recover` aborting a `published` journal;
`repack` rewriting the release files; `archive_resolve` release count off by one;
`prune` a no-op) each make `go test ./tests -run FD012Archive -short` exit 1.
No production bug found; no file outside the owned list changed.

Not verified: behavior on a non-darwin/linux host (only `go vet` for windows); a
file system without sparse files (the 300 MiB rows skip there); `go test ./tests`
on Go 1.27.4 with the grant applied (only 1.25.14 was run in the scratch copy).


GRANTED (coordinator): the catalogs grew by design, so two expectations owned by
earlier SDDs are updated by the coordinator as sole writer, by exact name only:
`tests/fd012_compat_test.go` (the `help-root` expectation drops the new `archive`
command line; the extra-tools check accepts exactly `forgia_vault_archive_resolve`,
`forgia_vault_archive_get` and `forgia_vault_release_get`) and
`tests/integration_vault_mcp_test.go` (the three names join
`ordinaryVaultToolNames`). No other line of those files changes.

**Correction round after review r1.** Fixes: (1) `TestArchiveLockWaitBoundsOnlyTheWait`
runs a 500 ms transaction under `--lock-wait 100ms`; a scratch-copy mutant whose
`archive.begin` hook does nothing fails it (exit 1), while a mutant that only drops
`timer.Stop()` still passes (exit 0) because the once-guard below already prevents
the cut. (2a) A `lockWaitGuard` decides under one mutex whether the timer fired
before the lock was taken; a later fire does nothing and a later `archive.begin`
cannot undo an expiry (`TestLockWaitGuardDecidesOnce`). (2b) `verify` arms no timer
where the platform has no archive lock (`lockWaitArmed`,
`TestArchiveVerifyUnlockedArmsNoTimer`). (2c) `archive_locked` is reported only when
the wait timer expired; an interrupt of the parent context during the wait keeps the
vault classification `conflict`, exit 3, without the `archive_locked` rule (the error
table has no interrupted class), `TestArchiveInterruptDuringWaitIsNotArchiveLocked`.
(5) The MCP bad-release-name rows assert rule `release_name` with
`precondition_failed`. (7) `item_not_found` of `archive resolve` and of the
`archive_resolve` tool carries a non-circular repair (`mcp.ResolveFailure`); three
CLI goldens changed (resolve-unknown-json, resolve-unknown-revision,
resolve-before-recover). (8) `locateFresh` stats each distinct pack once. (9) the
crash-hook tests build with the `go` of `runtime.GOROOT()` and use `t.TempDir()`
(one build per test, no process-wide cache). Notes 3, 4, 6, 10, 11 unchanged. Gates,
all on the worktree after the changes (Go 1.25.14 unless noted): `go build ./...`
exit 0; `go vet` of cmd, internal/mcp, internal/planning, tests exit 0 (GOOS=linux,
with and without `-tags fd012crash`, exit 0); GOOS=windows vet of tests exits 1 on
`syscall.Kill` in `tests/fd010_e2e_test.go` (not touched by this round), and
GOOS=windows vet of cmd, internal/mcp, internal/planning exits 0 with and without
`-tags fd012crash`; `go test -count=1 -timeout 30m` of those packages exit 0; `go
test -tags fd012crash ./cmd/forgia/cmd -run 'TestArchiveCrashHook|TestArchive'` exit 0;
`go test -race -count=1 ./cmd/forgia/cmd -run Archive` exit 0; Go 1.27 `go test
-count=1 -timeout 30m ./cmd/... ./internal/mcp/... ./tests/...` exit 0; `gofmt -l` on
the changed files empty (exit 0); `scripts/check-removed-commands.sh` exit 0.

**Correction round after reviews r2 (A+B) and C r1.** Coordinator-authorized
amendment (item 3): the Interfaces 2 Behavior sentence that called a rule-less
`conflict` the lock wait is amended: only an expired wait is `archive_locked`; an
interrupt during the wait is `conflict`, exit 3, no rule, message `interrupted while
waiting for the archive lock` (the library message said "locked by another process",
which is misleading for an interrupt). Reason: review r2 F5 and the classification
implemented in the first correction round. No golden contained the old message.
Items: (r2 F1) `TestArchiveCLIInterruptWhileLockedIsNotArchiveLocked` drives the real
command path (`pack --all` and `recover`, through the cobra tree, `ExecuteContext`
with a parent context cancelled while a second handle holds the archive lock) and
asserts `conflict`, exit 3, no details, the new message, and that an expiry on the
same path is `archive_locked`; production change limited to `archiveFail` (the
interrupt message). (r2 F2) `goTool(t)` uses `runtime.GOROOT()/bin/go` when it
exists, else `go` on `PATH`, else the test fails with a message; `go test -trimpath
./tests -run FD012Crash` passes. (C F1, adjusted by the coordinator per the recorded
step-6 decision) the production-binary row stays a secondary smoke check that
tolerates a roll-forward but no longer passes vacuously: the kill must have happened
(`killed`) and the process must have died by `SIGKILL` (wait status); the journal
state found after the kill decides the recovery outcome (`planned` is aborted with
every source intact, then a retried `pack`; `built`, `published` and `committed` are
rolled forward to `done`; anything else fails), then `resolve` exits 0. The hook row
keeps asserting `planned`. (C F2) the decision is now cited where it lives
(Decisions) and the unbacked "killed while planned" statement was dropped. (C F3)
every new-process MCP read (steps 3, 4 and after each recovery in 5) is bracketed by a
digest of the whole project tree, including `.forgia/archive`, before and after; the
executor-role process performs an `archive_get` and a `release_get`. (C F4)
`counts.retired` of `verify --deep` is asserted equal to the entries of `retired/`
after `repack --all` and after the recovered repack. (C F5) the second `recover` must
report no journals and no orphans (and, if journals were listed, no actions and no
transition), leave the journal states unchanged and the tree digest unchanged. (C F6)
7c asserts the exact distinct rule set of the truncated pack (`item_unresolved`,
`pack_mismatch`, `release_item_unresolved`) and of the deleted pack (`index_without_pack`,
`item_unresolved`, `release_item_unresolved`; `resolve`: `item_unresolved`); 7b asserts
that the resolve files and an `archive_get` through a new process came from the intact
twin pack. (C F7) the duplicate X3 read of 5d was removed. Goldens: step3, step5
(duplicate lines gone) and step7 changed by exactly those lines.
Mutants (scratch copies of the committed tree, one new directory each, Go 1.25.14):
N3 (`locks && (expired() || true)`) fails the new CLI test (exit 1); M7 (`archive_get`
writes a file under `.forgia/archive`) fails step 3 on the tree bracket (exit 1); M6
(verify reports `retired` 0) fails at the retired count (exit 1); M5b (the production
row killed with the journal already `built`) passes (exit 0) because recovery rolls
forward to `done`, the outcome the assertion expects for `built`; a no-kill variant and
a late-kill variant (kill after the pack ended) both fail on the `SIGKILL` check
(exit 1). Gates (Go 1.25.14 unless noted, all exit 0): `go build ./...`; `go vet
./...`; `GOOS=linux go vet ./...` with and without `-tags fd012crash`; `go test
-count=1 ./tests -run 'FD012Archive|FD012Crash'` (full, and `-short`); `go test
-trimpath -count=1 ./tests -run FD012Crash`; `go test -count=1 -timeout 30m ./cmd/...
./internal/mcp/... ./internal/planning/... ./tests/...`; Go 1.27 `go test -count=1
-timeout 30m ./cmd/... ./tests/...`; `go test -race -count=1 ./cmd/forgia/cmd -run
Archive`; `go test -tags fd012crash -count=1 ./cmd/forgia/cmd -run
'TestArchiveCrashHook|TestArchive'`; `gofmt -l` on the changed files empty;
`scripts/check-removed-commands.sh`. Not verified: a non-darwin/linux host.

- Coordinator-authorized amendment (review sdd006-fix-r3 F1): Test Requirements
  row "E2E-A (C)" item (6) reworded to match the recorded pre-handoff decision above:
  the hook row at `pack.build.after_pack:1` is the primary step-6 row (journal still
  `planned`, recover aborts, sources intact, retried pack and resolve succeed); the
  production-binary polling SIGKILL row is a secondary smoke check.
- Crash hook fix (review sdd006-fix-r3 F2): one run of `go test -trimpath ./tests
  -run FD012Crash` failed at `pack.prune.after_file:1` ("0 active files, want 1").
  Diagnosis (coordinator, not reproduced by an instrumented run): the hook returned
  after `syscall.Kill(self, SIGKILL)`, so the step could continue until the kernel
  terminated the process. The hook now blocks the calling goroutine forever after
  sending the signal. Evidence (Go 1.25.14, scratch copies, `go test -count=20 ./tests
  -run TestFD012CrashHookKillsAtTheNamedPoint` with two concurrent `go test
  ./internal/mcp/...` processes): before the fix, plain build 1 failing run of 20 (the
  same `pack.prune.after_file:1` "0 active files, want 1"), `-trimpath` 0 of 20 (the
  window is not deterministic); after the fix 0 of 20 in both modes. One sample per
  mode; this shows the window exists, not that it is closed. Gates after the fix, all
  exit 0: `go test -count=1 ./tests -run 'FD012Archive|FD012Crash'` (full and `-short`),
  `go test -trimpath -count=1 ./tests -run FD012Crash`, `go test -tags fd012crash
  -count=1 ./cmd/forgia/cmd -run 'TestArchiveCrashHook|TestArchive'`, `go vet` of
  `./cmd/... ./tests/...` (darwin and `GOOS=linux`, with and without `-tags
  fd012crash`), `gofmt -l` empty.

### Coordinator acceptance: SDD-006 complete (2026-12-06 19:41 CET)

A green. B green. C green.

Checkpoints A (85324f5) and B (878e94b) with the catalog grant (7289ac7), the r1
correction round (54cf860), checkpoint C (428b3ab, 8350553), the correction round
after A+B r2 and C r1 (9ed6da3, b9631a2, cb15bc3) and the crash hook fix (7e969f9,
44d1592) are ACCEPTED; SDD-006 is done. Independent reviews, each accept with notes
and no open blocker: A+B r1 and r2 (r2 redid every mutant in its own temporary
directory with a per-process exit code; one surviving mutant, interrupt classification
at the command path, fixed with a command-level test), C r1 (production kill row,
read-only bracket, retired count, rules and twin pack, all fixed), the correction
re-review r3 (two notes: the step-6 row text, amended; a crash test that saw a further
prune after the hook's SIGKILL, fixed by never returning from the hook) and the hook
review. Coordinator gates on cb15bc3, exit 0 each: build, vet, gofmt, removed
commands, `go test -count=1 -timeout 30m ./...` on Go 1.25.14 (561 s), Go 1.27.4 on
cmd, mcp, planning and tests (147 s), `-race` on cmd, mcp and planning (394 s),
tagged crash tests, `-trimpath` crash tests; on 44d1592: vet for darwin and linux
with and without `-tags fd012crash` and for windows on `./cmd/... ./internal/...`,
`./tests` (41 s), tagged crash tests, `-trimpath`, the crash test ten times, the
crash marker present only in the tagged binary (plain 0, release-ldflags 0, tagged 1).
Known and not part of this SDD: `GOOS=windows go vet ./tests/...` fails on
`syscall.Kill` in the FD-010 end-to-end test; CI and release build only linux and
darwin. Accepted deviations documented by SDD-007: failing `verify`/`recover` print
`{"ok":false,"result":...}`; `ArchivedGuard` leaves the operation's own not-found
when the archive Kit or contract Env cannot be built; the exit-table test is
hand-written; a never-existing SDD ID under a pruned legacy FD is refused as
`archived`; new MCP processes in E2E-A run with `--role coordinator` because a
role-less server starts the configured knowledge provider.

### Retrospective

- Mutation testing in separate temporary copies found the gaps that line coverage
  hid: the lock-wait timer, the interrupt classification at the command path, a
  production kill row that could pass without a kill, and reads not bracketed by a
  tree digest.
- A test-only crash hook must not return after signalling itself: the kernel may
  let the calling thread run on briefly, and a further prune step broke a
  "one file left" assertion once in twenty runs under load.
- The lock-wait timer bounds only the wait; a context deadline would have cut long
  packs, so the timer is decided once against lock acquisition.
