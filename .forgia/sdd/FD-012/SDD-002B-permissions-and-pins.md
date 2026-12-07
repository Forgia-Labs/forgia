---
id: "SDD-002B"
fd: "FD-012"
title: "Permission grammar, coverage, pins, staleness and revalidation"
status: done
revision: 2
fd_revision: 4
agent: ""
assigned_to: ""
created: "2026-12-05"
started: ""
completed: "2026-12-06"
tags: [go, contracts, permissions, coverage, pins, staleness]
---

# SDD-002B: Permissions and pins

> Parent FD: [[FD-012]], revision 4, Gate 1 PASS WITH NOTES by an independent
> Claude Sonnet reviewer (AI). Reviewed FD content SHA-256:
> `037a804644127cb23c0e5cc78431dd9de42b6b6b3f3c21a56e6a5906dc64779d`.
> Depends on SDD-002A being accepted and integrated (it uses `Pair`, `Pin`,
> `Checks`, `Candidate`, `Prepare`, `Commit`, `Issue`, `Load`, `LoadForWrite`,
> `EnumerateSDDs`, `recoverPending`). SDD-002C depends on this SDD.

## Scope

Implement FD-012 sections 4 and 5 inside `internal/contract`: the contract
permission grammar and parser, the coverage decision, effective permissions,
narrowing, deny-policy warnings, the pin computation, staleness, the dependency
cycle rule, the `Checks` implementation that SDD-002A's write pipeline consumes,
and `Revalidate` (the library function behind `contract_revalidate`).

Owned files (disjoint from SDD-001, 002A, 002C and SDD-003):

- `internal/contract/{perm,pins,deps,checks}.go` and their tests.
- `internal/contract/perm_ref_test.go` (independent reference matcher, test
  only) and `internal/contract/testdata/{perm,pins}/**`.
- This SDD's Work Log only.

SDD-002A files (including `fixtures_test.go`) are read-only here; own helpers
go in new `*_test.go` files. Lifecycle, effective status, `Derived` and bundle
are SDD-002C. This SDD adds the import edge `contract -> guardrails` (record for
SDD-007's CONTRIBUTING update).

### Decisions for review (FD ambiguous or silent; fail-closed choice)

1. `permission_widening` is an **error on both paths**: `Validate`/`ValidateSDD`
   report it (the SDD is invalid) and `contract_create`/`contract_update` refuse
   it with `precondition_failed` (FD acceptance 1). Narrowing or removing an FD
   pattern after SDDs exist is not refused at the FD write; it makes the affected
   SDDs stale (pin) and invalid (widening) until they are updated.
2. Pattern limits: <= 256 bytes, <= 16 segments, valid UTF-8, no control
   characters (bounds the DP and the brute-force universe).
3. A dependency target is an SDD of the same FD only. On write and validate an
   unknown target (not in `planned_sdds`, not on disk) is a warning
   (`dependency_unknown`); cycles are errors. Decision on review note N6: a
   target that is neither on disk nor archived (bundle state `missing`, whether
   or not it is listed in `planned_sdds`) is a **blocker for the `ready`
   transition and for export** (enforced in 002C, rule `dependency_unresolved`);
   a target that exists but is not finalized is only listed in the bundle (the
   FD does not require blocking on unfinished dependencies).
4. The forbidden pin is the digest of the sorted, de-duplicated FD forbidden
   list (a pure reorder never makes SDDs stale). The covering pin is the digest
   of the sorted, de-duplicated list of FD write patterns that cover at least
   one SDD write pattern (conservative: if two FD patterns cover the same SDD
   pattern, adding or removing either one stales the SDD).
5. `Revalidate` changes the contract revision, so bound approvals of the
   revalidated contract become `approval_stale` (FD section 6); it never edits
   `lifecycle.json`.
6. Exemption of finalized SDDs and archived items uses the narrow `Exempt`
   interface below; 002C's `Derived` satisfies it structurally (same method
   signatures), so this SDD does not depend on 002C.

## Interfaces

### Grammar and parser (`perm.go`)

A pattern is root-relative, `/`-separated. A segment is a literal, `*`,
`*<suffix>` or `**`. Literals and suffixes are non-empty and contain none of
`* ? [ ] { } \` or `/`, no NUL or control characters. `*` matches one or more
characters other than `/`; `*<suffix>` matches a segment that ends with the
suffix and is strictly longer than it (`*.go` does not match `.go`); `**` matches
zero or more whole segments, so `a/**` matches `a` and `a/b/c`. A path is a
`/`-separated string without empty segments; the empty string is the root.

```go
type SegKind int  // SegLiteral, SegStar, SegSuffix, SegDouble
type Segment struct{ Kind SegKind; Text string }   // Text: literal or suffix
type Pattern struct{ Raw string; Segs []Segment }
type PatternError struct{ Pattern, Reason string }  // Reason: empty, absolute, backslash, empty_segment,
// dot_segment, dotdot, forbidden_char, bad_star, too_long, too_many_segments, invalid_utf8
func ParsePattern(s string) (Pattern, error)
func (p Pattern) Match(path string) bool            // exact semantics above, no allocation per segment pair beyond slicing
func (p Pattern) Literal() bool                     // every segment is SegLiteral
```

`bad_star` covers `a*b`, `**x`, `***`, `*a*`. Rejected: `.`/`..` segments, a
leading `/`, a trailing `/` (`empty_segment`), `\`.

### Coverage (`perm.go`)

`Covers(parent, child Pattern) bool` is a dynamic program over (parent segment
i, child segment j), memoized (at most 17 x 17 states):

- parent exhausted: covered iff child exhausted;
- parent `**`: covered if `cover(i+1, j)` (zero segments) or, when a child
  segment remains, `cover(i, j+1)` (consumes any child segment, including a
  child `**`);
- child exhausted (parent not `**`): false; child `**` (parent not `**`): false;
- segment pair: parent literal covers only an equal literal; parent `*` covers a
  literal, `*` or `*sfx`; parent `*s1` covers a literal that ends with `s1` and
  is longer, `*s2` when `s2` ends with `s1` (including equal), never `*`;
  anything else false. Then continue with (i+1, j+1).

Anything not proven is not covered. The rule is sound; it is complete for fixed-
length parents and for literal children (property tests below). Documented
incompleteness (never claimed): coverage by a union of parent patterns, and
children with `**` under a parent with `**` when the child's `**` could match
zero segments for the benefit of the parent (for example `*/**` under `**/*`,
a true subset the DP does not prove; class `child_double_zero`, listed pair by pair in `testdata/perm/incomplete.golden`). Coverage by a union of parent patterns is also not claimed; it is not a pair property and is not tested as one.

### Effective permissions, narrowing, deny (`perm.go`)

```go
// Permissions is the stored shape {Write, Forbidden []string} (002A types.go).
type EffectivePermissions struct{ Write, Forbidden, DenyWrite []string }
func Effective(fd Permissions, sdd *Permissions, g *guardrails.Guardrails) EffectivePermissions
func (e EffectivePermissions) Allows(ctx context.Context, g *guardrails.Guardrails, path string) bool
func CheckNarrowing(fd, sdd Permissions) []Issue
func DenyWarnings(ctx context.Context, g *guardrails.Guardrails, perms Permissions) []Issue
```

`Effective` is list based, not set arithmetic. With `sdd == nil` (FD level):
`Write` and `Forbidden` are the FD lists. For an SDD: `Write` = its own write
list, `Forbidden` = sorted, de-duplicated union of its own and the FD forbidden
lists (inheritance is automatic). Both are sorted bytewise and de-duplicated, so
bundle bytes are deterministic. `DenyWrite` is a copy of `g.Write.Patterns` in
policy order, `!` exceptions included (the deny matcher keeps its own semantics:
basename match and exceptions; it is never mixed into a coverage proof).
`Allows` is `some Write pattern matches` and `no Forbidden pattern matches`
(forbidden always wins) and `len(g.CheckWritePaths(ctx, {path})) == 0`.

`CheckNarrowing` returns, for every SDD write pattern with no covering FD write
pattern, an `error` issue `permission_widening` at `/permissions/write/<i>`
whose message names the pattern and the FD patterns compared (at most 10, then
"and N more"); a pattern that does not parse is `permission_pattern_invalid`
(also for FD write/forbidden and SDD forbidden). `DenyWarnings` returns a
`warning` `permission_denied_by_policy` (pointer `/permissions/write/<i>`,
message names the pattern and the matching deny pattern) for every **literal**
write pattern that `g.CheckWritePaths` reports as denied; wildcard patterns are
not claimed denied. Forgia never states that a grant overrides deny.

### Pins and staleness (`pins.go`)

Pin table (`Pin{Ref, SHA256}`; exactly the `inputs` tuples fixed by 002A):

| Ref | Pinned by | Value |
|---|---|---|
| `file:.forgia/constitution.md` | every FD and SDD (`inputs`) | `HashFile` SHA-256 (limit 8 MiB) |
| `fd:/permissions/forbidden` | every SDD | `Digest` of the canonical JSON array of the parent FD forbidden list, sorted and unique |
| `fd:/permissions/write#covering` | every SDD | `Digest` of the canonical JSON array of the parent FD write patterns that cover >= 1 SDD write pattern (`[]` when none) |
| each `guidelines[].path` | the declaring contract (`guidelines[].sha256`) | `HashFile` SHA-256 |

The constitution pin lives in `inputs` of both FD and SDD (002A fixes the tuple
shape); guideline digests are the `sha256` of each guideline entry, not repeated
in `inputs`. The deny policy is not pinned.

```go
type Exempt interface {   // satisfied by 002C Derived
	Finalized(fd, sdd string) (bool, error)
	Archived(identity string) (itemRevision, terminal string, ok bool, err error)
}
type PinChange struct{ Ref, Recorded, Current, Reason string } // Reason: changed, missing, denied, unreadable, parent_unavailable, pair_invalid
type StaleReport struct{ Stale, Exempt bool; Changes []PinChange }
func ComputeInputs(ctx context.Context, s *vault.Store, c Candidate) ([]Pin, []Issue, error)
func Staleness(ctx context.Context, s *vault.Store, p *Pair, parent *Pair, ex Exempt) (StaleReport, error)
```

`Staleness` is computed, never stored. It recomputes every pin from the current
files and the **current** parent FD (`parent` required for an SDD) and compares
with the stored `inputs` and `guidelines[].sha256`. A pinned file that is missing,
read-denied or over the size limit counts as changed with the precise reason and
no file content; an invalid pair or an unavailable parent yields `Stale` with
`pair_invalid` / `parent_unavailable` (fail closed). Exemption: an SDD with
`Finalized(fd, sdd)` true or `Archived("sdd:<FD>/<SDD>")` found, and an FD with
`Archived("fd:<FD>")` found, returns `Exempt: true, Stale: false` without
reading pinned files. Only contracts pinning the changed source become stale;
changes are sorted by `Ref`. FD effect (applied by 002C): a stale FD blocks
`CreateSDD` and the FD `approved` transition; a stale SDD blocks `ready`, export
and `attempt_open`.

### Dependency cycles (`deps.go`)

`CheckDependencies(edges map[string][]string) []Issue` over the SDD ids of one
FD: strongly connected components of size > 1 (Tarjan over sorted ids) are
`dependency_cycle` errors whose message lists the members sorted
(`cycle among SDD-001, SDD-002`); self edges were already refused by 002A
(`dependency_self`). Unknown targets are `dependency_unknown` warnings.

### Checks implementation (`checks.go`)

`NewChecks() Checks` implements 002A's interface. `Inputs` = `ComputeInputs`.
`Check` for an FD: pattern syntax. For an SDD: pattern syntax, `CheckNarrowing`
against `c.Parent.FD` (a nil parent is `parent_unavailable`, an error),
`DenyWarnings` (using `s.Policy()`), and the cycle check over the graph built
from `EnumerateSDDs(c.Parent)` plus the candidate's own edges (sibling pairs that
fail to load contribute no edges and add a `dependency_graph_incomplete`
warning); only components containing the candidate are reported on write,
`ValidateFD/SDD` (002C) reports all.

### Revalidate (`pins.go`)

```go
type RevalidateResult struct{ Pair *Pair; Changed bool; Changes []PinChange }
func Revalidate(ctx context.Context, tx *vault.Tx, v *Validator, ref Ref,
	expectedRevision string, actor Actor, now time.Time, ex Exempt) (RevalidateResult, error)
```

Under the caller's vault lock: `LoadForWrite` (002A: `recoverPending`, then
`Load`; expected revisions are computed after recovery) of the pair, and `Load` of
the parent FD for an SDD (parent must have no error issues); refuse with
`PreconditionError` when exempt (`revalidate_exempt`), when the pair has an error
issue other than staleness (`pair_unbound`, drift, schema; repair:
`contract_update`), or when `expectedRevision` (`vault.ValidateRevision`) differs
from the current JSON revision (`conflict`). If `Staleness` reports no change,
return `Changed: false` and write nothing. Otherwise build an input from the
stored JSON without `markdown`, `inputs` and `guidelines[].sha256`, run
`Prepare` (rationale nil: kept byte-for-byte; `NewChecks()`; a missing or denied
guideline is `guideline_unreadable`, a widening is `permission_widening`, both
refuse) and `Commit` as an update with `ExpectedJSON = expectedRevision`. The
result has a new contract revision, new pins and re-rendered `inputs` /
`guidelines` blocks.

## Constraints

- Go 1.25 language level; Go 1.25.14 and 1.27.4. Imports: stdlib, `internal/vault`,
  `internal/guardrails` (read-only use of the parsed policy), and 002A symbols.
  No `init()`; no new dependency.
- Pure functions for the grammar, coverage, narrowing, effective permissions and
  cycles (no I/O); storage only in `ComputeInputs`, `Staleness`, `Revalidate`.
- Deterministic: sorted outputs, no map iteration order in results.
- Permissions are declarations for the external executor; nothing here enforces
  them at run time.

## Best Practices

- The reference matcher in tests is written from the grammar text, not from the
  production code (a backtracking matcher; production uses the DP and linear
  matching). Keep the brute-force universe tables in `testdata/perm/universe.json`.
- Table-driven tests; goldens only with `-update`.

## Test Requirements

| Level | Required behavior |
|---|---|
| Unit | Parser: at least 40 accept/reject cases covering every `Reason`, boundary lengths (256 bytes ok, 257 refused; 16 segments ok, 17 refused), `*` forms and `.go`/`.`/`..`. |
| Unit | `Match`: table of at least 60 (pattern, path, want) cases including `a/**` vs `a`, `**` vs the empty path, `*.go` vs `.go` (false) and `x.go` (true), `*` vs the root (empty path, false). |
| Property | Universe U: path segments {`a`,`b`,`ab`,`xb`,`x`,`a.go`,`x.go`,`.go`,`o`} (9), paths of depth 0-4: 1+9+81+729+6,561 = 7,381; pattern segments {`a`,`b`,`ab`,`x`,`.go`,`*`,`**`,`*o`,`*b`,`*.go`} (10), patterns of depth 1-3: 10+100+1,000 = 1,110; all 1,232,100 ordered pairs with bitsets of 7,381 bits; (pattern, path) cells: 8,192,910. Reference matcher independent of production; cross-checked against a regexp translation on 5,000 seeded pairs; `Pattern.Match` equals the reference on all 8,192,910 cells. Fixed seed (`rand.NewPCG(0x464f52474941, 12)`), no time or environment inputs. |
| Unit | **Separation check of U** (`testdata/perm/segments.json`, hand-written, 81 rows = every ordered pair of the 9 non-`**` pattern segments, each with the expected inclusion of their languages over the 9 path segments): over the path segments the nine languages are `a`={a}, `b`={b}, `ab`={ab}, `x`={x}, `.go`={.go}, `*`=all nine, `*o`={.go,a.go,x.go}, `*b`={ab,xb}, `*.go`={a.go,x.go}. The test asserts that (1) the nine languages are pairwise distinct; (2) brute force over single-segment patterns equals the table on all 81 rows; (3) `Covers` equals the table on all 81 rows; (4) for each single-segment counterexample of the listed cases (`*.go` vs `*o`, `*b` vs `ab`, `*.go` vs `.go`, `*` vs `*.go`, `*o` vs `*.go`) the table and the DP give the stated answer and a named witness path exists in U (`.go` separates `*o` from `*.go`; `xb` separates `*b` from `ab`; `.go` is matched by the literal `.go` and by `*o` but not by `*.go`, while `a.go` and `x.go` are matched by `*.go` and not by the literal `.go`). A failure of the separation check fails the suite before the property tests run (it protects against an under-separating universe). |
| Property | Exactness over U: reflexivity `Covers(p,p)` for every p; Tier A (neither has `**`): `Covers` equals brute-force subset exactly (so a correct DP passes: with the separation above no pair has equal-language-over-U but unequal DP result); Tier B (child has `**`, parent has none): `Covers` is false and brute force agrees (the depth-4 paths exceed every fixed parent length <= 3); Tier C (child literal, parent anything): `Covers` equals `parent.Match(child)`; Tier C' (child with `*` but no `**`, parent with `**`) and Tier D (both have `**`): sound (never true when brute force refutes) and incomplete pairs (DP false, brute force true) are **enumerated, not counted**: the set must equal the pair list in `testdata/perm/incomplete.golden`, which has zero entries for Tier C'. A never-covers or always-covers implementation fails Tiers A and C and the sound check. |
| Unit | **Incompleteness list** (`testdata/perm/incomplete.golden`, a hand-reviewed file; the test refuses to write it, there is no `-update` for it): one line per incomplete pair `parent<TAB>child<TAB>witness<TAB>class`. The only class is `child_double_zero` (both patterns contain `**`; the child's `**` matching zero segments is what the DP does not align). `witness` is the lexicographically smallest shortest path in U matched by the child with every child `**` matching zero segments. The test asserts per line: `child.Match(witness)`, the number of witness segments equals the number of non-`**` child segments, `parent.Match(witness)`, `Covers` is false, and the class rule holds; and asserts set equality between the list and the enumerated incomplete pairs. A new incomplete pair, a missing line, or a pair outside the class fails the test (escalation, not a golden edit). The independent reviewer reviews this file; the Work Log records its line count, which must be exactly 1,314 for the stated universe (independently computed during SDD review); any other count fails AC and is escalated. |
| Unit | Mutation checks (recorded in the Work Log with the failing test name for each): never-covers, always-covers, `*s` covering `s` (strictness off by one), parent `**` zero branch removed, parent `*` treated as covering `**`; each stub must fail at least one named test. |
| Unit | Listed cases (parent, child -> want): (`*o`, `*.go`) true; (`*.go`, `*o`) false; (`*b`, `ab`) true; (`ab`, `*b`) false; (`a/**`, `a`) true; (`a`, `a/**`) false; (`**/x`, `x`) true; (`x`, `**/x`) false; (`**`, `*`) true; (`*`, `**`) false; (`*.go`, `.go`) false; (`*`, `*.go`) true; (`*.go`, `*.go`) true; (`**/*`, `*/**`) false (documented incompleteness). |
| Property | Seeded supplement (20,000 pairs, patterns up to depth 5, 2,000 random paths each up to depth 6): soundness only. Runtime of the whole property suite under 10 s on CI (hard fail at 30 s); `-short` runs depth <= 2. |
| Unit | Effective and `Allows`: forbidden wins when a path matches both; inheritance (FD forbidden applies to the SDD); deterministic sorted output; `DenyWrite` keeps policy order and `!` exceptions; deny matcher semantics are not used for coverage. |
| Unit | Narrowing and deny: widening names the pattern and compared patterns (cap 10); literal pattern denied by policy warns, wildcard pattern never warns, an exception (`!`) clears the warning; policy loaded through `Store.Policy()`. |
| Unit | Staleness (fixtures with real files): guideline change stales exactly its declaring contracts; removing a covering FD write pattern stales exactly the SDDs it covered; adding an FD write pattern that covers nothing in an SDD leaves it valid; adding an FD forbidden pattern stales all child SDDs; reordering the FD forbidden list stales none; constitution change stales every FD and SDD; a deny-policy change that does not deny a pinned file stales none (and changes `Effective`); a pinned file that becomes read-denied, missing or oversize counts as changed with the right `Reason`; finalized SDD and archived item exempt (fake `Exempt`); parent unavailable fails closed. |
| Unit | Cycles and checks (`dependency_unknown` on write is a warning; `dependency_unresolved` is enforced by 002C): two- and three-node cycles, self edge handled upstream, unknown target warning, incomplete sibling warning, cycle introduced by an SDD write refused, FD pattern syntax errors. |
| Unit | Revalidate: stale guideline -> new contract revision, new pin, preserved rationale bytes, re-rendered blocks; not stale -> `Changed:false`, no write (bytes and mtimes unchanged); wrong expected revision -> `conflict`; exempt refused; unbound pair refused; widening after FD narrowing refused; guideline missing refused; a fault at `replace.after_rename` then `Repair` and retry converge; an interrupted earlier update (fault at each of 002A's update points) followed by `Revalidate` with the revision seen before the crash: `conflict` when recovery rolled forward, success when it rolled back. |
| Regression | `go test ./internal/contract/...` and `go vet ./...` on Go 1.25.14; the package on Go 1.27.4; statement coverage of owned files >= 85%. |

## Acceptance Criteria

- [ ] AC-1: grammar, parser, `Match`, `Covers`, `Effective`, `Allows`,
  `CheckNarrowing`, `DenyWarnings` exist with the stated semantics and doc comments.
- [ ] AC-2: the separation check, the property suite (all tiers, listed cases,
  seeded supplement) and the incompleteness list pass within the runtime cap and
  fail against every mutation stub of the mutation-check row (each recorded in
  the Work Log with its failing test); `incomplete.golden` has the stated format
  and its witnesses verify mechanically.
- [ ] AC-3: pin table, `ComputeInputs`, `Staleness` (with exemption) and the
  staleness-locality tests pass (FD acceptance 6).
- [ ] AC-4: `Revalidate` and `NewChecks` integrate with 002A's `Prepare`/`Commit`
  without changing 002A files; `permission_widening` refuses on write and fails
  validation.
- [ ] AC-5: owned-file coverage >= 85%; no file outside the owned list changed;
  outputs identical on both toolchains.

## Context

- [ ] `.forgia/fd/FD-012-contracts-results-archive.md` (sections 4 and 5)
- [ ] `.forgia/sdd/FD-012/SDD-002A-contract-foundation.md` (types, `Checks`, `Prepare`, `Commit`)
- [ ] `internal/guardrails/guardrails.go` (`Guardrails.Write`, `CheckWritePaths`)
- [ ] `internal/vault/store.go` (`Policy`, `HashFile`, `CheckRead`)
- [ ] `CONTRIBUTING.md`

## Escalation and out of scope

- If the DP disagrees with brute force on a Tier A, B or C case, fix the DP; if
  the grammar itself is ambiguous, stop and report (route: designer).
- If a Tier C' or D incompleteness cannot be explained by the documented class
  (`child_double_zero`), stop and report (route: designer); do not add a line to
  `incomplete.golden` silently.
- A needed change in an SDD-002A file: stop and report (route: designer).
- Out of scope: lifecycle, effective status, `Derived`, bundle, `Create*`/`Update`
  wrappers (002C); MCP and CLI (SDD-003); docs (SDD-007). At most two correction
  cycles after independent review before escalation.

## Constitution Check

- [x] Approved FD revision and review provenance recorded (FD-012 r4, Gate 1).
- [ ] Tests specified for every behavior (Test Requirements).
- [ ] Fail-closed on unprovable coverage, unreadable pins and invalid parents.
- [ ] No hardcoded secrets; no new dependency.

---

## Work Log

> Commit identifiers in this Work Log refer to the local development and audit
> history of FD-012. The public repository carries FD-012 as one release commit,
> so these identifiers are not published and have no public link.

### Agent

- Executor: Claude Sonnet 5.5 (implementer), checkout `forgia-fd012-sdd002`, branch `feat/fd012-sdd002-contract`
- Started: 2026-12-05
- Completed: 2026-12-05 (implementation; independent review pending)

### Decisions

- Coordinator, before handoff (review sdd002abc-r2): `Bundle` on an exempt
  (finalized, archived or terminal) SDD is refused with `precondition_failed`
  rule `not_dispatchable` instead of listing stale/widening blockers (N-R8);
  `Update`, `CreateSDD` and `Revalidate` refuse `lifecycle_missing` like
  `Transition` (N-R12); recovery-order tests assert by outcome, not hook order
  (N-R12); retry after roll-forward keeps the first author and actor (N-R4);
  remaining r2 notes N-R1..N-R14 are to be handled in implementation and listed
  in this Work Log with their resolution.

- Implementer decisions and deviations (002B):
  1. `ComputeInputs` digests the forbidden and covering arrays with
     `(*Value).Serialize()` on an array value: `Digest`/`Canonical` accept only
     objects (`not_object`), so the "canonical JSON array" of the pin table is
     produced by the canonical serializer directly (same JCS bytes).
  2. `NewChecks()` takes no Validator, so the dependency graph reads siblings
     with a shallow reader (`siblingEdges`: strict parse, `schema` equals
     `forgia.sdd/v1`, `id` equals the folder, `dependencies[].sdd` strings). A
     sibling that fails this is `dependency_graph_incomplete` (warning) and adds
     no edges; planned-but-absent siblings are known ids without edges.
  3. `Revalidate` ignores the loader's "guideline not readable under the policy"
     finding (`guideline_path`) when deciding whether the pair or the parent has
     errors: it is the denied-pin case of staleness and must reach `Prepare`,
     which refuses it with `guideline_unreadable` (the SDD's text). Every other
     error issue refuses with `pair_invalid` (first issue) followed by the pair's
     own issues, or `parent_unavailable`. Order: recovery, revision (`conflict`),
     parent `Load`, `Staleness` (exempt -> `revalidate_exempt`), parent errors,
     pair errors, `Changed:false`, `Prepare`/`Commit`.
  4. Parent of an SDD is read with `Load` as the SDD text says (N-R7): a pending
     or blocked parent refuses the revalidation as `parent_unavailable`; it is
     not recovered here.
  5. `CheckNarrowing` returns issues without `Path` (no reference); `Check`
     uses the internal `narrowing` that sets the JSON paths of the SDD and of
     the parent FD. `DenyWarnings` issues carry a pointer only; `Check` adds
     the path. Deny warnings run for SDDs only (as written); an FD gets the
     pattern syntax check.
  6. `Allows` fails closed on bad input: a Forbidden pattern that does not parse
     forbids everything, a Write pattern that does not parse grants nothing, a
     path with an empty segment is not allowed.
  7. `Pattern.Match` does not allocate (`AllocsPerRun` test); `coverDP` takes an
     unexported `*mutation` (nil in production) so the mutation checks run the
     real DP with one rule switched off.
  8. Staleness refs: guideline changes use `file:<path>`; an unavailable parent
     is `fd:<FD>` with reason `parent_unavailable`; an invalid pair is
     `pair:<ref>` with `pair_invalid`; `Recorded`/`Current` are digests only.
  9. `Revalidate` receives `actor` and `now` for the caller's audit trail; an
     update records neither, so they are unused by the write.
  10. `testdata/perm/segments.json` (81 rows) was produced from the nine
      languages stated in the SDD text and is re-verified by the test against
      the independent reference matcher; `universe.json` holds the alphabets and
      the expected sizes.
  11. `incomplete.golden` was generated once by a throwaway test in a scratchpad
      copy of the checkout (the repository has no generator and no `-update`
      path for it); witness = smallest joined path string among the shortest
      paths of U matched by the child with its `**` matching zero segments. The
      repository test only reads it.
- Review notes N-R1..N-R14 handled here: N-R1 (the exact count 1,314 is asserted
  by `TestIncompleteList`; the file's provenance is item 11); N-R7 (item 4);
  N-R9 (terminal non-exempt items): `Revalidate` is lifecycle-unaware and does
  not refuse them; deferred to SDD-002C (`Derived` exemption or a lifecycle
  guard before calling `Revalidate`); N-R12: `Revalidate` refuses
  `lifecycle_missing` (tested, via `LoadForWrite`) and the crash tests assert by
  outcome. N-R2..N-R6, N-R8, N-R10, N-R11, N-R13, N-R14 belong to SDD-002A/002C.

### Output

Files: `internal/contract/{perm,pins,deps,checks}.go`; tests `perm_test.go`,
`perm_prop_test.go`, `perm_ref_test.go`, `pins_test.go`, `deps_test.go`,
`checks_test.go`, `revalidate_test.go`; data `testdata/perm/{universe.json,
segments.json,incomplete.golden}`. No 002A file was changed; no new dependency
(`internal/guardrails` is the new import edge `contract -> guardrails`, for the
SDD-007 CONTRIBUTING update).

| Test Requirement row | Test (all pass) |
|---|---|
| Parser (>= 40 cases, every Reason, 256/257 bytes, 16/17 segments) | `TestParsePattern` (asserts >= 40 cases and every Reason) |
| `Match` (>= 60 cases) | `TestMatchTable` (asserts >= 60 cases, each also checked against the reference), `TestMatchDoesNotAllocate` |
| Property: universe, reference matcher, regexp cross-check, 8,192,910 cells | `theUniverse` (production `Match` equals the reference on every cell; sizes 7,381 / 1,110 / 1,232,100 / 8,192,910 asserted), `TestPermissionProperties/Supplement` (5,000 seeded regexp pairs; seed `rand.NewPCG(0x464f52474941, 12)`) |
| Separation check of U (81 rows, languages, witnesses) | `TestUniverseSeparation` (runs through `requireSeparation`, which every property test calls first) |
| Exactness tiers | `TestPermissionProperties/{Reflexive,TierA_exact,TierB_never,TierC_literal_child,Sound,TierCprime_no_incompleteness,TierD_incomplete_set}` |
| Incompleteness list (exactly 1,314 lines) | `TestIncompleteList`: 1,314 lines, sorted, unique, class `child_double_zero`, witness checks per line, set equality with the enumerated pairs |
| Mutation checks | `TestMutantsAreKilled` (see below) |
| Listed cases (14) | `TestListedCoverCases` |
| Seeded supplement (20,000 pairs, depth <= 5, 2,000 paths depth <= 6) | `TestPermissionProperties/Supplement` (soundness; `-short` runs 2,000 pairs, depth <= 2) |
| Effective and `Allows` | `TestEffectiveAndAllows` |
| Narrowing and deny | `TestNarrowing`, `TestDenyWarnings`, `TestChecksSDD/a_literal_write_pattern...` |
| Staleness (locality, deny change, denied/missing/oversize, exempt, fail closed) | `TestComputeInputsPins`, `TestStalenessLocality/*` |
| Cycles and checks | `TestCheckDependencies`, `TestChecksFD`, `TestChecksSDD/*` |
| Revalidate (stale, not stale, conflict, exempt, unbound, widening, guideline, fault + Repair, earlier interrupted update at four points) | `TestRevalidate/*`, `TestRevalidateCrash/*` |
| Regression | commands below |

Mutation checks (each stub is the real DP with one rule changed; it must fail
at least one named test; the test logs the killers):

| Mutant | Killed by |
|---|---|
| never covers | TestPermissionProperties/{Reflexive,TierA_exact,TierC_literal_child,TierCprime_no_incompleteness,TierD_incomplete_set}, TestListedCoverCases |
| always covers | TestPermissionProperties/{TierA_exact,TierB_never,TierC_literal_child,Sound,TierCprime_no_incompleteness,TierD_incomplete_set}, TestListedCoverCases |
| `*s` covers `s` (strictness off by one) | TestPermissionProperties/{TierA_exact,TierC_literal_child,Sound,TierCprime_no_incompleteness}, TestListedCoverCases |
| parent `**` zero branch removed | TestPermissionProperties/{Reflexive,TierC_literal_child,TierCprime_no_incompleteness,TierD_incomplete_set}, TestListedCoverCases |
| parent `*` covers `**` | TestPermissionProperties/{TierB_never,Sound,TierD_incomplete_set}, TestListedCoverCases |
| extra: `*s` covers `*` | TestPermissionProperties/{TierA_exact,Sound,TierCprime_no_incompleteness} |

Verification (this part; Go 1.25.14 unless stated):

- `gofmt -l internal/contract`: empty. `go vet ./...`: clean.
- `go test -count=1 ./...`: all packages ok. `go test -count=1 . ./internal/contract/... ./internal/vault/` on Go 1.27.4: ok. `go test -race -count=1 ./internal/contract/`: ok. `go test -short ./internal/contract/`: ok.
- Property suite runtime: universe build with the 8.19M-cell reference comparison about 1.1 s, property subtests including the supplement 0.32 s (1.25.14); 1.3 s for `TestPermissionProperties` including the build on 1.27.4 (budget 10 s, hard fail 30 s).
- `incomplete.golden` has 1,314 lines (the expected count, equal to the independent reviewer's).
- Statement coverage (profile weighted) of owned files: perm.go 94.9, deps.go 95.5, pins.go 89.6, checks.go 89.5; 002A files unchanged (write 90.1, repair 85.7, pair 94.0, ...); package 93.7.
- `git diff --stat` for the part lists only the owned files above.
- Not covered: `ComputeInputs`/`Staleness` I/O-error branches (platform failures), `Check` when `Store.Policy` fails, the `siblingEdges` I/O error branch.

### Retrospective

### Correction round 1 (independent review)

Review: `operations/forgia/contracts-results-archive/reviews/sdd002b-impl-r1-review.md`
(CHANGES REQUIRED, one item). Earlier text above is unchanged.

- REQUIRED, `Allows` path hardening: `validPath` (used by `Match` and by
  `Allows`) now refuses any path with an empty, `.` or `..` segment, a leading
  `/` or a backslash. `Allows` checks it first, so forbidden-wins cannot be
  stepped around by an unnormalized path, and `Match` on a raw path applies the
  same rule (it matches nothing). Dot-containing names such as `.hidden`, `...`
  and `b..c` stay ordinary segments. Tests (`TestEffectiveAndAllows`): Write
  `a/**`, Forbidden `a/secret/**` refuses `a/../a/secret/k`, `a/./secret/k`,
  `a/../../etc/passwd`, `/a/x`, `a//x`, `a\x` and more; `Match` of `**` and
  `a/**` is false for the same set. The property universe is unchanged (its
  paths are valid), `Match` still does not allocate.
- Note N1, `errorsOnly`: the loader reports an unreadable pinned guideline and a
  malformed guideline path with the same rule `guideline_path` (002A, accepted,
  unchanged). `errorsOnly` no longer inspects message text: it takes the pair and
  treats a `guideline_path` error on `/guidelines/N/path` as the read-policy
  finding only when that guideline's path passes the static path rules
  (`guidelinePathProblem` is empty), which is the only case in which the loader can
  have raised it from the read check. Deviation: the rule ID alone cannot separate
  the two, so rule plus pointer plus the document's own data is used; no 002A file
  was changed. Test `TestErrorsOnlyByRuleAndPointer` (message text is irrelevant;
  out-of-range pointers, other rules and warnings are not exempted).
- N-R9 (coordinator decision): `Revalidate` refuses a terminal non-exempt item
  (FD stored `closed`, `rejected`, `abandoned`; SDD stored `cancelled`) with
  `precondition_failed` rule `terminal`, path = the lifecycle file. It reads the
  stored status with `LoadLifecycle` (read-only, 002A) after the exempt check and
  before the parent and pair error checks. Absent or invalid lifecycle does not
  trigger it (recovery already blocks a missing one). Test
  `TestRevalidate/a_terminal_contract_is_refused_with_the_terminal_rule` covers the
  four terminal statuses (nothing written, although the pins are stale) and
  non-terminal statuses (`approved`, `ready`), which still revalidate.
- Notes N2, N3, N5 stand; N-R7 (pending parent recovery) is applied with SDD-002C.

Verification (Go 1.25.14 unless stated):

- `gofmt -l internal/contract`: empty. `go vet ./...`: clean.
- `go test -count=1 ./...`: all ok. `go test -count=1 . ./internal/contract/... ./internal/vault/` on 1.27.4: ok. `go test -race -count=1 ./internal/contract/`: ok.
- Coverage (profile weighted): perm.go 95.1, pins.go 89.8, package 93.7.
- `git diff --stat`: perm.go, perm_test.go, pins.go, revalidate_test.go and this SDD only.

### Coordinator acceptance — 2026-12-06

Accepted by the coordinator (Claude Opus 5.5, AI) for ba292aa plus
correction c910d00, after an independent code review by a separate Claude
Sonnet agent (CHANGES REQUIRED: one security item, `Allows` accepting `.`/`..`
segments; independent brute force reproduced the universe counts and the
1,314-line incompleteness list line by line). The fix in c910d00 was checked by
the coordinator in the diff (`validPath` refuses empty, `.`, `..` segments,
leading `/` and backslashes, applied in `Allows` and `Match`, with tests).
Coordinator rerun at 17f0ffb (also containing SDD-002C, not yet accepted):
`go vet ./...` clean, full suite ok on Go 1.25.14, contract package ok on Go
1.27.4 (`evidence/sdd002b-coordinator-check.log` in the coordination workspace).
Not Gate 2 or release approval; no human signature is attributed.

