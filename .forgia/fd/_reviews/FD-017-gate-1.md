# FD-017 revision 5, Gate 1: verdict on the delta

Reviewer: vault stream (Claude, `claude-fable-5-2`), 2026-12-31. The author is
the session "Claude Fable integration coordinator". I wrote no part of FD-017
and changed no file of the package. I record no approval metadata: this report
is the reviewer's record, and the lifecycle entry is the coordinator's to make.

## Verdict: pass

The delta from revision 2 closes C1 to C4 and takes up notes N1 to N5 of my
review of revision 2 (`FD-017-GATE1-R2-REVIEW.md`, SHA-256 `8b58951f…dab5`).
With the earlier outcome of R1 to R10, FD-017 passes Gate 1 from this reviewer
at contract revision
`fffa8bb706cb02ff8697365d5f2abf2d4f58ca7edcd0b969043ef679291dd994`.

The verdict is bound to that revision and to five conditions for the SDD gates
(S1 to S5). None of them needs a change of contract text.

## Reviewed content

| File in `release-092-input/FD-017-review-r5/` | SHA-256 | Check |
| --- | --- | --- |
| `FD-017.json` | `fffa8bb706cb02ff8697365d5f2abf2d4f58ca7edcd0b969043ef679291dd994` | equals the reference given |
| `FD-017.md` | `9eb4555f0e3519215c2ac465095813c5e41ca35f0d5b61adce368cb73956ec62` | equals `markdown.sha256` in the contract |
| `lifecycle.json` | `f4645c068ae6e42b7b37720c0ef900ceae85f30bb91835e75503d3f11e73f852` | `planned`, unchanged |
| Plan, inputs, rationale, six diffs, `REQUEST.md` | as listed | `sha256sum -c SHA256SUMS`: 13 of 13 OK |

- My own `diff` of the revision 2 and revision 5 Markdown has the same 73
  changed lines as the staged `r2-to-r5.FD-017.md.diff`. I reviewed that diff
  in full. Revisions 3 and 4 were not reviewed on their own.
- In a scratch copy of the `e5fbeee` vault, `forgia contract validate FD-017
  --json` answers `valid: true`, `stale: false`, no issue, revision
  `fffa8bb7…d994` (binary built locally from `e5fbeee`).
- The supporting plan was searched for the cases named below, not read line by
  line. It is not part of the contract.

## Outcome of C1 to C4

| Point | Outcome | Where |
| --- | --- | --- |
| C1 writers outside the store | closed | The table "Writers that do not pass through the store": each writer has one outcome. `forgia init`, the legacy document writers and `arch_init` go through the pending check and the vault lock. Head checks added in steps 6 and 7. `internal/skill/**` is in the write permissions. AC-9 and AC-10 name `forgia init`, a legacy document write and the architecture skill write |
| C2 scaffold files | closed | Third row of the policy gate: every staged file whose bytes differ from the original at the same path, or whose path is new. The fixture on `.forgia/sdd/_templates/**` is in AC-8. The untouched 0.9.1 policy still gives `enable: true` |
| C3 threat models, SDD folder without a readable FD | closed | Three rows: `threat_model_not_imported` at the path the tool reads, `fd_name_skipped_by_reader`, `parent_unreadable`. The plan and the record name the backup path; the tool is not changed. AC-6 |
| C4 backup and Git | closed, tighter option taken | Step 9 writes `.forgia/migration-complete.json`, bound to the record, after the decision and the rename. A vault with the record and without that file refuses writers in every state. Seven-row state table, `migration_original_missing`, selective staging in AC-12, the notice when a `.git` entry exists, `forgia/` closed in every state |

## The two points named in the request

**Lock held by the legacy writers.** Each operation acquires the vault lock
once, from before its first read until its last write, with the lock-identity
check; a compound operation acquires once around the whole. I checked the base
for the claim that no caller already holds a store lock:

- callers of the legacy writers in production code are
  `internal/vault/competitive.go:34` (`UpdateFD` in a loop) and
  `internal/boardsync/adapter.go:225,247` (`UpdateFD`, `UpdateSDD`);
- none of those files, nor `internal/skill/composite.go`,
  `cmd/forgia/cmd/sync.go` or `internal/vault/file_vault.go`, uses `WithLock`;
- `FileVault.Render` returns "not yet implemented" and writes nothing;
- the `internal/knowledge` writer writes `.mcp.json`, outside the vault.

The stated side effect is accepted: outside a migration these operations now
create the lock file and are subject to its validation. See S3.

**Completion record in a clone without the backup.** The record plus the
completion file means completed, with or without `forgia/`; a clone made with
selective staging carries both files and reports "completed, backup absent".
The record without the completion file is never completed, so a clone taken
while pending refuses writers and answers `migration_original_missing`.
Completion is a fact read from two files inside `.forgia`. The third file is in
the custom-ignore condition, the policy write check, the applicability rule and
AC-5, AC-8, AC-11.

## The author's decision offered for challenge

In the state "interrupted after the rename", a failed repeated decision
exchanges `forgia/` back into place and parks the new vault under the staging
name. Accepted for Gate 1: nothing is deleted and the end state is a row of the
table. Two conditions follow from it, S1 and S2.

## Notes N1 to N5 of the revision 2 review

| Note | State |
| --- | --- |
| N1 custom ignore as a real clone | in the plan, case E-05 |
| N2 scope of the Forgia-owned `.forgia/steering/.gitignore` | in the plan, case N-04 |
| N3 what the last step removes | step 9 says "if it is empty"; the plan (A-33) defines the staging directory as a wrapper |
| N4 order of the ignore and policy exclusions | in the plan, SDD-002 section |
| N5 clean-clone prerequisite | commit `00653d29dab32c009039479f15c064e473c13971` is in the shared object store with six files. Its `modules/vault-template/.gitignore` has SHA-256 `edb3664272c4cae27214cc366e476ac8088491cd20e7db4bc1606e9dcebfb4c5`, the digest the contract cites: every pattern anchored, both lock paths ignored. I did not run its tests; their results are the coordinator's statement |

## Conditions for the SDD gates

- **S1, SDD-003.** In the path "failed repeated decision after the rename",
  every intermediate state must be a row of the state table. An exchange
  followed by a rename leaves, after a crash between them, the original as
  `.forgia` and the new vault as `forgia/`, which is no row and which a later
  `apply` refuses as `migration_backup_exists`. Moving `forgia/` back under the
  staging name first returns to "pending", and the exchange back then follows
  step 7. A fault after each operation of this path is part of AC-9.
- **S2, SDD-003.** State and test what happens when the completion file is
  removed from a completed vault that has been written to since. The vault
  then reads as "interrupted after the rename", its message names `apply`, and
  a repeated decision can fail on items that were legitimately revised, which
  would bring an old original back as `.forgia`. My recommendation: when the
  repeated decision fails in that state, report and change nothing unless the
  vault is byte-identical to what the record lists.
- **S3, SDD-003 and SDD-004.** The legacy writers under the lock change one
  visible behaviour: in an existing vault whose lock file is tracked with mode
  0644, `forgia sync` and the other legacy writes are now refused. The release
  notes say so with the repair. The compatibility goldens of
  `tests/fd012_compat_test.go` stay unchanged; plan cases A-38 to A-40 are
  kept.
- **S4, SDD-003.** The row for `FileVault.Init` on open (writes nothing while
  undecided; remaining exposure an empty directory) is the author's reading of
  the base. I did not trace which commands reach it. SDD-003 lists the callers
  and shows the claim, as AC-13 asks.
- **S5, SDD-001.** It starts on top of `00653d29`, as the contract says.

## Limits

- Gate 1 only. No implementation exists and none was reviewed.
- The checks above are source reads at `e5fbeee` and one validation run with a
  locally built binary. No Go test was run.
- The exchange primitive does not exist yet; AC-13 keeps it under review.
- Nothing was verified on macOS.
