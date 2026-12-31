# FD-017 SDD-004 execution receipt

Attempt `a-1` on SDD-004 contract revision `1643491a36d1f7e7a0d29d213ae34c4be5d6c7f37a81e244b587b2b1631dc60b`,
bundle `0d6ede38864ee4d0d2c77a8185c1e0b25a04cff88e17366649bec4da1646cbf0`. FD-017 was at revision 8 when the
attempt was opened and is at revision 9 (`63878e220aef04d64fac5d40fabb7156a653659a682269ee491587e947a48285`)
now; revision 9 changed AC-11 and `planned_sdds` only.
Integration checkout `/srv/agents/workspaces/forgia-092-contracts`, base commit `00653d2`, SDD-001 to SDD-003 and
SDD-005 finalized, working files not committed. Date 2026-12-31. Written by the integration coordinator from the
writer's hand-back, the guide corrections after the independent review, and the runs named below. One writer
worked in the checkout at any time.

## Candidate

| Item | SHA-256 |
| --- | --- |
| Manifest of the 18 files of SDD-004 (8 new, 10 changed; `sha256sum` lines sorted by path) | `ee4d38eaef0f5b31e64e4190fbf07fd031049f16d05fcc8658ab196d03624189` |
| Sources of the integrated tree, equal before and after each of the three final phases (132 changed or new files of FD-017, run's own form) | `289608145c96557f8bea7b6bdda63fc364f205bb4d303f7fb64147fc5f2f7a2e` |
| All 513 production files of the tree, in the release coordinator's form | `4f3fd97244c0cd75183ee3f9aabb9421bdb9061b4a0d0fbbd95502b68c48151a` |
| Binary of the integrated tree (`go build ./cmd/forgia`, linux/amd64, Go 1.25.14, built in the checkout; two builds equal) | `baedf44c0eaa250af9f14cba61284eb3116f9b3bd7cf91f534261279adcc21f9` |

SDD-004 changed no product source: its 18 files are tests, test data and documentation. The integrated tree
also holds the three files of SDD-005 (manifest `ad76ba97…ad61`), of which `internal/steering/ignore.go` is
product code; that is why the binary differs from the SDD-003 candidate (`3b8c2e46…a759`). The manifest of
SDD-003 (`6661ac8d…8763`) still verifies in the checkout.

Receipts: `/srv/agents/workspaces/forgia-092-candidate-review/evidence-fd017/sdd-004/final/` (and `base-full/`).
Read-only snapshots under
`/srv/agents/workspaces/forgia-092-vault/release-092-input/FD-017-SDD-004-content-preview/`:
`snapshot-215519-writer-handback` (manifest `149859a0…00a2`), `snapshot-220026-guide-delta-1`,
`snapshot-220152-guide-delta-2` (manifest `ee4d38ea…4189`, this candidate).

Files:

- new: `docs-site/content/docs/2.cli/15.migration.md`; `tests/fd017_sdd004_e2e_test.go`,
  `fd017_sdd004_clone_test.go`, `fd017_sdd004_compat_test.go`, `fd017_sdd004_docs_test.go`;
  `tests/testdata/fd017-sdd004/cli-v0.9.1.json`, `mcp-e5fbeee.json`, `PROVENANCE.txt`;
- changed: `tests/testdata/fd012-docs/coverage.json` (three entries: `migration`, `migration apply`,
  `migration plan`); `docs-site/content/docs/2.cli/index.md`, `01.init.md`, `05.skill.md`, `07.sync.md`,
  `14.steering.md`; `docs-site/content/docs/3.mcp/1.authoring.md`; `docs/native-mcp-authoring.md`;
  `docs-site/content/docs/1.getting-started/4.migration.md`, `6.migrate-0-9.md`.

Nothing under `internal/`, `cmd/`, `modules/`, `schemas/`, `go.mod` or `go.sum` belongs to this SDD.
`tests/steering_clone_test.go`, `tests/fd012_docs_test.go` and `tests/fd012_compat_test.go` are unchanged.

## Final checks on the integrated tree (AC-4)

One run, three phases in sequence, one Go job at a time, offline (`GOPROXY=off`, `-mod=readonly`), runner
`final-receipt.sh`. The source digest above was taken before and after each phase and is equal in all six
places. `-p 1` and, for the race run, `-timeout 60m` were added to the commands of the contract because of
the memory of this machine (12 GB); nothing else differs from them.

| Command | Result |
| --- | --- |
| T-1 `git --version` | exit 0, `git version 2.43.0` |
| `go build ./...` | exit 0 |
| T-4 `go vet ./...` | exit 0 |
| T-5 `bash scripts/check-removed-commands.sh` | ok |
| T-6 `go test -count=1 -timeout 40m -p 1 ./...` (Go 1.25.14, uncached) | **exit 0**, 19 packages with tests: root 0.0s, `cmd/forgia` 0.1s, `cmd/forgia/cmd` 62.2s, `internal/archive` 398.7s, beads, board, boardsync, config, `internal/contract` 45.6s, guardrails, knowledge, `internal/mcp` 100.2s, `internal/migration` 66.1s, `internal/planning` 7.5s, `internal/records` 119.5s, skill, `internal/steering` 6.8s, `internal/vault` 4.2s, `tests` 109.2s (T-2 and T-3 are inside this run) |
| T-7 `go test -race -count=1 -timeout 60m -p 1 ./internal/migration/... ./internal/vault/... ./internal/steering/... ./cmd/forgia/cmd/... ./internal/mcp/...` | **exit 0**, no race report: migration 272.5s, vault 12.4s, steering 21.0s, cmd 216.8s, mcp 421.5s |
| T-8 `mise exec go@1.27.4 -- go test -count=1 -timeout 40m -p 1 ./internal/steering/... ./internal/migration/... ./internal/vault/... ./internal/mcp/... ./internal/planning/... ./cmd/...` (`go version go1.27.4`) | **exit 0**: steering 6.9s, migration 63.2s, vault 4.1s, mcp 100.6s, planning 7.4s, `cmd/forgia` 0.1s, `cmd/forgia/cmd` 59.8s |
| T-9 `mise exec go@1.27.4 -- go test -count=1 -timeout 40m ./tests -run 'FD010\|FD011\|FD012\|FD014\|FD016\|FD017\|Steering\|Migration'` | **exit 0**: `tests` 115.6s |

Logs: `run-full.log` (`2594fc67…308f`), `run-race.log` (`a9731f05…5222`), `run-go127.log` (`fb99783e…aa1d`).

### Earlier run on the base candidate, kept as it is and not attributed to the final tree

On the writer's hand-back (manifest `149859a0…00a2`, sources `3dd97c9f…18d4`, 131 files, before the guide
corrections and before SDD-005) the same full phase ran once: exit 0 on the same 19 packages, sources equal
before and after (`base-full/run-full.log`). Its race and Go 1.27.4 phases were stopped on the release
coordinator's instruction, so that they ran once, on the integrated tree.

Not run by the integration coordinator: anything on macOS, and the build of the documentation site.

Stated by the release coordinator and not rerun by me: on macOS (darwin/arm64) the CLI compatibility against
v0.9.1 including `completion` and its four shell subcommands, the MCP schemas against `e5fbeee`, all
`TestFD017SDD004…` and `TestFD012Docs…` tests and the removed-commands gate on the 18 digests of this manifest,
and migration, clone and compatibility on the integrated binary built there; the independent review PASS on
the guide delta `ee4d38ea…4189`; GitHub Actions run 53046988091 green for the coordinator's local commit
`53e8ef0` (tests, lint, build, demo, Go 1.27, site, removed commands). That commit is not in this checkout.

## Cases

| Case | Test | Result |
| --- | --- | --- |
| E-01 | `TestFD017SDD004LegacyVaultEndToEnd` | pass |
| E-02 | `TestFD017SDD004PairedVaultEndToEnd` | pass |
| E-03 | `TestSteeringVaultGitClone`, unchanged, ran and did not skip | pass |
| E-04 | `TestFD017SDD004CloneAfterMigration` | pass |
| E-05 | `TestFD017SDD004CloneAfterMigrationWithCustomIgnore` | pass |
| E-06 | `TestFD017SDD004CloneWithATrackedLock` | pass |
| E-07 | `TestFD017SDD004GitPreflight`, `TestFD017SDD004GitMissingFailsTheGate`; `git --version` in the run | pass |
| E-08 | `TestFD017SDD004CLICompatibilityWith091` (frozen tree of v0.9.1, binary `bb735445…2243`) | pass |
| E-09 | `TestFD017SDD004MCPCompatibilityWithE5fbeee` (frozen catalogues of `e5fbeee`, binary `1ef56f6a…7acc`) | pass |
| E-10, E-12 | `TestFD017SDD004MigrationPageNamesWhatTheBinaryHas`, `TestFD017SDD004PagesPointAtTheMigrationPage`, `TestFD017SDD004RemovedCommandsGate`, `TestFD012DocsCommandCoverage` | pass |
| E-11 | `TestFD017SDD004DocumentedWalkthrough` | pass |
| E-13 | `TestFD017SDD004CloneOfAPendingVault` | pass |
| beyond the plan | `TestFD017SDD004ManualRestoreByTwoRenames`, `TestFD017SDD004ManualRestoreBlocksAreSafeToPaste`, `TestFD017SDD004ManagedVaultWithLeftoverDevGuide` | pass |

The three documentation coverage subtests that were red since SDD-002 are green.

## Corrections after the independent review of the page (snapshot `149859a0`)

1. **Staging directories.** The sentence that allowed deleting a staging directory after reading the message is
   gone. A subsection says what such a directory can hold (a copy before the exchange, or the parked original
   after it), how to check the state with `forgia migration plan`, and when it may be removed: never while the
   vault is pending, also when the backup name is taken.
2. **`migration_verify_failed`.** The row has both outcomes: the exchange undone while the original is parked;
   after the rename nothing is rolled back when the live vault was changed.
3. **Manual restore.** Stop every writer, check the state, a free destination; each of the two examples is one
   guarded command (`&&`), refuses a destination that exists also as a dangling symbolic link and an original
   or vault that is a symbolic link, and uses a concrete staging name. A test runs both blocks as printed, with
   ten broken preconditions.
4. **Version control.** The two supported ways are staging by name and excluding `/forgia/` locally;
   committing the backup is not presented as a way.

## Points for the release coordinator (none changed here: this SDD changes no product behaviour)

1. `forgia migration plan --help` lists exit codes 0, 1, 2 and 4; on a `.forgia` that is a symbolic link the
   command exits 3. The page has the row.
2. `forgia migration apply --help` says other steering flags are refused; in a completed vault the recorded
   digest answers `written: false` whatever the flags. The page says so.
3. A `.forgia` at 0555 without a lock file ends with exit 4 and the message `create lock`; "atomic exchange of
   the vault failed" appears only when the lock file exists. The page has both.
4. In a migrated vault `attempt show` of a recovered attempt has one more member, `steering_verification`
   (`status: historical`), because the vault is managed; every other member is byte-equal (E-02 asserts it).
5. Three warnings in a managed vault with a leftover Dev Guide advise `forgia migration plan`, which answers
   `migration_not_applicable` there. The strings are under `internal/`, outside this SDD; documented only.
6. The contract text says `coverage.json` gains two command paths; the documentation test needs three.
7. E-08 freezes the 44 command paths of v0.9.1 without `help` and `completion`; `completion` and its four
   shell subcommands are covered by the release coordinator's bench, not by the repository test.
8. The rule `gitignore_unsupported` on the page is not extended for the pattern class of SDD-005.

## Decisions and limits

- The 0.9.1 to 0.9.2 summary is in `1.getting-started/6.migrate-0-9.md`; `4.migration.md` (0.7 to 0.8) has a
  pointer; the reference is the CLI page.
- The two frozen compatibility files are written by the test itself in a capture mode that refuses a reference
  binary with another digest; digests and commits are in `PROVENANCE.txt`.
- E-11 compares every output line of the page, with digests, the staging name and the version token
  normalised (the page prints "Forgia 0.9.2", the test binary says "dev").
- E-07 is shown in-process with a recording `testing.TB`; a child test binary without `go` on PATH dies before
  the test. No new test calls `Skip`.
- E-13 takes its pending vault from an in-process apply stopped after the exchange, in a real Git repository,
  staged by name and cloned.
- `forgia sync` is not run in E-06 and E-13 (without a board it stops before any write); its refusals rest on
  cases A-39 to A-42 of SDD-003.
- Release-note sentences (S3; the lock file in legacy-only vaults; `.forgia` as a symbolic link; migrate before
  `steering init`; permissions and ownership; the pattern class of SDD-005; older binaries; the plan digest and
  `.git`) are in
  `/srv/agents/workspaces/forgia-092-vault/release-092-input/FD-017-SDD-004-handoff/RELEASE-NOTE-SENTENCES.md`
  for the release coordinator; release notes are outside this SDD.
