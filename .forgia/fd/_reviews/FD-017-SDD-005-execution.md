# FD-017 SDD-005 execution receipt

Attempt `a-1` on SDD-005 contract revision `170b25043b291aa5003d783dfbc33f772e1db9d3cec0e6a61e2f0ae7463e523b`
(FD-017 revision 9, `63878e220aef04d64fac5d40fabb7156a653659a682269ee491587e947a48285`), bundle
`b01f1de1e386a6eee5cfd44a1d75f732858c066faa149f878b973467120dcad7`.
Integration checkout `/srv/agents/workspaces/forgia-092-contracts`, base commit `00653d2` with SDD-001 to SDD-003
finalized and the content of SDD-004 in place; working files not committed. Date 2026-12-31. Written by the
integration coordinator, who prepared the change in a separate copy of the tree and applied the three reviewed
files to the checkout after the contract was registered.

## Candidate

| Item | SHA-256 |
| --- | --- |
| Manifest of the three files of SDD-005 (`sha256sum` lines in path order) | `ad76ba97a8770a22f4f1accc9a4bd784134d56310dcc89c07cd0a18ba1cead61` |
| `internal/steering/ignore.go` (changed) | `9446997835a31f19b97b85850fa290e618d2e31659010dde824441d53d254f9b` |
| `internal/steering/ignore_test.go` (changed) | `ba3837887f7f442ba7eef8fcee127ae2e9793af1d60f8d102c83a18c3a6705cd` |
| `tests/fd017_sdd005_test.go` (new) | `fcf0680227743bab4fd6fd51d38cf2cae86b6e3644b92ecea8d7ea750fe25109` |
| Sources of the integrated tree, before and after the run (132 changed or new files of FD-017, run's own form) | `289608145c96557f8bea7b6bdda63fc364f205bb4d303f7fb64147fc5f2f7a2e` |
| Binary of the integrated tree (`go build ./cmd/forgia`, linux/amd64, Go 1.25.14, built in the checkout) | `baedf44c0eaa250af9f14cba61284eb3116f9b3bd7cf91f534261279adcc21f9` |

The three files are byte-identical to the read-only snapshot
`/srv/agents/workspaces/forgia-092-vault/release-092-input/FD-017-SDD-005-evaluator-preview/snapshot-220734-evaluator-fix/`
that the independent reviewer passed. Receipts:
`/srv/agents/workspaces/forgia-092-candidate-review/evidence-fd017/sdd-005/`. The manifests of SDD-003
(`6661ac8d…8763`) and of SDD-004 (`ee4d38ea…4189`) still verify in the checkout; no file outside the write scope
of this SDD changed with it.

## Why

`TestIgnoreEvaluatorEqualsGitCheckIgnore` failed on macOS with Git 2.56.1 on the pattern `a**/b` and the path
`ax/y/b`, at both depths, and passed with Git 2.50.1 and 2.43.0. Git's `match_pathname` compares the literal
head of a pattern and gives the rest to the wildcard matcher; older versions cut the whole head, newer ones keep
one byte of it, so a run of stars directly after the head is the directory wildcard for the first and ordinary
stars for the second. The evaluator of SDD-001 had the older reading. A plan made on that reading can take a
file as excluded that a clone made with another Git exposes.

## Change

`parseIgnoreRule` reports a line as unsupported when `versionDependentStars` holds: a pattern matched against
the whole path; after one leading `/`, a literal head that is not empty and does not end in `/`; directly
followed by two or more `*`; directly followed by the end of the pattern, `/` or an escaped `/`. Nothing else
changes behaviour. The line then follows the existing path of an unsupported line: no path is answered, the
vault report names it, the plan has `enable: false` with `gitignore_unsupported` and the line, apply answers
`precondition_failed`, and the clone-resume warning says the line cannot be evaluated. No rule name, field or
message was added, and neither reading of Git is preferred.

## Runs (Go 1.25.14 linux/amd64, Git 2.43.0, offline)

On the integrated tree in the checkout, `run-full.integrated.log`, source digest equal before and after:

| Command of the contract | Result |
| --- | --- |
| T-1 `git --version` | exit 0, `git version 2.43.0` |
| T-2 `go test -count=1 ./internal/steering/... ./internal/migration/...` | inside the uncached `go test -count=1 -timeout 40m -p 1 ./...`: steering ok 6.845s, migration ok 66.147s |
| T-3 `go test -count=1 ./tests -run TestFD017SDD005` | inside the same run: package `tests` ok 109.210s, which holds the three tests |
| T-4 `go vet ./...` | exit 0 |
| T-5 `bash scripts/check-removed-commands.sh` | ok |

The whole uncached suite of that run is exit 0 (all 19 packages with tests, `internal/archive` included).

In the separate copy, before the contract existed, with the same three files: T-2 as written, ok 8.5s and
71.5s; T-3 as written, ok 8.7s; `gofmt -l` clean; `GOOS=darwin go vet ./internal/steering/` exit 0.

Not run by the integration coordinator: Git 2.56.1 (not on this machine); macOS. Stated by the release
coordinator: on macOS `TestIgnoreEvaluator…` passes with Apple Git 2.50.1 and with Homebrew Git 2.56.1, the
binary tests of this SDD pass, and a real 0.9.1 fixture with the line `a**/b` gives a disabled plan with
`gitignore_unsupported` and the line, a refused apply, unchanged content and no record or backup. The race runs
and the Go 1.27.4 matrix of the integrated tree belong to the final receipt of SDD-004 and were still running
when this receipt was written.

## Tests

- `TestIgnoreEvaluatorRefusesStarsThatGitVersionsReadDifferently`: twelve patterns of the class, each with and
  without `!`; nineteen neighbours, each with and without `!`; the vault report.
- `TestIgnoreEvaluatorEqualsGitCheckIgnore`: the six rows of the class (`a**/b`, `a/x**`) left the equality
  table and nineteen rows with neighbouring patterns joined it. This is the one change of an existing
  expectation, declared in the contract.
- `TestFD017SDD005AmbiguousStarsBlockThePlanWithTheBinary` (five lines), `…StandardGlobsStayEvaluatedWithTheBinary`,
  `…UnmanagedVaultIsNotAffected`.

## Decisions and limits

- The six rows of the class are no longer compared with `git check-ignore`: no single answer equals every Git.
  The product is protected by the refusal, not by the assertion.
- A refused apply may create the empty 0600 lock file of the vault; the binary test allows exactly that entry
  and compares everything else.
- The comments name the Git versions seen (up to 2.50; 2.56.1). The reviewer's editorial note on the wording of
  the versions was left as it is, by decision, so that the reviewed bytes stay unchanged.
- A deny rule of Forgia's policy is another matcher; it is not touched and does not control what Git ignores.
- The documentation of the rule `gitignore_unsupported` on the migration page was not extended for this class.
