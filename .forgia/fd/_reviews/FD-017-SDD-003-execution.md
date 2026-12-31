# FD-017 SDD-003 execution receipt

Attempt `a-1` on SDD-003 contract revision `a997a60d2d95c8bc998803f3dd33ee9f29cc574f284dae9f04fec2ecf1b34cf6`
(FD-017 revision 8, `bb78fd938c0266d8537e914e2ba2a0d3e7fe96ef24d17e3aba252b60182ae152`), bundle
`a2454be84d685a26d4f854006a7be497d0d08b3a0399ee56781fdddbe19429ff`.
Integration checkout `/srv/agents/workspaces/forgia-092-contracts`, base commit `00653d2` with the finalized
change sets of SDD-001 and SDD-002, working files not committed. Date 2026-12-31. Written by the integration
coordinator from the executor's hand-back, the two correction passes after the independent review, and the
runs named below. One writer worked in the checkout at any time.

## Candidate

| Item | SHA-256 |
| --- | --- |
| Manifest of the 34 files of SDD-003 (22 production, 12 test; `sha256sum` lines sorted by path) | `6661ac8d87d54526733cb17153e9f31f130653d28fb366f8ee01e2a1ef038763` |
| The 22 production files alone | `4692f53815fe162e80f777e2081db04f07cb8332fc059b88c83ef949f4cc73f2` |
| All 513 production files of the tree, in the release coordinator's form | `0facce7444574813493028156cd6032cff2a2186810de0127730fdbfb69ab34f` |
| Source manifest before and after the run (run's own form, 117 files) | `c9c133d1a3ec4ab97278b0466eb51042b9beaa737e7a3fad60469d0ebe3db23d` |
| Binary built from the candidate (`go build ./cmd/forgia`, linux/amd64, Go 1.25.14, version `dev`); two builds give the same digest | `3b8c2e466be3ea4abe46862bb2cac4cd7e8c6c3836a1148ee2e91aa140b4a759` |

Receipts: `/srv/agents/workspaces/forgia-092-candidate-review/evidence-fd017/sdd-003/final/`. Read-only snapshots
for the reviewer, in order, under
`/srv/agents/workspaces/forgia-092-vault/release-092-input/FD-017-SDD-003-code-preview/`:
`snapshot-180323-executor-handback` (manifest `02e8a386…eb04`, binary `f29a84a1…f67a`),
`snapshot-205332-review-delta-1` (`d232e79e…ed49`, `e9487af2…25ca`),
`snapshot-210925-review-delta-2` (`6661ac8d…8763`, `3b8c2e46…a759`). The last one is this candidate.

Files of SDD-003:

- new production: `internal/migration/apply.go`, `apply_head.go`; `internal/vault/store_migration.go`,
  `file_vault_lock.go`, `store_owner_unix.go`, `store_owner_other.go`; `cmd/forgia/cmd/init_lock.go`;
  `internal/testfixture/migration_apply.go`;
- changed production, first touched by this SDD: `internal/vault/store.go`, `store_ext.go`, `store_fault.go`,
  `store_rename_linux.go`, `store_rename_darwin.go`, `store_rename_other.go`, `competitive.go`;
  `internal/boardsync/adapter.go`; `internal/skill/composite.go`;
- changed production, already in the manifests of SDD-001 and SDD-002: `cmd/forgia/cmd/init.go`,
  `cmd/forgia/cmd/migration.go`, `internal/migration/inventory.go`, `internal/migration/migration.go`,
  `internal/vault/file_vault.go`;
- tests: `internal/migration/apply_test.go`, `apply_concurrency_test.go`, `apply_writers_test.go`,
  `apply_helpers_test.go`, `apply_lock_unix_test.go`, `apply_lock_other_test.go`;
  `internal/vault/store_migration_test.go`, `store_platform_other_test.go` (two assertions added);
  `cmd/forgia/cmd/migration_apply_test.go`; `tests/fd017_sdd003_test.go`, `fd017_sdd003_legacy_test.go`,
  `tests/testdata/fd017-sdd003/legacy-writers.golden`.

The other 83 files of the 88-file manifest of SDD-001 and SDD-002 are byte-identical. Nothing changed under
`internal/contract`, `internal/records`, `internal/archive`, `schemas`, `go.mod`, `go.sum`. No expectation of a
test that existed before this attempt was changed.

## Runs on the candidate (Go 1.25.14 linux/amd64, offline, one job at a time)

`run-static.log` and `run-final.log`: source manifest equal before and after.

| Command | Result |
| --- | --- |
| `go build ./...` | exit 0 |
| `GOOS=darwin GOARCH=arm64 go build ./...` (T-3) | exit 0 |
| `go vet ./...` (T-4) | exit 0 |
| `GOOS=darwin go vet` and `GOOS=windows go vet` on the touched packages | exit 0 |
| `gofmt -l` on the changed and new Go files | no output |
| `bash scripts/check-removed-commands.sh` (T-5) | ok |
| `go test -count=1 -p 2 ./internal/migration/... ./internal/vault/... ./internal/skill/... ./internal/boardsync/... ./internal/steering/... ./internal/planning/... ./cmd/forgia/cmd/...` (T-1 and neighbours) | exit 0: migration 70.6s, vault 4.3s, skill, boardsync, steering 7.8s, planning 7.7s, cmd 64.8s |
| `go test -count=1 -p 2 ./internal/mcp/...` | ok 100.2s |
| `go test -count=1 -p 2 ./tests/...` | **exit 1**: only `TestFD012DocsCommandCoverage/binary/migration`, `/migration_plan` and `/migration_apply` fail |
| `go test -race -count=1 -p 2 ./internal/migration/... ./internal/vault/...` (T-2) | ok 247.2s and 12.5s, no race report |
| `go test -race -count=1 ./cmd/forgia/cmd/ -run 'TestInit|TestMigration'` | ok 24.8s, no race report |
| `go test -count=1 -p 2 ./internal/contract/... ./internal/records/...` | ok 51.7s and 127.5s |
| `go test -count=1 .` | ok |

The three failing subtests ask for the documentation of the new commands. Documentation and `coverage.json`
are the scope of SDD-004; `./tests` stays red on those three until then.

Not run by the integrator for this SDD: the uncached full suite `./...`, `internal/archive`, Go 1.27.4 (all in
the final receipt of SDD-004); any test on macOS. The full Windows build cannot run offline here (a module of
the command-line library is not in the module cache).

Stated by the release coordinator and not rerun by me: native darwin/arm64 build of this manifest, the real
0.9.1 round trip with a clean clone and eight targeted regressions passing on macOS
(`/tmp/forgia-fd017-accept.DAzb0p`); the independent review of delta 2 (34 digests recomputed, mode, owner and
group before the exchange, the earlier regressions intact).

## Real v0.9.1 fixture and the acceptance scripts

- `accept-v091-clean-pending.sh` (the coordinator's script, where the pending copy comes from a clone that did
  not run `restore`) on this binary: exit 0, "Migration and clone round trip passed."
  (`/tmp/forgia-fd017-accept.CM8Vac`, output in the receipts).
- The first form of the script, `accept-v091.sh`, exited 1 on the hand-back binary at
  `test ! -e "$pending/.forgia/.authoring.lock"`: the lock file was created in the clone by
  `forgia steering restore` (FD-016 code, unchanged; the finalized SDD-002 binary does the same) and copied by
  `cp -a`. `forgia init` in a pending clone is refused and creates no lock file. Evidence `../lock-origin.txt`.
- Plan digest with a `.git` entry `648e6b2b9b19203e8e70aab98b8aeca9c91411225fac2f3e47ab626661a93726`, source
  head `34afd6763d92a5b77160fe1c66af6ec0bafa55047936e0a8ff14fb592dcae38f`, unchanged from SDD-002.
- `real-modes.txt`: the fixture with `fd/` and `sdd/FD-003/` at 0770, 02770 and 0700: after apply the new vault
  has the bits of the backup in each case; owners equal.
- `real-0555.out`: the fixture with `.forgia` at 0555 and an existing lock file: the plan is enabled; apply
  exits 4, "atomic exchange of the vault failed; nothing was exchanged", names the staging directory that is
  left; every file of the original is identical and no `forgia/` exists.

## Corrections after the hand-back (independent review, two passes)

1. **The Dev Guide decision is made inside the lock.** `forgia init` reads whether the vault is managed inside
   the function that runs under the vault lock, immediately before the template copy, and the closing text uses
   the same value. `FileVault.Init` runs under the vault lock when the vault directory exists (pending check
   before a lock file is created, lock identity, managed read inside the lock). Before, an `init` that started
   during an apply could wait for the lock and then write the Dev Guide into the migrated vault.
2. **`Staging.Remove` checks the identity of the wrapper.** The entry at the name must be the directory that
   the staging opened; another directory at that name, also an empty one, is left and named as a leftover.
3. **Mode bits of the original, exactly.** The staged vault directory is 0700 inside the 0700 wrapper until its
   content is verified. Then `Seal` gives the vault directory and every directory above a carried or recovered
   file the permission, set-group-ID and sticky bits of the directory of the same path in the original,
   deepest first, with no regard to the mode the scaffold used: a private directory stays private under every
   ancestor, and a directory the group may write (0770, 02770) stays so. Delta 1 had intersected the source
   bits with the scaffold mode; the review showed that this dropped group write and set-group-ID on `fd/`.
4. **Owner and group before the exchange.** `Seal` then verifies every such directory and every copied file
   against its counterpart: mode bits, owner, group. Forgia changes no owner and no group. A difference is the
   refusal `migration_staged_invalid` before the head check and the exchange; the message names each entry
   with both pairs, the original is unchanged, the staging directory is left and named.
5. Help text: the root line says "Plan and apply"; the apply text says that a refusal writes no content and may
   leave the lock file `.forgia/.authoring.lock` (0600, empty) in a vault that had none.

Regressions added: `TestInitDecidesTheDevGuideUnderTheVaultLock`, `TestFileVaultInitDecidesUnderTheVaultLock`,
`TestStagingRemoveLeavesAReplacedWrapper`, `TestReplacedStagingWrapperIsLeftAndNamed`,
`TestStagedDirectoriesFollowTheSourceDirectories`, `TestSealRefusesAnotherOwnerOrGroup`,
`TestApplyKeepsTheModeBitsOfSourceDirectories`, `TestApplyRefusesBeforeTheExchangeWhenOwnershipDiffers`.
`red-proof-delta-1.log`: the tests of the first three corrections fail against the production files of the
hand-back snapshot (run in a scratch copy). A real difference of owner or group needs privileges or a second
group; this machine has one group, so those two tests use the store's owner reader seam for the difference,
and the comparison runs with real `stat` values in every other apply test and on the real fixture.

## Cases

Every case A-01 to A-44 has a passing test (packages `internal/migration`, `internal/vault`,
`cmd/forgia/cmd`, `tests`), with three stated readings:

- **A-24, guideline half.** A contract guideline `forgia/constitution.md` is refused by the existing rule
  `guideline_path` (`precondition_failed`, "the path must be under .forgia/") before any file is read, so the
  request never reaches the store and the answer is not `policy_denied`. Nothing is created and no content is
  disclosed. Store reads and writes below `forgia/` answer `policy_denied`. A literal `policy_denied` would need
  a change in `internal/contract`, which the scope lock forbids.
- **A-18.** A changed parked original is a failed decision (row "pending" of the FD table): the run exchanges
  back and reports `migration_verify_failed`; the original, as edited, is `.forgia` again and no `forgia/` is
  created. "Nothing renamed" is read as "not renamed to `forgia/`".
- **A-20.** `forgia init` through the binary is run at the pauses that answer at once; at the pause after the
  exchange back it would wait 15 s for the lock, so that pause is covered in-process only.

F-20 is repeated on a real apply (`TestThreatModelToolAfterARealApply`). The pending check of
`internal/vault` and `migration.ReadState` are compared on 45 state rows (`TestStoreGateAgreesWithReadState`).

## Gate conditions

- **S1.** The failed repeated decision after the rename moves `forgia/` back under the staging name first
  (state "pending"), then exchanges back. A fault after each of the four operations leaves a row of the state
  table and a re-run completes.
- **S2.** Before that, the live vault is compared with the whole inventory frozen in the record: every path and
  digest, no unexpected file, directory or other entry; only the two lock files, `logs/`, `run/` and the record
  are left out. On any difference nothing is changed. Shown also through the binary on the real fixture.
- **S3.** A lock file with a group or other bit refuses every writer, including `forgia sync` status writes, with
  the repair text. `tests/fd012_compat_test.go` and `store_named_lock_test.go` are unchanged and pass.
- **S4.** Callers of `vault.Open` (checked with a search of the tree): `cmd/forgia/cmd/skill.go:82`,
  `validate.go:68`, `status.go:38`, `mcp.go:150`, `doctor.go:165` and `:181`, `cmd_io.go:162`
  (`openPairedVault`, used by `sync`), `cmd_io.go:176` (`OpenWithPaired`). Opening writes nothing and takes no
  lock. `FileVault.Init` is reached only through `vault.InitVault` (`file_vault.go`), which no command calls;
  it now writes under the vault lock. `Store.InitVault` (the MCP `init` tool) writes under the store lock.
  Thirteen read commands end within 10 s while a migration holds its locks and change no file or modification
  time.
- **Root identity (reviewer's condition).** Exchange, rename to `forgia/`, the move back and the removal of the
  wrapper use the two directory handles opened once (project root and staging wrapper) and check the identity
  of both roots, and of the wrapper, before each call; no path is resolved again in the middle of the operation.

## Decisions and limits

1. **A vault reached through a symbolic link (decided by the release coordinator: kept).** `forgia init` in an
   existing vault and the legacy writers take the store lock, and the store refuses a `.forgia` that is a
   symbolic link, so that one lock protects every writer. `forgia init` exits 0 with v0.9.1 there and 1 with
   this candidate (`../symlink-vault.txt`). The compatibility note goes to SDD-004 and the release notes.
2. **A refusal and the lock file.** The plan is recomputed under the vault lock. A refusal for the digest writes
   no content and may create the lock file (0600, empty) in a vault that had none (case A-05 tests exactly
   this). The states that end without a change (completed, original missing, invalid record or completion,
   pending with a foreign `forgia`, managed) are answered without a lock and create nothing.
3. **Permissions and ownership: what is kept and what is not.** Kept: the nine permission bits of every carried
   or recovered file; permission, set-group-ID and sticky bits of the vault directory and of every directory
   above such a file; owner and group are verified, never changed. Not kept: access control lists and extended
   attributes (not read, not copied); set-user-ID and set-group-ID bits of regular files. A directory that holds
   only new scaffold files has the mode of `forgia init`, also when a directory of that name exists in the
   original with other bits, and it does not inherit a set-group-ID bit from a parent that is sealed later.
4. **Refused before the exchange, by design, with the original unchanged:** an original whose group differs
   from the effective group of the run, or whose owner is another user (the staged copies would have another
   owner or group); a file system that drops a set-group-ID bit for a group the caller is not in; and a vault
   directory that its owner cannot write (for example 0555), where the kernel refuses the exchange itself
   (exit 4, "atomic exchange of the vault failed; nothing was exchanged"). No further gate was added for the
   last case, as decided; it is documented in SDD-004.
5. The plan digest includes the backup state: `forgia` appearing after the plan is `migration_plan_stale`;
   `migration_backup_exists` is given when the plan already saw the entry or when it appears before the rename.
6. The pending check runs before the lock file is opened or created and again after the lock is held; the held
   file is compared with the lock file of the current `.forgia` through the root handle, and the acquisition is
   repeated within the same wait when the vault was exchanged meanwhile.
7. The lock of the staged vault is its own file, created 0600 by the selection initializer; apply holds the lock
   of the original and of the staged vault until the outcome is final.
8. Test seams of the store, nil outside tests: the fault hook (existing), a lock observer and an owner reader.
   Lock-path events use the observer, not the fault hook, because the crash matrices of `internal/contract` and
   `internal/records` count fault-hook hits; both packages pass.
9. The backup name is closed case-insensitively on its first path component.
10. A crash between the completion file and the removal of the staging wrapper leaves an empty wrapper that a
    later run does not report. A crash or a refusal after staging leaves the staging directory with the bits it
    had at that moment; Forgia never removes it.
11. `forgia init` in an existing vault acquires the lock twice in sequence (template copy, `logs/`), and a third
    time inside the steering initializer with `--steering`; never nested.
12. A-08: the probe creates and removes two scratch directories at the project root, so the modification time
    of the root directory itself changes; everything below is identical.
13. The record stores `tool`; with this build it is `dev`.

## For SDD-004

Hand-off and preliminary compatibility check:
`/srv/agents/workspaces/forgia-092-vault/release-092-input/FD-017-SDD-004-handoff/`
(`SDD-004-DOCS-HANDOFF.md`, `COMPAT-SDD-003-f29a84a1.md`). In short: three coverage entries and the pages;
the release-note sentences (S3, the lock file in legacy-only vaults, the symbolic link, migrate before
`steering init`); the permission and ownership limits of this receipt; the three warnings that send a managed
vault with a leftover Dev Guide to `forgia migration plan`, which SDD-004 may not edit; the final receipt with
the uncached full suite, the Go 1.27.4 matrix and the macOS results.
