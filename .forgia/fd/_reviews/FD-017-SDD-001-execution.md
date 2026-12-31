# FD-017 SDD-001 execution receipt

Attempt `a-3` on SDD-001 contract revision `fc73b58f3e82fa7f536a3a162de7b95c65064c817db5cba6496aa5815edde043`
(FD-017 revision 8, `bb78fd938c0266d8537e914e2ba2a0d3e7fe96ef24d17e3aba252b60182ae152`).
Integration checkout `/srv/agents/workspaces/forgia-092-contracts`, base commit `00653d2`, working files
not committed. Date 2026-12-31. Written by the integration coordinator from the executors' reports and
from the runs named below. Attempts `a-1` and `a-2` were closed administratively when the contract was
amended; no work was judged under them and the implementation was carried into `a-3`.

## Candidate

| Item | SHA-256 |
| --- | --- |
| Manifest of the 64 changed or new product files (`sha256sum` lines, sorted by path) | `b080d6973e038974f14ccff1d5b24a9d647d70b9099b30ca4675757510d960c3` |
| Source manifest before and after the final run (run's own form) | `c1736ec4cfc15a0a0887cab5c2b4cad83bd30c95189d5af9084f90700718e589` |
| Manifest of the 11 files changed after the first candidate, as passed by the reviewer | `1af8a7be4565bac1219acb3da3754f4f32f7a3ccd57e7e4017a61ebfcf8b1c47` |
| Binary built from the candidate (`go build ./cmd/forgia`, version `dev`) | `2de034c73a5ecfd316afbb95c79e3869ccdc654e64bf6b2db6287def90c57846` |
| `modules/vault-template/sdd/_templates/sdd-template.yaml`, unchanged from the base | `af4a17a2aeef6cb814db61366f6c7e3cae20e3a23c119fb7e0d3f3972450cd06` |

All 64 files are inside the write scope of the contract. Receipts are kept in
`/srv/agents/workspaces/forgia-092-candidate-review/evidence-fd017/sdd-001/`.

## Final run on the candidate (Go 1.25.14 linux/amd64, offline, one job at a time)

`run-final.log`: source manifest equal before and after.

| Command | Result |
| --- | --- |
| `go build ./...` | exit 0 |
| `go vet ./...` | exit 0 |
| `gofmt -l` on the changed and new Go files | no output |
| `bash scripts/check-removed-commands.sh` | ok |
| `go test -count=1 ./tests -run 'TestFD012Docs\|TestFD017MethodsAndTemplatesDoNotSendTheReaderToTheDevGuide'` | 15 FD-012 documentation tests and K-05 pass |
| `go test -count=1 -p 2 ./internal/steering/...` | ok 6.801s |
| `go test -count=1 -p 2 ./internal/vault/...` | ok 3.851s |
| `go test -count=1 -p 2 ./internal/planning/...` | ok 7.424s |
| `go test -count=1 -p 2 ./internal/skill/...` | ok |
| `go test -count=1 -p 2 ./cmd/forgia/cmd/...` | ok 42.835s |
| `go test -count=1 -p 2 ./internal/mcp/...` | ok 100.720s |
| `go test -count=1 -p 2 ./tests/...` | ok 69.985s |
| `go test -race -count=3 -p 2 ./internal/steering/... ./internal/planning/...` | ok 54.659s and 26.479s, no race report |
| `go test -count=1 .` | ok |

Not run for this SDD: the uncached full suite `./...`, `internal/archive`, Go 1.27.4, any macOS build.
They belong to the final receipt of SDD-004.

## Earlier runs, kept honestly

- `run-1.log` (first integrated state): everything passed except the race step, where
  `TestFD017ComposeIntegrityAndExposure` failed. Cause: the test iterated its two cases over a Go map, and
  the second case ran with the damage of the first still present. No race was reported. The test now uses a
  fixed order and looks for the expected guide among the details.
- `run-2.log` (after the reviewer's scope corrections): `TestFD017MethodsAndTemplatesDoNotSendTheReaderToTheDevGuide`
  failed, because the test held a rule that is not in the contract (a method that mentions the Dev Guide had to
  mention a managed vault). The rule was removed; K-05 asserts what the contract says.

## Independent checks by the release coordinator

Recorded in `/tmp/forgia-fd017-sdd001-integrated-check.T9irnv` and stated to this author: on the integrated
binary, `forgia skill fd-review` with a `/bin/true` harness in a managed vault with a leftover Dev Guide
completed, and `strace` showed 0 opens of Dev Guide files and 1 open of the unnamed PCB guide;
`forgia init --steering` created `steering.toml` and no Dev Guide; the real PCB package installed in the new
vault and all 5 selected guides resolved. The pre-fix trace had 2 and 3 opens
(`/tmp/forgia-fd017-sdd001-preview.370kQU/skill-read-check.UkuDHr/reads.trace`). I did not rerun these.

## Decisions

- **Guide access goes through one seam** (`internal/steering/context.go`, `ContextGuides`): the FD-016
  resolver for the integrity read and one content read per named guide. Both contexts use it. The resolver
  is unchanged.
- **Read recording in tests**: a recorder on the seam, and a kernel open counter (inotify) that also catches a
  read outside the seam. The open counter runs on Linux only; on other systems those assertions rely on the
  seam recorder and on unreadable files.
- **Snapshots of `forgia skill` in a managed vault**: `.forgia/steering/` and `.forgia/dev-guide/` use the
  existing metadata-only representation (path, size, mtime; never opened), with the vault kind resolved once
  and kept for both snapshots. Patch by the release coordinator
  (`b7d7ce7f4f84ab42b7f1a85159585179e11e04fd1688a7871818110ffb5cad76`), applied with a corrected comment.
  **Limit:** below those two trees a rewrite that keeps size and mtime is not in the change report, and changes
  there carry no revision; the resolver refuses a changed guide at the next run. Directories below the Dev Guide
  are still listed, which keeps additions and removals visible. Unmanaged vaults are hashed as before.
- **Ignore-file evaluator** owned by this SDD in `internal/steering` (`ParseIgnoreFile`, `Ignored`,
  `ClassifyVaultIgnore`, `CloneResumeWarning`). It is case-sensitive and bytewise and judges one file. A lock
  that a negation re-includes keeps the deciding line in its finding.
- **Planning methods**: the ten declared replacements in `fd-review`, `fd-verify`, `fd-new`, `fd-sdd`, one
  line for one. In `fd-explore` the four lines of step 2 and steps 3 and 4 are reworded and the numbering is
  that of the base. `project-init` states that a managed vault copies every template except `dev-guide/`.

## Existing expectations touched

- `tests/fd012_compat_test.go`: the optional `guides` property of `forgia_vault_authoring_context`, and the
  removal of exactly the new `--guide` line of `skill --help`. No golden rewritten.
- `tests/fd012_docs_test.go`: the ten legacy lines in `allowedReplaced` and their ten replacements in
  `allowedAdded`, each allowed once.
- `internal/planning/gate_test.go`, `run_test.go`, `snapshot_archive_test.go`: five call sites adapted to
  `takeSnapshot(root, managed)`; no expectation changed.

## Open points for later SDDs

- The warnings name `forgia migration plan`, which arrives with SDD-002 and answers
  `migration_not_applicable` in a vault that is already managed. The wording is reviewed in SDD-004.
- `forgia init --steering` in an existing 0.9.1 vault gives no ignore-file warning; only
  `forgia steering init` does, as the contract says.
- A guide that the policy denies fails every context call in that vault; this is the unchanged resolver.
- In `fd-arch-review` and `fd-threat-model` several lines that named Dev Guide paths were merged into one.
