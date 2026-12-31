# FD-017 SDD-002 execution receipt

Attempt `a-1` on SDD-002 contract revision `31e1ad4f46d1cb216c4714088e9087a996c2de7c389110d950642e0ff481b825`
(FD-017 revision 8, `bb78fd938c0266d8537e914e2ba2a0d3e7fe96ef24d17e3aba252b60182ae152`).
Integration checkout `/srv/agents/workspaces/forgia-092-contracts`, base commit `00653d2` with the finalized
SDD-001 change set, working files not committed. Date 2026-12-31. Written by the integration coordinator from
the three executor passes and from the run named below.

## Candidate

| Item | SHA-256 |
| --- | --- |
| Manifest of the 25 files of SDD-002 (13 production, 12 test; `sha256sum` lines sorted by path) | `3ca8ae2c144e5b857c36c1deb85649af40bd0e9e9c074ff3f580dc7a15dac642` |
| The 13 production files alone | `8e5586d8ca5a246df467b20607533d252fca7d16f77c5d6016752107657f7411` |
| All 505 production files of the tree, in the release coordinator's form | `d58866309d9f784fa5abe73910e1183e0aa9ff9e21a5c239e52a36010c881757` |
| Source manifest before and after the run (run's own form) | `dd73bb4730624e5d6bc862c483c350d7f4738214e933aa906f87a0041908f5cd` |
| Binary built from the candidate (`go build ./cmd/forgia`, version `dev`) | `e55a899ea58ae6680240ef16777f3dc65666649ad7a52b1d60c9443f13846a1f` |
| Designer decisions cited below (`.forgia/fd/_proposals/FD-017/DESIGNER-DECISIONS.md`) | `302da8ad83ed8d817d26ebf9e2264568c07d235185a1124e46505790796a7bd8` |

The release coordinator's third production snapshot (`146dcb49896c04316f1ce766420e0cc88170d2c8f84cd9114ff06d17059021bd`)
differs from the candidate in one file, `internal/migration/migration.go`, by the `gofmt` alignment of one struct
field. Receipts are kept in `/srv/agents/workspaces/forgia-092-candidate-review/evidence-fd017/sdd-002/`.

Files of SDD-002: `internal/migration/**`, `cmd/forgia/cmd/migration.go` and its test, `internal/testfixture/migration.go`,
`internal/vault/artifacts.go` (+27 lines: `ValidateArchitectureContent`, `ValidateContextContent`),
`internal/vault/artifacts_validate_test.go`, `tests/fd017_sdd002_test.go`, and one token in
`tests/fd012_compat_test.go`. The other 63 files of the SDD-001 manifest are byte-identical.

## Run on the candidate (Go 1.25.14 linux/amd64, offline, one job at a time)

`run-final.log`: source manifest equal before and after.

| Command | Result |
| --- | --- |
| `go build ./...` | exit 0 |
| `go vet ./...` | exit 0 |
| `gofmt -l` on the changed and new Go files | no output |
| `bash scripts/check-removed-commands.sh` | ok |
| `go test -count=1 -p 2 ./internal/migration/...` | ok 34.122s |
| `go test -count=1 -p 2 ./internal/vault/...` | ok 3.911s |
| `go test -count=1 -p 2 ./cmd/forgia/cmd/...` | ok 45.089s |
| `go test -count=1 -p 2 ./tests/...` | **exit 1**: only `TestFD012DocsCommandCoverage/binary/migration` and `/binary/migration_plan` fail |
| `go test -race -count=1 -p 2 ./internal/migration/...` | ok 145.988s, no race report |
| `sha256sum -c` of the SDD-001 manifest | 63 OK; `tests/fd012_compat_test.go` differs by the declared token |

The two failing subtests ask for a documentation page for the new command. Documentation is the scope of
SDD-004; no page was written and `coverage.json` was not edited. Until SDD-004 `./tests` stays red on those two.

Not run for this SDD: the uncached full suite `./...`, `internal/archive`, Go 1.27.4. `GOOS=darwin` and
`GOOS=windows` builds of `internal/migration` were reported by the executor, not repeated here.

## Real v0.9.1 fixture

Copy of `/tmp/forgia-migration-v091-expanded.zCVMCW/project` with a `.git` entry, candidate binary,
`forgia migration plan --steering-release 0.9.2 --steering-local-directory vendor/steering --json`, twice:
exit 0, byte-equal, `enable: true`, `.forgia` identical to the pristine copy, no `forgia` entry.

- `plan_digest` `648e6b2b9b19203e8e70aab98b8aeca9c91411225fac2f3e47ab626661a93726`, `source_head`
  `34afd6763d92a5b77160fe1c66af6ec0bafa55047936e0a8ff14fb592dcae38f` (the digest the release coordinator obtained
  independently on the earlier snapshots).
- Recovered: `architecture/system-context.yaml`; family FD-003 (`fd/FD-003-fd-arch-review.md`,
  `sdd/FD-003/SDD-001-fd-arch-review-command.md`).
- Manual: `fd/FD-003-threat-model.md` and `fd/FD-005-threat-model.md` (`threat_model_not_imported`),
  `fd/FD-005-fd-threat-model.md` (`fd_name_skipped_by_reader`), `sdd/FD-005/SDD-001-fd-threat-model-command.md`
  (`parent_unreadable`).

## Independent checks by the release coordinator and the reviewer

Stated to this author and not rerun by me: plan-only acceptance on the real fixture
(`/tmp/forgia-fd017-accept.OadIXq`); reproductions of the review findings
(`/tmp/forgia-fd017-sdd002-review-repro.WK7Aab`, `…-state-repro.YC4EzD`, `…-family-review.6RKXVS`,
`…-runtime-repro.VPTSMo`, `…-plan-changes.g5xqaA`); three production snapshots, the last
`/tmp/forgia-fd017-sdd002-final-review.6cHcoi` with all re-proofs passing. The cases of the reviewer's
`independent_family_test.go` and `independent_protocol_test.go` were ported into `internal/migration`.

## Corrections after the first delivery (all from the independent preliminary review)

1. Presence of `forgia` and of `.git` by `Lstat` only; a dangling link gives `backup.state: blocked`.
2. The anchored-pattern gate counts over the whole original tree except the two lock files; the head is unchanged.
3. Strict state: valid record; completion equal to the record on four values; a parked original only as a directory;
   new state `record_invalid`; the clone with a bound completion and no backup is `completed`.
4. `ambiguous_id` also for a paired family with a root-level SDD of the same FD and ID.
5. Attempt pins only from protocol documents.
6. Descent into `logs/` and `run/` only where an anchored pattern can reach; an incomplete count blocks a pertinent
   read pattern and is informative for a write pattern; names listed with root-anchored handles and an identity check.
7. Protocol documents by the native inventory, plus `bundle.json` and the two exact contract copies.

## Decisions and limits (see the designer decisions file, D-1 to D-7)

- The plan is read-only: no lock, no write path, no Git.
- `backup.state` and `enable` are independent; `apply` will refuse a blocked backup with its own rule.
- A directory of the head that the policy denies is a manual `policy_denied` entry; one that the file system
  cannot list fails the plan with `io_error` unless a pertinent anchored read pattern turns it into an explicit
  blocked plan (D-2).
- Cases F-10 and the input half of R-05 are met at rule level with synthetic input only: the published schemas fix
  `inputs` to the constitution pin, so a contract with another `file:.forgia/…` input is `contract_invalid`. The
  reviewer confirmed this limit (D-6).
- R-09 is reachable only with a custom ignore file that is itself blocked; the context is then `ignore_would_expose`
  and the family `pins_to_rebuild`, with `enable` false.
- F-20 was shown on a vault built by the test from the plan; it is repeated on a real apply in SDD-003.
- `logs/` and `run/` are listed under `not_imported` without counts, so that ordinary log writes do not change a
  plan. With a custom pattern anchored there, matching files do change the digest.
- Terminal legacy SDD statuses are `done` and `cancelled`; every other status counts as active.

## For SDD-003

- The record must hold `recovered`, `manual` and `inventory` as arrays and a non-empty `tool`, or the migrated
  vault reads as `record_invalid`.
- `internal/vault` cannot import `internal/migration`; the pending check in the lock path needs its own minimal
  reading of the two files, kept equal to `migration.ReadState`.
- `apply` keeps the same root identity for the whole operation (reviewer's condition).
