---
id: "SDD-005A"
fd: "FD-012"
title: "Archive read side: schemas, ZIP, items, catalog, resolution, extraction, releases, verify and catalog Derived"
status: done
revision: 2
fd_revision: 4
agent: ""
assigned_to: ""
created: "2026-12-05"
started: ""
completed: "2026-12-06"
tags: [go, archive, zip, catalog, release-index, json-schema, derived]
---

# SDD-005A: Archive read side

> Parent FD: [[FD-012]], revision 4, Gate 1 PASS WITH NOTES by an independent
> Claude Sonnet reviewer (AI). Reviewed FD content SHA-256:
> `037a804644127cb23c0e5cc78431dd9de42b6b6b3f3c21a56e6a5906dc64779d`.
> First half of the split of the former draft SDD-005 (archive core), made after its
> independent review r1 (`operations/forgia/contracts-results-archive/reviews/sdd005-r1-review.md`):
> 005A is the **read side**, [[SDD-005B]] is the **transactions** (journal, pack,
> prune, repack, retire, recover) and depends on this SDD being accepted.
> Depends on SDD-001 (accepted), SDD-002A/B/C, SDD-003 and SDD-004 being accepted
> and integrated (it uses the exported names of their current drafts: `Canonical`,
> `CanonicalOf`, `Digest`, `ParseStrict`, `Issue`, `PreconditionError`, `Derived`,
> `Env`, `Load`, `LoadLifecycle`, `EnumerateSDDs`, `EffectiveSDD`, `records.Kit`,
> `records.InventoryOf`, `records.Verify`, `records.NewDerived`; a small rename is
> absorbed in this SDD's own files, never by editing theirs). SDD-005B, SDD-006
> (archive commands and MCP read tools) and SDD-007 (documentation) consume this SDD.
> **Revision 2** resolves the independent review r1 of the pair
> (`operations/forgia/contracts-results-archive/reviews/sdd005ab-r1-review.md`:
> A-B1..A-B4, N-A1..N-A7) with the coordinator decisions recorded in decisions 2, 8,
> 21 and 22 and in Interfaces 5 and 6. Revision 2 supersedes the "narrow meta-test
> edit of the count assertions" idea: SDD-004 owns the count conversion.
> Review notes assigned here: r4 O-6 (SDD archived while its FD is active), r3 N-H
> (rejected or abandoned FD with planned SDDs, legacy handling), r3 N-F (worst-case
> index size), r2 N-6, and the user's release instruction (below), read-side part.

## Scope

Implement the read side of FD-012 section 8 (Archive) as a library:

1. the four archive schemas `forgia.catalog-item/v1`, `forgia.pack-index/v1`,
   `forgia.release-index/v1` and `forgia.journal/v1` (all four live here because the
   `schemas/v1` directory, the meta-test edit and the shared-definition test are one
   unit; the journal is only **parsed** here, written by 005B);
2. archive items (paired SDD folder, paired FD, legacy FD), canonical manifests, item
   revisions and the packability rules with precise blockers (read-only `Collect`);
3. ZIP writing (a library used by 005B and by this SDD's test-only builder), ZIP
   safety on read, pack verification (`VerifyPack`) and pack indexes;
4. the catalog (create-once items, reads, selection of a revision), the archive
   lock helper, the step-hook type, `Resolver` (resolution, digest-checked reads),
   extraction outside the vault, `Verify`, `ListItems`, `Counts`, `ArchivedIssue`;
5. **release indexes, including their creation**. Placement decision: release
   creation is one create-once JSON write plus a generated view, needs no journal
   and no pack mutation, and its only lock needs are the archive lock (to serialize
   with `recover`/`repack` and make "resolves now" stable) and one short vault lock
   for the `Create`. It is a read-side feature in effect (it only cites existing
   items) and 005A's read-side E2E needs releases; therefore it belongs here, with
   its two step points `release.after_json` and `release.after_view`;
6. the catalog implementation of `contract.Derived` (`Archived`, `sequence`,
   terminal state) and its wiring by editing the two `derived()` functions that
   SDD-003 hands off.

The user's release instruction is an acceptance condition of the pair
005A + 005B: archive acceptance must demonstrate **locating and reading an archived
FD or SDD by identity and revision and through release indexes, with references
still valid after archive rotation (repack and retire), and recovery after an
interrupted archival transaction.** 005A demonstrates the read half (locate and read
by identity and revision, through release indexes, extraction, a new process) on
archives built by a **test-only pack builder** (Interfaces 12); rotation and
recovery are demonstrated by E2E-1 in 005B on the real transactions. CLI and MCP
evidence repeats it in SDD-006 and SDD-007 on the real binary.

Out of scope: pack, prune, repack, retire and recover and everything with a journal
write (SDD-005B); `forgia archive ...` commands and `archive_get`, `archive_resolve`,
`release_get` MCP tools (SDD-006, `archiveTools()` stays a stub); the
`precondition_failed` for archived IDs in `contract_get`/`fd_get`/`sdd_get` and archived
counts in `forgia status` (decision 15); snapshot treatment of packs (SDD-006); all
documentation (SDD-007); remote storage, signatures, Git history rewriting.

### Owned files (explicitly disjoint from SDD-005B, and from every other SDD except the edits named)

005A owns exactly:

- `schemas/v1/{catalog-item,pack-index,release-index,journal}.schema.json` (new; the
  `embedded.go` of 002A embeds the directory, no edit there).
- **One narrow edit of a 002A-owned test, granted by the coordinator (decision 2):**
  `internal/contract/schema_test.go`, function `TestMetaSchemas`, the array limit
  only (no other line, no other test). The two **count** assertions in
  `schema_test.go` and the root `embedded_test.go` are **not** edited here: SDD-004
  owns their conversion to name checks (decision 2), which lands before this SDD.
- `internal/archive/{doc,errors,limits,ids,types,paths,schema,manifest,lock,step,
  zipwrite,zipread,verifypack,packindex,journaldoc,collect_sdd,collect_fd,
  collect_legacy,packable,catalog,derived,counts,resolve,extract,release,verify,
  view}.go`, their `_test.go` files (including `schema_limits_test.go`,
  `lock_static_test.go` and `lock_probe_test.go`), `internal/archive/fixtures_test.go`,
  `internal/archive/packbuilder_test.go`, `internal/archive/e2e_read_test.go` and
  `internal/archive/testdata/**` (new package). `lock.go` holds the lock and trace
  helpers of decision 21 (`withVault`, `readArchive`, `txRemove`).
- `internal/mcp/vault_derived.go` (edit `derived()` only: the third argument of
  `records.NewDerived` and the one-time construction of the archive schemas), test
  `internal/mcp/vault_derived_archive_test.go` (new).
- `cmd/forgia/cmd/derived.go` (edit `derived()` only, same change), test
  `cmd/forgia/cmd/derived_archive_test.go` (new).
- This SDD's Work Log only.

**SDD-005B owns** (and 005A never touches): `internal/archive/{journal,plan,pack,
build,publish,commit,prune,repack,recover,abort,txnerrors,view_txn}.go`, their tests,
`internal/archive/fixtures_txn_test.go`, `e2e_test.go`, `scale_test.go`,
`crash_test.go`, `race_test.go`, `helper_child_test.go`. The two sets are disjoint.
005B's tests compile in the same package and may **call** helpers of 005A's
`_test.go` files but never edit them; a needed change is a request to the
coordinator, not an edit.

No other file changes: no `go.mod`/`go.sum` change (stdlib `archive/zip`, `os.Root`,
the already pinned schema library), no edit in `internal/vault`, `internal/records`,
`internal/guardrails` or any surface file, no other edit in `internal/contract`.

**Internal checkpoints** (ownership unchanged; each ends with a Work Log line
"<X> green"; the coordinator may request an independent review per checkpoint):

- **A1 (schemas, identity, manifests, ZIP):** the four schemas, the meta-test edit,
  `limits`, `ids`, `types`, `paths`, `schema`, `manifest`, `lock`, `step`, `zipwrite`,
  `zipread`, `verifypack`, `packindex`, `journaldoc`. Acceptance: rows tagged A1
  pass, coverage of these files >= 85%.
- **A2 (items, catalog, read side):** `collect_*`, `packable`, `catalog`, `resolve`,
  `extract`, `release`, `verify`, `view`, `counts`, `packbuilder_test.go`.
  Acceptance: rows tagged A2 pass including the corruption suite. **Review
  checkpoint (N-A review note):** the coordinator requests an independent review
  after checkpoint A2 is green and **before A3 starts** (A2 is the heaviest part:
  collectors, resolver, extraction, verify, releases); the executor stops at A2 and
  reports, A3 begins after the review's verdict.
- **A3 (wiring, scale, read-side scenario):** `derived`, the two `derived()` edits
  and their tests, the read-side scale rows and E2E-R. Acceptance: rows tagged A3
  pass.

### Decisions for review (FD ambiguous or silent; fail-closed choice)

1. **Logical paths** are relative to `.forgia/` (for example
   `fd/FD-3fa2/sdd/SDD-001/finalization.json`, `sdd/FD-0007/SDD-001.md`), so one
   rule serves all kinds. Limits: at most 240 bytes, valid UTF-8, none of `"`, `\`,
   `:` or a control character (the colon is refused because the ZIP reader rejects it in
   member names, `zip_name`, and a writer must not produce a name its reader refuses), no segment over 255 bytes, `fs.ValidPath` rules; member
   names (`<64 hex>/<logical_path>`) are therefore at most 305 bytes. An item with a
   longer path is refused (`path_invalid`). Items with case-insensitively colliding
   paths are refused (`path_case_collision`). The deepest file SDD-004 writes
   (`fd/F/sdd/S/attempts/<id>/<sub>/<file>`) passes the depth limit 8 (a test builds
   it; N14).
2. **Schema array limit and its meta-test (review B1, coordinator decision).**
   Archive documents may hold arrays of up to 2,000 elements (members, files,
   items); the FD's general "500 items" rule is lifted for them only, stated in each
   schema. All other arrays keep 500. The 002A meta-test (`TestMetaSchemas`, case
   `array`) currently fails any array with `maxItems > 500` (1,000 for the bundle's
   `effective_permissions`). This SDD is granted **one narrow edit** of that test:
   the limit is 2,000 **only** when the schema file name is one of
   `catalog-item.schema.json`, `pack-index.schema.json`, `release-index.schema.json`,
   `journal.schema.json`; every other file and every other assertion is unchanged.
   **Count assertions (review A-B1, coordinator decision 1).** The same test also
   asserts `len(set.docs) != 5` and the root `embedded_test.go` asserts
   `len(embeddedNames) != 5`; both would fail with four more schema files. **SDD-004
   (which lands before this SDD) owns converting both to set-membership checks** (its
   ownership grant paragraph); this SDD does **not** edit them. Precondition checked
   first by the executor: neither test asserts a count of files in `schemas/v1`; if
   one still does, stop and report (Escalation). This SDD's own tests assert only the
   presence of the four archive names (`catalog-item`, `pack-index`, `release-index`,
   `journal`) in `SchemasFS()` and in the embedded FS, never a total. The diff check
   of this SDD therefore covers the array-limit lines of `TestMetaSchemas` only. A 005A test (`schema_limits_test.go` in the archive package, independent of the
   edited test) asserts, over `SchemasFS()`, that no non-archive schema has an array
   above 500 (bundle 1,000) and that the four archive files carry `maxItems` of
   at most 2,000 on every array, so the narrowing cannot silently widen.
3. **`archive.Schemas` owns its validator** (review B1b): same library as
   `contract` and `records`, offline loader over the `fs.FS` it is given,
   `contract.ParseStrict` for parsing, a document cap of
   `vault.MaxStoredDocumentBytes` (2 MiB, not the contract cap of 256 KiB), and the
   same mapping to `contract.Issue`. `contract.Validator` is **not** used (it
   compiles a fixed set of four contract schemas and caps documents at 256 KiB, so
   an index of 1.3 MB cannot pass through it; SDD-004 decision 13 reached the same
   conclusion). A parity test compiles two contract schemas through the archive
   validator's internal constructor and requires the same issues as
   `contract.Validator` on 20 shared cases (JSON Pointers, keywords, messages).
   `NewSchemas` is constructed once per process in `derived()`.
4. **Worst-case index (r3 N-F, r4 N-F, review N4).** A canonical index member is
   `189 + 2P` bytes for a path of `P` bytes (derivation in Interfaces 1). At the cap
   `P = 240` and 2,000 members the index is 1,338,000 bytes plus a header under
   2,000 bytes, below the 2 MiB document limit with 0.7 MB spare; a test builds
   that worst case and asserts it, with the exact sum formula
   `sum(181 + 2P_i + digits_i)` (the earlier `189 + ...` form counted the digits
   twice). The worst-case **journal** size (about 1.6 MB, 005B-written) is stated
   and asserted in 005B.
5. **Legacy FDs** use catalog kind `legacy-fd`: identity `legacy-fd:FD-0007`,
   catalog path `catalog/legacy-fd/<FD>/<rev>.json` (the FD names only `fd` and `sdd`
   directories). `Derived.Archived("fd:<ID>")` also answers for a `legacy-fd` item
   with that ID, because an FD id is one namespace across layouts and archived ids
   are never reused (SDD-003 allocator). `Archived` `sdd:<FD>/<ID>` answers only for
   paired SDD items; legacy SDDs are covered by their `legacy-fd` item.
6. **Catalog item fields.** Besides identity, `item_revision`, files and the terminal
   state, an item records `sequence`, `contract_revision` (paired FD and SDD only:
   store revision of the contract JSON at archival), `archived_at` and `txn`.
   `terminal` is `finalized` or `cancelled` for SDDs and `closed`, `rejected` or
   `abandoned` for FDs, which is what 002C decision 1 requires. The **assignment**
   of `sequence` (plan time, refinement of 002C decision 11) is 005B's; 005A defines
   the field, its uniqueness rule per identity and the selection rule.
7. **Items are never split across packs.** An item has at most 2,000 files, each at
   most 32 MiB, and **at most `MaxTotalBytes` (1 GiB) in total**: a larger item is
   refused (`item_too_large`, with separate messages for "files" and "total bytes";
   a test at exactly 1 GiB and at 1 GiB + 1 using lowered limits plus the real
   constants, review N9), never truncated. A pack holds at most 2,000 members and
   1 GiB uncompressed; a transaction handles at most 2,000 items (005B,
   `too_many_items`).
8. **Paired FD packability (N-H).** Stored terminal status required. For every SDD
   slot (`planned_sdds` union on-disk folders): archived with terminal `finalized`
   or `cancelled` is fine; on disk it must itself be packable and selected in the
   same transaction (`sdd_not_archived` otherwise). **The selection is an argument
   (review A-B2, coordinator decision 2):** `Collect(ctx, r, s, k, id, sel Selection)`
   receives the set of base identities selected **together in the transaction** and
   `Collect` of an FD decides `sdd_not_archived` against **catalog ∪ selection**: a
   slot is satisfied when its SDD has a valid catalog item with terminal `finalized`
   or `cancelled`, or when its identity is in `sel`. `Collect` of the FD does not
   re-check the selected SDD's own packability: that SDD's own `Collect` reports it,
   and 005B refuses an explicit request as a whole (and skips with blockers under
   `All`) when any selected item has a blocker, then recomputes the selection
   without the skipped items before collecting an FD (so a skipped SDD never
   satisfies its FD's slot). Rule emission is therefore entirely in 005A. `rejected` and `abandoned` FDs
   additionally require every on-disk SDD to be stored `cancelled`
   (`sdd_not_cancelled`, repair: cancel the SDD with `lifecycle_set`, then
   archive); a planned SDD that was never created has no artifact and is not a
   blocker. A `closed` FD with a slot that is neither finalized nor cancelled is
   `sdd_missing`. **Stated dependency on 002C** (review N-H question, answered): the
   002C transition row "SDD `planned`/`ready -> cancelled`" guards only "not finalized
   (active or archived)", `UndecidedAttempt` false and `reason`; it has **no parent-FD
   status guard**, so an SDD under an already `rejected` or `abandoned` FD can still be
   cancelled and both orders work (cancel the SDDs first, or reject first). This SDD
   depends on that row staying as is, and a test pins it through the real
   `contract.Transition` (Test Requirements, packability). Only if that test fails
   is it an escalation to the designer; nothing is worked around. SDD-007 documents
   both orders.
9. **Paired SDD member set** is every regular file under the SDD folder, including
   `attempts/`, `finalization.json` and `WORKLOG.md`. Refused: symlinks and special
   files (`unexpected_entry`), `.tmp-*` files (`temp_leftover`), a `.<ID>.md.pending`
   file (`pair_pending`), incomplete attempt directories and undecided attempts
   (SDD-004 hand-off), records that `records.Verify` flags as error, a stale
   `WORKLOG.md` (`view_stale`, repair `forgia attempt render`), files denied for read,
   and depth over 8. An unknown regular file is included and reported as warning
   `unexpected_file` (history is preserved, not dropped).
10. **Paired FD member set** is the regular files directly in `fd/<FD>/`
    (`<FD>.md`, `<FD>.json`, `lifecycle.json`, others); a `.tmp-*` file directly in
    the FD folder is `temp_leftover` (review N5; before, it would have been packed
    as `unexpected_file`), a pending file is `pair_pending`; an unknown regular
    file is included with warning `unexpected_file`; the `sdd/` subtree belongs to
    the SDD items.
11. **Legacy FD rules.** Member set exactly as FD section 8. `_`- and `.`-prefixed
    files of `sdd/<ID>/` are excluded and left active (warning `excluded_file_left`;
    the directory then stays). A subdirectory in `sdd/<ID>/` is refused
    (`unexpected_entry`). The ID must be declared by exactly one FD candidate and by
    no paired folder and no other file (`duplicate_id`); a candidate whose stem names
    this FD but whose `id` is another is `legacy_declaration`. A rejected or abandoned
    legacy FD is packable when all its SDD files are `done`, `cancelled` or `failed`;
    a `planned`, `validated` or `in-progress` file blocks (`legacy_sdd_not_terminal`,
    repair: mark it `cancelled` with the legacy `sdd_update`).
12. **ZIP writing (review N1, coordinator decision).** Members are written sorted by
    member name, fixed `Modified` (an argument: the journal `created_at` in 005B,
    the builder time in tests), mode 0644, no ZIP comment. Method: `zip.Deflate`;
    a member whose deflate ratio would exceed 1,000:1 (uncompressed size over 1,000
    times the compressed size, for example a megabyte of zeros) is written with
    `zip.Store` **instead of being refused**, so a legitimately sparse file never makes
    its item unarchivable. Members up to 1 MiB are compressed once in memory and the
    method is chosen from the result; larger members use a counting first pass
    (source opened twice, both passes verify size and SHA-256). The method is a pure
    function of the content, so packs stay **deterministic per toolchain**: the
    deflate output size comes from `compress/flate` at a fixed level in a single pass
    (the counting pass equals the writing pass), and may differ between Go 1.25.14 and
    1.27.4 for a member near the 1,000:1 boundary; that is harmless (names and digests
    are unchanged, the reader accepts both methods), so byte-equality tests compare
    only within one toolchain. The ZIP header `Modified` is passed **in UTC truncated
    to whole seconds** (the extended-timestamp extra field is then deterministic) and
    a golden pack pins the bytes for a fixed input. The writer and the reader use the
    same predicate (`uncompressed > 1000 * compressed`), so a written pack always
    passes its reader. A repack re-deflates on copy and may change a member's method
    versus the source pack: only member digests matter. **Reading** still enforces
    the ratio for deflated members (`zip_ratio`, a hostile 1,001:1 deflate entry is
    refused); a stored member has ratio 1. The behavior is pinned by tests (Test
    Requirements, ZIP).
13. **Resolution matching.** An item file is located by its catalog digest and size
    in the indexes under `packs/` (digest first, as the FD says), preferring the entry
    whose member name equals `<item_revision>/<logical_path>`. A pack's size is
    checked when its index loads; its SHA-256 is verified once per `Resolver` on first
    use (a skipped pack gives warning `pack_mismatch`); hashing a pack of up to 1 GiB
    on first use is the accepted cost of a one-file read in a new process (the FD says
    so; SDD-007 documents it). Every read verifies the
    member against the catalog digest. Release creation uses the locate level (index,
    pack digest, member presence and size); a read uses the full member digest.
14. **Reads take no vault lock and no archive lock** (`Resolver`, `Locate`,
    `ReadFile`, `Extract`, `CatalogDerived`, `ListItems`, `Counts`, `GetRelease`),
    so hash-heavy reads never block vault writers and never wait for the archive
    lock (review B2, read side). If a pack vanishes between locate and read (a
    concurrent retire), the call **reloads the index set** (drops the cached
    indexes and the per-pack verification cache; review N7), re-resolves once and
    then fails with `item_unresolved`. A long-lived `Resolver` (the MCP server)
    therefore never serves a stale index set: a test retires a pack (planted files)
    under a live `Resolver` and requires a successful read from the new pack.
    `Verify` is different: it takes the archive lock (decision 16).
15. **Surfaces outside this SDD (coordinator ownership transfer, decision 20 of
    the former draft).** FD section 8 "After prune" needs (a) `precondition_failed`
    with the catalog identity for `contract_get`, `fd_get`, `sdd_get` of an archived
    ID and (b) archived counts in `forgia status`; both live in files owned by
    SDD-003. **They belong to SDD-006**, which is granted the edit of those files;
    the coordinator records this ownership transfer in the FD review state (review
    N8). This SDD provides `archive.ArchivedIssue` and `archive.Counts`.
16. **`Verify` takes the archive lock (review N2).** It is read-only but needs a
    stable view: it waits up to 15 s for the archive lock (`conflict` afterwards),
    so a run during a pack never reports transient states (pack without index,
    unfinished journal, `tmp_orphan` of a running transaction). The wait is the
    nominal `LockWait` constant, but `vault.lockWait` is unexported: `acquireLock`
    takes the minimum of the context deadline and its own wait, so `WithArchive` and
    `Verify` simply honor a **context deadline** (tests use 50 ms to 1 s); no
    option is added to the vault package. When `archive/` exists but
    `.archive.lock` does not yet, `Verify` creates that one empty lock file
    (`acquireLock` opens with `O_CREATE`); the "tree unchanged" assertion allows
    exactly that file and the test states it (absent `archive/` creates nothing).
    Where the platform
    has no named lock (non-unix), `Verify` runs unlocked and adds the info issue
    `verify_unlocked`. An archive directory that does not exist is a clean empty
    result without creating anything.
17. **Release indexes** cite `{identity, item_revision}` with the identity without
    `@revision`; SDD-006 must accept `identity@rev` input and split it (review N13).
    Empty releases, duplicate identities (even with different revisions) and
    unresolvable items are refused. The summary is secret-scanned with
    `guardrails.ScanText` (SDD-004) and is 1 to 2048 bytes. `release create` takes the
    archive lock, then one short vault lock for the `Create` (the `Locate` hashing
    runs under the archive lock only, before the vault lock). An identical repeat
    (same name, summary, items; the server `created_at` is ignored) returns the
    existing release and completes a missing view; any other input for an existing
    name is `conflict`. The generated `<name>.md` is a view that may be replaced
    (like `WORKLOG.md`).
18. **`CatalogDerived` is catalog-only** (it reads catalog items, never packs), so
    `Archived` stays cheap in listings; integrity is `verify`'s job. A corrupt
    catalog item for the queried identity is an error (fail closed, rule
    `catalog_corrupt`), contained to that identity; other identities keep working.
19. **Extraction layout** is `DIR/<item_revision>/<logical_path>` for one item or a
    release (one rule). `DIR` must be absolute, must not exist, its parent must be a
    directory that is not a symlink (ancestors may be symlinks, as the FD says), and
    `DIR` must not lie inside the vault (`target_in_vault`). Directories are 0700,
    files 0600.
20. **Platform.** `CreateRelease` and `EnsureArchive` are unix-only (darwin, linux)
    because they use SDD-001 mutations and the named lock; they return the
    unsupported-platform error elsewhere. Resolve, read, verify (decision 16),
    extract, list and `CatalogDerived` work on every platform. No build-tagged
    non-test file.

21. **Lock observation seam (review A-B3, coordinator decision 3).** `*vault.Store`
    is a concrete type and `FaultHook` fires only at mutation points, so lock and hash
    discipline could not be tested. This SDD freezes a seam used by 005B:
    `Kit.Trace func(Event)` (optional observer, nil means none) and three internal
    helpers in `lock.go` through which **every** call to `Store.WithLock`,
    `Store.WithNamedLock`, `Store.HashFile`, `Store.OpenRead` and `Tx.Remove` in
    non-test files of `internal/archive` goes (Interfaces 6):
    `withVault(ctx, s, k, name, fn)` (emits `vault.begin`/`vault.end`),
    `readArchive(ctx, s, k, op, rel, max)` (emits `hash` or `open` with the path) and
    `txRemove(ctx, tx, k, rel, wantSHA256, max, allowMissing)` (emits `remove.hash`
    with the path, because `Tx.Remove` hashes the file inside the call), plus the
    `WithArchive` wrapper (emits `archive.begin`/`archive.end`). A **static test**
    parses the package with `go/ast` and fails on any such call outside `lock.go`
    (selector-name based, conservative). Behavioral probes use a **second
    `*vault.Store` handle** on the same root inside `Kit.Step` hooks with a 50 ms
    context (Test Requirements, "Lock discipline"). Every step point states whether
    it fires **with the vault lock held** (Interfaces 6 table); tests compare the probe
    result with the table.
22. **Frozen export contract (review A-B4, coordinator decision 4).** Interfaces 5
    lists complete field sets for every type 005B uses, the canonical journal
    writer, a reader for one member of a **named** source pack and the constructor
    and validation functions. 005B compiles against exactly that list; a name or
    field missing from it is a coordinator-visible edit of both SDDs, never a guess.

### Coordinator-acknowledged refinements of the FD

Decisions 21 (trace seam) and 22 (export contract) are test and interface seams with
no FD behavior change. Decisions 5 (legacy-fd kind), 8 (rejected/abandoned and never-created SDDs; the
`planned/ready -> cancelled` dependency), 10 (paired FD member set), 12 (Store
fallback instead of refusal), 14 (index reload), 15 (ownership transfer), 16
(`Verify` under the archive lock), 17 (release placement and repeat rule) and 19
(extraction layout and `target_in_vault`) are additions or reading choices the
coordinator records in the FD review state. None weakens an FD rule: every one is
stricter or fills a silence, and each is a test row. The plan-time `sequence`
refinement of 002C decision 11 is recorded in SDD-005B.

## Interfaces

### 1. Layout, limits and size derivation

```
.forgia/archive/                 created (Mkdir under the vault lock) before the lock opens
  .archive.lock  packs/  catalog/{fd,sdd,legacy-fd}/...  releases/  journal/
  tmp/<txn>/  quarantine/  retired/
packs/pack-<YYYYMMDD>-<8hex>.zip        packs/pack-<...>.index.json   (commit marker)
catalog/fd/<FD>/<rev>.json     catalog/sdd/<FD>/<SDD>/<rev>.json     catalog/legacy-fd/<FD>/<rev>.json
releases/<name>.json  <name>.md        journal/<txn>.json
quarantine/<txn>/...  quarantine/recover-<UTC compact>/...      retired/<txn>/...  retired/orphans-<UTC compact>/...
```

005A reads all of it and creates only `catalog` items (library function used by
005B and the test builder), pack indexes (same), releases and the directory skeleton.
`packs/`, `quarantine/`, `retired/`, `journal/` and `tmp/` are written by 005B.

```go
const (MaxMembers = 2000; MaxMemberBytes = 32 << 20; MaxTotalBytes = 1 << 30
	MaxRatio = 1000; MaxItemFiles = 2000; MaxTxnItems = 2000
	MaxLogicalPath = 240; MaxMemberName = 305; MaxPackBytes = MaxTotalBytes + 16<<20
	MaxDepth = 8; LockWait = 15 * time.Second)
type Limits struct{ MaxMembers, MaxItemFiles, MaxTxnItems, MaxRatio int; MaxMemberBytes, MaxTotalBytes int64 }
func DefaultLimits() Limits
```

`Kit.Limits` (zero value means defaults) may only **lower** a limit; a larger value is
`invalid_input`. Tests use lowered limits to split packs without 1 GiB of data; the
real constants are asserted by dedicated rows.

**Index size derivation (N-F).** Canonical member entry (keys sorted: `logical_path`,
`member`, `sha256`, `size`): `{"logical_path":"` 17 + P + `","member":"` 12 + (65 + P)
+ `","sha256":"` 12 + 64 + `","size":` 9 + at most 8 digits (32 MiB is 33554432) +
`},` 2 = `189 + 2P` (fixed 52 + 64 + 65 + 8 digits + 2P; for an entry with `d` digits
exactly `181 + 2P + d`). P = 240 gives 669 bytes; 2,000 entries give 1,338,000 bytes
plus a header under 2,000 bytes. Paths cannot contain characters that JCS escapes
(decision 1), so bytes equal runes times their UTF-8 width and the bound is exact.
Catalog item entry: `112 + P` = 352 bytes, 704 KB for 2,000 files. Release item
entry about 135 bytes, 270 KB for 2,000. The journal bound (about 1.6 MB) is in
005B. Every writer checks the document size against `vault.MaxStoredDocumentBytes`
(2 MiB) before writing (`document_too_large`).

### 2. Schemas (`schemas/v1/`)

Draft 2020-12, `$id` `https://forgia-labs.github.io/forgia/schemas/v1/<name>.schema.json`
(the 002A prefix, last segment equal to the file name), `additionalProperties: false`
except an optional top-level `extensions` object (keys
`^[a-z0-9-]+\.[a-z0-9.-]+$`; Forgia never writes it), `schema` a `const`, integers
with `minimum`/`maximum` inside +-(2^53-1), no `format`, 002A's meta-test applies
**as amended by decision 2**. Shared defs are repeated in each file and a test
asserts the copies are byte-identical (as SDD-004 does; no reliance on
`common.schema.json` def names): `sha256` `^[0-9a-f]{64}$`; `time`
`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`; `fdid`
`^FD-[A-Za-z0-9]{1,10}$`; `sddid` `^SDD-[A-Za-z0-9]{1,10}$`; `identity`
`^((fd|legacy-fd):FD-[A-Za-z0-9]{1,10}|sdd:FD-[A-Za-z0-9]{1,10}/SDD-[A-Za-z0-9]{1,10})$`
(no `@revision`); `logical_path` string, `minLength` 1, `maxLength` 240 (code points;
the byte rule is Go, rule `path_invalid`); `file` `{logical_path, sha256, size}` with
`size` 0..33554432. Arrays `maxItems` 500 except where stated (2,000).

**`forgia.catalog-item/v1`** (`catalog/<...>/<rev>.json`; all fields required unless `?`):

| Field | Type |
|---|---|
| `schema` | const |
| `kind` | `fd` \| `sdd` \| `legacy-fd` |
| `id` | `fdid` (kinds fd, legacy-fd) or `sddid` (kind sdd) |
| `fd?` | `fdid`, present only for kind `sdd` |
| `identity` | `identity` (must equal the one derived from kind, id, fd) |
| `item_revision` | `sha256` (must equal the digest of the manifest of this document and the file name) |
| `sequence` | integer 1..2^31-1 |
| `terminal` | `finalized` \| `cancelled` (sdd); `closed` \| `rejected` \| `abandoned` (fd, legacy-fd) |
| `contract_revision?` | `sha256`; required for kinds `fd` and `sdd`, forbidden for `legacy-fd` |
| `archived_at` | `time` |
| `txn` | transaction id pattern `^tx-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{8}(-[0-9]{1,3})?$` |
| `files` | 1..2,000 `file`, sorted by `logical_path` in byte order, unique |

Go rules (stable IDs, run after the schema): `catalog_identity`, `catalog_revision`
(manifest digest), `catalog_sorted`, `catalog_scope` (each logical path lies in the
item's own roots: paired SDD `fd/<FD>/sdd/<SDD>/`, paired FD `fd/<FD>/` directly,
legacy FD `fd/<ID>.md`, `fd/<ID>-*.md` and `sdd/<ID>/`), `path_invalid`,
`path_case_collision`, `string_too_long`.

```json
{"schema":"forgia.catalog-item/v1","kind":"sdd","id":"SDD-001","fd":"FD-3fa2",
 "identity":"sdd:FD-3fa2/SDD-001","item_revision":"<64 hex>","sequence":1,
 "terminal":"finalized","contract_revision":"<64 hex>","archived_at":"2026-12-05T10:15:00Z",
 "txn":"tx-20261205T101500Z-9f3a1c2e",
 "files":[{"logical_path":"fd/FD-3fa2/sdd/SDD-001/SDD-001.json","sha256":"<64 hex>","size":1234}]}
```

**`forgia.pack-index/v1`** (`packs/<pack>.index.json`, the commit marker):

| Field | Type |
|---|---|
| `schema`, `extensions?` | as above |
| `pack` | `^pack-[0-9]{8}-[0-9a-f]{8}$`, equals the file stem |
| `pack_sha256` | `sha256` of the ZIP bytes |
| `pack_size` | integer 1..2^53-1 |
| `txn`, `created_at` | txn pattern, `time` |
| `members` | 1..2,000 `{member, logical_path, sha256, size}`, sorted by `member` in byte order, unique |

`member` is `<64 hex>/<logical_path>` (Go rule `index_member_name`: the prefix is an
item revision, the rest equals `logical_path`; at most 305 bytes). Go rules:
`index_sorted`, `path_invalid`, `path_case_collision` (over the whole member list),
`document_too_large`.

**`forgia.release-index/v1`** (`releases/<name>.json`, created once): `schema`,
`release` (`^[a-z0-9][a-z0-9._-]{0,63}$`, equals the file stem), `summary` (1..2048
bytes, non-blank), `created_at`, `items` (1..2,000 `{identity, item_revision}`,
sorted by `identity`, identities unique), `extensions?`.

**`forgia.journal/v1`** (`journal/<txn>.json`; written by 005B, parsed here by
`journaldoc.go` for `Verify` and for 005B):

| Field | Type |
|---|---|
| `schema`, `extensions?` | as above |
| `txn` | txn pattern, equals the file stem |
| `kind` | `pack` \| `repack` |
| `state` | `planned` \| `built` \| `published` \| `committed` \| `retiring` \| `done` \| `aborted` |
| `created_at`, `updated_at` | `time` |
| `prune` | boolean (pack only; false for repack) |
| `items` | 0..2,000 (pack only, empty for repack): `{identity, item_revision, sequence, terminal, contract_revision?, archived_at, action: new\|restore\|catalogued, pack}` where `pack` is a pack name, or `""` for `catalogued` |
| `packs` | 0..2,000 `{name, items: [item_revision] (1..2,000), members (1..2000), members_digest, pack_sha256?, size?}`; `pack_sha256` and `size` appear from state `built` on |
| `sources` | repack only, 1..2,000 `{pack, pack_sha256, size, index_sha256}` (`index_sha256` is the store revision of the index bytes); empty for pack |
| `transitions` | 1..12 `{state, at}` history, oldest first |
| `notes` | 0..500 strings of at most 512 bytes (`prune_skipped ...`, `prune_deferred ...`) |
| `abort_reason?` | string 1..512, only with state `aborted` |

`members_digest` is `contract.Digest` of the canonical document
`{"members":[{"member","sha256","size"},...]}` sorted by `member` (function
`MembersDigest` here). Go rules in `journaldoc.go` (read-side structure only):
`journal_kind` (pack: `sources` empty; repack: `items` empty, `prune` false,
`sources` non-empty), `journal_state_end` (`transitions` ends with `state`). The
transition **table** (which transitions are legal) is 005B's `journal_state`.

### 3. Identity, items and manifests (`ids.go`, `manifest.go`)

```go
type Identity struct{ Kind, FD, ID, Revision string } // Kind fd|sdd|legacy-fd; FD only for sdd
func ParseIdentity(s string) (Identity, error)  // "fd:FD-3fa2", "sdd:FD-3fa2/SDD-001@<rev>", "legacy-fd:FD-0007@<rev>"
func (i Identity) Base() string                 // without @revision
func (i Identity) String() string
type File struct{ LogicalPath, SHA256 string; Size int64 }
type Manifest struct{ Kind, ID, FD string; Files []File }
func (m Manifest) Canonical() ([]byte, error)   // contract.CanonicalOf of {"kind","id","fd"?, "files":[{"logical_path","sha256","size"}]}, files sorted by logical_path bytes
func (m Manifest) Revision() (string, error)    // contract.Digest of the manifest document (hex SHA-256, no newline)
type MemberRef struct{ Member, LogicalPath, SHA256 string; Size int64 }
func MembersDigest(m []MemberRef) (string, error)
```

Item revision = `Manifest.Revision()`. The manifest has exactly the FD fields
(`kind`, `id`, `fd?`, `files`); the terminal state, `contract_revision`, times and
`sequence` are not part of it (they are catalog attributes). Identity syntax errors
(wrong kind, id outside `vault.ValidateID`, missing slash, revision not 64 lowercase
hex, more than one `@`) are `invalid_input` naming the position.

Item kinds and member sets (logical paths relative to `.forgia/`):

| Kind | Root | Members |
|---|---|---|
| `sdd` (paired) | `fd/<FD>/sdd/<SDD>/` | every regular file below (decision 9): `<SDD>.md`, `<SDD>.json`, `lifecycle.json`, `WORKLOG.md`, `finalization.json`, `attempts/<id>/**` (contract copies, `bundle.json`, `attempt.json`, reports, reviews, decision) |
| `fd` (paired) | `fd/<FD>/` | `<FD>.md`, `<FD>.json`, `lifecycle.json` and any other regular file directly in the folder (decision 10); the `sdd/` subtree belongs to the SDD items |
| `legacy-fd` | `fd/`, `sdd/<ID>/` | `fd/<ID>.md`, every `fd/<ID>-*.md` (slugged FD files and threat models), every regular file of `sdd/<ID>/` not starting with `_` or `.` (decision 11) |

Current rules (constitution, deny policy, architecture, contexts, dev-guide,
templates, guidelines) are never members. A file denied for read by the deny policy
(`Store.CheckRead`, every file, at collect time and again at open) refuses its item
with `read_denied` naming the path (never its content); nothing is silently omitted.

### 4. Packability and blockers (`collect_*.go`, `packable.go`)

```go
type Candidate struct { Identity Identity; Terminal, ContractRevision string
	Files []SourceFile; Warnings []contract.Issue; Blockers []contract.Issue }
type SourceFile struct{ Rel, LogicalPath, SHA256 string; Size int64 } // Rel is project-relative
// Selection is the set of base identities (no @revision) selected together in one
// transaction. The zero value is the empty selection.
type Selection struct{ ids map[string]struct{} }
func NewSelection(ids ...Identity) Selection
func (s Selection) Has(base string) bool
func (s Selection) Without(base string) Selection // copy without one identity (005B drops skipped items)
func Collect(ctx context.Context, r vault.Reader, s *vault.Store, k Kit, id Identity, sel Selection) (*Candidate, error)
func Discover(ctx context.Context, s *vault.Store, k Kit) ([]Identity, error) // every active identity that could be an item
```

`Collect` is read-only and returns blockers instead of failing for content findings
(errors only for policy, I/O and platform). It computes `Files[].SHA256` by reading
the active files (inherent source hashing; 005B states the lock consequences), and
for a paired FD it reads the catalog items of its SDD slots (small JSON documents,
never a pack) to decide `sdd_not_archived` against **catalog ∪ `sel`** (decision 8).
`sel` is ignored for SDD and legacy kinds. `Discover` lists directories only; it and
the catalog reads are cheap, never hash archive content and may run under the vault
lock (N-A1; the active-file hashing of `Collect` is the only heavy part and is the
stated, inherent exception). A blocker is a
`contract.Issue{Rule, Severity: "error", Path, Message, Repair}`.

| Kind | Packable when | Blockers (rule IDs) |
|---|---|---|
| paired SDD | `contract.Load` has no error issue; effective status `finalized`, or stored `cancelled`; `records.InventoryOf`: `Undecided`, `Incomplete`, `Temps` empty, `ViewStale` false; `records.Verify` has no error issue | `not_terminal` (names status), `pair_invalid` (the 002A rule IDs as details), `pair_pending`, `attempt_undecided`, `attempt_incomplete` (repair `forgia attempt repair`), `temp_leftover`, `view_stale`, `records_unverified`, `unexpected_entry`, `read_denied`, `member_too_large`, `item_too_large` (files over 2,000 **or total over `MaxTotalBytes`**, decision 7), `path_invalid`, `path_case_collision` |
| paired FD | stored status `closed`, `rejected` or `abandoned`; pair loads without error issue; every SDD slot per decision 8 | `not_terminal`, `pair_invalid`, `pair_pending`, `temp_leftover`, `sdd_not_archived`, `sdd_not_cancelled`, `sdd_missing`, `duplicate_id` (a legacy FD file declares the same ID), `unexpected_entry`, `read_denied`, `path_invalid`, `item_too_large` |
| legacy FD | exactly one FD candidate declares the ID (`vault.ListFDs`, `Record.Ambiguous` false), no paired folder of that ID, status `closed`, `rejected` or `abandoned`; every `sdd/<ID>/` SDD record (`vault.ListSDDs(..., false)`) has status `done`, `cancelled` or `failed` | `not_terminal`, `duplicate_id`, `legacy_declaration`, `legacy_sdd_not_terminal`, `legacy_unreadable` (a candidate fails to parse; the whole listing fails in v0.8, so this names the path), `unexpected_entry`, `read_denied`, `path_invalid`, `item_too_large` |

An SDD archived while its FD is still active (O-6) is allowed: the SDD packability
rules do not look at the parent FD's status. Afterwards `CollectSDDStates` (002C)
resolves its slot through `Derived.Archived` and counts it `finalized` (or
`cancelled`), so the FD can reach `complete` and `closed` with all SDDs archived and
pruned. A packed-but-active-FD case is a test row (built with the test-only builder;
the real transaction is 005B's). `Discover` lists paired SDD and FD folders and
legacy FD candidates; it never reads packs. Selection semantics at the `Pack` level
(an explicit request refuses as a whole, `All` skips with blockers) are 005B's; this
SDD provides `Collect` and the blocker ordering helper `SortBlockers` (identity,
then rule, then path).

### 5. Package API, read side (`internal/archive`)

```go
type Kit struct{ Records records.Kit; Schemas *Schemas; Step StepHook; Trace func(Event); Limits Limits }
type Event struct{ Op, Path, Name string } // Op: archive.begin|archive.end|vault.begin|vault.end|hash|open|remove.hash; Path project-relative or ""; Name the call-site label
type Schemas struct{ /* compiled; own validator, 2 MiB cap (decision 3) */ }
func NewSchemas(fsys fs.FS) (*Schemas, error)
func (sc *Schemas) Validate(schema string, doc []byte) []contract.Issue

type StepHook interface{ Step(point string) error }
type StepFunc func(point string) error // adapter; Kit.Step nil means none
func (k Kit) step(point string) error

type Resolver struct{ /* store, kit, lazily loaded index set, per-pack verification cache, warnings */ }
func NewResolver(s *vault.Store, k Kit) *Resolver
func (r *Resolver) Item(ctx context.Context, ref string) (*Item, error)          // identity[@rev]; no @rev: selection rule of section 7
func (r *Resolver) Locate(ctx context.Context, it *Item) (*Located, error)       // every file found in a valid pack
func (r *Resolver) ReadFile(ctx context.Context, l *Located, logicalPath string) ([]byte, error) // digest-checked, policy re-checked
func (r *Resolver) Release(ctx context.Context, name string) (*ReleaseResolved, error)
func (r *Resolver) Reload()                                                       // drops the index set and the verification cache
func (r *Resolver) Warnings() []contract.Issue

type ExtractRequest struct{ Ref, Release, To string } // exactly one of Ref and Release
func Extract(ctx, s, k, ExtractRequest) (*ExtractResult, error)

type ReleaseRequest struct{ Name, Summary string; Items []ReleaseItem; Now time.Time }
type ReleaseItem struct{ Identity, ItemRevision string }
func CreateRelease(ctx, s, k, ReleaseRequest) (*ReleaseResult, error)
func GetRelease(ctx, s, k, name string) (*ReleaseDoc, error)

type VerifyRequest struct{ Deep bool }
func Verify(ctx, s, k, VerifyRequest) (*VerifyReport, error)       // read-only, archive lock (decision 16)

type ItemSummary struct{ Identity, ItemRevision, Terminal, ContractRevision, ArchivedAt string; Sequence, Files int }
func ListItems(ctx, s, k, filter ListFilter) ([]ItemSummary, error)   // for SDD-006 (archive list)
type CatalogCounts struct{ FDs, SDDs, LegacyFDs, Revisions int }
func Counts(ctx, s, k) (CatalogCounts, error)                          // distinct identities per kind; for `forgia status`
func ArchivedIssue(identity string, sum ItemSummary) contract.Issue    // {rule "archived", path identity@rev, repair "archive_get / forgia archive extract"}

func NewCatalogDerived(s *vault.Store, sc *Schemas) contract.Derived
```

`Kit.Records.Env.Derived` must be the full wired derived (so `Finalized` works);
nothing in this SDD constructs it except the two `derived()` edits.

**Functions and types exported for SDD-005B** (the contract between the two SDDs;
**complete**: 005B compiles against exactly this list, review A-B4; a missing name or
field is a coordinator-visible edit of both SDDs, never a guess). JSON documents are
normative in section 2; the structs below are their mapping (`omitempty` fields are
zero when absent: empty string, 0, nil).

```go
// Archive lock, vault lock and observation (section 6)
func EnsureArchive(ctx context.Context, s *vault.Store, k Kit) error          // Mkdir archive/ under the vault lock if absent
func WithArchive(ctx context.Context, s *vault.Store, k Kit, fn func(ctx context.Context) error) error // EnsureArchive, then WithNamedLock(".forgia/archive/.archive.lock"), emits archive.begin/end
func withVault(ctx context.Context, s *vault.Store, k Kit, name string, fn func(tx *vault.Tx) error) error // the only WithLock caller; emits vault.begin/end {Name: name}
func readArchive(ctx context.Context, s *vault.Store, k Kit, op readOp, name, rel string, max int64) (*vault.ReadHandle, vault.StreamResult, error) // the only HashFile/OpenRead caller; op opHash or opOpen
func hashFile(ctx context.Context, s *vault.Store, k Kit, name, rel string, max int64) (vault.StreamResult, error) // readArchive(opHash)
func openFile(ctx context.Context, s *vault.Store, k Kit, name, rel string, max int64) (*vault.ReadHandle, error) // readArchive(opOpen)
func txRemove(ctx context.Context, tx *vault.Tx, k Kit, name, rel, wantSHA256 string, max int64, allowMissing bool) error // the only Tx.Remove caller; emits remove.hash {Path: rel}

// Identity, files, members (section 3)
type Selection struct{ /* section 4 */ }                                 // plus NewSelection, Has, Without (section 4)
type SourceFile struct{ Rel, LogicalPath, SHA256 string; Size int64 }   // section 4
type Candidate struct{ Identity Identity; Terminal, ContractRevision string; Files []SourceFile; Warnings, Blockers []contract.Issue }
func ManifestOf(c *Candidate) Manifest                                   // kind, id, fd and the sorted files of the candidate; Revision() gives the item revision
func ValidTxn(s string) bool                                             // ^tx-[0-9]{8}T[0-9]{6}Z-[0-9a-f]{8}(-[0-9]{1,3})?$
func ValidPackName(s string) bool                                        // ^pack-[0-9]{8}-[0-9a-f]{8}$
func ValidLogicalPath(p string) error                                    // path rules of decision 1 (path_invalid), without the case-collision rule
func FilesFromMembers(members []MemberRef, itemRevision string) ([]File, error) // members whose name starts with "<itemRevision>/", prefix stripped, sorted; empty result is an error

// ZIP (section 8)
type PackWriteMember struct{ Member, LogicalPath, SHA256 string; Size int64; Open func() (io.ReadCloser, error) } // Open must read through openFile
func WritePack(w io.Writer, members []PackWriteMember, modified time.Time, lim Limits) ([]MemberRef, error) // sorted, Store fallback, verifies size and SHA-256 while streaming; modified is converted to UTC and truncated to seconds
type PackExpect struct{ SHA256 string; Size int64; MembersDigest string; Members []MemberRef } // zero fields are not checked
type PackInfo struct{ Name, SHA256 string; Size int64; Members []MemberRef; MembersDigest string } // Name is the file stem
func VerifyPack(ctx context.Context, s *vault.Store, k Kit, rel string, e PackExpect, lim Limits) (*PackInfo, error) // ZIP safety, every member decompressed and hashed; no vault lock
// OpenPackMember streams ONE member of ONE named pack (repack reads from a specific source,
// not the catalog-based Resolver). It applies the ZIP safety rules, requires the entry to
// exist, caps the output at want.Size (+1 detected), and the final Read returns member_mismatch
// when size or SHA-256 differs from want. It does not hash the whole pack (the caller verified it).
func OpenPackMember(ctx context.Context, s *vault.Store, k Kit, packRel string, want MemberRef, lim Limits) (io.ReadCloser, error)

// Pack index (section 2)
type PackIndex struct{ Pack, PackSHA256 string; PackSize int64; Txn, CreatedAt string; Members []MemberRef } // members sorted by Member; Schema is written by MarshalIndex
func NewPackIndex(pack, packSHA256 string, packSize int64, txn, createdAt string, members []MemberRef) (PackIndex, error) // validates names, sorts, uniqueness, case collisions, <= 2,000
func MarshalIndex(ix PackIndex) ([]byte, error)                          // canonical + "\n", size-checked
func ParseIndex(sc *Schemas, name string, b []byte) (*PackIndex, error)
func CreateIndex(tx *vault.Tx, ix PackIndex) error                       // create-once; different bytes: index_conflict
func IndexRel(pack string) string                                        // ".forgia/archive/packs/<pack>.index.json" (all *Rel helpers return project-relative paths)
func PackRel(pack string) string                                         // ".forgia/archive/packs/<pack>.zip"
func LoadIndexes(ctx context.Context, s *vault.Store, k Kit) (*IndexSet, error)
type IndexSet struct{ Indexes []*PackIndex /* sorted by Pack */; Warnings []contract.Issue }
func (is *IndexSet) Pack(name string) (*PackIndex, bool)
func (is *IndexSet) Find(sha256 string, size int64) []IndexHit           // packs in name order
type IndexHit struct{ Pack string; Member MemberRef }

// Catalog (section 7)
type CatalogItem struct{ Kind, ID, FD, Identity, ItemRevision string; Sequence int
	Terminal, ContractRevision, ArchivedAt, Txn string; Files []File }   // FD only for kind sdd; ContractRevision empty for legacy-fd
func NewCatalogItem(id Identity, itemRevision string, sequence int, terminal, contractRevision, archivedAt, txn string, files []File) (CatalogItem, error) // derives Kind, ID, FD, Identity; requires Manifest.Revision() == itemRevision; sorts files
func MarshalItem(it CatalogItem) ([]byte, error)
func ParseItem(sc *Schemas, rel string, b []byte) (*CatalogItem, error) // schema + Go rules
func CreateItem(tx *vault.Tx, it CatalogItem) error                      // create-once; identical bytes accepted; different: catalog_conflict
func ItemRel(id Identity, itemRevision string) string
func ReadCatalog(ctx context.Context, s *vault.Store, k Kit, id Identity) ([]CatalogItem, error) // valid items of one identity, sequence order; invalid item: catalog_corrupt
func ItemIdentity(it CatalogItem) Identity                               // base identity with Revision = ItemRevision

// Resolution (section 7)
type Item struct{ CatalogItem; Rel string }
type Located struct{ Item *Item; Files []LocatedFile }
type LocatedFile struct{ File; Pack, Member string }

// Releases (section 7)
type ReleaseDoc struct{ Release, Summary, CreatedAt string; Items []ReleaseItem } // ReleaseItem{Identity, ItemRevision}

// Journal (section 2; 005A parses, 005B writes)
type Journal struct{ Txn, Kind, State, CreatedAt, UpdatedAt string; Prune bool
	Items []JournalItem; Packs []JournalPack; Sources []JournalSource
	Transitions []JournalTransition; Notes []string; AbortReason string }
type JournalItem struct{ Identity, ItemRevision string; Sequence int; Terminal, ContractRevision, ArchivedAt, Action, Pack string }
type JournalPack struct{ Name string; Items []string; Members int; MembersDigest, PackSHA256 string; Size int64 } // PackSHA256 and Size zero before state built
type JournalSource struct{ Pack, PackSHA256 string; Size int64; IndexSHA256 string }
type JournalTransition struct{ State, At string }
func MarshalJournal(j Journal) ([]byte, error)                           // canonical + "\n"; schema and Go rules; size checked against vault.MaxStoredDocumentBytes (document_too_large)
func ParseJournal(sc *Schemas, txn string, b []byte) (*Journal, error)
func JournalRel(txn string) string
type JournalFile struct{ Txn, Rel string; Journal *Journal; Revision string; Issues []contract.Issue } // Journal nil when Issues has an error; Revision is the store revision of the bytes read
func ListJournals(ctx context.Context, s *vault.Store, k Kit) ([]JournalFile, error) // sorted by txn; corrupt ones carry the issue
func MembersDigest(m []MemberRef) (string, error)                        // section 3

// Selection and blockers (section 4)
func SortBlockers(b []contract.Issue)
```

(`Resolver`, `NewResolver`, `Item`, `Locate`, `ReadFile`, `Release`, `Reload`,
`Warnings`, `Verify`, `Extract`, `CreateRelease`, `GetRelease`, `ListItems`, `Counts`
and the view functions are as listed above and are also frozen.)

`View` functions in `view.go` are the only place read-side result keys are built
(SDD-006 CLI and MCP never build them by hand): `ResolveView`, `VerifyView`,
`ReleaseView`, `ListView`, `CountsView`, `IssuesView` (reusing
`contract.IssuesView`). 005B adds `PackView`, `RepackView`, `RecoverView` in
`view_txn.go`. Keys: resolve `{identity, item_revision, kind, id, fd?, sequence,
terminal, contract_revision?, archived_at, files[{logical_path, sha256, size, pack,
member}], warnings[]}`; verify `{verified, issues[], counts{packs, indexes, items,
releases, journals_unfinished, quarantined, retired}}`; release `{release, summary,
created_at, items[{identity, item_revision, terminal}], written, view_written}`.

### 6. Archive lock and step hook (`lock.go`, `step.go`)

`WithArchive` is the only place the archive lock is taken: `EnsureArchive` (vault
lock, `Mkdir`, released) then `WithNamedLock` (waits up to 15 s, then `conflict`; the
15 s is nominal, a context deadline shortens it, decision 16). Lock order everywhere
in the package is **archive lock, then vault lock**, never the reverse; the context
handed out by `WithNamedLock` is passed to every call below it. `Step` (nil means
none) is called **after** the durable effect a point names; a non-nil error makes the
operation return it immediately with no further effect, no cleanup and no write (a
simulated crash; deferred lock releases still run, as for the SDD-001 `FaultHook`).
005B adds its own points and tables.

**Observation seam (decision 21).** `Kit.Trace` receives `Event{Op, Path, Name}` in
call order for: `archive.begin`/`archive.end` (`WithArchive`), `vault.begin`/
`vault.end` (`withVault`; `Name` is the call-site label, for example `plan.collect`),
`hash`/`open` (`readArchive`; `Path` is the project-relative path) and `remove.hash`
(`txRemove`; the hash of the file inside `Tx.Remove`). The events are emitted
synchronously on the calling goroutine; `Trace == nil` costs nothing. Tests record
the stream and assert: (a) between `vault.begin` and `vault.end` there is no `hash`
or `open` event with a path under `archive/packs`, `archive/tmp`, `archive/retired`,
`archive/quarantine` or `archive/catalog` (reads of archive content never run under
the vault lock); `remove.hash` of a pack under `archive/tmp/<txn>/` is the only
allowed content hash under the vault lock, and only at the abort and recovery call
sites 005B names (its Constraints); (b) every `vault.begin` lies between an
`archive.begin` and its `archive.end` (lock order), except the single `vault.begin`
of `EnsureArchive` before the archive lock exists, which creates only the directory;
(c) a resolution event stream contains no `vault.begin` and no `archive.begin`.

**Step points of 005A and the vault lock.** Each point states whether it fires while
the vault lock is held; the probe (below) must find exactly this:

| Point | Durable effect | Vault lock held at the hook | Archive lock held |
|---|---|---|---|
| `release.after_json` | `releases/<name>.json` created, no view | yes (inside the `Create` closure) | yes |
| `release.after_view` | `releases/<name>.md` created or replaced | yes (same closure) | yes |

**Probe technique (no seam needed beyond `Kit.Step`).** Inside a `Step` hook the test
uses a **second `*vault.Store` handle on the same root** and a 50 ms context:
`s2.WithLock(ctx50ms, fn)` succeeds exactly where the table says "no" and returns
`conflict` where it says "yes"; `s2.WithNamedLock(ctx50ms, ".forgia/archive/.archive.lock",
...)` returns `conflict` at every point of an archive operation. (`acquireLock` bounds
its wait by the context deadline, so no change to `vault.lockWait` is needed.) The
**inverse test** holds the vault lock externally (a second handle whose closure blocks
on a channel) and runs the read-only phases (`Locate`, `VerifyPack`, `OpenPackMember`,
`Resolver.ReadFile`, `Extract`, `ListItems`, `Counts`, `CatalogDerived`) with a 2 s
context: all complete, because they take no vault lock; and holds only the archive
lock externally and requires `CreateRelease` and `Verify` to return `conflict` after
their deadline. Reads with both locks held externally succeed.

### 7. Catalog, resolution, releases (`catalog.go`, `resolve.go`, `release.go`)

**Catalog files** are created once with `Tx.Create` (`catalog/<...>/<rev>.json`,
`Canonical + "\n"`). A read validates schema, then the Go rules (revision equals the
manifest digest and the file name, identity, sort, scope). `.tmp-*` leftovers are
ignored by reads (005B's recover removes them).

**Item selection without a revision** (`Resolver.Item("sdd:FD/SDD")`,
`Derived.Archived`): collect the valid items of the identity; if any has terminal
`finalized`, take the one with the greatest `sequence` among those; otherwise the
greatest `sequence` (002C decision 11). Duplicate sequences or an invalid item for
the identity are `catalog_corrupt`.

**Resolution of an item** (`Resolver.Locate`):

1. Read the catalog item (above). 2. Load the pack indexes under `packs/` once per
`Resolver` (schema, sorted, size within limits; a malformed index is skipped with
warning `index_invalid`). 3. For each catalog file, find index entries with the same
digest and size, preferring the entry whose member name is
`<item_revision>/<logical_path>`, packs in name order. 4. A pack is usable only if it
is present, its size equals `pack_size` and its SHA-256 equals `pack_sha256` (checked
once, on first use); otherwise skip it with warning `pack_mismatch` or `pack_missing`
and try the next candidate. 5. A file with no usable candidate makes the item
`item_unresolved` listing every missing logical path. `ReadFile` opens the pack with
`Store.OpenRead`, applies the ZIP safety checks, finds the member, reads it with
`io.LimitReader` at the declared size, and requires size and SHA-256 equal to the
**catalog** values (`member_mismatch`); it re-checks the deny policy on
`.forgia/<logical_path>` first (`policy_denied`, no bytes returned).
`Resolver.Release(name)` reads and validates the release index, resolves every item
by `{identity, item_revision}` and returns them; any unresolvable item fails the
call naming it. `Locate` takes neither lock; a test records the `Kit.Trace` stream and asserts
no `vault.begin` and no `archive.begin` during resolution of 100 items.

**Releases.** `CreateRelease` (`WithArchive`): validate name, summary (`ScanText`),
items sorted, uniqueness; require every item to exist in the catalog and `Locate`
(decision 13; hashing under the archive lock only); then one short vault lock:
`Create` `releases/<name>.json`; step `release.after_json`; `Create`/`Replace` the
generated `releases/<name>.md` (title, summary as blockquote lines, the item table);
step `release.after_view`. A crash after the JSON leaves a release without its view:
the identical repeat completes it (`view_written: true`); `verify` reports
`release_view_stale`. 005B's `Recover` does not own releases; there is no release
journal.

### 8. ZIP rules (`zipwrite.go`, `zipread.go`, `verifypack.go`)

Reading (`openPack`: `Store.OpenRead(rel, MaxPackBytes)` then `zip.NewReader`) is the
only way packs are opened. In order, the first violation names a rule ID and rejects
the pack: `zip_invalid` (central directory unreadable or truncated); `zip_comment`
(non-empty comment); `zip_too_many` (more than 2,000 entries); per entry: `zip_name`
(empty; absolute; `.` or `..` segment; empty segment; backslash; colon or drive
letter; control character; invalid UTF-8; trailing slash; longer than 305 bytes; not
`<64 lowercase hex>/<valid logical path>`), `zip_duplicate` (exact or
case-insensitive duplicate, `strings.ToLower` key), `zip_non_regular` (directory,
symlink, device, FIFO or any non-regular mode bit), `zip_encrypted` (flag bit 0),
`zip_method` (anything but Store and Deflate), `zip_member_size` (declared size over
32 MiB), `zip_ratio` (a **deflated** entry whose declared uncompressed size is over
`1000 *` compressed size, or compressed size 0 with data; a Store entry is exempt
because its ratio is 1); then `zip_total_size` (sum of declared sizes over 1 GiB,
overflow-safe). zip64 records are accepted when the above limits hold. While reading
a member, output is capped at the declared size plus one byte (more is
`zip_size_mismatch`) and the cumulative decompressed bytes per open pack are capped at
1 GiB. Writing applies the same limits before commit and the same name rules to the
names it generates (decision 12 for the method); a pack the writer produced must pass
its own reader (tested). `VerifyPack` additionally compares the file SHA-256 and
size, `members_digest` and the member list with `PackExpect`.

### 9. Extraction (`extract.go`)

Outside the vault, never through the vault store. Steps: (1) resolve and `Locate`
everything and `Store.CheckRead` every `.forgia/<logical_path>`; any failure returns
before anything is created; (2) `To` must be absolute and clean, its base not
`.`/`..`; `Lstat` of the parent: a directory and not a symlink
(`target_parent_invalid`), `Lstat` of `To`: absent (`target_exists`,
`target_symlink` name the finding); the resolved target must not be inside
`<project>/.forgia` (`target_in_vault`); (3) `os.OpenRoot(parent)`, `root.Mkdir(base,
0o700)` (fails if anything exists there), `root.OpenRoot(base)`; (4) per file: create
each directory component with `Root.Mkdir` (0700), `Root.OpenFile(name,
O_WRONLY|O_CREATE|O_EXCL, 0o600)`, stream the member through `ReadFile`'s checks while
hashing, fsync, close, then re-stat; the path is the validated logical path under
`<item_revision>/`, so `os.Root` also blocks a symlink raced into place. On any
failure Extract removes **only what it created** (files, then directories, via the
roots, in reverse order, then `To` itself) and returns the error; a partial target
never remains. Extraction never overwrites, follows or creates a symlink.

### 10. Verify (`verify.go`)

`Verify` (`WithArchive`-style lock but never creates `archive/`: absent directory is
a clean result) reports `contract.Issue`s with rule IDs and severity. Shallow: schema
and Go rules of every index, catalog item, release and journal; pack present with
size equal to the index; every catalog item resolvable at the locate level; every
release item resolvable; unfinished journals (`journal_unfinished`, error), packs
without index, indexes without pack, `.tmp-*` leftovers, unexpected entries,
`tmp_orphan`, `release_view_stale`; counts of packs, indexes, items, releases,
journals_unfinished, quarantined and retired entries. Deep (`Deep: true`): also
pack SHA-256 and every member decompressed and hashed (`member_mismatch`). The
lock makes a run during a transaction wait (or `conflict`), so transient states of a
running transaction are never reported (decision 16); states left by a crash are
reported as real. The tree is unchanged after every run (tree digest test).

### 11. Catalog `Derived` and wiring (`derived.go`, `counts.go`)

`NewCatalogDerived(s, sc)` implements `contract.Derived`: `Archived(identity)`
implements decision 18 and the selection rule above for `fd:<ID>` (checking `fd` and
`legacy-fd`) and `sdd:<FD>/<ID>`, returning `(itemRevision, terminal, ok, err)`; the
other four methods return false (archived items are not in the active vault; a
missing catalog directory is `ok=false`, I/O errors propagate). An identity with `@`
or another shape is `invalid_input`. It reads only; safe without a lock.

Wiring: in `internal/mcp/vault_derived.go` and `cmd/forgia/cmd/derived.go`, the third
argument of `records.NewDerived(store, schemas, contract.StoredOnly{})` becomes
`archive.NewCatalogDerived(store, archiveSchemas)`, with `archiveSchemas` built once
next to the existing one-time constructions in the same function
(`archive.NewSchemas(forgia.SchemasFS())`); no other line changes. The executor reads
the then-current `derived()` and changes only that. With the wiring, archived and
pruned SDDs count as `finalized`/`cancelled` in effective FD status, FD `complete`
and `closed`, dependency resolution (`requires: finalized`, the bundle's `archive`
state with the item revision) and ID allocation, with no edit to those modules.

### 12. Test-only pack builder (`packbuilder_test.go`, not shipped)

```go
// buildArchive packs the given active identities into one or more packs (lowered
// limits split them), writing only through the production functions of
// section 5 (Collect, WritePack, VerifyPack, MarshalIndex/CreateIndex,
// MarshalItem/CreateItem) in a fixed order with fixed txn names and times,
// assigns sequences in call order, optionally removes the active files with
// a plain Tx.Remove, and returns the txn, pack names and catalog items.
func buildArchive(t *testing.T, s *vault.Store, k Kit, spec archiveSpec) archiveResult
func plantPack(t *testing.T, ...)  // plants arbitrary (hostile) packs, indexes, items for corruption rows
func retireForTest(t *testing.T, s *vault.Store, pack string) // moves index then pack to retired/<txn>/, as 005B's retire does, for rotation-shaped read tests
```

It has no journal, no `Pack`, no recovery. 005B replaces it for the end-to-end
rows with the real transactions; 005A rows must pass with it alone.

## Constraints

- Go 1.25 language level; Go 1.25.14 and 1.27.4. Imports: stdlib (`archive/zip`,
  `os`, `io/fs`, ...), `internal/vault`, `internal/contract`, `internal/records`,
  `internal/guardrails` (`ScanText`) and the already pinned schema library. `archive`
  never imports `mcp`, `cmd` or the root package (the schema FS is passed in). No
  `init()`, no package-level mutable state, no clock read, no randomness, no
  environment read, no network, no process spawn. `Now` is always an argument.
- Writes only through `*vault.Tx` (catalog items, indexes, releases, the archive
  directory) and by `Extract` outside the vault; no stream write is made here.
  Indexes, catalog items and release JSON are created once; the release `.md` view
  is the only replaced file.
- **This SDD deletes nothing in the vault.** The only deletion is `Extract` removing
  what it just created. A test greps the non-test files of this SDD for `os.Remove`,
  `RemoveAll`, unlinks and `Tx.Remove`/`RemoveEmptyDir`/`RemoveTemps` and asserts
  the only hit is the extraction cleanup (005B owns the deletion list of FD section 8
  and its own grep test over its files).
- Archive documents never contain denied content; errors never echo file content.
- Lock order is archive lock then vault lock, never the reverse; every `WithLock`,
  `WithNamedLock`, `HashFile`, `OpenRead` and `Tx.Remove` call of the package goes
  through the helpers of `lock.go` (decision 21), enforced by the static test and the
  trace assertions of the Lock discipline row.
- The `archive` package compiles and its read paths run on every platform (no build
  tags in non-test files); mutating paths return the unsupported-platform error.
- Legacy behavior frozen: no legacy tool, listing or status output changes in a vault
  without archive files; the 20-tool catalogs are unchanged by this SDD.
- The only file outside the owned list that changes is the one narrow meta-test edit
  of decision 2 (diff-checked: at most the array-limit lines of `TestMetaSchemas`).
  The two schema-count assertions are SDD-004's conversion, not edited here.

## Best Practices

- One shared fixture builder (`fixtures_test.go`) creating a project, an approved
  paired FD, ready SDDs, finalized and cancelled SDDs through the exported `contract`
  and `records` libraries, legacy FDs (plain, slugged, with threat model, YAML SDD,
  duplicates), and synthetic closed legacy FDs for scale. Goldens only with
  `-update`; tree digests (path, mode, SHA-256) compared before and after every
  refusal and every read.
- Table-driven tests generated from the tables in this SDD (packability, ZIP rules,
  rule IDs); a test fails if a rule ID named here has no case.
- No sleeps, no wall clock; cross-process tests use the helper-child pattern of
  SDD-001 with file barriers.

## Test Requirements

All tests use temp directories and a temp `HOME`; none uses a network or a model.

| Level | Required behavior |
|---|---|
| Unit (A1) | Schemas: per file at least 8 valid and 20 invalid documents (every required field, every enum, limits at and above each bound, extra key, wrong `schema`, non-canonical `time`, float, 2,001 array elements, unsorted or duplicate members); the journal schema also with its pack/repack shapes; shared defs byte-identical across the four files. At least 100 cases. |
| Unit (A1) | **Meta-test amendment (B1):** `go test ./internal/contract/` passes with the four archive schemas present; the diff of `schema_test.go` is limited to the array-limit lines (asserted by the executor in the Work Log with the diff stat); **no assertion in this SDD's tests or in any test it touches counts the files of `schemas/v1`**: a test requires by name that `catalog-item`, `pack-index`, `release-index` and `journal` are present in `SchemasFS()` and in the embedded FS (set membership), and a precondition test (first thing the executor runs) fails with a clear message if `TestMetaSchemas` or the root `TestSchemasFSMatchesDisk` still asserts a count (SDD-004's conversion missing, Escalation); `schema_limits_test.go` of the archive package asserts, over `SchemasFS()`, that non-archive schemas still have no array above 500 (bundle `effective_permissions` 1,000) and every array of the four archive schemas has `maxItems` <= 2,000. Validator parity: 20 shared cases through `archive.Schemas` (internal constructor on two contract schemas) and `contract.Validator` give equal issues; a 1.3 MB index validates (cap 2 MiB), a 2 MiB + 1 document is `document_too_large`. |
| Unit (A1) | `ParseIdentity` and rendering: at least 30 cases (all three kinds, with and without `@`, bad kind, bad ids, uppercase or 63-hex revision, two `@`, missing slash, unicode), round trip. |
| Unit (A1) | `Manifest`: golden item revisions for fixtures of each kind; independent of input order; changing one byte, one path, `kind`, `id` or `fd` changes the revision; the terminal state and `sequence` do not; JCS-sorted keys; the manifest of a catalog item recomputes to its file name; `MembersDigest` golden and order-independent. |
| Unit (A1) | Path rules: 40 generated paths accepted/rejected; 240-byte limit exact (240 ok, 241 refused), multi-byte UTF-8 counted in bytes, `"` `\` controls NUL invalid UTF-8 refused, 255-byte segment limit, case collision; member name 305-byte bound; **depth 8: the deepest file SDD-004 writes passes, depth 9 is refused (N14)**. |
| Size (A1/A2) | **N-F worst case:** a pack index of 2,000 members with 240-byte paths (ASCII and 4-byte UTF-8 variants) serializes to exactly `sum(181 + 2P_i + digits_i)` plus the header (size equality asserted), `<= 1,340,000` bytes and `< 2 MiB`; the writer accepts 2,000 and refuses a 2,001st member (`zip_too_many`/split); catalog item with 2,000 files `< 800 KB`; release with 2,000 items `< 400 KB`; each below the 2 MiB store limit. (The journal worst case is asserted in 005B.) |
| Unit (A1) | ZIP writer and reader (`zipwrite`, `zipread`, `verifypack`): round trip of every kind; a pack built by the writer passes the reader; members sorted; deterministic bytes for equal input and `Modified`; 2,000 members ok and 2,001 refused; lowered-limit tests for member size, total size and item files; **a 1 MiB + 1 zero-filled member (ratio over 1,000) is written with `zip.Store`, is read back with ratio 1 and passes, a 100 KB whitespace file is deflated or stored by the same pure rule; **a Store entry whose `CompressedSize` differs from `UncompressedSize` is refused on read (`zip_size_mismatch`, hostile header, N-A3); two builds of one input with `Modified` given in a non-UTC zone and in UTC are byte-identical (UTC truncated to seconds) and a golden pack pins the bytes within one toolchain**; a deflate entry crafted with ratio 1,001:1 is refused on read (`zip_ratio`)**; zip64 header within limits accepted (crafted with `CreateRaw`); every rule ID of section 8 has a negative case built with `archive/zip` (names: `../x`, `/abs`, `a/../b`, `./a`, `a//b`, `a\b`, `C:/x`, `C:\x`, NUL, trailing `/`, missing hex prefix, uppercase prefix, 306 bytes; exact and case-only duplicates; directory, symlink (`SetMode(fs.ModeSymlink)`), FIFO entry; encrypted flag; method 12; zip comment; declared 33 MiB; ratio bomb 1,001:1; declared total over 1 GiB across 40 `CreateRaw` entries without data; entry whose real data exceeds its declared size stops at declared+1 with `zip_size_mismatch`; truncated file at 5 offsets including inside the central directory). At least 60 cases. |
| Unit (A2) | **Packability table** generated from section 4: at least 60 cases, one positive and every rule ID negative per kind, including: finalized and cancelled SDD, planned/ready/accepted/in-progress SDD (`not_terminal`), undecided and incomplete attempts, `.tmp-*` leftover, pending file, stale `WORKLOG.md`, tampered record (`records_unverified`), unknown regular file included with warning, symlink, read-denied file (refusal names the path, no content in any message), 32 MiB + 1 member, item with 2,001 files, **item total exactly `MaxTotalBytes` accepted and `MaxTotalBytes` + 1 `item_too_large` (lowered limits and a sparse-file case at the real constant, N9)**, 241-byte path, case collision; paired FD closed (all SDDs archived and pruned (planted by the builder); one SDD active and not selected: `sdd_not_archived`; selected (`Selection` holding its identity): packable; **selection decisions (A-B2): the same FD collected with `sel` containing both SDDs, one SDD (the other archived in the catalog), no SDD, and `sel.Without(x)`; the slot rule is evaluated against catalog ∪ selection, an SDD present only in the catalog with terminal `finalized` or `cancelled` satisfies it, a selected id of another FD does not**; missing: `sdd_missing`), `.tmp-*` directly in the FD folder `temp_leftover` (N5); **rejected and abandoned FD with cancelled SDDs ok, with a planned SDD on disk `sdd_not_cancelled`, with never-created planned SDDs ok (N-H); an SDD created and cancelled through the real `contract.Transition` under an already `rejected` FD, then collected: packable (pins the 002C `planned/ready -> cancelled` row, decision 8)**; planned/approved FD refused; **SDD archived while its FD is active counts finalized afterwards (O-6)**; legacy closed, rejected with all SDD files `cancelled`/`failed`, SDD `planned` blocks, slugged and threat-model members included, `_notes.md` excluded and left with warning, YAML SDD, subdirectory refused, no `sdd/` directory, two files declaring one ID and ID also a paired folder (`duplicate_id`), stem/id mismatch (`legacy_declaration`), unparsable candidate. `SortBlockers` ordering. `Collect` never writes (tree digest). |
| Unit (A2) | Catalog: create-once and identical-bytes acceptance, different bytes `catalog_conflict`; selection rule with several revisions (finalized beats a greater non-finalized sequence; greatest sequence otherwise; duplicate sequence `catalog_corrupt`); `CatalogDerived`: `Archived` for `fd:`, `sdd:`, `legacy-fd` through `fd:`, absent, `@` invalid, corrupt item for one identity errors while another identity answers, other four methods false; `Counts`; `ListItems`; `ArchivedIssue`. At least 25 cases. |
| Unit (A2) | Resolution and read: resolve by `identity@rev`, by identity alone, through a release; every file readable with digest check; pack skipped with warning when missing, truncated, or SHA-256 mismatched while a second pack holds the same digests (still resolves); `item_unresolved` lists missing paths; `ReadFile` refuses a path outside the item and a policy-denied path (policy changed after archive); `Resolver` hashes each pack once (counted as `hash` events of `Kit.Trace`, decision 21) for 100 resolutions; **the event stream of a resolution of 100 items contains no `vault.begin` and no `archive.begin`**; **a pack retired (index then pack moved to `retired/`, a second pack holding the members published) under a live `Resolver` reloads the index set and the next read succeeds; with no second pack it fails `item_unresolved` after exactly one reload (N7)**. |
| **Corruption (A2)** | FD acceptance 5, each row asserts the precise rule ID, the tree unchanged, and nothing written outside the target: truncated pack (cut at 5 offsets, to zero, size smaller than the index); tampered member (one byte flipped; **and** CRC-consistent substitution so only the SHA-256 differs); tampered index (member digest, member size, `pack_sha256`, `pack_size`, extra member, missing member, non-sorted, invalid JSON, schema-invalid, mismatching `pack` name); tampered catalog item (file digest changed with the old name, renamed to another revision, file removed, duplicate sequence, scope violation `catalog_scope`, schema-invalid); traversal and dot-segment names; case-insensitive duplicates; symlink entries; zip bombs (ratio, declared size, total, count, size lie); extraction target existing as directory, file, symlink to an existing directory, dangling symlink, parent a symlink, parent missing, target inside the vault, relative path; failed extraction (member tampered after 3 files) leaves no target and nothing else created; a successful extraction twice into one target is `target_exists`. At least 70 cases; every rule ID of section 8 and the Interfaces appears. |
| Unit (A2) | Releases: create with two items; two releases citing one item revision; every item must exist and resolve (missing item, unresolved item refused, tree unchanged); empty, duplicate identity, bad name, summary with a secret (`ScanText`), summary over 2,048 bytes; identical repeat `written: false`; different repeat `conflict`; view generated deterministically, a summary containing `### x` or `---` cannot forge a heading; crash after `release.after_json` (`Kit.Step`) completed by the identical repeat; **no pack is hashed while the vault lock is held during `CreateRelease` (trace assertion (a) of section 6 and the `Step` probe at `release.after_json`)**; `GetRelease` of a tampered release is `release_corrupt`; cross-process (helper child, 25 iterations): two identical `release create` give one `written: true` and one `false`, two different releases with one name give one `conflict`. At least 20 cases. |
| Unit (A2) | `Verify`: clean archive reports `verified: true`; each of the following is reported with its rule ID and severity: unfinished journal (planted), pack without index, index without pack, pack digest mismatch, member mismatch (deep only), catalog item unresolvable, catalog corrupt, release item unresolvable, release view stale, `.tmp-*` leftover, unexpected entry, `tmp_orphan`; shallow and deep modes; read-only (tree digest unchanged, **allowing exactly the one empty `.archive.lock` file that the first locked run creates, N-A5, which the test names**); absent `archive/` is clean and creates nothing; **`Verify` waits for a held archive lock and returns `conflict` after the wait (a 50 ms context deadline; the `LockWait` constant is nominal, decision 16), and never reports the transient state of a transaction that holds the lock (N2: a helper child holds the lock with a pack in `tmp/` while `Verify` runs after release: no `tmp_orphan` of the finished run)**. |
| **Lock discipline (A1/A2)** | The seam of decision 21 and section 6. (1) **Static test** (`lock_static_test.go`): `go/ast` parse of every non-test file of `internal/archive` (005B's files included once they exist); any call whose selector is `WithLock`, `WithNamedLock`, `HashFile`, `OpenRead` or `Remove` outside `lock.go` fails the test (selector-name based, conservative; a self-check plants a violating source in a temp dir and requires the failure). (2) **Probe** (`lock_probe_test.go`): at each `Kit.Step` point of 005A (`release.after_json`, `release.after_view`) a second `Store` handle with a 50 ms context finds the vault lock held (`conflict`) and the archive lock held (`conflict`), as the table of section 6 says; outside the closures both are free. (3) **Inverse test**: the vault lock is held externally (second handle, closure blocked on a channel) and `Locate`, `VerifyPack`, `OpenPackMember`, `Resolver.ReadFile`, `Extract`, `ListItems`, `Counts`, `CatalogDerived` complete within 2 s; with only the archive lock held externally `CreateRelease` and `Verify` return `conflict` after a 50 ms deadline; with both held, reads succeed. (4) **Trace assertions** of section 6 (a)-(c) over `CreateRelease`, `Verify`, `Extract` and a resolution of 100 items; `vault.begin` before `archive.begin` is a failure except the `EnsureArchive` directory creation. (5) `Kit.Trace == nil` changes no behavior (tree digests equal with and without a recorder). |
| Unit (A3) | Wiring (`vault_derived_archive_test.go`, `derived_archive_test.go`): with the real `derived()`, an archived and pruned SDD (builder) is effective `finalized` in the FD's states; an FD with all SDDs archived becomes `complete` and `lifecycle_set closed` succeeds; `requires: finalized` on an archived dependency is resolved and the bundle shows `archive` with the item revision; an archived cancelled SDD does not satisfy `requires: finalized`; an archived ID is occupied for allocation (`conflict` for `fd_create`/`contract_create`); the two functions differ from `StoredOnly` wiring only by the third argument; schemas constructed once per process (counted). |
| Scale (A3) | Read-side scale (FD acceptance 9, read part): an archive of 2,000 synthetic closed legacy FDs (FD file plus two SDD files each, 6,000 members) built with the builder into at least 3 packs (default limits, each pack at most 2,000 members, each index under 2 MiB); resolve all 2,000 through one `Resolver` and through one 2,000-item release: pack SHA-256 computed once per pack (counted), indexes parsed once each, every file digest verified; `Verify{Deep}` clean; peak heap growth during the resolution stays under 128 MiB (`runtime.MemStats`); an index of exactly 2,000 maximal members verifies; a streaming test writes and reads four 32 MiB incompressible members with heap growth under 64 MiB (skipped under `-short`). |
| **E2E-R (A3)** | Read-side scenario, the first half of the release instruction, in `internal/archive/e2e_read_test.go` using the real `contract`, `records` and wired derived libraries, not fakes: (1) create an approved paired FD with two SDDs; drive SDD-001 through a failed attempt, a rejected decision, a contract update, ready again, a delivered attempt with review, acceptance and finalization; cancel SDD-002; close the FD; also a closed legacy FD with a threat model. (2) Build the archive with the test-only builder (two packs, active files removed): `Archived` answers with revision and terminal, listings stay consistent, FD stays `closed`. (3) **Locate and read by identity and revision:** `Item("sdd:FD-x/SDD-001@<rev>")` and without revision; read `finalization.json`, the FD Markdown, the legacy FD file and the **superseded consumed contract snapshot** (`attempts/<first>/contract/SDD-001.json`), each digest equal to the catalog digest. (4) Create two release indexes (`r-1`, `r-2`) citing the same item revision; resolve and read through each; extract an item and a release into fresh directories and compare trees. (5) A new `Store` and `Resolver` (a new process in effect) read every item and both releases with digest checks. Rotation, repack and interruption are 005B's E2E-1. |
| Regression | `go vet ./...`, `gofmt -l` clean on owned files; `go test ./...` on Go 1.25.14; `go test ./internal/archive/ ./internal/contract/ ./internal/mcp/ ./cmd/...` on Go 1.27.4; `go test -race ./internal/archive/ ./internal/mcp/`; statement coverage of every new file >= 85%; `GOOS=windows`, `linux`, `darwin` `go vet ./...` (a test confirms `CreateRelease` returns the unsupported-platform error on a non-darwin/linux stub and reads work); the deletion grep test of Constraints; `go.mod`/`go.sum` unchanged; legacy tests unchanged; the `schema_test.go` diff limited as stated. |

## Acceptance Criteria

- [ ] AC-1: the four schemas exist, are embedded without editing `embedded.go`, the
  002A meta-test passes **as amended by the one narrow edit of decision 2** (diff
  limited to the array-limit lines) **and as converted by SDD-004 to name checks**
  (no count of schema files is asserted anywhere; this SDD's tests check only its four
  names), the independent `schema_limits_test.go` holds, and the size derivation (N-F)
  is asserted at the worst case.
- [ ] AC-2: items, manifests and item revisions are as specified; every packability
  rule and blocker ID holds, including N-H (rejected/abandoned FD with cancelled
  planned SDDs, never-created SDDs, the real `contract.Transition` cancellation under
  a rejected FD, legacy handling, duplicate IDs), O-6, `item_too_large` by files and
  by total, and read-denied refusals.
- [ ] AC-3: ZIP writing and reading follow section 8: Store fallback instead of
  `zip_ratio` on write, ratio still enforced on read, every rule ID has a negative
  case, a pack written by the writer passes the reader.
- [ ] AC-4: resolution, digest-checked reads, release indexes (creation included) and
  extraction work by `identity@revision`, by identity, and through release indexes,
  take no lock on read, reload the index set when a pack vanishes, and extraction
  writes nothing outside its newly created target and cleans only what it created.
- [ ] AC-5: the corruption suite (FD acceptance 5, read side) passes with precise
  rule IDs and trees unchanged.
- [ ] AC-6: `Verify` takes the archive lock, is read-only, reports every listed rule
  ID, and never reports the transient state of a running transaction.
- [ ] AC-7: `CatalogDerived` implements `Archived` with `sequence` and terminal state
  per 002C decision 11 and is wired by editing only the two `derived()` functions;
  effective FD status, dependencies and allocation consult the catalog.
- [ ] AC-8: scale and limits (FD acceptance 9, read part): 2,000 items across several
  packs resolve through one `Resolver` within the thresholds; worst-case index under
  2 MiB.
- [ ] AC-9: E2E-R passes and demonstrates locate and read by identity and revision and
  through release indexes on a real contract/records scenario.
- [ ] AC-10: coverage and toolchain thresholds met; no file outside the owned list
  changed except the one narrow meta-test edit and the two `derived()` edits;
  `go.mod`/`go.sum` unchanged; the exported functions and types for 005B (section 5)
  exist with exactly the listed fields and signatures, `Collect` takes the
  `Selection`, and the lock seam (`Kit.Trace`, `withVault`, `readArchive`, `txRemove`)
  is the only route to the vault primitives, proven by the static, probe, inverse and
  trace tests of the Lock discipline row.
- [ ] AC-11: the independent review after checkpoint A2 has been requested and its
  verdict recorded in the Work Log before A3 started.

## Context

- [ ] `.forgia/fd/FD-012-contracts-results-archive.md` (section 8 in full including
  the "After prune", ZIP safety, deletion list, lock order; acceptance 1, 3, 4, 5, 9;
  review state refinements)
- [ ] `operations/forgia/contracts-results-archive-mandate.md`, section "Explicit
  release instruction" (locate and read by identity/revision and release indexes,
  references valid after rotation, recovery after an interrupted transaction)
- [ ] `operations/forgia/contracts-results-archive/reviews/sdd005-r1-review.md`
  (B1-B5, N1-N14, decisions, proposed split) and the former draft
  `.forgia/sdd/FD-012/SDD-005-archive-core.md` (kept by the coordinator for history)
- [ ] review notes `operations/forgia/contracts-results-archive/reviews/fd012-r2-gate1.md`
  (N-6), `fd012-r3-gate1.md` (N-F, N-H), `fd012-r4-gate1.md` (N-F, N-H, O-6, O-7)
- [ ] `.forgia/sdd/FD-012/SDD-001-store-extensions.md` and `internal/vault/store_ext.go`,
  `store_named_lock.go`, `store_fault.go` (`OpenRead`, `HashFile`, `WithNamedLock`,
  fault points; note `OpenRead`/`HashFile` refuse `max <= 0`)
- [ ] `.forgia/sdd/FD-012/SDD-002A-contract-foundation.md`, `002B`, `002C` (`Canonical`,
  `CanonicalOf`, `Digest`, `ParseStrict`, `Issue`, `PreconditionError`, `SchemasFS`,
  `Derived`, decision 1 and 11, the transition row `SDD planned/ready -> cancelled`,
  `EffectiveSDD`, `CollectSDDStates`, `Bundle`) and the implemented
  `internal/contract/schema_test.go` (`TestMetaSchemas`, array limit)
- [ ] `.forgia/sdd/FD-012/SDD-003-contract-surfaces.md` (the `derived()` hand-off,
  `archiveTools()` seam, allocator and catalog identity lookups, status)
- [ ] `.forgia/sdd/FD-012/SDD-004-attempt-records.md` (`InventoryOf`, `Verify`,
  finalized state, temp leftovers, attempt layout, decision 13 validator pattern,
  `ScanText`)
- [ ] `internal/vault/document.go` (`ListFDs`, `ListSDDs`, `Record`, `Reader`),
  `internal/vault/store.go` (`Tx`, `Create`, `Replace`, `CheckRead`, `Revision`)

## Escalation and out of scope

- A needed change in a 001, 002A/B/C, 003 or 004 file beyond the one granted
  meta-test edit (a missing or renamed export, `embedded.go` not embedding the new
  schemas, a records or contract rule that contradicts packability): stop and report
  (route: designer).
- The meta-test edit proves insufficient (for example another 002A test also caps
  arrays): stop and report to the coordinator; do not widen the edit. If a test still
  asserts a **count** of the files in `schemas/v1` (SDD-004's conversion to name
  checks is missing or incomplete), stop and report: this SDD never edits it.
- The real `contract.Transition` test of decision 8 fails (002C refuses cancelling an
  SDD under a rejected or abandoned FD): report (route: designer); this is the only
  condition under which decision 8 is revisited.
- A primitive of SDD-001 that cannot give a stated guarantee (`WithNamedLock`
  unavailable for `Verify` on a platform that needs it, `os.Root` lacking an
  operation extraction needs on a supported platform): stop (route: designer); never
  weaken extraction guarantees.
- The coordinator may prefer a different choice for decisions 8, 11, 12 or 15; a
  change is a documented edit of this SDD, not an executor judgment.
- Legacy output would change in a vault without archive files: stop (designer).
- A human decision (for example deleting retired or quarantined packs, or attributing
  a release): route human. Forgia never deletes them.
- At most two correction cycles after independent review before escalation.

**Hand-off to SDD-005B.** The exported functions of Interfaces 5, the schemas, the
ZIP library, `Collect`, the catalog and index writers, `Resolver`/`Locate`, the
lock helper and trace seam (`Kit.Trace`, `withVault`, `readArchive`, `txRemove`), the
`Selection` argument of `Collect` and the step hook. 005B must not edit any 005A
file.

**Hand-off to SDD-006 (surfaces).** Library functions and view keys of section 5 are
the contract: `forgia archive verify|resolve|extract` (with 005B's `pack|recover|
repack`), `release create|show`, a list command over `ListItems`, and the MCP read
tools `archive_resolve`, `archive_get` (`Resolver.ReadFile` with the policy re-check),
`release_get`. The tools and commands accept `identity@rev` and split it (the release
document keeps identity and `item_revision` apart). Also assigned to SDD-006, with
the coordinator's approval to edit those SDD-003-owned files (decision 15):
`precondition_failed` for `contract_get`/`fd_get`/`sdd_get` of an archived ID using
`ArchivedIssue`, and archived counts in `forgia status` using `Counts`. **O-7
confirmation:** under the planning snapshot rule `journal/`, `catalog/`, `releases/`
and `archive/.archive.lock` keep content hashing (small documents, replaced journals
change size or digest); `packs/` (zips and their `.index.json`), `retired/`,
`quarantine/` and `tmp/` are path, size and mtime only. Pack, repack, recover and
`release create` are CLI-only.

**Hand-off to SDD-007 (documentation).** Archive layout and identity syntax;
packability (including rejected/abandoned FDs: **both orders work**, cancel the SDDs
first or reject first; legacy duplicate IDs; `_`-files left), `verify` (takes the
archive lock), `resolve`, `extract` (layout, target rules), release indexes, limits
(2,000 members, 32 MiB, 1 GiB, ratio 1,000 with Store fallback on write, 240-byte
paths), that the first read of an archived file in a new process hashes the whole pack
(up to 1 GiB) once, that `verify` creates the empty `archive/.archive.lock` on first
use, that archiving shrinks the active vault but not Git history, and the doc
examples that the E2E suites exercise. 005B hands over the transactional part.

## Constitution Check

- [x] Approved FD revision and review provenance recorded (FD-012 r4, Gate 1).
- [ ] Tests specified for every behavior (Test Requirements).
- [ ] Fail-closed: refusal as a whole on blockers, create-once files, digest-checked
  reads, a validator that rejects instead of guessing, read paths without any
  deletion (tick the unticked boxes on acceptance).
- [ ] No hardcoded secrets; no new dependency.

---

## Work Log

> Commit identifiers in this Work Log refer to the local development and audit
> history of FD-012. The public repository carries FD-012 as one release commit,
> so these identifiers are not published and have no public link.

### Agent

- Executor: Claude Sonnet 5.5 (AI), sole implementer of checkpoints A1 and A2
- Started: 2026-12-05
- Completed:

### Decisions

- Coordinator, before handoff (review sdd005ab-r2, blocking N-1 and N-2 and
  notes), binding additions to Interfaces 5 (frozen export list):
  - `func RuleOf(err error) (rule string, ok bool)` returns the stable rule ID
    carried by any error produced by this package (including
    `index_conflict`, `catalog_conflict`, `item_unresolved`, every ZIP safety
    rule and every packability rule); `ok` is false for errors without a rule
    (I/O, policy, platform). 005B branches only through `RuleOf`.
  - `func (k Kit) EffectiveLimits() Limits` returns the limits in force
    (members per pack, member bytes, pack bytes, item files, item bytes, items
    per transaction, logical path bytes, compression ratio), each the
    package default unless a test overrides it through `Kit`; 005B uses it
    instead of re-declaring constants.
  - The go/ast static lock test checks selector calls whose receiver type is
    `*vault.Store` or `*vault.Tx` (resolved with `go/types`), not every
    `Remove` selector; `Extract` cleanup through its own `*os.Root` is
    allowed and routed through a small helper `cleanupCreated`.
  - `openPack` goes through `openFile`; trace labels for `recover.tmp_clean`
    and repack aborts match the 005B step-point table exactly.
  - (Review sdd006-r1, B-2.) `Resolver.Item` (and every resolve entry point:
    `Resolver.Release`, `Extract`) returns, when no catalog item exists for the
    identity or for the requested revision, an error whose `RuleOf` is
    `item_not_found`, of class `invalid_input` (not `item_unresolved`, which
    stays for a catalog item whose files cannot be located; not
    `catalog_corrupt`). A syntactically invalid reference stays `invalid_input`
    without that rule. SDD-006 decides "absent versus found" only through this
    rule.
  - (B-3.) Frozen result types: `type ReleaseResolved struct{ Release string;
    Items []ReleaseResolvedItem }` with `type ReleaseResolvedItem struct{
    Identity, ItemRevision string; Files []LocatedFile }` (each `LocatedFile`
    carries logical path, sha256, size, pack, member); `type ExtractResult
    struct{ Dir string; Items int; Files int; Bytes int64 }` (`Dir` absolute
    target, `Items` items written, `Files` and `Bytes` totals written).
  - (B-3.) `func (it *Item) Summary() ItemSummary` maps `Identity` = the
    catalog `Identity` string (base identity, no revision), `ItemRevision`,
    `Terminal`, `ContractRevision`, `ArchivedAt`, `Sequence`, `Files` =
    `len(Files)`; it is the input of `ArchivedIssue`.
  - (B-3.) `Resolver` is not safe for concurrent use; a caller sharing one
    `Resolver` between goroutines serializes every method call (including
    `Reload` and `Warnings`) with its own mutex. `Locate` results are not
    cached by the library.

- Executor, checkpoint A1 (decisions and deviations, fail-closed where the text was silent):
  - Precondition checked first: neither `TestMetaSchemas` nor `TestSchemasFSMatchesDisk`
    asserts a count of the schema files (SDD-004's conversion is in place); the archive
    package keeps a test (`TestPreconditionNoSchemaCountAssertion`) that fails with a
    clear message if that changes. The only edit outside the owned list is the meta-test
    array limit: `git diff --stat` of `internal/contract/schema_test.go` is
    `1 file changed, 4 insertions(+)`, all inside the `case "array"` branch.
  - Error model: every error of the package is `*archive.Error{Rule, V *vault.Error,
    Issues}` and unwraps to the classified vault error, so `vault.CodeOf` keeps working
    and `RuleOf` returns the rule. Classes: caller input problems are `invalid_input`;
    corrupt or inconsistent archive data (ZIP, index, catalog, release, journal) and
    digest or size mismatches are `conflict`; platform and I/O stay `io_error`.
  - `ValidLogicalPath` also refuses `:` (decision 1 is silent, ZIP section 8 refuses a
    colon in a member name; a writer must never produce a name its reader rejects).
  - `WritePack` uses `zip.Writer.CreateRaw` so the method is chosen from the real
    compressed size. `CreateRaw` derives no time fields, so the writer sets the DOS date
    and time and the extended-timestamp extra field itself (UTC, whole seconds). A golden
    all-Store pack (ratio limit 1) pins the bytes independent of the deflate encoder;
    its digest was recomputed and its headers inspected with an independent Python zip
    reader before it was pinned. Manifest and members-digest goldens were recomputed
    independently the same way.
  - Toolchain finding (decision 12 predicted a boundary difference): the Go 1.27.4
    `compress/flate` encoder reaches about 510:1 on zero-filled content, Go 1.25.14 about
    1,011:1. The 1 MiB + 1 zero member is therefore Store on 1.25.14 and Deflate on
    1.27.4. The tests assert the pure rule and the reader invariant on both toolchains,
    and a lowered ratio (100) makes the Store fallback deterministic on both.
  - Reader mapping of decoder failures: more or fewer bytes than declared
    (`zip.ErrFormat`, `io.ErrUnexpectedEOF`) is `zip_size_mismatch`; a checksum failure
    or corrupt stream is `member_mismatch`. Added rule IDs, all conflict class:
    `member_missing`, `pack_mismatch` (pack size or SHA-256), `pack_members_mismatch`,
    `index_pack_name`, `index_member_name`, `index_sorted`, `journal_txn`,
    `journal_state`, `journal_time`, `journal_size`, `journal_item`, `journal_pack`,
    `journal_source`, `journal_notes`, `journal_abort_reason` (abort_reason only with
    state aborted).
  - `MarshalJournal` and `MarshalIndex` have no `Schemas` parameter (frozen signatures):
    they apply the field forms and Go rules and the size check; the schema is applied by
    `ParseJournal` and `ParseIndex`, and the tests validate marshalled documents against
    the schemas.
  - `LoadIndexes` skips a malformed index with warning `index_invalid` (resolution);
    `Verify` (A2) reports the same finding as an error.
  - The static lock test uses `go/types` with the source importer (about 2 s); it fails
    when the package does not type-check, and a self-check over stub sources proves it
    flags `*vault.Store`/`*vault.Tx` calls and ignores `Remove` on other types.
  - Gate hygiene: `gofmt -l` is run on the changed files only (the repository holds
    pre-existing unformatted files outside this SDD, for example in `internal/vault`,
    `internal/guardrails`, `internal/mcp`).

- Executor, checkpoint A2 (decisions and deviations, fail-closed where the text was silent):
  - Error classes and rule IDs added by A2 (all `RuleOf` stable): `item_not_found`
    (invalid_input, the B-2 rule), `item_unresolved`, `path_not_in_item`,
    `pack_missing` and `pack_mismatch` (resolver warnings), `catalog_corrupt` (outer rule
    of `ReadCatalog`; the inner rule, for example `catalog_revision`, `catalog_scope`,
    `catalog_sorted`, `catalog_identity`, `catalog_sequence`, `catalog_terminal`, is in
    `Error.Issues` and returned as such by `ParseItem`), `catalog_conflict`,
    `release_name`, `release_summary`, `release_items`, `release_duplicate`,
    `release_sorted`, `release_time`, `release_conflict`, `release_corrupt`,
    `release_not_found`, `secret_detected` (policy_denied class), `target_invalid`,
    `target_exists`, `target_symlink`, `target_parent_invalid`, `target_in_vault`, and the
    verify rules `journal_unfinished`, `pack_without_index`, `index_without_pack`,
    `release_item_unresolved`, `release_view_stale` (warning), `tmp_orphan` (error),
    `temp_leftover` and `unexpected_entry` (warnings), `verify_unlocked` (severity
    `info`). Packability blockers use the names of section 4 plus `catalog_corrupt` when
    a slot's catalog item is corrupt.
  - `Collect`: files are hashed only when no blocker was found by the structural phase
    (a blocked candidate carries no files); an oversized member is detected from the
    oversize failure of `hashFile` (the `readOpt` pattern of 002A); a denial by the deny
    policy at any loader (`contract.Load`, `LoadLifecycle`, `EnumerateSDDs`,
    `InventoryOf`, `records.Verify`, `ReadDir`, `ListFDs`, `ListSDDs`) becomes a
    `read_denied` blocker naming the path and never an error; a legacy listing that
    fails to parse (the v0.8 whole-listing failure) is the blocker `legacy_unreadable`;
    `Discover` finds legacy candidates by file name (`FD-<id>.md`, `FD-<id>-<slug>.md`)
    without reading them. `SortBlockers` orders by rule, path and message (an `Issue`
    carries no identity; one candidate's findings share it).
  - `Resolver`: a pack is checked once per resolver (present, size equal to the index,
    SHA-256 equal) through `open` then `hash` events labelled `resolve.pack.*`; the
    resolver counts its index loads (an unexported counter) so the tests assert "exactly
    one reload". `Verify` shallow uses the same resolver in a size-only mode (no pack
    hashing), deep adds the pack SHA-256 and every member (`VerifyPack`); in deep mode a
    pack whose size differs is reported as `pack_mismatch` before the ZIP rules run (the
    precise rule for a truncated pack).
  - `EnsureArchive` takes no vault lock and emits no event when the directory exists.
  - Release view: summary lines are blockquoted (`> `), so a summary cannot forge a
    heading or a rule; an identical repeat regenerates a missing or different view.
  - Extraction: the vault test compares the resolved target's ancestors with the vault
    directory by `os.SameFile` (case-insensitive file systems); `target_exists` is
    returned for the vault directory itself.
  - Test infrastructure: `fixtures_test.go` holds the world (real `contract` and
    `records` libraries: approved FD, ready, finalized and cancelled SDDs, closed, rejected
    and abandoned FDs, legacy FDs) and a per-process cache of the archived scenario that
    is copied for every test (a build once, `TestMain` removes it); `packbuilder_test.go`
    is the test-only builder (production functions only; active files removed with a plain
    `Tx.Remove`). A test-local `Derived` wrapper (catalog-backed `Archived`) pins the O-6
    behavior until A3 wires `NewCatalogDerived` (its own rows stay in A3).
  - Not verifiable here: `CreateRelease` on a non-unix platform (the stub test is
    compiled by `GOOS=windows go vet` and skipped on darwin and linux); the unlocked
    `Verify` path is exercised through the internal `verify(..., locked=false)`.

- Executor, checkpoint A3 (decisions and deviations, fail-closed where the text was silent):
  - `derived.go`: `NewCatalogDerived(s, sc)` reads the catalog only (`ReadCatalog` and the
    selection rule of section 7). `Archived` answers `fd:<ID>` from `fd` items and, when
    there is none, from a `legacy-fd` item of that ID; `sdd:<FD>/<ID>` from paired SDD
    items. An identity with `@`, a `legacy-fd:` identity or any other shape is
    `invalid_input` (the lookup takes only the two shapes `contract` passes). A corrupt
    item of the queried identity is `catalog_corrupt` and contained to that identity. The
    other four answers are false. `counts.go` needed no change.
  - The two `derived()` edits: the third argument of `records.NewDerived` is
    `archive.NewCatalogDerived(store, archiveSchemas)`. `mcp.derived()` runs on every
    `Archived` lookup of the provider, so the archive schemas are compiled once per
    process by a package-level `sync.OnceValues` in each of the two owned files
    (`archiveSchemas`, with an `archiveSchemasBuilds` counter the wiring tests read).
    Deviation: `cmd/forgia/cmd/derived.go` also gains a small `brokenDerived` (fail
    closed when the archive schemas cannot compile), the twin of the one already in
    `internal/mcp`; no other line of those files changed.
  - Test fixtures: `world` (`fixtures_test.go`) now wires `records.NewDerived(..,
    NewCatalogDerived(..))`, so every earlier archive test also runs over the catalog
    Derived; the A2 test-local `testCatalogDerived` wrapper is removed and the O-6 test
    uses `w.d` (the switch the spec asked for). All earlier rows still pass.
  - Wiring rows (`vault_derived_archive_test.go`, `derived_archive_test.go`): the wiring
    tests plant a catalog item over the real files of an SDD or FD through the production
    `NewCatalogItem`/`CreateItem` and remove the folder (the catalog Derived never reads a
    pack, and the packing itself is covered by the archive package). The mcp tests use the
    tools and the real `contract` libraries: archived SDD counts finalized with the item
    revision and `ArchivedTerminal`, `requires: finalized` resolves from the archive and the
    exported bundle shows `source: archive` with the `item_revision`, an archived cancelled
    SDD is reported `cancelled` (never `finalized`), a cancelled sibling lets the FD reach
    `complete` and `lifecycle_set closed` succeeds, `contract_create` of an archived SDD or
    FD id is `conflict`, and `derived()` is the records Derived whose records answers equal
    the `StoredOnly` wiring (only `Archived` differs). The cmd tests drive the real CLI:
    an FD with one finalized and one cancelled SDD, both archived and pruned, closes; an
    archived SDD id cannot be created again; schemas compile once. Both counters are
    asserted to be exactly 1.
  - Deviation (scale): the 2,000-FD scale row builds its packs, indexes and catalog items
    with the production writers (`WritePack`, `VerifyPack`, `NewPackIndex`/`CreateIndex`,
    `NewCatalogItem`/`CreateItem`) from in-memory synthetic content and not through
    `Collect`: `Collect` of a legacy FD lists every FD file per call, which is quadratic
    over 2,000 FDs. The packability rules are covered by the A2 table. Default limits split
    the 6,000 members into four packs of at most 1,998 members (items are never split).
  - Scale and E2E-R rows live in `e2e_read_test.go` (the file named in the owned list; no
    new test file name was introduced). The scale row takes about 66 s on the reference
    machine (the streaming row is skipped under `-short`).

### Output

- Checkpoint A1 (schemas, identity, manifests, ZIP). New files: the four schemas in
  `schemas/v1/`, `internal/archive/{doc,errors,limits,types,ids,paths,schema,manifest,
  lock,step,zipwrite,zipread,verifypack,packindex,journaldoc}.go` and their tests
  (`fixtures_test.go`, `schema_test.go`, `schema_limits_test.go`, `ids_test.go`,
  `manifest_test.go`, `paths_test.go`, `size_test.go`, `zip_test.go`,
  `packindex_test.go`, `journaldoc_test.go`, `lock_test.go`, `lock_static_test.go`);
  edit outside the new files: `internal/contract/schema_test.go` (4 lines, decision 2).
  Gates, all exit 0 (Go 1.25.14 unless stated): `gofmt -l` on the changed files (empty);
  `go vet ./...`; `GOOS=linux`, `GOOS=darwin`, `GOOS=windows go vet ./internal/archive/...`;
  `go test -count=1 ./...`; Go 1.27.4 `go test -count=1 ./internal/archive/...
  ./internal/contract/... .`; `go test -race -count=1 -timeout 60m ./internal/archive/...`;
  `go test -count=1 -coverprofile ./internal/archive/`. Per-file statement coverage of
  the A1 files: errors 100.0, ids 100.0, journaldoc 91.9, limits 100.0, lock 93.3,
  manifest 97.4, packindex 93.0, paths 97.2, schema 86.2, step 100.0, types 100.0,
  verifypack 92.2, zipread 88.5, zipwrite 89.4 (all >= 85%). `go.mod` and `go.sum`
  unchanged. Test rows covered: schemas (4 files, at least 8 valid and 20 invalid each,
  more than 100 cases in total, shared defs byte-identical, array limits over `SchemasFS()`,
  validator parity on 20 cases, 2 MiB cap), identity (more than 30 cases), manifest and
  members digest goldens, paths (more than 40 cases, 240/241, depth 8/9), worst-case
  index size equality (ASCII and 4-byte UTF-8) and the 2,000/2,001 bounds, ZIP writer
  and reader (more than 60 cases, every rule ID of section 8, truncation at 7 offsets,
  zip64 records, Store fallback, determinism and golden), journal documents, static lock
  discipline, trace and step seams, limits.
- **A1 green** (every gate above exit 0).

- Checkpoint A2 (items, catalog, read side). New files: `internal/archive/{catalog,
  collect_fd,collect_legacy,collect_sdd,counts,extract,packable,release,resolve,verify,
  view}.go` and tests (`packable_test.go`, `catalog_test.go`, `resolve_test.go`,
  `extract_test.go`, `release_test.go`, `verify_test.go`, `lock_probe_test.go`,
  `packbuilder_test.go`); edited A1 files: `lock.go` (platform capability helper),
  `lock_test.go`, `zip_test.go`, `fixtures_test.go`. No file outside the owned list changed
  in A2. Gates, all exit 0 (Go 1.25.14 unless stated): `gofmt -l` on the changed files
  (empty); `go vet ./...`; `GOOS=linux`, `GOOS=darwin`, `GOOS=windows go vet
  ./internal/archive/...`; `go test -count=1 ./...`; Go 1.27.4 `go test -count=1
  ./internal/archive/... ./internal/contract/... .`; `go test -race -count=1 -timeout 60m
  ./internal/archive/...`; `go test -count=1 -coverprofile ./internal/archive/`. Per-file
  statement coverage of `internal/archive`: catalog 92.6, collect_fd 90.5, collect_legacy 86.3, collect_sdd 91.1, counts 88.3, errors 100.0, extract 86.2, ids 100.0, journaldoc 94.4, limits 100.0, lock 93.5, manifest 97.4, packable 91.6, packindex 93.0, paths 97.2, release 88.9, resolve 89.5, schema 86.2, step 100.0, types 100.0, verify 87.0, verifypack 92.2, view 100.0, zipread 88.5, zipwrite 89.4. `go.mod` and `go.sum` unchanged.
  Test rows covered: packability table (more than 60 cases over paired SDD, paired FD,
  rejected and abandoned FDs, the real `contract.Transition` cancellation under a rejected
  FD in both orders, legacy FDs, selection decisions, item size at lowered limits and at
  the real constants with sparse files), catalog (create-once, selection rule, tampered
  items, counts, listing), resolution and reads (by identity and revision, release, skipped
  packs with warnings, one hash per pack for 100 resolutions, no lock events, retire under a
  live `Resolver`), the corruption suite (more than 70 cases: ZIP rules, truncated packs,
  tampered members including a CRC-consistent substitution, tampered indexes and catalog
  items, extraction targets, failed extraction), releases (creation, refusals, repeat,
  conflict, view, crash completion, tamper, 25 cross-process iterations), `Verify` (every
  rule, shallow and deep, read-only, absent archive, lock wait and conflict, a helper child
  holding the lock with a pack in `tmp/`), lock discipline (static, probe at both step
  points, inverse, trace, nil trace). The A3 rows (`NewCatalogDerived`, the two `derived()`
  edits, scale, E2E-R) are not started: AC-11 requires the independent review of A2 first.
- **A2 green** (every gate above exit 0). Stop: the coordinator requests the independent
  review of A2 before A3 starts (AC-11 is open until its verdict is recorded).

- Review r1 corrections (independent A2 review verdict: changes required, R1 plus
  notes). New test file `internal/archive/r1_corrections_test.go`; edited
  `collect_fd.go`, `collect_legacy.go`, `resolve.go`, `zipwrite.go`, `packable_test.go`
  and Decision 1 of this SDD (the colon is refused in logical paths, because the ZIP
  reader rejects it in member names; this records the reading the A2 code already had).
  - R1: `legacyTwin` no longer drops the `vault.ListFDs` error; a shared helper
    `legacyListBlock` (also used by `collectLegacy`) maps a deny policy to a
    `read_denied` blocker, a parse or format failure to `legacy_unreadable`, anything
    else to an error. Test `TestCollectFDUnparsableLegacyFileBlocks`: a closed paired FD
    plus an unrelated unparsable `fd/FD-*.md` is not packable; the plain case stays
    packable; the `duplicate_id` case (alone and with the unparsable file) still holds.
  - N1: a deny policy on an SDD slot `lifecycle.json` under a rejected or abandoned FD is
    a `read_denied` blocker. Test `TestCollectFDDeniedSlotLifecycleIsABlocker` asserts the
    one blocker exactly; the tolerance of a `policy_denied` error in `packable_test.go`
    (paired FD table) is removed, and the cases still pass.
  - N2: `rawHeader` sets general purpose bit 11 for names with a byte >= 0x80; ASCII
    names are byte-identical, so the golden pack digest is unchanged (it holds ASCII names
    only). Test `TestWritePackSetsUTF8FlagForNonASCIINames`. The reader already accepts
    both.
  - N3: `usablePack` treats a vault `conflict` on open or hash (a symlinked pack) like
    `invalid_input`: warning `pack_mismatch` and the pack is skipped, so `Locate` yields
    `item_unresolved` and `Verify` returns a report with `item_unresolved` (not verified)
    instead of aborting. Test `TestVerifySymlinkedPackIsReported` (shallow and deep).
  - N4: `errors.As` instead of the type assertion in `usablePack` (no behavior change,
    no separate test).
  - Deferred: N5 (deep Verify hashes a pack up to three times; performance only, a shared
    resolver changes the Verify structure, fits A3 or later), N6 (blocker order by rule,
    path, message; 005B groups by identity when merging candidates), N7 (Windows-hostile
    logical path names; extraction is path-safe, to document in SDD-007), N8 (test fixture
    cache holds its mutex across a build that can `t.Fatal`; test infrastructure only),
    N9 (content-addressed member fallback is intended, decision 13).
  - Each new test fails on 0ba35c3 (run in a separate detached worktree with only the new
    and the tightened test files copied) and passes after the fix. Gates, all exit 0:
    `gofmt -l internal/archive`; `go vet ./...`; `GOOS=linux` and `GOOS=windows go vet
    ./internal/archive/...`; Go 1.25.14 `go test -count=1 ./...`; Go 1.27.4 `go test
    -count=1 ./internal/archive/... ./internal/contract/... .`; `go test -race -count=1
    -timeout 60m ./internal/archive/...`. Coverage of `internal/archive` 90.5 %, every
    file >= 86.2 %. `go.mod` and `go.sum` unchanged. A3 is not started.

- Checkpoint A3 (wiring, scale, read-side scenario). New files: `internal/archive/derived.go`,
  `derived_test.go`, `e2e_read_test.go`, `internal/mcp/vault_derived_archive_test.go`,
  `cmd/forgia/cmd/derived_archive_test.go`. Edited: `internal/mcp/vault_derived.go` and
  `cmd/forgia/cmd/derived.go` (`derived()` only, plus the once-per-process schema
  constructor and, in cmd, `brokenDerived`), and the test files `fixtures_test.go` and
  `packable_test.go` (the `testCatalogDerived` wrapper removed). No other file changed;
  `go.mod` and `go.sum` unchanged. Rows: catalog `Derived` (cases over the four
  kinds, absent, invalid shapes, selection rule with three revisions, corrupt item
  contained, the four false answers), wiring (mcp and cmd, see Decisions), scale (2,000
  synthetic closed legacy FDs, 6,000 members, four packs: one `Resolver`, each pack hashed
  once (`Kit.Trace`), the index set loaded once, no `vault.begin`/`archive.begin`, every file
  compared byte for byte, a 2,000-item release resolved through the same `Resolver`, heap
  growth during resolution under 128 MiB, `Verify{Deep}` clean with counts 4 packs, 2,000
  items, 1 release), the maximal index (2,000 members of 240-byte paths, member names of
  exactly 305 bytes, pack verified, index below 1,340,000 bytes, loaded without warning),
  four 32 MiB incompressible members written and read back with heap growth under 64 MiB,
  and E2E-R (a rejected attempt, a contract update, ready again, a superseding delivered
  attempt with review, acceptance and finalization, a cancelled SDD, the closed FD and a
  closed legacy FD with a threat model; two packs, files pruned; `Archived`, `ListItems`
  and `Counts` consistent; read by `identity@revision` and by identity: `finalization.json`,
  the FD Markdown, the legacy FD and threat model and the superseded consumed contract
  snapshot `attempts/a-0/contract/SDD-001.json`, each digest equal to the one taken from the
  active file before pruning; releases `r-1` and `r-2` citing one item revision, resolved,
  read and extracted (item tree equals the release subtree); a new `Store` and `Resolver`
  reread every item and both releases and `Verify{Deep}` is clean).
  Fails-before: the three mcp and the one cmd wiring behavior tests (counter tests removed)
  were run in a detached worktree at 6b935ef and fail there (the SDD stays `planned`, the
  dependency is `dependency_unresolved`, `Archived` answers false).
  AC-7, AC-8 and AC-9 are met by the rows above; AC-10 is checked by the gates.
  Gates, all exit 0 (Go 1.25.14 unless stated): `gofmt -l` on the changed Go files (empty);
  `go vet ./...`; `GOOS=linux` and `GOOS=windows go vet ./internal/archive/...
  ./internal/mcp/... ./cmd/...`; `go test -count=1 ./...`; Go 1.27.4 `go test -count=1
  ./internal/archive/... ./internal/mcp/... ./internal/contract/... ./internal/records/...
  ./cmd/... ./tests/... .`; `go test -race -count=1 -timeout 60m ./internal/archive/...
  ./internal/mcp/` (about 11 minutes); `go test -count=1 -coverprofile ./internal/archive/`
  (total 90.6 %; per file, statement weighted: catalog 92.6, collect_fd 91.0, collect_legacy
  86.4, collect_sdd 91.1, counts 88.3, derived 100.0, errors 100.0, extract 86.2, ids 100.0,
  journaldoc 94.4, limits 100.0, lock 93.5, manifest 97.4, packable 91.6, packindex 93.0,
  paths 97.2, release 88.9, resolve 91.0, schema 86.2, step 100.0, types 100.0, verify 87.0,
  verifypack 92.2, view 100.0, zipread 88.5, zipwrite 89.7; all >= 85 %);
  `bash scripts/check-removed-commands.sh`. `go.mod` and `go.sum` unchanged.
- **A3 green** (every gate above exit 0).

### Retrospective

### AC-11 review verdict (coordinator record) — 2026-12-06

The independent review after checkpoint A2 (separate Claude Sonnet agent, range
8e606d3..0ba35c3) returned CHANGES REQUIRED with one required finding (R1:
`legacyTwin` ignored the `vault.ListFDs` error, so an unrelated unparsable legacy FD
disabled the `duplicate_id` check) and notes N1–N9; all implementer decisions were
accepted. Correction ec15d27 fixes R1 and N1–N4 with tests that fail on 0ba35c3;
N5–N9 deferred with reasons. Re-check by the coordinator (Claude Opus 5.5,
AI): diff read; the four new tests pass and the fails-before log shows each failing
on the unfixed code; archive package and vet exit 0. Verdict after correction:
ACCEPT WITH NOTES for A1/A2. A3 may start. For SDD-005B: an existing pack is checked
against its recorded `pack_sha256` and never rebuilt expecting identical bytes
(deflate output differs between Go toolchains).

### Coordinator acceptance — 2026-12-06

SDD-005A accepted by the coordinator (Claude Opus 5.5, AI): A1 e768faa, A2
0ba35c3, review r1 corrections ec15d27 (AC-11 verdict 6b935ef), A3 6202eca. The
independent A3 review by a separate Claude Sonnet agent returned ACCEPT WITH NOTES
with no required changes (gates exit 0; fails-before of the wiring tests confirmed at
6b935ef; all seven A3 deviations accepted). Carried to SDD-005B: legacy `Collect`
calls `vault.ListFDs` per call and is quadratic over a pack run (about 28 minutes
extrapolated for 2,000 legacy FDs) — memoize the listing per run and keep a real
`Collect`-based scale row; group blockers by identity when merging candidates (N6);
never rebuild a pack expecting identical bytes. Open test gaps noted: a corrupt `fd`
item does not fall back to `legacy-fd`, and an `fd` item wins over a `legacy-fd` one
(behaviour per section 11, no explicit test). Not Gate 2 or release approval; no
human signature is attributed.
