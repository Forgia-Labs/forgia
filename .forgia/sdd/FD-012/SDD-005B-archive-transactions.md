---
id: "SDD-005B"
fd: "FD-012"
title: "Archive transactions: journal, pack, prune, repack, retire, recover and the full archive scenario"
status: done
revision: 2
fd_revision: 4
agent: ""
assigned_to: ""
created: "2026-12-05"
started: ""
completed: "2026-12-06"
tags: [go, archive, journal, crash-recovery, pack, repack, prune, concurrency]
---

# SDD-005B: Archive transactions

> Parent FD: [[FD-012]], revision 4, Gate 1 PASS WITH NOTES by an independent
> Claude Sonnet reviewer (AI). Reviewed FD content SHA-256:
> `037a804644127cb23c0e5cc78431dd9de42b6b6b3f3c21a56e6a5906dc64779d`.
> Second half of the split of the former draft SDD-005 (archive core), made after its
> independent review r1 (`operations/forgia/contracts-results-archive/reviews/sdd005-r1-review.md`).
> **Depends on [[SDD-005A]] being accepted and integrated** (it calls its exported
> functions listed in 005A Interfaces 5: `WithArchive`, `WritePack`, `VerifyPack`,
> `MarshalIndex`/`CreateIndex`, `MarshalItem`/`CreateItem`, `ReadCatalog`,
> `LoadIndexes`, `ParseJournal`, `ListJournals`, `Collect`, `Discover`, `Resolver`,
> `Kit`, `Limits`, `StepHook`, the four schemas), and on SDD-001 (accepted),
> SDD-002A/B/C, SDD-003 and SDD-004. **Revision 2** resolves the independent review r1
> of the pair (`operations/forgia/contracts-results-archive/reviews/sdd005ab-r1-review.md`:
> B-B1, B-B2, N-B1..N-B11 and the inherited 005A items A-B2..A-B4) with decisions 1, 2,
> 5, 9, 14, 15, 18, 20 and 21, the step-point table, rows J-R3b and J-O7, scenario S5
> and the rewritten E2E-1 and lock-discipline rows. It compiles against the **frozen
> export list of 005A Interfaces 5** (types with fields, `MarshalJournal`,
> `OpenPackMember`, `Selection`, the trace seam). A needed change in a 005A file is a
> request to the coordinator, never an edit. SDD-006 (archive commands) and SDD-007
> (documentation) consume this SDD. Review notes assigned here: r3 N-C (recover
> finishes journals before the orphan sweep), r3 N-H (transaction side), r2 B13 and
> BLOCK-4 (journal and repack recovery), r2 N-6, r4 O-7 (confirmed as a hand-off),
> and the user's release instruction (below), transactional part.

## Scope

Implement the write side of FD-012 section 8 (Archive) as a library: (1) the **pack
transaction** (plan, build, publish, commit, prune) with the journal, the pack index
as commit marker and create-once catalog items; (2) `repack` with retirement;
(3) `recover` (journals first, then the orphan sweep); (4) the write-side views
(`PackView`, `RepackView`, `RecoverView`); (5) the crash, journal-row, race and scale
tests and the full end-to-end scenario **E2E-1**.

The user's release instruction is an acceptance condition of this SDD together with
005A: archive acceptance must demonstrate **locating and reading an archived FD or SDD
by identity and revision and through release indexes, with references still valid
after archive rotation (repack and retire), and recovery after an interrupted
archival transaction.** E2E-1 (Test Requirements) is that demonstration on the real
transactions; CLI and MCP evidence repeats it in SDD-006 and SDD-007 on the real
binary.

Out of scope: everything owned by 005A (schemas, ZIP library, items and packability
rules, catalog and index writers, `Resolver`, extraction, releases, `verify`,
`CatalogDerived` and its wiring); `forgia archive ...` commands and MCP tools
(SDD-006); snapshot treatment of packs (SDD-006); documentation (SDD-007); remote
storage, signatures, Git history rewriting, any deletion beyond the list in
Constraints.

### Owned files (explicitly disjoint from SDD-005A)

005B owns exactly:

- `internal/archive/{journal,plan,pack,build,publish,commit,prune,repack,recover,
  abort,txnerrors,view_txn}.go`, their `_test.go` files,
  `internal/archive/fixtures_txn_test.go`, `internal/archive/e2e_test.go`,
  `internal/archive/scale_test.go`, `internal/archive/crash_test.go`,
  `internal/archive/race_test.go`, `internal/archive/helper_child_test.go` and
  `internal/archive/testdata/txn/**`.
- This SDD's Work Log only.

**SDD-005A owns** (and 005B never edits): the four schema files, the narrow
`internal/contract/schema_test.go` edit, `internal/archive/{doc,errors,limits,ids,
types,paths,schema,manifest,lock,step,zipwrite,zipread,verifypack,packindex,
journaldoc,collect_*,packable,catalog,derived,counts,resolve,extract,release,verify,
view}.go` and their tests, `fixtures_test.go`, `packbuilder_test.go`,
`e2e_read_test.go`, and the two `derived()` edits with their tests. The two sets are
disjoint. 005B's tests live in the same package and may **call** 005A's test
helpers (`fixtures_test.go`) but never edit them; extra helpers go to
`fixtures_txn_test.go`.

No other file changes: no `go.mod`/`go.sum` change, no edit in `internal/vault`,
`internal/contract`, `internal/records`, `internal/guardrails`, `internal/mcp`,
`cmd/**` or any surface file.

**Internal checkpoints** (ownership unchanged; each ends with a Work Log line
"<X> green"; the coordinator may request an independent review per checkpoint):

- **C1 (pack transaction):** `journal`, `plan`, `pack`, `build`, `publish`, `commit`,
  `prune`, `abort`, `txnerrors`, `view_txn` (pack part). Acceptance: rows tagged C1
  pass, including lock-discipline rows.
- **C2 (repack and recover):** `repack`, `recover`. Acceptance: rows tagged C2 pass:
  every journal row.
- **C3 (crash, race, scale, scenario):** crash runs for every call index, race rows,
  scale and E2E-1. Acceptance: rows tagged C3 pass, thresholds below.

### Decisions for review (FD ambiguous or silent; fail-closed choice)

1. **Locks: hash-heavy work runs under the archive lock only (review B2).** The
   archive lock (005A `WithArchive`) is held for the whole transaction; the **vault
   lock is held only for short steps**: reading and hashing the *active* source
   files in `Collect` (inherent and bounded by the selected items, never a pack),
   the journal `Create`/`Replace`, the source re-`Collect` compare at publish,
   `RenameNoReplace`, `Create` of indexes and catalog items, the removal of one
   item's files and empty directories. Everything that hashes **archive content**
   runs with **no vault lock**, because `packs/`, `tmp/`, `catalog/` and `journal/`
   change only under the archive lock: `Resolver.Locate` for action selection (the
   `new`/`restore`/`catalogued` decision), `VerifyPack` after publish and in
   recovery, prune verification (reading every member of an item through the pack),
   repack source verification and target copying. Maximum work under the vault lock
   per acquisition: the hashing of the active files of the selected items once
   (plan), the same once more (publish compare), and the removal of one item's
   files (`Tx.Remove` re-hashes each active file against its catalogued digest; at
   most one item, at most `MaxTotalBytes`). **One more exception, abort and recovery
   only (review B-B1, coordinator decision 5):** removing Forgia's own packs in
   `tmp/<txn>/` (the abort path of decision 9 and rows J-P1, J-R1, J-O5) uses
   `Tx.Remove`, which hashes the whole file **inside the call, under the vault lock**
   (`hashRaw` in `store_ext.go`); that is at most one pack of at most `MaxPackBytes`
   per acquisition, once per pack, and **never on the happy path** (decision 20 names
   the call sites). Consequently ordinary writers wait for Collect, for one item's
   removal and, only after an abort or crash, for one own-tmp pack removal, never for a
   pack hash on the happy path. A test (Test Requirements, lock discipline) asserts
   through `Kit.Trace` that no `hash`/`open` of a path under `archive/packs`,
   `archive/tmp`, `archive/retired` or `archive/catalog` occurs while the vault lock is
   held, and that the `remove.hash` of an own tmp pack occurs only at the call sites
   of decision 20.
2. **Plan in three short phases** (consequence of decision 1): (a) vault lock:
   `Discover`/`Collect` the selection (`Collect` takes the transaction's `Selection`,
   005A decision 8: SDDs and legacy FDs first, then each FD against catalog ∪
   selection; under `All`, an item with blockers is removed with `Selection.Without`
   and the FDs are collected again, so a skipped SDD never satisfies its FD's slot),
   compute manifests and item revisions; release. (b) archive lock only: read the catalog, `Locate` existing revisions
   (`catalogued` versus `restore`), assign `sequence`, bin-pack, compute names,
   `members_digest`, `txn`. (c) vault lock: `Create` the journal `planned`. No
   source recheck is needed between (a) and (c): the streamed size and SHA-256 are
   compared with the plan at build, and `Collect` is repeated at publish
   (`source_changed`).
3. **Prune order (review B3).** Within one transaction, items are pruned in the
   fixed order **`sdd:` items first (identity order), then `fd:` items, then
   `legacy-fd:` items**, a pure function of the journal items (`PruneOrder`),
   recorded nowhere else, so recovery (J-P11) uses the same order. A feature
   archived in one transaction is therefore fully pruned in one run: the paired FD's
   files are removed after its SDD folders are gone, `fd/<FD>/` disappears
   completely. Within an item, files go deepest first, then root files with
   `finalization.json` and the contract JSON last (decision 12).
4. **Plan-time `sequence` (review N10, refinement of 002C decision 11).** 002C says
   `sequence` is assigned "at catalog commit under the vault lock". This SDD assigns
   it at plan time under the **archive lock** and records it in the journal. The two
   are equivalent because only archive transactions write the catalog and the
   archive lock serializes them; an aborted transaction leaves no catalog item, so
   its numbers are reused. The coordinator records this refinement in the FD review
   state. A test: a transaction aborted before commit (for example `source_changed`),
   then the same request again, yields the same `sequence` values.
5. **Recovery rebuilds catalog items from verified pack members (review B5).** The
   journal stores per item `{identity, item_revision, sequence, terminal,
   contract_revision?, archived_at, action, pack}` but no file list. To (re)create a
   catalog item, recovery takes the members of the **verified** pack named by the
   item whose member name starts with `<item_revision>/` (items are never split, so
   they all live in that one pack), sorted, derives `files` (`logical_path`,
   `sha256`, `size`), recomputes `Manifest.Revision()` and **requires it to equal the
   journaled `item_revision`** (else `catalog_conflict`, recovery of that journal
   takes the conflict path of decision 8). The remaining fields (`kind`, `id`, `fd`
   from the identity; `sequence`, `terminal`, `contract_revision`, `archived_at`,
   `txn` from the journal) are exactly what an uninterrupted run wrote, so the
   recovered bytes are **byte-identical** to an uninterrupted run (a test asserts it
   after a crash at every `pack.commit.after_item`). The pack index is rebuilt the
   same way: its members are the observed verified members, `pack`, `pack_sha256`,
   `pack_size` from the journal, `txn` the journal's and `created_at` the journal's
   `created_at`, so an index written by recovery equals the one the original run
   would have written. **Repack recovery derives indexes by the same rule** (review
   N-B6): a target index has `pack`, `pack_sha256` and `pack_size` from the journal
   `packs[]` entry, `txn` and `created_at` from the journal, and `members` from the
   members observed in the **verified** target pack (their names and digests equal the
   journal's `members_digest`), so a recovered index equals the one an uninterrupted
   run wrote.
6. **Journal size (review N4).** Worst case: 2,000 items (about 360 B each, 0.72 MB)
   plus 2,000 packs (about 330 B each including one item revision, 0.66 MB; extra
   revisions in a pack list cost 67 B each, never more in total than the term
   already counted when packs and items are both 2,000) plus 500 notes of 512 B
   (about 0.26 MB) plus a header budget of 1,600 B (the fixed fields, up to 12
   transitions of about 52 B each, about 620 B, and an `abort_reason` of up to 512 B;
   the earlier "512 B" counted only the reason, review N-B11):
   `J <= 1,600 + 360*I + 330*K + 515*N` = 1,639,100 bytes for I = K = 2,000, N = 500,
   **about 1.6 MB, below the 2 MiB document limit** (the earlier "under 0.9 MB" was wrong). A test builds that
   document (with `MarshalJournal`) and asserts `<= 1,650,000` bytes and `< 2 MiB`; every journal write
   checks `vault.MaxStoredDocumentBytes` (`document_too_large`, aborting the
   transaction before the oversized write when it is the plan).
7. **Item actions.** Per item the plan picks `new` (no catalog item of this
   revision), `restore` (a catalog item of this revision exists but does not
   resolve, so the still-active files are packed again; the catalog file is not
   rewritten) or `catalogued` (exists and resolves: no pack; the item takes part in
   prune only when `--prune` is set). This is how `pack --prune` finishes items
   packed earlier without prune and how a lost pack is rebuilt while the sources are
   still active. The FD sentence "items already catalogued with the same revision
   are skipped" is read as "skipped for packing".
8. **Conflicts never leave a journal stuck (review N6).** `index_conflict` (an
   existing index with different bytes) and `catalog_conflict` (an existing catalog
   file with different bytes, or a rebuilt item whose manifest differs) abort the
   transaction through the **abort path of decision 9**: the transaction's own new
   indexes and packs (those whose bytes equal what this journal derives) move to
   `quarantine/<txn>/`, the conflicting foreign file is left where it is and
   reported, catalog files this transaction already created stay (create-once), the
   journal becomes `aborted` with `abort_reason` naming the conflict. `Pack`
   performs this itself and returns the conflict error; if the process dies before,
   `Recover` takes the same path (row J-P9c), so the state is always resumable by
   `recover` and never a permanent `journal_unfinished`. Active sources are untouched
   (prune has not started); a repeated `pack` restores any missing catalog or pack
   (action `restore`).
9. **Abort** (`planned`, `built` or `published` failures, verification failure,
   `source_changed`, conflicts): move every pack of the transaction found in
   `packs/` (its index first when one exists, then the pack) to `quarantine/<txn>/`;
   empty `tmp/<txn>/` (as row J-P1) and remove it; set `aborted` with `abort_reason`.
   Active sources are never touched by an abort. Nothing is deleted except the
   transaction's own `tmp/<txn>/` content. The pack files of `tmp/<txn>/` are
   removed with `Tx.Remove`, so each one is hashed once under the vault lock (the
   documented exception of decisions 1 and 20); moves into `quarantine/` are
   `RenameNoReplace` and hash nothing.
10. **Failed re-verification after publish** (disk damage between steps) moves the
    transaction's indexes first and then its packs to `quarantine/<txn>/` and marks
    the journal `aborted`; catalog files already written stay (create-once) and are
    repaired by running `pack` again (action `restore`) while the sources are active.
    Prune only starts after verification, so active content is never lost.
11. **Items are never split across packs; limits** are 005A's (`MaxMembers`,
    `MaxTotalBytes`, `MaxItemFiles`); a transaction handles at most 2,000 items
    (`too_many_items`, repair: pack in batches). `Pack` with explicit identities
    refuses the whole request when any item has a blocker: a
    `*contract.PreconditionError` with every blocker of every item (005A
    `SortBlockers`), nothing planned, no journal, no file touched. With `All: true` the
    packable items are packed and the rest are returned in `skipped[]` with their
    blockers; an empty selection is a no-op result (`written: false`).
12. **Prune details.** Files are removed deepest first, then root files with
    `finalization.json` and the contract JSON last. During an interrupted prune the
    SDD folder may list as invalid or with a lower derived status;
    `forgia archive recover` completes it (documented by SDD-007). A file denied for
    **write** by the deny policy (`Tx.Remove` returns `policy_denied`) is kept with
    warning `prune_kept_denied`, never an error (review N5). A file whose active digest
    differs from the catalogued one is kept (`prune_kept_changed`). The paired FD's
    three files are removed only when its `sdd/` directory is empty after the SDD items
    were pruned in the same or an earlier transaction; otherwise the FD item is
    catalogued and its prune is reported `prune_deferred`; a later `pack --prune`
    completes it. A non-empty directory (`conflict`) is residue, warning
    `prune_residue`, never an error.
13. **Step hook and fault hook are driven together.** `StepHook` calls and SDD-001
    `FaultHook` points are one ordered sequence in tests; a crash test runs once per
    call index of a recording pass. Packs, repacks and recovery themselves never read
    a clock, a random source or the environment: `Now` is an argument.
14. **Recovery scope.** `recover` finishes every unfinished journal first (N-C), then
    sweeps: a pack without an index goes to `retired/` (FD), an index without a pack or
    a pack that does not match its index goes to `quarantine/` (index first), own
    `.tmp-*` files are removed, `tmp/<txn>/` of a terminal journal is emptied. A
    `tmp/<txn>/` without any journal and any unknown entry in an archive directory are
    only reported, never moved or removed. **The sweep rows that move packs or indexes
    (J-O1, J-O2, J-O3) are skipped while any journal is `journal_corrupt` or still
    unfinished after step 1** (review N-B5): a corrupt journal may own a pack awaiting
    its index, and moving it to `retired/` is the N-C hazard in disguise (no data loss,
    but wrong). The report lists `sweep_skipped` with the reason and the affected paths
    (row J-O7); J-O4, J-O5 and J-O6 still run (they never move a pack). A corrupt
    journal is `journal_corrupt`:
    recovery stops for that journal and changes nothing; other journals are still
    finished.
15. **Hash and remove limits inside `tmp/` (review N11).** `HashFile`/`OpenRead`/
    `Remove` of a pack under `tmp/<txn>/` or `packs/` use `max = MaxPackBytes`
    (SDD-001 refuses `max <= 0`); `Remove` of an active source in prune uses
    `MaxMemberBytes`. Stated per call site and tested with a pack above 32 MiB
    (lowered limits do not hide it: the dedicated row uses the real constants on an
    item of **two sparse 20 MiB members**, each below `MaxMemberBytes`, which the
    Store fallback stores so the pack exceeds 32 MiB; a single 40 MiB member would be
    refused by the 32 MiB member cap, review N-B2).
16. **Verification wording (review N12).** Wherever a row says "verify" it means
    `VerifyPack` (005A): file size and SHA-256, ZIP safety, **every member
    decompressed and hashed**, member list and `members_digest` equal to the journal.
    There is no cheaper check; row J-P8's former "re-verify cheaply" is that full
    verification (under the archive lock only, decision 1).
17. **Platform.** Pack, repack and recover are unix-only (darwin, linux) because they
    use SDD-001 mutations; they return the unsupported-platform error elsewhere. No
    build-tagged non-test file.
18. **Transaction names are deterministic.** `txn = "tx-" + UTC compact time + "-" +
    first 8 hex of SHA-256 of the canonical plan input`, where the **plan input** is the
    canonical document `{kind, prune, now (UTC compact), limits (the effective
    Limits), items: [{identity, item_revision, action}]}` (repack: the sorted source
    pack names with their `pack_sha256`), which contains no `txn`, no pack name and no
    `sequence`, so there is no circularity (review N-B7); with `-2`, `-3` appended when the
    journal exists; `pack-<YYYYMMDD>-<8 hex>` from SHA-256 of `txn + ordinal +
    members_digest`, re-derived with a salt if the name exists in `packs/`,
    `retired/` or `quarantine/`.
19. **Surfaces outside this SDD.** The `precondition_failed` for archived IDs and
    the archived counts in `forgia status` are SDD-006's (005A decision 15);
    nothing here edits SDD-003 files.

20. **Lock observation and the one hashing exception (review B-B1, A-B3,
    coordinator decisions 3 and 5).** Every `WithLock`, `WithNamedLock`, `HashFile`,
    `OpenRead` and `Tx.Remove` call of this SDD's files goes through the 005A helpers
    `withVault`, `readArchive` (`hashFile`, `openFile`) and `txRemove`, so
    `Kit.Trace` sees them and the 005A static test passes over 005B's files. Each
    `withVault` call carries a **label** (`Name`): `plan.collect`, `plan.journal`,
    `build.journal`, `publish.rename`, `publish.journal`, `commit`, `prune.item`,
    `done.journal`, `abort.move`, `abort.tmp_clean`, `abort.journal`,
    `recover.<row>`, `repack.*` analogues. The **only** allowed content hash under
    the vault lock is the `remove.hash` of an own pack in `tmp/<txn>/`, and only inside
    `abort.tmp_clean` and `recover.tmp_clean` (rows J-P1, J-P2 failure branch, J-P4,
    J-P5, J-R1, J-R2 failure branch, J-O5 and the abort path of decision 9); the
    digest handed to `Tx.Remove` is computed first by `hashFile` **outside** the vault
    lock. The trace test asserts that this event never appears in a run without an
    abort or recovery (happy path: zero). The `remove.hash` of an **active source** in
    prune (`prune.item`, at most `MaxMemberBytes` per file) is the second allowed
    content hash under the vault lock, as decision 1 says. Nothing else hashes.
21. **Exact vault-lock count (review N-B10).** A `Pack` that has at least one
    journal takes exactly `7 + e + m` vault locks: plan collect 1, journal create 1,
    `built` replace 1, publish (compare plus renames) 1, `published` replace 1 (after
    verification, with the removal of the empty `tmp/<txn>/`), commit 1, `done`
    replace 1, plus `e` = 1 when `archive/` did not exist (`EnsureArchive`) and `m` =
    the number of items whose removal lock is taken in prune (one per pruned item,
    none for an item skipped as `prune_unverified` or deferred as `prune_deferred`).
    The count is independent of the number of packs and items except through `m`
    (the renames of all packs share one closure; the indexes and catalog files share
    the commit closure). A journal always passes through every state, also when it
    has no pack (all items `catalogued` with `Prune`): the count is the same. A test
    asserts the exact value from the `vault.begin` events for N = 1, 10, 100 items
    with `Prune` false and true and for 1 and 3 packs; abort and recovery paths are
    excluded from the formula (they are counted by their own rows).

### Coordinator-acknowledged refinements of the FD

Decisions 20 and 21 are test seams and a stated count, with no FD behavior change.
Decisions 2 (three-phase plan under decision-1 lock discipline), 3 (prune order),
4 (plan-time `sequence`), 5 (recovery derivation), 7 (`restore`, `catalogued`),
8 (conflict abort), 12 (FD files pruned last, `prune_kept_denied`) and 14 (recover
scope) are additions or reading choices the coordinator records in the FD review
state. None weakens an FD rule: every one is stricter or fills a silence, and each is
a test row.

## Interfaces

### 1. Package API, transactions (`internal/archive`)

```go
type PackRequest struct{ Identities []string; All, Prune bool; Now time.Time } // identities without @revision
type PackResult struct{ Txn, State string; Written bool; Packs []PackInfo; Items []ItemResult
	Skipped []SkippedItem; Warnings []contract.Issue }
func Pack(ctx context.Context, s *vault.Store, k Kit, r PackRequest) (*PackResult, error)

type RepackRequest struct{ Packs []string; All bool; Now time.Time }
func Repack(ctx, s, k, RepackRequest) (*RepackResult, error)
type RecoverRequest struct{ Now time.Time }
func Recover(ctx, s, k, RecoverRequest) (*RecoverReport, error)

func PruneOrder(items []JournalItem) []JournalItem // decision 3, pure
```

Mutating functions take the archive lock themselves (005A `WithArchive`) and manage
the vault lock internally; they never expect the caller to hold one.
`Kit.Records.Env.Derived` must be the full wired derived (so `Finalized` works);
`Pack` does not construct it. `PackView`, `RepackView`, `RecoverView` in `view_txn.go`
are the only place write-side result keys are built. Keys: pack `{txn, kind, state,
prune, written, packs[{name, sha256, size, members, items}], items[{identity,
item_revision, sequence, terminal, action, pack, pruned}], skipped[{identity,
blockers[]}], warnings[]}`; repack `{txn, state, written, sources[], packs[], notes[]}`;
recover `{journals[{txn, from, to, actions[]}], orphans[{path, action, to}],
warnings[]}`. The journal document and its schema are 005A's (Interfaces 2).

### 2. Journal and transition table (`journal.go`)

Journal writes are `Create` (state `planned`) then `Tx.Replace(rel,
expectedRevision, bytes)` with the store revision of the bytes written by the previous
transition; a `conflict` there means someone else wrote the journal and stops the run
(`journal_conflict`). `updated_at` and `transitions` are set at every transition from
`Now`. **Transition table** (anything else is `journal_state`):

| Kind | Allowed |
|---|---|
| `pack` | planned->built, planned->aborted, built->published, built->aborted, published->committed, published->aborted, committed->done |
| `repack` | planned->built, planned->aborted, built->published, built->aborted, published->retiring, published->aborted, retiring->done |

### 3. The pack transaction (`plan.go` ... `prune.go`)

`Pack` runs, in order. The archive lock is held for the whole run (`WithArchive`:
waits up to 15 s then `conflict`); lock order is always archive lock then vault lock.
The context handed out by `WithNamedLock` is passed to every call below.

1. **Guard.** Read `journal/` (`ListJournals`). Any journal not `done`/`aborted` (or
   unreadable) is `precondition_failed` rule `journal_unfinished` (repair `forgia
   archive recover`).
2. **Plan** (decision 2, three phases). (a) vault lock: `Discover`/`Collect` the
   selected identities with the transaction `Selection` (decision 2); refuse blockers; per item compute the manifest and item
   revision. (b) archive lock only: read the catalog for the action (decision 7:
   `Resolver.Locate`, hashing packs, decides `catalogued` versus `restore`); assign
   `sequence` for `new` items (highest existing sequence of the identity + 1, first
   item 1, items in identity order); bin-pack `new`/`restore` items into packs
   (identity order; a new pack when the next item would exceed `MaxMembers` or
   `MaxTotalBytes`); compute pack names, `members_digest`, `txn`. Nothing to pack and
   no prune work: return without a journal (`written: false`). (c) vault lock:
   `Create` `journal/<txn>.json` in state `planned`.
3. **Build** (no vault lock). For each pack: `Store.CreateStreamUnlocked(ctx,
   "tmp/<txn>/<pack>.zip", MaxPackBytes, "", write)` where `write` calls 005A
   `WritePack`, which `OpenRead`s each source (sorted), streams it into the member
   while hashing, and fails with `source_changed` when the streamed size or SHA-256
   differs from the plan. (A member with ratio over 1,000 is stored, not refused:
   005A decision 12; `zip_ratio` is therefore no longer a build error.) A failure
   aborts the transaction (decision 9). Then `Replace` the journal to `built` with
   each pack's `pack_sha256` and `size` (from `StreamResult`).
4. **Publish.** Vault lock (short): re-run `Collect` and compare every item revision
   with the journal (`source_changed` aborts); for each pack `RenameNoReplace`
   `tmp/<txn>/<pack>.zip` to `packs/<pack>.zip`; release the vault lock. Archive lock
   only: reopen and verify each pack with `VerifyPack` (decision 16: hash equals the
   journal, ZIP safety, entries equal the expected member list, every member
   decompressed and hashed). A verification failure moves that pack (and the others
   renamed) to `quarantine/<txn>/`, marks the journal `aborted` and returns
   `pack_verification_failed`. Then vault lock (short): remove the empty `tmp/<txn>/`
   and `Replace` the journal to `published`.
5. **Commit** (vault lock, short; the index is the commit marker). For each pack
   `Create` `packs/<pack>.index.json` (005A `CreateIndex`); an existing file with
   different bytes is `index_conflict` (never overwritten; decision 8). Then for each
   `new` item `Create` its catalog file (005A `CreateItem`: an existing file with the
   identical canonical bytes is accepted; a different one is `catalog_conflict`);
   `restore` and `catalogued` items write nothing. `Replace` journal to `committed`.
6. **Prune** (when `prune`; items in `PruneOrder`, decision 3). Per item, **without
   the vault lock**: re-locate it and read every member through the pack (digest equals
   the catalog digest, else the item is skipped with note `prune_skipped`, rule
   `prune_unverified`; a paired FD whose `sdd/` is not empty is `prune_deferred`).
   Then **one short vault lock per item**: in the order of decision 12,
   `Tx.Remove(rel, catalogDigest, MaxMemberBytes, true)` for each file whose active
   digest still equals the catalogued digest (a differing file is kept, warning
   `prune_kept_changed`; a write-denied file `prune_kept_denied`), then
   `RemoveEmptyDir` deepest first up to and including the item root. **For a paired FD
   the order is `fd/<FD>/sdd/` (the now-empty directory that held the SDD folders,
   review N-B3) and then `fd/<FD>/`**, each only when empty (the FD's three files go
   only when `sdd/` holds no SDD folder); legacy `sdd/<ID>/` only when empty. A non-empty directory
   (`conflict`) is residue, warning `prune_residue`, never an error.
7. **Done.** `Replace` journal to `done`.

**Step hook points** (005A `StepHook`; each fires after the durable effect it names;
the table maps each to the journal state that is durable when it fires and says
whether the **vault lock is held at the hook** (review N-B1). Rule: the hook of a
journal-state point fires **after** the `withVault` closure that replaced the journal
has returned (lock free); the hook of a per-file point (`after_rename`, `after_index`,
`after_item`, `after_file`, `after_dir`, `after_pack_move`, `after_index_move`,
`abort.after_action`) fires **inside** the closure that performed a batch of such
effects (lock held). The build hook fires with no vault lock at all. The archive
lock is held at every point of `Pack` and `Repack`; `recover.after_action` fires
inside the closure of a file mutation and after the closure of a pure journal
transition.)

| Point (call count) | State durable | Vault lock held | Recovery row |
|---|---|---|---|
| `pack.plan.after_journal` (1) | planned | no | J-P1 |
| `pack.build.after_pack` (per pack) | planned | no | J-P1 |
| `pack.built.after_journal` (1) | built, packs in tmp | no | J-P2 |
| `pack.publish.after_rename` (per pack) | built | yes | J-P3, J-P3b |
| `pack.publish.after_verify` (per pack) | built | no | J-P3 |
| `pack.published.after_journal` (1) | published | no | J-P8 |
| `pack.commit.after_index` (per pack) | published | yes | J-P9 |
| `pack.commit.after_item` (per new item) | published | yes | J-P9 |
| `pack.committed.after_journal` (1) | committed | no | J-P10 |
| `pack.prune.after_file`, `pack.prune.after_dir` (per removal) | committed | yes | J-P11 |
| `pack.done.after_journal` (1) | done | no | J-P13 |
| `pack.abort.after_action` (per move/removal) | unchanged, abort under way | yes | the row of the state |
| `repack.plan.after_journal`, `repack.built.after_journal`, `repack.published.after_journal`, `repack.retiring.after_journal`, `repack.done.after_journal` | as named | no | J-R1 ... J-R9 (section 4) |
| `repack.build.after_pack` | planned | no | J-R1 |
| `repack.publish.after_rename`, `repack.publish.after_index`, `repack.retire.after_index_move`, `repack.retire.after_pack_move`, `repack.abort.after_action` | as named | yes | J-R2 ... J-R9 |
| `recover.after_action` (per action) | any | yes after a file mutation, no after a pure journal transition | the row being recovered, re-run converges |

The probe test (Test Requirements, Lock discipline) opens a second `Store` handle
inside every hook and compares the result with the "Vault lock held" column; a point
missing from the table or a column mismatch fails the test.

(`release.after_json` and `release.after_view` are 005A's.) SDD-001 `FaultHook` points
also fire inside these flows (`create_stream.after_temp_write`,
`create_stream.after_publish`, `create.after_link`, `replace.after_rename`,
`rename_no_replace.*`, `remove.before_unlink`); the crash tests run both kinds as one
ordered call sequence.

### 4. Repack (`repack.go`)

`Repack` (same lock discipline, same journal with kind `repack`) rebuilds selected
packs into fewer or smaller ones without changing member names, so every catalog item
and release index keeps resolving.

1. Guard as pack. **Plan:** sources are the named packs (or `All`, capped at 2,000
   items); each must verify (index valid, pack size and SHA-256 match, ZIP safety;
   archive lock only, decision 1), else `source_invalid`. Targets are bin-packed by
   whole item revision (members grouped by the 64-hex prefix) under the same limits;
   if the targets equal the sources, `nothing_to_do`. The journal records `sources`
   (with `index_sha256`) and `packs` (target names, item revisions, `members_digest`);
   state `planned`.
2. **Build** target packs into `tmp/<txn>/` by streaming members out of the source
   packs (each member verified against its index digest while copied; the Store
   fallback of 005A applies to the copy); `built`. No vault lock.
3. **Publish** (short vault lock): sources unchanged (size, SHA-256, index revision as
   journaled), `RenameNoReplace` each target into `packs/`, release the lock, verify
   (archive lock only), then vault lock: `Create` its index (same bytes rule as pack);
   `published` means new packs and indexes are in place and verified.
4. **Safety check, then retire.** Before `published -> retiring`, every member of every
   source index (name and digest) must be present in the new indexes, each new pack
   verified (`retire_unsafe` aborts: the new indexes then packs go to
   `quarantine/<txn>/`, sources untouched). `retiring`: for each source pack, in order,
   **move its index first** to `retired/<txn>/<pack>.index.json` (`RenameNoReplace`),
   then its pack to `retired/<txn>/<pack>.zip`; then `done`. Because the index moves
   first, no index in `packs/` ever points to a retired pack. Retired packs and indexes
   are never deleted by Forgia and are not consulted by resolution.

### 5. Recovery (`recover.go`)

`Recover` takes the archive lock (waits up to 15 s), then:

**Step 1, journals** (sorted by txn). A journal that is `done` or `aborted` needs
nothing. An unreadable or schema-invalid journal is `journal_corrupt` (reported,
recovery of that journal stops, nothing guessed; other journals continue). Each
unfinished journal is finished per the tables. "Verify" below is `VerifyPack`
(decision 16) under the archive lock only.

| Row | Journal state and disk | Recovery |
|---|---|---|
| J-P1 | `planned` (any partial or complete packs in `tmp/<txn>/`, `.tmp-*` leftovers) | Remove `tmp/<txn>/`: `RemoveTemps`, then `hashFile` (outside the vault lock) + `txRemove` (both with `max = MaxPackBytes`; `Tx.Remove` re-hashes inside the vault lock, the exception of decision 20) with the returned digest for each remaining regular file, then `RemoveEmptyDir`; an unexpected entry is reported and stops that removal (only Forgia's own files are removed). Mark `aborted` (`abort_reason: "recovered from planned"`). Active sources are intact; a repeated `pack` retries. |
| J-P2 | `built`, every pack in `tmp/<txn>/` | Re-verify each; re-run the source check of publish (re-`Collect`, item revisions equal the journal); then continue publish, commit and the rest (**roll forward**). A pack that fails verification or a changed source: remove `tmp/<txn>/` as J-P1 and mark `aborted` (`pack_verification_failed` or `source_changed`). |
| J-P3 | `built`, pack(s) in `packs/` and verified | Continue (the source check already happened at the rename): finish publish verification, `published`, commit, prune, `done`. |
| J-P3b | `built`, some packs in `packs/`, some still in `tmp/` | Handle each pack by its own location as J-P2/J-P3; any failure aborts the whole transaction (J-P4 moves). |
| J-P4 | `built`, a pack in `packs/` fails verification | Move the transaction's indexes (none yet) and packs found in `packs/` to `quarantine/<txn>/`, remove `tmp/<txn>/` as J-P1, mark `aborted`. |
| J-P5 | `built`, a pack is in neither place | Mark `aborted` (`pack_missing`) after the same moves/removal; no content is lost (sources are active). |
| J-P8 | `published`, no index | Verify (full decompress-and-hash, decision 16); create every missing index (bytes derived per decision 5), then catalog items (decision 5), `committed`, prune, `done`. |
| J-P9 | `published`, some indexes and/or items exist | Create the missing ones; an existing index or item must equal the expected bytes (decision 5), else row J-P9c. |
| J-P9c | `published`, `index_conflict` or `catalog_conflict` | Abort path of decision 8: own indexes and packs to `quarantine/<txn>/`, foreign conflicting file untouched and reported, journal `aborted` with the conflict as reason. Never a stuck journal. |
| J-P14 | `published`, re-verification fails | Decision 10: indexes then packs of the txn to `quarantine/<txn>/`, `aborted`. |
| J-P10 | `committed`, `prune` false | Mark `done`. |
| J-P11 | `committed`, `prune` true, none or some files removed | Run prune in `PruneOrder` (idempotent: `Remove` with `allowMissing`, digest checks, `RemoveEmptyDir`); an item that no longer verifies is skipped with a note; then `done`. |
| J-P13 | `done` / `aborted` | None. |
| J-R1 | repack `planned` | Remove `tmp/<txn>/` as J-P1; `aborted` (sources untouched). |
| J-R2 | repack `built`, targets in `tmp/<txn>/` | Verify; sources unchanged (size, SHA-256, index revision); continue publish. A source changed or a target fails: remove `tmp/<txn>/`, `aborted`. |
| J-R3 | repack `built`, targets in `packs/` with or without index | Verify; create missing indexes; `published`. |
| J-R3b | repack `built`, some targets in `packs/`, some still in `tmp/<txn>/` (mixed, as J-P3b), with or without indexes of the former | Handle each target by its own location as J-R2/J-R3 (sources unchanged first; verify every target; rename the remaining ones under the vault lock; create missing indexes derived per decision 5); any failure aborts the whole repack as J-R4 (new indexes first, then packs found in `packs/`, to `quarantine/<txn>/`; `tmp/<txn>/` removed as J-P1; sources untouched). |
| J-R4 | repack `built`/`published`, a target fails verification | Move new indexes (first) and packs to `quarantine/<txn>/`, sources untouched, `aborted`. |
| J-R5 | repack `published` | Run the safety check of section 4.4; on success `retiring` then retire; on `retire_unsafe` abort as J-R4. |
| J-R6 | repack `retiring`, index and pack of a source still in `packs/` | Move the index, then the pack. |
| J-R7 | repack `retiring`, index in `retired/<txn>/`, pack still in `packs/` (an index moved without its pack) | Move the pack; resolution never listed it (no index). |
| J-R8 | repack `retiring`, index and pack both in `retired/<txn>/` | Nothing for that source. After all sources: `done`. |
| J-R9 | repack `retiring`, source pack missing from both places | Report `pack_missing`; the new packs hold every member (safety check), so continue and mark `done` with a note. |

**Step 2, orphan sweep, only after every unfinished journal is finished (N-C)**, so a
pack awaiting its index is never moved. **If any journal is `journal_corrupt` or is still
unfinished after step 1, rows J-O1, J-O2 and J-O3 are skipped (row J-O7)**:

| Row | Finding | Action |
|---|---|---|
| J-O1 | a pack in `packs/` without an index (no journal owns it) | Move to `retired/orphans-<UTC compact>/`. |
| J-O2 | an index in `packs/` whose pack is missing | Move the index to `quarantine/recover-<UTC compact>/`; report. |
| J-O3 | index and pack disagree (size or SHA-256), or the index is schema-invalid | Move the index first, then the pack, to `quarantine/recover-<...>/`. |
| J-O4 | `.tmp-*` files directly in `journal/`, `packs/`, `catalog/**`, `releases/` | `RemoveTemps` (Forgia's own temporaries). |
| J-O5 | `tmp/<txn>/` whose journal is `done` or `aborted` | Empty and remove as J-P1. |
| J-O7 | any journal `journal_corrupt` or unfinished after step 1 | Skip J-O1, J-O2 and J-O3; report `sweep_skipped` naming the journal and the unmoved packs and indexes; J-O4, J-O5 and J-O6 still run; a later `recover` (after the journal is repaired by a human) sweeps. |
| J-O6 | `tmp/<txn>/` without a journal; any unknown entry in an archive directory | Report only (`tmp_orphan`, `unexpected_entry`); nothing moved or removed. |

Recovery is idempotent: a second run reports no actions and changes no byte; a crash
inside recovery (`recover.after_action`) is repaired by running it again. `Recover`
returns a `RecoverReport`; it never deletes anything beyond the Constraints list.

## Constraints

- Go 1.25 language level; Go 1.25.14 and 1.27.4. Imports as 005A plus the 005A
  package surface. `archive` never imports `mcp`, `cmd` or the root package. No
  `init()`, no package-level mutable state, no clock read, no randomness, no
  environment read, no network, no process spawn. `Now` is always an argument.
- Writes only through `*vault.Tx` and `CreateStreamUnlocked` (build area only).
  Journals, indexes and catalog items are created once; journals are replaced only
  through the transition table.
- **Forgia deletes only** (FD section 8 list): its own `tmp/<txn>/` and `.tmp-*`
  files, and active files whose catalogued copies verified, with their then-empty
  directories. (Pending files and incomplete attempt directories are SDD-004's.)
  Moves into `retired/` and `quarantine/` are not deletions. Retired and quarantined
  files are never deleted. A test greps the files of this SDD for `os.Remove`,
  `RemoveAll` and unlinks and for `Tx.Remove`/`RemoveEmptyDir`/`RemoveTemps` call
  sites, and asserts each is one of the listed uses.
- Lock order is archive lock then vault lock, never the reverse; **no pack, index,
  catalog or release hashing happens while the vault lock is held** (decision 1),
  **with exactly one documented exception: removing Forgia's own packs in
  `tmp/<txn>/` uses `Tx.Remove`, which hashes the file under the vault lock; it
  happens only on abort and recovery paths, once per pack, at most `MaxPackBytes`,
  and only inside the call sites `abort.tmp_clean` and `recover.tmp_clean`**
  (decision 20; the prune removal of an active source, at most `MaxMemberBytes` per
  file, is the other stated content hash under the lock). The `Kit.Trace` test
  asserts all of it.
- Archive documents never contain denied content; errors never echo file content.
- Legacy behavior frozen: no legacy tool, listing or status output changes in a vault
  without archive files; the 20-tool catalogs are unchanged by this SDD.

## Best Practices

- Fault tests use `Store.WithFaultHook` and `Kit.Step` together: a recording pass
  lists every call in order; then one run per call index. No sleeps, no wall clock;
  cross-process tests use the helper-child pattern of SDD-001 with file barriers.
- Table-driven tests generated from the tables in this SDD (journal rows, transition
  table, rule IDs, step points); a test fails if a rule ID or point named here has no
  case.
- Use 005A's fixtures; tree digests (path, mode, SHA-256) compared before and after
  every refusal and every abort.

## Test Requirements

All tests use temp directories and a temp `HOME`; none uses a network or a model.

| Level | Required behavior |
|---|---|
| Unit (C1) | Pack, per kind and mixed: txn happy path leaves journal `done`, packs and indexes in `packs/`, catalog items, `tmp/<txn>/` gone; identical re-run is a no-op (`written: false`, no journal); a changed legacy FD file yields revision 2 with `sequence` 2 while both stay resolvable; `restore` after deleting a pack with active sources; `catalogued` plus `--prune`; explicit request with one blocker refuses the whole request with every blocker and the tree unchanged; `All` skips with blockers; **prune** removes exactly the catalogued files and empty directories, keeps a file whose digest changed (`prune_kept_changed`), keeps a write-denied file (`prune_kept_denied`, N5), keeps FD files while `sdd/` has residue (`prune_deferred`), skips an item whose pack was corrupted before prune (`prune_unverified`); **an FD and its SDDs packed with `--prune` in one run leaves `fd/<FD>/` completely removed (B3), and the same pair split over two runs (SDDs first, FD later) ends identically**; `source_changed` when an active file changes during build (hook edits the file) aborts with sources intact and no pack in `packs/`; **an aborted transaction followed by the same request yields the same `sequence` values (N10)**; `too_many_items` at 2,001; pack with lowered limits splits into several packs, items never split; unfinished journal makes `pack` and `repack` refuse (`journal_unfinished`); a 1 MiB + 1 zero-filled file packs (Store fallback) and resolves; an item of **two sparse 20 MiB members** (each within `MaxMemberBytes`; the Store fallback gives a pack above 32 MiB) exercises `max = MaxPackBytes` for `HashFile`/`Remove` in `tmp/` with the real constants (N11, N-B2), and its `Remove` of the own tmp pack on an induced abort appears as the one allowed `remove.hash`; **after the one-run FD prune the directories `fd/<FD>/sdd/` and `fd/<FD>/` are both gone (N-B3)**. At least 45 cases. |
| **Lock discipline (C1)** | Built on the 005A seam (`Kit.Trace`, `withVault`, `readArchive`, `txRemove`, second-handle probes with a 50 ms context; no wrapped store). (1) **Static**: 005A's `go/ast` test runs over 005B's files too: no direct `WithLock`, `WithNamedLock`, `HashFile`, `OpenRead` or `Remove` call outside `lock.go`. (2) **Trace**: during `Pack`, `Repack` and `Recover`, between `vault.begin` and `vault.end` there is no `hash`/`open` of a path under `archive/packs`, `archive/tmp`, `archive/retired`, `archive/quarantine` or `archive/catalog`; `remove.hash` of a path under `archive/tmp/<txn>/` occurs **only** inside `abort.tmp_clean` or `recover.tmp_clean` and **never in a happy-path run** (zero events asserted over 20 happy runs); every `vault.begin` lies inside an `archive.begin`/`archive.end` pair (lock order). (3) **Probe at every hook**: inside each `Kit.Step` point a second `Store` handle with a 50 ms context takes the vault lock where the "Vault lock held" column of section 3 says no (success, then released) and gets `conflict` where it says yes; the archive named lock gives `conflict` at every point; the table and the observation must agree for every point of the table, and the completeness test fails for a point missing from the table. (4) **Inverse test**: the vault lock is held externally and `VerifyPack`, `Resolver.Locate`/`ReadFile`, the prune verification of an item, the repack source verification and the target copy complete within 2 s (they take no vault lock); the same phases with the archive lock held externally from another handle are not reachable (`conflict` on entry). (5) **Exact count** (decision 21): the number of `vault.begin` events of a `Pack` equals `7 + e + m` for N = 1, 10, 100 items, `Prune` false and true, 1 and 3 packs. |
| **Prune order (C1)** | `PruneOrder` unit test (`sdd:` before `fd:` before `legacy-fd:`, identity order within kind, independent of input order); recovery J-P11 uses the same function (a crash after the first SDD file removal and after the FD's first removal both converge to the uninterrupted tree). |
| **Journal rows (C2)** | One named test per row J-P1 ... J-P14 (including **J-P9c**), J-R1 ... J-R9 (with **J-R3b**, mixed `tmp/`/`packs/` targets) and J-O1 ... J-O7 of section 5, each building the exact disk state of the row (by running to the point, or planting files for rows that need an external state: damaged pack, missing pack, moved index) and asserting the stated recovery, the final journal state and the invariants. **J-P9c: a planted catalog file with different bytes and a planted index with different bytes each end `aborted` with the foreign file untouched, the own files in `quarantine/<txn>/`, and a repeated `pack` then succeeds (decision 8, N6).** **Catalog byte identity (B5): for a crash after each `pack.commit.after_item`, `Recover` writes catalog bytes byte-identical to the uninterrupted run (same sequence, terminal, `archived_at`, `txn`, files); a journal whose item revision does not equal the manifest rebuilt from the pack members takes J-P9c.** **N-C ordering** (a pack awaiting its index in `published` state with a second, orphan pack present: the first is completed, only the orphan goes to `retired/`; reversing the order in code makes the test fail); two unfinished journals finished in txn order; `journal_corrupt` stops only that journal; **index moved without its pack** (J-R7) and **pack moved without its index** (J-O1); **J-O7: with one `journal_corrupt` journal that owns a pack awaiting its index, the sweep leaves that pack and an unrelated orphan pack in place, reports `sweep_skipped`, and J-O4/J-O5/J-O6 still run; after the journal is replaced by a valid one and `Recover` runs again, the sweep proceeds; repack index bytes recovered at J-R3/J-R3b equal an uninterrupted run (decision 5)**. Every transition in the table of section 2 is exercised and every illegal one is `journal_state`; `Replace` with a stale `expected_revision` is `journal_conflict`; a journal at the worst-case size (decision 6: 2,000 items, 2,000 packs, 500 notes) is written, read back and asserted `<= 1,650,000` bytes and `< 2 MiB`, and a 2 MiB + 1 plan is refused with `document_too_large` before anything is written. |
| **Crash (C3)** | FD acceptance 4. Scenarios S1 (SDD + FD + legacy FD, `--prune`, lowered `MaxMembers` so two packs), S2 (`restore` plus `catalogued`), S3 (repack of three packs into two), S4 (recover itself), **S5 (aborting runs, review N-B4):** (S5a) a hook at `pack.build.after_pack` changes one active source so publish ends in `source_changed` and the abort path runs (`pack.abort.after_action` fires per move and removal; the crash index runs through every abort action), (S5b) a hook at `pack.published.after_journal` plants a foreign catalog file with different bytes so commit takes the J-P9c conflict abort, (S5c) a hook at `repack.published.after_journal` rewrites one new index without a member so the safety check ends in `retire_unsafe` and `repack.abort.after_action` fires. For each, a recording pass lists the ordered calls of `Kit.Step` and the `FaultHook` points; then **one run per call index** `k` crashing at call `k`, followed by `Recover` and the invariants: (I1) no content loss: every source file is active with the same digest or readable through the catalog with the same digest; (I2) every journal is `done` or `aborted`; (I3) no pack without an index and no index without a pack in `packs/`; (I4) `Verify{Deep}` reports no error; (I5) a second `Recover` is a no-op byte for byte; (I6) re-running the same `Pack` request ends with the same catalog set as an uninterrupted run (compared after normalizing `txn`, `archived_at`, pack names); (I7) no `.tmp-*` and no `tmp/<txn>/` of a terminal journal. A completeness test fails when a point in the table of section 3 is never reported or a reported point is not in the table. At least 60 distinct crash runs across S1-S5 (the recording passes list at least 24 calls for S1, 14 for S3 and 6 abort actions across S5a-S5c). Point completeness holds because S5 reports `pack.abort.after_action` and `repack.abort.after_action` and S3 reports every `repack.retire.*` point; no point is waived. |
| Race (C3) | Cross-process (helper child, 25 iterations each, file-barrier synchronization): two `pack` processes for one item: exactly one pack, one catalog item, one journal `done`, `Verify` clean, and the second process ends with **either a no-op (finds everything catalogued) or `conflict` after the lock wait (the helper passes the loser a 1 s context deadline, review N-B8, so an iteration costs about a second; the nominal 15 s is not waited); both are accepted, exactly one winner (N3)**; `pack` paused at `pack.build.after_pack` while another process runs `Recover` (waits for the lock, then changes nothing or returns `conflict`) and while a third process writes to the vault (the vault lock is free during build: the write succeeds); pack crashed, then two processes run `Recover`: one does the work, the other finds nothing; `Recover` versus `Verify` (005A) serialize on the archive lock. |
| Scale (C3) | FD acceptance 9, transaction part: **2,000 archived items across several packs**: 2,000 synthetic closed legacy FDs (an FD file plus two SDD files each) packed with `--prune` in one transaction with default limits (6,000 members, at least 3 packs, each pack at most 2,000 members, each index under 2 MiB, journal under its computed bound of decision 6); resolve all 2,000 through one `Resolver` and through one 2,000-item release: pack SHA-256 computed once per pack (counted), indexes parsed once each, every file digest verified; active vault holds no archived file afterwards; peak heap growth during the pack and the resolution stays under 128 MiB (`runtime.MemStats`); the same with a lowered `MaxTotalBytes` splitting by size; a `Repack` of those packs into fewer packs keeps every item resolvable. A streaming test packs four 32 MiB incompressible members with heap growth under 64 MiB (skipped under `-short`). |
| **E2E-1 (C3)** | Full library-level scenario, the release instruction, in `internal/archive/e2e_test.go` using the real `contract`, `records` and wired derived libraries and the **real `Pack`/`Repack`/`Recover`**, not fakes. Every revision used in a step exists when the step uses it (review B-B2). **(1) Setup:** an approved paired FD with two SDDs; SDD-001 driven through a failed attempt, a rejected decision, a contract update, ready again, a delivered attempt with review, acceptance and finalization; SDD-002 cancelled; the FD closed; **two closed legacy FDs**: `L1` (with a threat model) and `L2` (plain, three plain Markdown files: FD file and two `sdd/<ID>/` files in `done`). **(2) First transactions:** `Pack{SDD-001, SDD-002, FD, L1, Prune: true}` in one run (pack P1: the FD is collected with the SDDs in the `Selection`, active files gone including `fd/<FD>/sdd/` and `fd/<FD>/`, `Archived` answers with revision and terminal, listings and `status` inputs stay consistent, the FD stays `closed`); then `Pack{L2, Prune: false}` (pack P2): **`L2` stays active on purpose, its revision 1 is archived and its files remain editable**. **(3) Locate and read by identity and revision:** `Item("sdd:FD-x/SDD-001@<rev>")` and without revision; read `finalization.json`, the FD Markdown, the `L1` file and the **superseded consumed contract snapshot** (`attempts/<first>/contract/SDD-001.json`), each digest equal to the catalog digest. **(4) Releases:** two release indexes (`r-1`, `r-2`) citing the same item revisions (SDD-001, FD, `L1`, `L2` revision 1); resolve and read through each. **(5) Archive rotation with real revisions:** (5a) edit one body line of an active `L2` file (status unchanged): `L2` revision 2; `Pack{L2, Prune: false}` makes pack P3 with `sequence` 2. (5b) `Repack{All}` of P1, P2, P3 into one pack P4: the old packs and indexes are in `retired/<txn>/` (not deleted), every item resolves and reads again by `identity@revision` and through `r-1` and `r-2`, the release index bytes are unchanged, and `L2` revisions 1 and 2 **resolve independently inside the one pack P4**. (5c) edit the still-active `L2` file again (revision 3 after revisions 1 and 2 exist): `Pack{L2, Prune: true}` makes pack P5 (`sequence` 3, files pruned); `L2` without a revision resolves to revision 3 (greatest `sequence`, no finalized terminal), the three revisions resolve independently, and `Repack{All}` of P4 and P5 into P6 keeps all three resolvable, with P4 and P5 under `retired/<txn>/`. **(6) Interrupted transactions, exact outcomes per the recovery table (B4, N-B9).** Each case uses a **fresh closed legacy FD** (`X1`..`X9`, created for the case) and is interrupted by a `Step` error, then `Recover` runs, then the checks. `Prune` is stated per case: **with `Prune: false` the active sources are intact before and after recovery; with `Prune: true` recovery rolls forward and completes the prune (J-P11), so the sources are gone afterwards and the item resolves.** Cases: `X1` `planned` (`pack.plan.after_journal`, Prune false) and `X2` `planned` (`pack.build.after_pack`, Prune false): **aborted** (J-P1), sources intact, the item does **not** resolve, a repeated `Pack` then resolves it; `X3` `built` with packs in `tmp/` (`pack.built.after_journal`, Prune false, J-P2); `X4` `built` with packs in `packs/` (`pack.publish.after_rename`, Prune false, J-P3); `X5` `published` (`pack.published.after_journal`, Prune false, J-P8); `X6` mid-commit after an index (`pack.commit.after_index`, Prune false, J-P9) and `X7` mid-commit after an item (`pack.commit.after_item`, Prune false, J-P9); `X8` `committed` (`pack.committed.after_journal`, **Prune true**, J-P10/J-P11); `X9` mid-prune (`pack.prune.after_file`, **Prune true**, J-P11): `X3`..`X9` are **rolled forward**: the journal is `done`, the item resolves by identity@rev and through a release created afterwards, and the active sources are intact for the Prune-false cases and gone after recovery for `X8` and `X9`. **Interrupted repack:** fresh closed legacy FDs `Y1`..`Y4` are packed one per pack (`Pack{Yn}`, Prune false, four packs); `Repack{Packs: [Y1's pack, Y2's pack]}` is interrupted at `repack.retire.after_index_move` (**an index moved to `retired/` without its pack, J-R7**), and `Repack{Packs: [Y3's pack, Y4's pack]}` at `repack.retiring.after_journal` (J-R6); `Recover` after each: journal `done`, the pack follows its index into `retired/<txn>/`, every item including `Y1`..`Y4` and everything of steps (2)-(5) resolves and reads through `r-1` and `r-2` again; the **pre-existing release indexes are byte-unchanged** throughout. **(7)** A new `Store` and `Resolver` (a new process in effect) read every item and both releases with digest checks; `Verify{Deep}` is clean (no `retired/` or `quarantine/` error, no unfinished journal). |
| Regression | `go vet ./...`, `gofmt -l` clean on owned files; `go test ./...` on Go 1.25.14; `go test ./internal/archive/ ./internal/mcp/ ./cmd/...` on Go 1.27.4; `go test -race ./internal/archive/`; statement coverage of every new file >= 85%; `GOOS=windows`, `linux`, `darwin` `go vet ./...` (a test confirms mutations return the unsupported-platform error on a non-darwin/linux stub); the deletion grep test of Constraints (it lists the own-tmp `txRemove` sites of decision 20 as allowed); 005A's static lock test passes over 005B's files; `go.mod`/`go.sum` unchanged; legacy tests unchanged; no 005A file modified (diff check in the Work Log). |

## Acceptance Criteria

- [ ] AC-1: pack follows the journal table; the index is the commit marker; catalog
  items are create-once; the plan, build, publish, commit and prune steps follow the
  lock discipline of decision 1 (no archive-content hashing under the vault lock),
  asserted by test through the 005A trace seam, with the single documented exception
  of own-tmp-pack removal on abort and recovery paths (decision 20), and the exact
  vault-lock count of decision 21.
- [ ] AC-2: prune removes only digest-verified catalogued files in the order of
  decision 3; an FD archived with its SDDs in one run is fully pruned in that run;
  write-denied and changed files are kept with their warnings.
- [ ] AC-3: repack and retire follow section 4 (index first, never deleted); every
  journal row (J-P1 ... J-P14 including J-P9c, J-R1 ... J-R9 including J-R3b, J-O1 ... J-O7) recovers
  as specified; a conflicted journal is resumable by `recover` and never stuck; **every
  crash call index recovers with no loss of active or archived content** (FD
  acceptance 4).
- [ ] AC-4: recover finishes unfinished journals before the orphan sweep (N-C),
  rebuilds catalog items from verified pack members with byte identity and the
  manifest-digest check (B5), quarantines and retires as specified, never deletes
  beyond the Constraints list, and a second recovery is a no-op.
- [ ] AC-5: concurrency rows pass (two pack processes with one winner and `conflict`
  or no-op for the loser, pack versus recover, recover versus verify) with valid state
  (FD acceptance 3, `archive pack`).
- [ ] AC-6: scale and limits (FD acceptance 9, transaction part): 2,000 items across
  several packs packed and pruned in one transaction, journal at its computed worst
  case (about 1.6 MB) under 2 MiB, thresholds of the Scale row.
- [ ] AC-7: E2E-1 passes with the outcomes of step (6) exactly as the recovery table
  states and demonstrates locate/read by identity and revision, through release
  indexes, after rotation (repack and retire) and after interruption and recovery of
  both a pack and a repack (including an index moved without its pack).
- [ ] AC-8: coverage and toolchain thresholds met; no file outside the owned list
  changed; no 005A file modified; `go.mod`/`go.sum` unchanged.

## Context

- [ ] `.forgia/fd/FD-012-contracts-results-archive.md` (section 8 in full including
  the journal table, repack, deletion list, lock order; acceptance 1, 3, 4, 5, 9;
  review state refinements)
- [ ] `operations/forgia/contracts-results-archive-mandate.md`, section "Explicit
  release instruction" (locate and read by identity/revision and release indexes,
  references valid after rotation, recovery after an interrupted transaction)
- [ ] `operations/forgia/contracts-results-archive/reviews/sdd005-r1-review.md` (B2,
  B3, B4, B5, N3, N4, N5, N6, N10, N11, N12) and the former draft
  `.forgia/sdd/FD-012/SDD-005-archive-core.md`
- [ ] review notes `fd012-r2-gate1.md` (B13, BLOCK-4, N-6), `fd012-r3-gate1.md` (N-C,
  N-F, N-H), `fd012-r4-gate1.md` (N-C, N-F, N-H, O-6, O-7) in the same reviews folder
- [ ] `.forgia/sdd/FD-012/SDD-005A-archive-read.md` (the exported functions of its
  Interfaces 5, the schemas, ZIP rules, packability, the test-only builder)
- [ ] `.forgia/sdd/FD-012/SDD-001-store-extensions.md` and `internal/vault/store_ext.go`,
  `store_named_lock.go`, `store_fault.go` (`CreateStream`, `CreateStreamUnlocked`,
  `OpenRead`, `HashFile`, `Remove`, `RemoveTemps`, `RenameNoReplace`, `RenameReplace`,
  `Mkdir`, `RemoveEmptyDir`, `WithNamedLock`, fault points; note `OpenRead`/`HashFile`
  refuse `max <= 0`)
- [ ] `.forgia/sdd/FD-012/SDD-002C-lifecycle-and-bundle.md` (decision 1 and 11, the
  `sequence` wording refined by decision 4 here)
- [ ] `.forgia/sdd/FD-012/SDD-004-attempt-records.md` (finalized state, temp leftovers,
  attempt layout used by E2E-1)

## Escalation and out of scope

- A needed change in a 005A file, or in a 001, 002A/B/C, 003 or 004 file (a missing or
  renamed export, a records or contract rule that contradicts a transaction rule):
  stop and report to the coordinator (route: designer); never edit it.
- A primitive of SDD-001 that cannot give a stated guarantee (for example
  `CreateStreamUnlocked` rejecting the archive-lock context, `RemoveEmptyDir` on a
  directory with only `.tmp-*`, a second `Store` handle that cannot probe the vault
  lock inside a `Step` hook, or `Tx.Remove` hashing under the vault lock for a pack
  above `MaxPackBytes`): stop (route: designer); never weaken journal guarantees.
- The coordinator may prefer a different choice for decisions 3, 8, 12 or 14; a change
  is a documented edit of this SDD, not an executor judgment.
- Legacy output would change in a vault without archive files: stop (designer).
- A human decision (for example deleting retired or quarantined packs, or releasing a
  quarantined pack): route human. Forgia never deletes them.
- At most two correction cycles after independent review before escalation.

**Hand-off to SDD-006 (surfaces).** Library functions and view keys of section 1 (with
005A's) are the contract: `forgia archive pack|recover|repack` (with 005A's
`verify|resolve|extract|release`). `pack`, `repack`, `recover` are CLI-only (no MCP
tools). The SDD-003-owned edits (`precondition_failed` for archived IDs, archived
counts in `forgia status`) are SDD-006's, recorded by the coordinator (005A decision
15). **O-7 confirmation:** under the planning snapshot rule `journal/`, `catalog/`,
`releases/` and `archive/.archive.lock` keep content hashing; `packs/`, `retired/`,
`quarantine/` and `tmp/` are path, size and mtime only.

**Hand-off to SDD-007 (documentation).** `pack` (selection, prune, order and the
one-run full prune of a feature, refusals with rule IDs, `restore`/`catalogued`,
`prune_kept_*` warnings), `recover` (journal rows, orphans, quarantine, retired, never
deleted; a conflicted pack is recovered by `recover` into `aborted`, then repeat
`pack`), `repack`, the transient window of an interrupted prune, the lock behavior
(vault writers wait only for short steps; `pack` and `verify` wait up to 15 s for each
other), and the doc examples that the E2E suites exercise.

## Constitution Check

- [x] Approved FD revision and review provenance recorded (FD-012 r4, Gate 1).
- [ ] Tests specified for every behavior (Test Requirements).
- [ ] Fail-closed: refusal as a whole on blockers, create-once files, digest-checked
  deletion and reads, recovery that stops on corruption instead of guessing, no
  deletion outside the listed set (tick the unticked boxes on acceptance).
- [ ] No hardcoded secrets; no new dependency.

---

## Work Log

> Commit identifiers in this Work Log refer to the local development and audit
> history of FD-012. The public repository carries FD-012 as one release commit,
> so these identifiers are not published and have no public link.

### Agent

- Executor: Claude Sonnet 5.5 (AI), sole implementer, checkpoints C1 and C2.
- Started: 2026-12-05
- Completed:

### Decisions

- Coordinator, before handoff (review sdd005ab-r2, ACCEPT WITH NOTES): error
  classification uses only `archive.RuleOf(err)` from 005A; limits come only
  from `Kit.EffectiveLimits()`. J-P2 rebuilds the `Selection` from the journal
  items. The third E2E-1 edit must produce new content (a new item revision).
- Coordinator, run decisions (binding): an existing pack is verified against its
  recorded `pack_sha256`; a pack is never rebuilt expecting identical bytes
  (Go's deflate output differs between toolchains, so the Store fallback
  differs); recovery rebuilds catalog items from verified pack members. When
  merging candidates the blockers are grouped by identity (candidates in
  identity order, each candidate's blockers in 005A `SortBlockers` order).
- C1, abort rule: a failure with a rule ID (`archive.RuleOf`) other than
  `journal_conflict` and `journal_state` aborts the transaction (decision 9); an
  error without a rule (I/O, context, a simulated crash from a Step or Fault
  hook) leaves the journal for recovery with no cleanup. A failure inside the
  abort itself returns the original error and leaves the journal for recovery.
- C1, `restore` and `catalogued` journal items carry the sequence, terminal,
  contract revision and `archived_at` of the existing catalog item; only `new`
  items take `archived_at` from `Now` and a fresh sequence.
- C1, the journal `committed` replace runs inside the commit closure (so the
  count of decision 21 is `7 + e + m`); the `published` replace runs in the same
  closure as the removal of the empty `tmp/<txn>/`. A `tmp/<txn>/` that is not
  empty at that point is left for recovery (row J-O5), never an error.
- C1, `PackResult` has one field more than section 1 (`Prune`), used by
  `PackView` (`prune` key). `ItemResult.Pruned` means no file of the item was
  kept or unverified; a `prune_residue` directory does not clear it.
- C1, `Verify` of a pack under the vault lock never happens: the source check of
  publish and the compare of repack sources are split so that archive content is
  hashed outside the vault lock only.
- C1, a prune finding is a warning of the result and a journal note
  (`<rule>: <path or identity>`, at most 500 notes of 512 bytes), written with
  the `done` transition.

- C2, `Repack` verifies its sources (index valid, `VerifyPack` against the
  index) and the unchanged-source check of publish (pack SHA-256, size, index
  SHA-256 as journaled) under the archive lock only, before the short vault
  lock of the renames (decision 1). A repack whose targets hold exactly the
  member sets of the sources returns `written: false` with the note
  `nothing_to_do` (a result, not an error); `source_invalid` is an error.
- C2, recovery never rebuilds a pack: rows J-P2, J-P3, J-P3b, J-P8 and J-P9
  verify the existing pack against the journal and derive indexes and catalog
  items from the verified members (decision 5); `Recover` reports
  `journal_corrupt` as a journal entry (`from` and `to` both `corrupt`) plus a
  warning, and the sweep reports `index_without_pack`, `pack_without_index`,
  `index_mismatch`, `temp_removed`, `tmp_cleaned`, `tmp_orphan`,
  `unexpected_entry` and `sweep_skipped` as orphan actions.
- C2, in recovery every step point is `recover.after_action` (the `pack.*` and
  `repack.*` points are not reported twice); the lock-held state at each call
  matches the trace (test `TestRecoverLockProbeMatchesTheTrace`).
- C2, J-P9c: after the journal is aborted the sweep (row J-O2) may quarantine a
  foreign index whose pack went to quarantine, with the same bytes; the foreign
  file is never touched by the journal recovery itself.
- C2, `Recover` of a damaged source pack of an aborted repack: the sweep (J-O3)
  quarantines the pack and its index, as the table says.

### Deviations (granted and found)

- GRANTED (coordinator): `internal/archive/collect_legacy.go`,
  `internal/archive/collect_fd.go` and the `collector` struct in
  `internal/archive/packable.go` were edited to memoize `vault.ListFDs` per
  phase: `withLegacyCache(ctx, store)` returns a context whose `Collect` calls
  share one listing (read on first use); the cache is bound to one `Store`
  (another store ignores it), is created per phase (plan collect, publish
  compare, recovery source check) and so is never reused across runs. Tests:
  `TestLegacyListingIsReadOncePerPhase` (reads counted through a counting
  `vault.Reader`: 144 FD file reads unmemoized, 12 memoized, candidates
  `reflect.DeepEqual`, a new phase and a foreign store re-list) and
  `TestPackListsLegacyFDsOncePerPhase`. No other 005A line changed.
- BLOCKER FOUND (needs a coordinator decision, not edited): 005A's
  `TestNoDeletionsOutsideAllowedFiles` (`lock_static_test.go`) greps every
  non-test file of the package except `lock.go` and `extract.go` for
  `RemoveEmptyDir`, `RemoveTemps`, `.Remove(`, ... and cannot pass once the
  transaction files that the SDD itself requires (`abort.go`: own `tmp/<txn>/`
  cleanup; `prune.go`: removal of digest-verified active files and empty
  directories) exist, because 005A has no helper for these two primitives and
  the SDD forbids editing 005A files. The edit that would make it pass is
  one line: add `"abort.go": true, "prune.go": true` to its `allowed` map. The
  edit was attempted and was refused by the permission system, so it is not
  made. 005B's own `TestTxnDeletionsAreTheListedUses` asserts the same
  invariant more narrowly (which file may contain which primitive, exactly one
  `txRemove` call site in `abort.go`).

- FILES OUTSIDE THE OWNED LIST (flag): new test files whose names are not
  `<owned file>_test.go`: `txnlock_test.go`, `txn_unit_test.go`,
  `txn_static_test.go`, `collect_memo_test.go`, `journal_rows_test.go`. All
  belong to this SDD's tests; `collect_memo_test.go` tests the granted 005A
  edit. No other file changed: no `go.mod`/`go.sum` change, no edit in
  `internal/vault`, `contract`, `records`, `guardrails`, `mcp`, `cmd`.
- The 005A edits of the run are exactly `collect_legacy.go`, `collect_fd.go` and
  `packable.go` (the grant); `git diff <base> --name-only` lists no other 005A file.

### Output

Commits: C1 `feat(FD-012): SDD-005B checkpoint C1 pack transaction`, C2
`feat(FD-012): SDD-005B checkpoint C2 repack and recover`.

Files: `journal`, `plan`, `pack`, `build`, `publish`, `commit`, `prune`,
`abort`, `txnerrors` (C1), `repack`, `recover` (C2), `view_txn` (`PackView`,
`RepackView`, `RecoverView`); tests `pack_test`, `prune_test`, `txnlock_test`,
`txn_unit_test`, `txn_static_test`, `collect_memo_test`, `journal_rows_test`,
`repack_test`, `recover_test`, `fixtures_txn_test`. 110 test functions (plus their
table subtests). C3 (crash runs per call index, race, scale,
E2E-1) is not started; the repack crash-per-call-index test and the
recovery-crash test of this checkpoint are C2 sanity runs only.

Gates at the end of C2 (Go 1.25.14 = `env -u GOROOT GOTOOLCHAIN=local
<mise go 1.25.14>`, Go 1.27.4 = the same with the Homebrew go):

| Gate | Result |
|---|---|
| `gofmt -l internal/archive` | exit 0, no output |
| `go vet ./...` (1.25.14) | exit 0 |
| `GOOS=linux go vet ./internal/archive/...` | exit 0 |
| `GOOS=windows go vet ./internal/archive/...` | exit 0 |
| `GOOS=darwin go vet ./internal/archive/...` | exit 0 |
| `go test -count=1 ./...` (1.25.14) | exit 1: every package ok except one failing test, 005A's `TestNoDeletionsOutsideAllowedFiles` (see the blocker above) |
| `go test -count=1 ./internal/archive/... .` (1.27.4) | exit 1: the same single test |
| `go test -race -count=1 -timeout 60m ./internal/archive/...` | exit 1: the same single test (about 14 minutes) |

The same three test gates were run at the end of C1 on the C1 commit with the
same single failure. No other test fails on either toolchain. Because of that
one 005A guard test no gate line is exit 0, so neither "C1 green" nor "C2
green" is claimed; the coordinator can make the one-line allowlist edit
(`"abort.go": true, "prune.go": true` in the `allowed` map of
`lock_static_test.go`), after which the gates are expected to be exit 0.

Statement coverage per 005B file (all 005B tests, `-run` of their names):
`abort.go` 85.7%, `build.go` 93.1%, `commit.go` 97.9%, `journal.go` 96.3%,
`pack.go` 92.8%, `plan.go` 91.3%, `prune.go` 91.0%, `publish.go` 89.7%,
`recover.go` 85.3%, `repack.go` 86.7%, `txnerrors.go` 100%, `view_txn.go` 100%.

Acceptance rows: C1 rows (unit, lock discipline 1 to 5, prune order) and C2 rows
(J-P1 ... J-P14 with J-P9c, J-R1 ... J-R9 with J-R3b, J-O1 ... J-O7, byte
identity of catalog and indexes, N-C ordering, transition table, worst-case
journal size) pass. AC-1 to AC-4 are demonstrated for C1 and C2; AC-5 to AC-8
belong to C3 or to the final acceptance.

### C1/C2 review r1 minors

Four minor findings of the independent C1/C2 review are fixed, each with a test
that fails on the previous code (`internal/archive/r2_minors_test.go`):

- Blockers of a refused explicit request are grouped by identity and ordered by
  identity across kinds (`fd:`, `legacy-fd:`, `sdd:`):
  `TestPackExplicitBlockersGroupedInIdentityOrder` (exact list).
- Prune re-checks that the FD `sdd/` folder is empty inside the item vault lock;
  a folder added in between keeps the FD files (`prune_deferred`):
  `TestPruneRechecksSDDFoldersInsideTheItemLock`.
- Build reports `source_changed` only for a missing source or a member mismatch
  (constant `ruleMemberMismatch`); any other not-found stays an I/O error:
  `TestBuildMissingSourceIsSourceChanged`,
  `TestBuildFailureMapsOnlyASourceProblemToSourceChanged`.
- Recovery reports `tmp_cleaned` only when the `tmp/<txn>` directory is gone; a
  kept directory is reported through its `unexpected_entry` rows:
  `TestRecoverReportsTmpCleanedOnlyWhenTheDirectoryIsGone`.

The 005A guard `TestNoDeletionsOutsideAllowedFiles` still fails as before; every
other test passes on Go 1.25.14 and 1.27.4, and the race run of the new and
related tests passes.

### Coordinator ownership exception: 005A deletion guard

GRANTED (coordinator, on the independent C1/C2 review finding 2): one scoped edit
of the 005A-owned `internal/archive/lock_static_test.go`. `abort.go` and
`prune.go` join the allowlist of `TestNoDeletionsOutsideAllowedFiles`, because
this SDD requires removals there (own `tmp/<txn>/` content, digest-verified
active files and their empty directories) and 005A has no helper for them. The
grant is conditional on the narrower `TestTxnDeletionsAreTheListedUses`, which
stays and limits each file to its listed primitives (`abort.go`: `RemoveTemps`,
`RemoveEmptyDir`, one `txRemove(` call site; `prune.go`: `RemoveEmptyDir`,
`txRemove(`). Every other file of the package stays under the original guard.
No other deletion permission is widened.

### Coordinator acceptance: checkpoints C1 and C2 (2026-12-06 12:13 CET)

C1 (93cc45d) and C2 (08a3cb2), with the review minors (7d9a37d) and the guard
exception (d2d708a), are ACCEPTED. Independent reviews r1 and r2: accept with
notes. Coordinator gates on d2d708a, exit 0 each: build, vet, gofmt, removed
commands, `go test -count=1 ./...` on Go 1.25.14 and 1.27.4, `go test -race` on
`internal/archive` (844 s). Four deletion mutations in scratch copies are caught
(`os.Remove(` or `RemoveTemps` in prune.go, a second `txRemove(` in abort.go by
`TestTxnDeletionsAreTheListedUses`; `os.Remove` in repack.go by both guards).
The line of the r1-minors entry saying the 005A guard still fails is superseded:
it passes since d2d708a. Carried into C3: widen this SDD's static deletion
needles, scan every non-test file for `txRemove(`, count the prune sites, and
state that an in-lock deferral still takes one prune lock. Status stays
in progress until C3.

### C3 (crash, race, scale, scenario) and carried notes

Spec check at the start of C3: the sections above this Work Log hash to
`deff4bc7...a07` at 465c17e and at every earlier commit (unchanged); the whole file
at 465c17e is `2805b277...27b3` (the contract part is unchanged since the
`4d099e37...b2` version, only Work Log entries were added).

Files (all in the owned list): `crash_test.go`, `race_test.go`,
`helper_child_test.go`, `scale_test.go`, `e2e_test.go`, plus the widened
`txn_static_test.go`. One production change (below) in `abort.go` and `recover.go`.

**Crash (C3).** `TestCrashRunsPerCallIndex`: `Kit.Step` and the SDD-001 `FaultHook`
are numbered as one sequence; a recording pass per scenario, then one run per call
index (340 runs in the full run; under `-short` a stride of about 12 runs per
scenario). Recorded calls and runs: S1 103, S2 37, S3 45, S4 63 (Recover itself),
S5a 17, S5b 39, S5c 36; abort actions (`*.abort.after_action`) S5a 2, S5b 4, S5c 4
(10 in total, at least 6 required); S1 and S3 exceed the 24 and 14 required. Each
run checks I1 (no loss, against the source baseline taken before the run, through
the real `Resolver`), I2 and I3 (`assertClean`), I4 (`Verify{Deep}`), I5 (a second
`Recover` leaves the tree digest unchanged), I6 (the repeated request ends with the
catalog set of an uninterrupted run, normalized: `txn`, `archived_at`, pack names
removed, pack members compared as a set; for S5a the reference is the run with the
edit applied up front when the hook fired) and I7 (no `.tmp-*` in the vault, no
`tmp/<txn>/`). The completeness test fails for a point of the table of section 3
that no recording pass reported and for a reported point outside the table: every
point is reported (S5 reports `pack.abort.after_action` and
`repack.abort.after_action`, S3 every `repack.retire.*`), none is waived. Pack bytes
are never compared (deflate output is toolchain-dependent): packs are verified
against their recorded `pack_sha256`.

**Production fix (found by the C3 crash rows).** A crash inside the conflict abort
(S5b: `pack.abort.after_action`, after the own index moved to `quarantine/<txn>/`)
left a journal that `Recover` could not finish: `recoverPublished` saw no index,
created it again, met the same `catalog_conflict` and failed on the second move
because the target already existed in quarantine (`conflict: target already
exists`); every later `Recover` failed the same way, a stuck journal against decision
8 and AC-3. Fix: `recoverPublished` first asks `abortUnderWay` (an own index or pack
of the journal already in `quarantine/<txn>/`) and then finishes the abort
(row J-P14 path, reason `recovered an interrupted abort`) instead of committing
again. Test `TestRecoverResumesAnInterruptedConflictAbort` fails before the fix
(`recover after a crash inside the abort: conflict: target already exists: file
exists`, subtest "crash at abort action 1") and passes after; the S5b crash runs
at calls 29 and 33 failed the same way before.

**Clarifications for the coordinator (no contract section edited).**

- I4 at S2 and S5b: between `Recover` and the repeated request `Verify{Deep}` reports
  `item_unresolved` errors by design (S2 starts with a lost pack; S5b leaves the
  foreign catalog file whose pack was quarantined, decision 8: the repeated `pack`
  restores it). The crash tests allow only that rule before the repeat and require a
  fully clean `Verify` after it; all other scenarios are strictly clean at I4.
- Spec line about deferred items: an in-lock deferral (`prune_deferred` decided inside
  the item's prune lock because an `sdd/` folder appeared since the pre-lock check,
  the r1 minor fix) still takes one prune vault lock, whereas the text says deferred
  items take none; only the pre-lock deferral takes none. The exact count of
  decision 21 therefore holds with `m` = the number of items whose prune lock is
  taken, including in-lock deferrals.
- Test duration: the full archive run (non-short) takes about 432 s on Go 1.25.14
  (358 s on Go 1.27.4), below the default 10 min `go test` timeout. To get there the
  C3 tests that do not measure the heap run in parallel (`t.Parallel`): the crash
  scenarios, the race rows and the two 2,000-item tests. The heap bounds of the scale
  tests are measured while those run together, so they include the garbage of the
  others (about 42 to 50 MiB observed against the 128 MiB bound; 18 MiB when run
  alone); the 32 MiB streaming test stays serial and runs before the parallel group.
- Helper polling: the helper child and the parent poll barrier files with a 2 ms sleep
  (no wall-clock decision depends on it); the only deadline is the 1 s loser deadline
  of the race rows, implemented as a cancel when the archive lock was not taken
  within 1 s.

**Race (C3).** `TestRaceTwoPackProcessesForOneItem` (exactly one `written=true`,
the other a no-op or `conflict`; one pack, one index, one catalog item, one journal
`done`, `Verify` clean, 25 iterations), `TestRacePackPausedWhileRecoverAndAVaultWriteRun`
(pack paused at `pack.build.after_pack`; a vault write from a third process succeeds
meanwhile; `Recover` gets `conflict` after 1 s on even iterations and waits and then
changes nothing on odd ones; 25 iterations), `TestRaceTwoRecoverProcessesAfterACrashedPack`
(one `journals=1`, the other `journals=0 orphans=0`; 25 iterations),
`TestRaceRecoverVersusVerifySerializeOnTheArchiveLock` (a recovery paused at
`recover.after_action`; `Verify` gets `conflict` or, after the resume, a clean result,
never the transient state; 25 iterations). Under `-short` each runs 2 iterations.

**Scale (C3).** `TestScaleTwoThousandItemsDefaultLimits`: 2,000 synthetic closed
legacy FDs (6,000 members), `All` with `Prune`, default limits: 4 packs (at most
2,000 members each, 1,998 in the first three), largest index 441,809 bytes, journal
601,428 bytes (bound 1,650,000), the active vault holds no archived file; every item
resolved and read through one `Resolver` (index set loaded once, each pack hashed
once: `resolve.pack.hash` 4 for 4 packs), one 2,000-item release resolved through
`CreateRelease` and a second `Resolver` (each pack hashed twice in total, once per
`Resolver`); the transaction hashes each pack exactly twice, `verify.pack.hash` once
(publish) and `resolve.pack.hash` once (prune), plus `collect.hash` 12,000 (6,000 files
twice, plan and publish compare, under the vault lock as decision 1 states). Heap
growth 18 MiB for the pack and 11 MiB for the resolution when run alone (42 and 22 MiB
in the parallel full run), 13 MiB for the release. Pack phase about 60 s alone.
`TestScaleTwoThousandItemsLoweredTotalBytesAndRepack` (`MaxTotalBytes` 40,000):
12 packs, 6,000 members, largest index 114,950 bytes, journal 603,324 bytes, each
pack within the byte limit; a `Repack` of the 12 packs into 4 keeps every item and the
release resolvable, release bytes unchanged (skipped under `-short`).
`TestScaleStreamingFourBigMembers`: four 32 MiB incompressible members (a paired FD
folder), packed with prune and streamed back by digest; heap growth 3 to 4 MiB for the
pack and 0 MiB for the read, packs 134,278,341 bytes (skipped under `-short`).

**E2E-1 (C3).** `TestE2E1ReleaseInstructionOnTheRealTransactions` on the real
`contract`, `records` and wired derived libraries and the real `Pack`, `Repack` and
`Recover`: (1) setup (failed attempt `a-0` with a rejected decision, a contract
update, ready again, delivered attempt `a-1` with review, acceptance and
finalization, `SDD-002` cancelled, the FD closed, closed legacy `L1` with a threat
model and plain `L2`); (2) `Pack{SDD-001, SDD-002, FD, L1, Prune}` as P1 (files, `sdd/`
and `fd/<FD>/` gone, `Archived`, listings and counts consistent, the FD terminal
`closed`), `Pack{L2}` as P2 with `L2` still active; (3) read by `identity@revision`
and by identity (finalization, FD Markdown, `L1` file, the superseded contract
snapshot of `a-0`, digests equal to the catalog); (4) releases `r-1`, `r-2`; (5a) `L2`
edited: revision 2, P3, `sequence` 2; (5b) `Repack` of P1, P2, P3 into P4, old
packs and indexes under `retired/<txn>/`, everything resolves by revision and through
both releases, release bytes unchanged, `L2` revisions 1 and 2 resolve inside P4;
(5c) third edit, `Pack{L2, Prune}` as P5 (`sequence` 3), `L2` without a revision
resolves to revision 3, the three revisions resolve independently, `Repack` of P4 and
P5 into P6; (6) interrupted packs `X1`..`X9` with the stated points, `Prune` and rows
(J-P1 twice, J-P2, J-P3, J-P8, J-P9 twice, J-P11 twice) and the interrupted repacks
`Y1`..`Y4` at `repack.retire.after_index_move` (J-R7) and `repack.retiring.after_journal`
(J-R6), the pre-existing releases byte-unchanged and everything resolving after each;
(7) a new `Store` and `Resolver` read every catalog item and both releases, `Verify`
deep without error or unfinished journal. About 5 s.

**Carried notes.** (a) `TestTxnDeletionsAreTheListedUses` needles widened with
`Unlink`, `Rmdir`, `Truncate` (time truncations are stripped first), `Delete(`;
(b) every non-test `.go` file of the package is scanned for `txRemove(` (definition
excluded): the sites are exactly `abort.go` and `prune.go`; (c) the sites are pinned:
`abort.go` `RemoveTemps` 2, `RemoveEmptyDir` 1, `txRemove(` 1; `prune.go`
`RemoveEmptyDir` 1, `txRemove(` 1; (d) the in-lock deferral note above.

Gates at the end of C3 (Go 1.25.14 unless noted; logs in the executor's scratch
directory, exit codes as run):

| Gate | Result |
|---|---|
| `gofmt -l internal/archive` | exit 0, empty |
| `go vet ./...` | exit 0 |
| `GOOS=linux go vet ./internal/archive/...` | exit 0 |
| `GOOS=windows go vet ./internal/archive/...` | exit 0 |
| `go test -short -count=1 ./internal/archive/...` | exit 0, 254 s |
| `go test -count=1 ./...` | exit 0, 434 s (archive package 432 s, default timeout) |
| Go 1.27.4 `go test -count=1 ./internal/archive/...` | exit 0, 360 s |
| `go test -race -count=1 -timeout 90m ./internal/archive/...` | exit 0, 1,574 s (about 26 min) |

The race run is above the 20 min mark the coordinator named: CI time is the
coordinator's decision (the non-race full run is 7 minutes).

### C3 review r1 fixes

1. **Resumed conflict abort (decision 8).** `recoverPublished` takes the resume
   path (an own file already in `quarantine/<txn>/`) with an empty `foreign` set,
   so `quarantineOwn` moved a foreign conflicting index into `quarantine/<txn>/`.
   Choice: byte equality, not re-running the conflict detection. Re-running
   `commit` cannot work on resume (the own pack is already in quarantine, so there
   is nothing to verify at `packs/`, and creating the index again is what made the
   old resume get stuck). `markForeignIndexes` verifies the pack where it is
   (`packs/` or `quarantine/<txn>/`), derives the index the journal implies
   (decision 5) and marks an index in `packs/` as foreign unless its bytes equal
   the derived bytes; an unreadable index or an unverifiable pack also counts as
   foreign, so the doubtful file stays untouched. This matches the recovery table
   (J-P14 moves only the transaction's own files) and decision 8 ("those whose
   bytes equal what this journal derives"). Catalog files are never moved by the
   abort. New test `TestRecoverResumesAnInterruptedIndexConflictAbort` plants a
   foreign index at `pack.published.after_journal`, crashes at each abort action,
   runs `Recover` and asserts: journal `aborted`, own packs in `quarantine/<txn>/`,
   foreign index bytes unchanged and never under `quarantine/<txn>/`, sources
   intact, I2/I3/I5/I7, a repeated `pack` resolving, and a strict deep `Verify`.
   Note: the orphan sweep of the same `Recover` (J-O2) may then move the pack-less
   foreign index to `quarantine/recover-*` and report it; the test accepts that
   place only with the orphan report and identical bytes (a first-hook check of
   the journal phase is not possible, because a resumed abort may fire no hook
   before the sweep). The test fails on 672b560 (the foreign index ends in
   `quarantine/<txn>/`, not reported).
2. **Race row 1 barrier.** Each child touches its own `HELPER_STARTED` file before
   it waits for the barrier; the parent waits for both files and only then writes
   the barrier; the 1 s loser deadline starts after the barrier wait in the child
   (`helper_child_test.go`). The recover race got the same started files. 25
   iterations kept. Verified by the ordering in code and by the passing run; no
   timing assertion exists.
3. **I4 relaxation.** `item_unresolved` before the repeated request is tolerated
   only for the baseline identities (S2: FD-0001; S5b: the planted FD-0007, asserted
   in the hook), through `unresolvedIsBaseline`; unit test
   `TestI4RelaxationOnlyForBaselineIdentities`.
4. **Scale.** `releaseAll` now reads every file of the 2,000-item release and
   checks each digest (`releaseLocated` + `ReadFile`; the pack verification is
   cached, so the hash counts are unchanged).

### Coordinator acceptance: SDD-005B complete (2026-12-06 15:26 CET)

C3 (a50b7d5, 6eb4c7d, 0a8b7da, 672b560) and its review fixes (8addf0b) are
ACCEPTED; with C1 and C2 (accepted at 465c17e) SDD-005B is done. Independent
reviews: C3 r1 accept with notes (two majors fixed in 8addf0b: resumed conflict
abort no longer quarantines a foreign index; CI time handled by the coordinator's
release-prep change), C3 r2 accept with notes, no blocker. Coordinator gates on
8addf0b, exit 0 each: build, vet, gofmt, `GOOS=linux` and `GOOS=windows` vet of
`internal/archive`, removed commands, `go test -count=1 ./...` with the default
timeout on Go 1.25.14 (archive 472 s) and Go 1.27.4 (437 s), `-short` archive
(253 s), `-race` archive (1,755 s). AC-1 to AC-8 are demonstrated. Carried to
SDD-007: document J-O2 quarantining a pack-less foreign index after a J-P9c abort,
and the in-lock prune deferral taking one prune lock. Carried to the release: the
archive package needs more than the default 10 min `go test` budget on slower CI
runners (job and test timeouts raised in the release preparation).

### Retrospective

- The crash rows per call index found the one production bug of C3 (an
  interrupted conflict abort could not be finished by `Recover`); the review then
  found that the resumed abort touched a foreign index. Both are covered by tests
  that fail on the earlier code.
- Pack bytes depend on the Go toolchain; verifying by recorded SHA-256 instead of
  rebuilding kept every recovery path toolchain-independent.
