---
id: "SDD-002C"
fd: "FD-012"
title: "Lifecycle, derived status, contract operations and bundle"
status: done
revision: 2
fd_revision: 4
agent: ""
assigned_to: ""
created: "2026-12-05"
started: ""
completed: "2026-12-06"
tags: [go, contracts, lifecycle, derived-state, bundle, golden]
---

# SDD-002C: Lifecycle and bundle

> Parent FD: [[FD-012]], revision 4, Gate 1 PASS WITH NOTES by an independent
> Claude Sonnet reviewer (AI). Reviewed FD content SHA-256:
> `037a804644127cb23c0e5cc78431dd9de42b6b6b3f3c21a56e6a5906dc64779d`.
> Depends on SDD-002B (which depends on SDD-002A) being accepted and integrated.
> SDD-003 (surfaces), SDD-004 (records `Derived`) and SDD-005 (catalog `Derived`)
> consume this SDD.

## Scope

Implement FD-012 section 6 and the bundle of section 7 in `internal/contract`:
the `Derived` seam and `StoredOnly`, effective status of FDs and SDDs, the
transition table with every guard, the public contract operations `CreateFD`,
`CreateSDD` and `Update` (they combine 002A's `Prepare`/`Commit`, 002B's
`NewChecks` and the lifecycle guards), `ValidateFD`/`ValidateSDD`, and bundle
computation with its exact bytes.

Owned files (disjoint from SDD-001, 002A, 002B and SDD-003):

- `internal/contract/{derived,status,lifecycle,ops,validate,bundle}.go`, their
  tests, and `internal/contract/testdata/{lifecycle,bundle}/**`.
- This SDD's Work Log only.

002A and 002B files (including `fixtures_test.go`) are read-only; own test
helpers go in new files. No MCP tool, CLI, listing, record or archive code.

### Decisions for review (FD ambiguous or silent; fail-closed choice)

1. `Derived.Archived` also returns the catalog item's terminal state
   (`finalized`, `cancelled`, `closed`, `rejected`, `abandoned`), so that an
   archived cancelled SDD does not satisfy `requires: finalized` or count as
   finalized (O-6 speaks only of finalized). **SDD-005 must record the terminal
   state in the catalog item**; until then `StoredOnly` returns `ok=false`. See decision 11 for several item revisions.
2. Effective SDD precedence is `finalized`, `cancelled`, `accepted`, `in-progress`,
   stored (`ready`/`planned`): `cancelled` is inserted because a cancelled SDD
   with decided attempts would otherwise read `in-progress`.
3. An FD whose approval is stale is effective `planned` with `approval_stale`
   (FD text) even with attempts present; only SDDs show `in-progress` with the
   flag (O-3).
4. FD `complete` requires at least one planned or on-disk SDD and at least one
   `finalized` (all-cancelled is not `complete`; use `abandoned`).
5. FD approval: both the transition `actor` and `reviewer.actor` must differ from
   the FD author (first history entry), exact and case-sensitive comparison on
   `name`; the FD wording names only "actor".
6. **Lifecycle-first create supersedes the FD text** "a missing lifecycle.json is
   read as planned and created by the next lifecycle write". `CreateFD` and
   `CreateSDD` (through 002A create) write `lifecycle.json` first, with the
   creating actor as the recorded author; `Repair` never creates it and never
   invents an author. A committed pair without `lifecycle.json` (external
   deletion only) is `lifecycle_missing`: transitions are refused and the repair
   text tells the user to restore the file from version control. This is a
   stricter, fail-closed refinement acknowledged by the coordinator; the FD will
   be amended in its review-state section by the coordinator. It also removes
   the old risk that a repairer or an approver becomes the "author" (review
   notes N5 and N14). There is no `absent` sentinel.
7. FD `rejected`/`abandoned` is also refused while any SDD has an undecided
   attempt. Terminal states (`closed`, `rejected`, `abandoned`, `cancelled`) have
   no outgoing transitions. Contract updates are refused for terminal FDs and
   SDDs and for finalized SDDs.
8. A history `at` earlier than the previous entry is refused (`clock_regression`).
9. `contract_export` is refused for `finalized` and `cancelled` SDDs. A
   dependency whose state is `missing` (neither on disk nor archived) blocks both
   `ready` and export with `dependency_unresolved` (review note N6; FD silent,
   fail-closed); `not-finalized` and `cancelled` dependencies are listed in the
   bundle but do not block.
10. `CreateSDD` refuses an SDD id that is not in the parent's `planned_sdds`
   (`sdd_not_planned`, an error; was a warning), so every created SDD is
   enumerated by `EnumerateSDDs` even after archive pruning and the reject/abandon
   guard cannot miss it (review note N7).
11. `Derived.Archived(identity)` with several archived item revisions of one
   identity: if any has terminal `finalized`, it returns that item (a recorded
   finalization is not undone); otherwise the item with the greatest catalog
   `sequence`, an integer SDD-005 assigns at catalog commit under the vault
   lock as one more than the highest existing sequence for that identity
   (first item: 1). SDD-005 must implement exactly this (review notes N8,
   N-R11).
12. `clock_regression` has no override. A client with a skewed clock repairs by
   retrying with a `Now` not earlier than the last history `at`; the error text
   says so (review note N9).

## Interfaces

### Derived seam (`derived.go`)

```go
// Derived answers questions about state that lives in later packages.
// Primitive types only (O-2). Any error makes the calling function fail closed.
type Derived interface {
	AttemptsPresent(fd, sdd string) (bool, error)  // a committed attempt (attempt.json) exists; incomplete directories are invisible
	UndecidedAttempt(fd, sdd string) (bool, error) // a committed attempt without decision.json
	AcceptedFor(fd, sdd, contractRevision string) (bool, error) // latest decision accepted and bound to that revision
	Finalized(fd, sdd string) (bool, error)        // a valid finalization exists in the active vault
	Archived(identity string) (itemRevision, terminal string, ok bool, err error) // "sdd:FD/SDD", "fd:FD"
}
type StoredOnly struct{}   // every query false / ok=false
type Env struct{ Validator *Validator; Checks Checks; Derived Derived } // Checks defaults to NewChecks()
```

`UndecidedAttempt` is new relative to the rejected draft (SDD-004 implements it).
`Derived` satisfies 002B's `Exempt` structurally.

### Status (`status.go`)

```go
const ( StatusPlanned = "planned"; StatusApproved = "approved"; StatusReady = "ready"
	StatusRejected = "rejected"; StatusAbandoned = "abandoned"; StatusClosed = "closed"
	StatusCancelled = "cancelled"; StatusInProgress = "in-progress"
	StatusAccepted = "accepted"; StatusFinalized = "finalized"; StatusComplete = "complete"
	FlagApprovalStale = "approval_stale" )
type SDDState struct{ ID string; Planned, OnDisk bool; Stored string; Status Status
	ArchivedTerminal, ItemRevision string }
func EffectiveSDD(lc *Lifecycle, currentRev, fd, sdd string, d Derived) (Status, error)
func EffectiveFD(lc *Lifecycle, currentRev, fd string, states []SDDState, d Derived) (Status, error)
func CollectSDDStates(ctx context.Context, s *vault.Store, env Env, fdPair *Pair) ([]SDDState, error)
```

`lc == nil` (no lifecycle file) reads as stored `planned`. `currentRev` is the
store revision of the contract JSON (`Pair.ContractRevision`). A stored
`approved`/`ready` is **bound** when `lc.ContractRevision == currentRev`.

**SDD** (first match wins): `Finalized(fd,sdd)` or an archived item with terminal
`finalized` -> `finalized`; stored `cancelled` or archived terminal `cancelled`
-> `cancelled`; `AcceptedFor(fd,sdd,currentRev)` -> `accepted`; `AttemptsPresent`
-> `in-progress`; stored `ready` and bound -> `ready`; otherwise `planned`. The
flag `approval_stale` is set when stored is `ready`, not bound, and the value is
`planned` or `in-progress` (O-3). A contract change after acceptance therefore
returns `in-progress` (the decision no longer matches).

**FD**: archived `fd:` item -> its terminal; stored `rejected`, `abandoned`,
`closed` -> same; stored `planned` -> `planned`; stored `approved` not bound ->
`planned` + `approval_stale`; stored `approved` bound -> `complete` when
(decision 4) every state is `finalized` or `cancelled`, at least one is
`finalized`, and at least one state exists; else `in-progress` when any state is
`in-progress`, `accepted` or `finalized`; else `approved`.

`CollectSDDStates` uses `EnumerateSDDs` (002A: union of `planned_sdds` and
on-disk folders). An on-disk SDD is loaded (`Load`, `LoadLifecycle`) and gets
`EffectiveSDD`; an unloadable pair is `planned` unless `Derived.Finalized` says
otherwise. A slot absent from disk is resolved with `Archived("sdd:FD/SDD")`
(terminal `finalized` -> `finalized`, `cancelled` -> `cancelled`, anything else
or not found -> `planned`, i.e. missing). An SDD archived while its FD is active
therefore counts as finalized (O-6).

### Transitions (`lifecycle.go`)

```go
type ReviewRef struct{ Path, SHA256 string }
type Reviewer struct{ Actor Actor; Ref *ReviewRef }
type TransitionRequest struct { Ref Ref; To string; Actor Actor; Reason string
	Reviewer *Reviewer; ExpectedRevision string; Now time.Time }
func Transition(ctx context.Context, tx *vault.Tx, env Env, req TransitionRequest) (*Lifecycle, string, error)
```

`ExpectedRevision` is the store revision of `lifecycle.json` and must pass
`vault.ValidateRevision` (a non-hex value, including a sentinel, is
`invalid_input`); `at` is `req.Now` only (UTC, second precision, never a clock
read in this package). Steps, all under the caller's vault lock and against the
bytes just read: (1) arguments; (2) **recovery first**: `LoadForWrite` (002A:
`recoverPending`, then `Load`) of the pair and, for an SDD, of the parent FD,
before any lifecycle read; then `LoadLifecycle`: absent ->
`lifecycle_missing` (repair: restore `lifecycle.json` from version control),
schema issues -> `lifecycle_corrupt`, revision mismatch -> `conflict`; (3) **history check** on the
file just read, every write: first entry `from: null, to: planned`, each `from`
equals the previous `to`, the last `to` equals `status`, `at` non-decreasing,
`contract_revision` of the last entry equals the top-level binding when bound,
ids and kind match `req.Ref`, `reviewer` only on an FD `planned|approved ->
approved` entry; violations are `lifecycle_corrupt` (fail closed: no
transition, approvals included); (4) with the pairs from step 2, `Staleness` (002B, with `env.Derived` as `Exempt`) and `Checks.Check`;
(5) guards below; (6) build the entry, append it (the old history must be a
prefix of the new, asserted), the bytes are `Canonical(doc) + "\n"`, validated against
`forgia.lifecycle/v1` before the write, then
`Replace(lifecycle.json, ExpectedRevision, bytes)`.
Binding: `approved`/`ready` store the current contract revision; every other
status stores none. `reason` is required (non-blank, <= 2048 bytes) for
`rejected`, `abandoned` and `cancelled`.

"FD approved bound" below means: stored `approved` bound to the current FD
revision, FD pair valid and not stale, and effective status `approved` or
`in-progress` (a `complete` FD takes no new work).

| Transition | Guard (all must hold; failures list every blocker) |
|---|---|
| SDD `planned -> ready`, or `ready -> ready` when the stored binding is stale | not finalized, cancelled or archived; SDD pair valid (no error issue, no `permission_widening`) and not stale; no dependency in state `missing` (`dependency_unresolved`); parent FD pair valid, not stale and approved bound; attempts present are allowed; binds the current SDD revision |
| SDD `ready -> planned` | stored `ready` (bound or stale); `AttemptsPresent` false |
| SDD `planned`/`ready -> cancelled` | not finalized (active or archived); `UndecidedAttempt` false (decide open attempts first); `reason` |
| FD `planned -> approved`, or `approved -> approved` when the stored binding is stale | FD pair valid and not stale; `Reviewer` present with a valid actor (optional `Ref` with SHA-256); lifecycle author known; `reviewer.actor.name` and `req.Actor.name` differ from the author; refused when already approved and bound; binds the current FD revision |
| FD `approved -> closed` | approved bound and `EffectiveFD` is `complete` |
| FD `planned`/`approved -> rejected`/`abandoned` | no SDD effective `finalized` (active **and** archived, via `EffectiveFD` states and `Archived`); no SDD with `UndecidedAttempt`; `reason` |
| any from a terminal state, or `to == status` without a stale binding | refused (`terminal_state`, `no_change`) |

**Author** = `actor.name` of `history[0]` (written by `CreateFD`/`CreateSDD`
as part of the create, decision 6; never by a repair). Absent lifecycle, empty history, or a first entry
that is not `from: null, to: planned` -> `approved` is refused with
`precondition_failed` (`author_unknown`); an actor equal to the author, compared
byte-for-byte (case-sensitive, name only; leading or trailing whitespace is
rejected by the schema), is refused (`approval_not_distinct`). Existing `ready`
SDDs are not re-checked when their FD changes (O-4): the guards of
export and `attempt_open` re-check the FD approval; `Transition` only checks the
rows above at the time of the call.

### Operations and validation (`ops.go`, `validate.go`)

```go
func CreateFD(ctx context.Context, tx *vault.Tx, env Env, ref Ref, in Input, rationale string, actor Actor, now time.Time) (*Pair, []Issue, error)
func CreateSDD(ctx context.Context, tx *vault.Tx, env Env, ref Ref, in Input, rationale string, actor Actor, now time.Time) (*Pair, []Issue, error)
func Update(ctx context.Context, tx *vault.Tx, env Env, ref Ref, in Input, rationale *string,
	expectedRevision, expectedMarkdownRevision string, actor Actor, now time.Time) (*Pair, []Issue, error)
type Report struct{ Valid, Stale bool; Status Status; ContractRevision string; Issues []Issue; Limitations []string }
func ValidateFD(ctx context.Context, s *vault.Store, env Env, fd string) (Report, error)
func ValidateSDD(ctx context.Context, s *vault.Store, env Env, fd, sdd string) (Report, error)
func BundleSHA256(b []byte) string   // vault.Revision
```

Each returns warnings alongside the pair; errors are `*PreconditionError` or
`vault` errors. `CreateFD` and `CreateSDD` call 002A `Prepare` (input id must
equal `ref`) and `Commit`; 002A's lifecycle-first create writes `lifecycle.json` (`null ->
planned`, `actor`, `now`) as its first file, and a retried create with an
identical input completes, rolls back or returns the existing pair as 002A
defines. Every mutating operation here (`CreateFD`, `CreateSDD` for the new
pair and for the parent, `Update`) first calls `LoadForWrite` under the lock,
then computes expected revisions and the plan from the post-recovery pair
(mirror of `Revalidate`). `CreateSDD` itself reads the parent: `LoadForWrite` of
the FD pair, `LoadLifecycle`,
`Staleness`, `CollectSDDStates`, `EffectiveFD`; it requires a valid pair, not
stale, effective `approved` or `in-progress` bound to the current revision (not
`planned`+`approval_stale`, not terminal): else `fd_not_approved`,
`fd_approval_stale` or `fd_stale` (O-4 also holds at create); an id missing from
`planned_sdds` is the error `sdd_not_planned` (decision 10). `Update` refuses finalized SDDs
(`sdd_finalized`, through `EffectiveSDD`), terminal FDs and SDDs, a stale
`expectedRevision` (`conflict`) and passes `expectedMarkdownRevision` to `Commit`;
an update after acceptance needs no extra code (the decision no longer binds, the
derived status becomes `in-progress`).

`Report.Limitations` always contains: "Prose outside generated blocks is not
semantically compared; reviewing it remains a human or reviewer duty."
`Validate*` runs the 002A loader and pair rules, lifecycle load and history
check (`lifecycle_corrupt`; `lifecycle_missing` is an error) and computes
effective status. For **non-exempt** items it also runs `Checks.Check`
(including the full dependency graph for an FD) and staleness (`pin_stale`, an
`error`: repair `contract_revalidate`). **Exempt items** (FD section 4 and
acceptance 6: effective `finalized` SDDs and archived items, decided through
`Derived`; also terminal items that can no longer change: FDs stored `closed`,
`rejected` or `abandoned` and SDDs stored `cancelled`, review note N-R9) skip
every contract-versus-current-parent check: staleness, widening,
deny warnings, narrowing, cycles and the dependency graph; they report only
schema, pair integrity and lifecycle integrity (the 002A rules that depend on
the item's own files). Narrowing the FD later therefore never makes a finalized
SDD invalid. `Valid` is false on any error issue.

### Bundle (`bundle.go`)

```go
func Bundle(ctx context.Context, s *vault.Store, env Env, fd, sdd string) ([]byte, error)
```

Returns `Canonical(doc) + "\n"` of the `forgia.bundle/v1` document of 002A (no
timestamp, no Forgia version, no host data), or a `*PreconditionError` listing
**every** blocker, sorted: pair or schema invalid (FD or SDD), FD or SDD stale,
`permission_widening`, FD not approved bound (`fd_not_approved`,
`fd_approval_stale`), SDD not stored `ready` bound to its current revision
(`sdd_not_ready`, `approval_stale`; derived statuses never satisfy this),
`sdd_not_exportable` (finalized or cancelled), `dependency_unresolved` (a
dependency in state `missing`). Construction: `contract` is the
parsed tree of the stored SDD file (so `extensions` survive; not a Go struct
round trip); `contract_revision`, `fd_contract_revision` and `markdown_sha256`
come from the loaded pairs; `effective_permissions` = 002B `Effective(fd, &sdd,
s.Policy())`; `guidelines` and `pins` are the stored `guidelines` and `inputs`;
`dependencies` keep the SDD's order and resolve each target: on disk and
`Finalized` -> `finalized`/`active`; on disk stored `cancelled` -> `cancelled`/
`active`; on disk otherwise -> `not-finalized`/`active`; not on disk and
`Archived("sdd:FD/T")` -> terminal (`finalized`, `cancelled`, else
`not-finalized`), `archive`, `item_revision`; else `missing`/`none`. A consumer
tests `state == requires`. The result is validated against the bundle schema
before it is returned (failure is `io_error`, a bug). `bundle_sha256` is
`BundleSHA256(bytes)`, the store revision of the future `bundle.json`.

### Parameters each function needs

| Function | Store/policy | Validator | Checks | Derived |
|---|---|---|---|---|
| `EffectiveSDD`/`EffectiveFD` | none | none | none | yes |
| `CollectSDDStates` | `Store` | yes | none | yes |
| `Transition` | `Tx` (policy via `Store.Policy()` inside `Checks`) | yes | yes | yes |
| `CreateFD`/`CreateSDD`/`Update` | `Tx` | yes | yes | yes (`CreateFD`: not used beyond `StoredOnly`) |
| `ValidateFD`/`ValidateSDD`/`Bundle` | `Store`, `Store.Policy()` | yes | yes | yes |

## Constraints

- Go 1.25 language level; Go 1.25.14 and 1.27.4. Imports: stdlib,
  `internal/vault`, `internal/guardrails`, 002A and 002B symbols. No `init()`,
  no package-level clock, no new dependency; `vault` never imports `contract`.
- All writes through `*vault.Tx`; `lifecycle.json` only through `Replace` with
  the expected revision; history is append-only.
- Status functions are pure; any `Derived` error propagates (fail closed).
- Deterministic bytes: the bundle depends only on stored files, the deny list of
  the policy, and `Derived` answers.

## Best Practices

- Table-driven transition tests generated from one table that also drives the
  guard documentation check (every row of the table above has a positive and at
  least one negative case).
- Golden files only with `-update`; fakes for `Derived` records the calls made.

## Test Requirements

| Level | Required behavior |
|---|---|
| Unit | Effective status: every precedence branch for SDD and FD, `approval_stale` placement (O-3 `in-progress` + flag), update after acceptance returns `in-progress`, cancelled with decided attempts, FD complete rules (empty, all cancelled, archived mix), archived SDD with an active FD counts as finalized, archived cancelled does not; a failing `Derived` returns an error. At least 30 table cases. |
| Unit | Transitions: every row of the table positive; each guard negative (at least 40 cases): stale pair, widening, FD not approved or stale approval, attempts present, undecided attempt, finalized and archived-finalized blocking reject/abandon, terminal states, `no_change`, re-ready after a contract change with attempts present, reason required for the three statuses, bound revision recorded, `at` taken only from `Now` (a test with a zero `Now` fails and none reads the clock), `clock_regression`. |
| Unit | Approval distinctness: absent lifecycle; empty history; first entry not `null -> planned`; actor equal to author; reviewer equal to author; case differs (allowed); whitespace variant (schema-rejected); history not append-only or inconsistent (`lifecycle_corrupt`) is refused for every transition on the file just read; hand-edited history between read and write is impossible under the lock (test with a bypassing write returns `conflict`). |
| Unit | Revision handling: `ExpectedRevision` `"absent"` or empty is `invalid_input`; a stale value is `conflict`; no sentinel path exists. |
| Unit | Operations: `CreateSDD` refused for a parent that is `planned`, approval-stale, stale, closed, rejected, complete; allowed for `approved` and `in-progress`; the parent read by `CreateSDD` itself (no caller-supplied status); O-4 existing `ready` SDD after an FD edit keeps stored `ready`, `Transition` does not recheck it, `Bundle` refuses with `fd_approval_stale`; `Update` refused for finalized, cancelled and terminal FD; hand-edited Markdown acknowledgment passes through. |
| Unit | Concurrency: two stores racing `Update` on one pair, two racing `Transition` on one lifecycle, and `Update` racing `Transition`: exactly one winner per contested file, the loser gets `conflict`, and no committed lifecycle is bound to a revision other than the one current at its write. |
| Unit | `ValidateFD`/`ValidateSDD`: reports every rule family, `Limitations` always present, stale -> `Valid` false, dependency cycle across SDDs. **Exempt items**: finalize an SDD, then narrow the FD write patterns (and change a guideline, add a forbidden pattern, introduce a cycle among other SDDs): the finalized SDD validates `Valid` true with no `pin_stale`, `permission_widening`, deny warning or cycle issue; an archived item likewise; the same changes make a non-finalized SDD invalid; a finalized SDD with a schema error, an unbound Markdown or a corrupt lifecycle is still invalid (pair and lifecycle integrity are checked); a committed pair with `lifecycle.json` deleted reports `lifecycle_missing`. |
| Unit | Recovery order: interrupted `Update`, `CreateSDD` (new pair and parent) and `Transition`, at each fault point of 002A's create/update tables, followed by the operation with the revision the user saw before the crash: `conflict` when recovery rolled forward (no overwrite of the rolled-forward JSON), success when it rolled back; expected revisions in every case come from the post-recovery pair (asserted by hook order: recovery precedes the first `Load` used for revision computation). |
| Unit | Lifecycle-first create and retry: `CreateFD`/`CreateSDD` write `lifecycle.json` first with the creating actor as author; crash at each create hit then retry with identical input ends in the outcome of 002A's crash-outcome table (equal to a never-interrupted run except `history[0].at` when rewritten); retry after a roll-forward by a different actor keeps the first author; a retry with different input is `conflict`; a committed identical pair is returned idempotently; a committed pair with `lifecycle.json` removed: `Transition` refuses with `lifecycle_missing`, `Repair` does not create it. |
| Unit | Dependencies: `ready` and `Bundle` refused with `dependency_unresolved` for a `missing` dependency (also when planned but not created); a `not-finalized` or `cancelled` dependency does not block; `CreateSDD` with an id outside `planned_sdds` is refused (`sdd_not_planned`); `Archived` with several item revisions follows decision 11 (fake `Derived`); `clock_regression` text names the retry with a later `Now`. |
| Golden | Bundle: a fixture vault in `testdata/bundle/` produces `bundle.golden.json` and `bundle.golden.sha256` byte-identically; the same files pass on Go 1.25.14 and Go 1.27.4 (both toolchains run `go test ./internal/contract/ -run Bundle`); two computations are identical; reordering FD forbidden patterns leaves the bytes unchanged; a deny-policy change alters only `deny_write`; dependency fixtures cover `finalized`, archived `finalized`, archived `cancelled` and `not-finalized` (a `missing` dependency yields no bundle: covered by the preconditions row); `lifecycle.json` written by any transition is `Canonical + "\n"` and schema-valid (asserted on bytes). |
| Unit | Bundle preconditions: a fixture violating at least six conditions at once returns all of them in sorted order; each condition alone is reported; derived `in-progress` or `accepted` never satisfies the ready guard. |
| Regression | `go test ./...`, `go vet ./...` on Go 1.25.14; `./internal/contract/...` and the root package on 1.27.4; statement coverage of the owned files >= 85%; `go mod tidy` leaves no diff. |

## Acceptance Criteria

- [ ] AC-1: `Derived` (with `UndecidedAttempt` and terminal-aware `Archived`),
  `StoredOnly`, the effective status functions and `CollectSDDStates` exist with
  the stated semantics and doc comments.
- [ ] AC-2: every row of the transition table and every guard is implemented and
  tested; approval distinctness fails closed; history is append-only and checked
  on every write; no sentinel revision exists.
- [ ] AC-3: `CreateFD`, `CreateSDD`, `Update`, `ValidateFD`, `ValidateSDD` match
  the stated semantics; `CreateSDD` reads and checks the parent itself; every
  mutating operation recovers before loading; exempt items skip parent checks
  and keep pair and lifecycle integrity; lifecycle-first create semantics hold.
- [ ] AC-4: `Bundle` bytes equal the committed goldens on both toolchains and list
  every precondition failure.
- [ ] AC-5: owned-file coverage >= 85%; no file outside the owned list changed;
  decisions 1 and 11 (terminal state and item choice in `Derived.Archived`)
  recorded in the Work Log as requirements for SDD-005; decision 6 recorded as
  superseding the FD text.

## Context

- [ ] `.forgia/fd/FD-012-contracts-results-archive.md` (sections 6, 7 bundle, review-state decisions O-1 to O-9)
- [ ] `.forgia/sdd/FD-012/SDD-002A-contract-foundation.md` and `SDD-002B-permissions-and-pins.md`
- [ ] `internal/vault/store.go` (`Replace`, `Policy`), `store_errors.go`
- [ ] `internal/guardrails/guardrails.go`

## Escalation and out of scope

- If a guard in the FD table conflicts with an FD rule discovered while
  implementing, stop and report (route: designer); do not weaken a guard.
- A needed change in an SDD-002A or 002B file: stop and report (route: designer).
- Out of scope: attempt, report, review, decision and finalization records and
  the records `Derived` (SDD-004); catalog `Derived` (SDD-005); MCP tools, CLI,
  listing and planning-gate changes (SDD-003); docs (SDD-007). At most two
  correction cycles after independent review before escalation.

## Constitution Check

- [x] Approved FD revision and review provenance recorded (FD-012 r4, Gate 1).
- [ ] Tests specified for every behavior (Test Requirements).
- [ ] Fail-closed on missing lifecycle or history, undecided attempts, stale or unbound approvals.
- [ ] No hardcoded secrets; no new dependency.

---

## Work Log

> Commit identifiers in this Work Log refer to the local development and audit
> history of FD-012. The public repository carries FD-012 as one release commit,
> so these identifiers are not published and have no public link.

### Agent

- Executor:
- Started:
- Completed:

### Decisions

- Coordinator, before handoff (review sdd002abc-r2): `Bundle` on an exempt
  (finalized, archived or terminal) SDD is refused with `precondition_failed`
  rule `not_dispatchable` instead of listing stale/widening blockers (N-R8);
  `Update`, `CreateSDD` and `Revalidate` refuse `lifecycle_missing` like
  `Transition` (N-R12); recovery-order tests assert by outcome, not hook order
  (N-R12); retry after roll-forward keeps the first author and actor (N-R4);
  remaining r2 notes N-R1..N-R14 are to be handled in implementation and listed
  in this Work Log with their resolution.

Implementation decisions and deviations (executor):

1. `Reviewer` and `ReviewerRef` already exist in `types.go` (002A, read-only); the
   SDD's `ReviewRef`/`Reviewer` were not declared again. `TransitionRequest.Reviewer`
   is the 002A `*Reviewer` (`Ref *ReviewerRef`). `Status` and the stored status
   constants are 002A's; `status.go` adds the derived ones and `FlagApprovalStale`.
2. `Transition` returns `(*Lifecycle, string, error)`: the new lifecycle and the
   store revision of the new `lifecycle.json`. Unlisted pairs (planned->closed,
   approved->planned, ...) are refused with the extra rule `transition_invalid`;
   other extra rules: `reviewer_required`, `reviewer_invalid`, `reason_too_long`,
   `attempts_present`, `attempt_undecided`, `sdd_finalized`, `sdd_archived`,
   `fd_not_complete`, `fd_approval_stale`, `fd_not_approved`, `fd_stale`,
   `clock_regression`. `pin_stale` (SDD or FD contract, repair `contract_revalidate`)
   is an error issue produced by this package, not by 002B. Blockers are returned
   sorted by rule, path, pointer.
3. Step order of `Transition` follows the SDD (recovery, lifecycle absent/schema,
   revision `conflict`, history check, guards). A first-entry violation with
   `to == approved` also reports `author_unknown` next to `lifecycle_corrupt`.
4. `Update` takes both expected revisions as required, valid SHA-256 values
   (`invalid_input` otherwise, no sentinel); a Markdown revision other than the
   current one is `conflict`. A terminal or archived item is `terminal_state`, a
   finalized SDD `sdd_finalized`. `Update` and `CreateSDD` check the lifecycle
   (`lifecycle_missing`, `lifecycle_corrupt`) before preparing (N-R12).
5. `CreateSDD` recovers the new pair, then the parent (`LoadForWrite`), runs the
   parent checks (`parentApproval`), then `sdd_not_planned`, listing all blockers
   together. An identical retry of a committed create is therefore also subject to
   the parent checks (it is refused when the parent approval has gone stale since).
6. `Bundle` on an exempt SDD (finalized, archived, or stored cancelled) returns the
   single blocker `not_dispatchable` (coordinator decision N-R8); `sdd_not_exportable`
   of the SDD text is subsumed by it. FD problems found by `Bundle` use the rules
   `fd_stale` (stale pin of the parent), `fd_approval_stale`, `fd_not_approved`,
   `parent_unavailable`; the SDD's own stale pins are `pin_stale`.
7. Validation of an exempt item (finalized, archived, FD closed/rejected/abandoned,
   SDD cancelled) also drops the loader's `guideline_path` finding that comes from the
   current read policy (the structural test of `errorsOnly`): it concerns a current
   file, like a stale guideline pin, not the item's own integrity.
8. `ValidateFD` adds the whole-feature dependency graph (cycles are errors, unknown
   targets and unreadable siblings warnings) using 002B's `dependencyAnalysis` and
   `siblingEdges`; `ValidateSDD` relies on `Checks.Check` (cycles through the SDD).
9. N-R10: an FD `Update` that would remove a `planned_sdds` id whose SDD exists on disk
   or is archived is refused with `planned_sdd_removed` (002C `Update`, no 002A change).
10. N-R7 (coordinator decision, applied): `Revalidate` loads the parent with
    `LoadForWrite` like every other mutating operation. A parent whose recovery is
    blocked is reported as `parent_unavailable` followed by the recovery blockers
    (the previous contract of the 002B test). This is the one `pins.go` edit of
    Part 2. N-R9 and the `errorsOnly` rework were done in the separate correction
    commit of 002B.
11. Remaining r2 notes: N-R1, N-R2, N-R3, N-R5, N-R6, N-R13, N-R14 concern 002A/002B
    and need no 002C code; N-R4 (first author kept after a roll-forward) is tested in
    `TestCreateCrashRetry`; N-R8, N-R9, N-R10, N-R12 as above; N-R11 below.
12. Requirements recorded for SDD-005 (decisions 1 and 11): the catalog item must record
    the terminal state of the archived SDD or FD (`finalized`, `cancelled`; FD `closed`,
    `rejected`, `abandoned`); `Derived.Archived` returns it. With several item revisions
    of one identity it returns the item with terminal `finalized` if any, otherwise the
    item with the greatest catalog `sequence`, an integer assigned at catalog commit
    under the vault lock as one more than the highest existing sequence for that
    identity (first item: 1). N-R11: the FD defines no such field; SDD-005 must store it.
13. Decision 6 (lifecycle-first create) supersedes the FD sentence "a missing
    lifecycle.json is read as planned and created by the next lifecycle write": no code
    path in this package creates a lifecycle except the create of a pair, and
    `lifecycle_missing` refuses `Transition`, `Update`, `Revalidate`, `Bundle` readiness
    and is an error of validation.

### Output

- Files: `derived.go`, `status.go`, `lifecycle.go`, `ops.go`, `validate.go`,
  `bundle.go`; tests `lc_helpers_test.go`, `status_test.go`, `lifecycle_test.go`,
  `ops_test.go`, `validate_test.go`, `bundle_test.go`, `failclosed_test.go`; goldens
  `testdata/bundle/bundle.golden.json` and `bundle.golden.sha256`; one edit in 002B's
  `pins.go` (N-R7, `Revalidate` parent recovery) and its test expectations unchanged.
- Test Requirements map: effective status `TestEffectiveSDD` (18 cases + 4 failing
  `Derived` methods), `TestEffectiveFD` (20 cases), `TestCollectSDDStates`,
  `TestStoredOnly`, `TestArchivedWithSeveralItemRevisions`; transitions
  `TestTransitionTable` (70 cases, every table row positive and negative, asserted),
  `TestTransitionEntryAndBytes`, `TestClockRegressionText`, approval distinctness and
  history integrity cases inside the table plus `TestApprovalWhitespaceActorIsRefusedByTheSchema`,
  `TestAuthorUnknownEmptyHistory`, `TestBypassedWriteGivesConflict`; revision handling
  (`absent`, empty, stale) in the table; operations `TestCreateSDDChecksTheParentItself`,
  `TestCreateFDAndIdempotence`, `TestUpdateRules`, `TestO4ExistingReadySDDAfterAnFDEdit`;
  concurrency `TestConcurrentOperations`; validation `TestValidateReport`,
  `TestValidateRuleFamilies`, `TestValidateExemptItems`; recovery order by outcome
  `TestRecoveryOrderUpdate`, `TestRecoveryOrderTransition`, `...TransitionRecoversThePair`,
  `...CreateSDDRecoversTheParent`, `TestRevalidateRecoversThePendingParent`; lifecycle-first
  create and retry `TestCreateCrashRetry` (every create hit, FD and SDD);
  dependencies in `TestTransitionTable`, `TestBundlePreconditions`, `TestArchivedWithSeveralItemRevisions`;
  bundle golden `TestBundleGolden`, `TestBundleInvariants` (reorder, deny-policy change, deep
  and large extensions), `TestBundlePreconditions` (each condition alone, six at once, sorted),
  `TestBundleEmptyListsAndPolicyErrors`; fail closed `TestDerivedFailuresFailClosed`,
  `TestParentUnavailable`.
- Verification (Go 1.25.14 unless stated): `gofmt -l internal/contract` empty; `go vet ./...`
  clean; `go test -count=1 ./...` all ok; `go test -count=1 . ./internal/contract/... ./internal/vault/`
  on 1.27.4 ok; `go test -race -count=1 ./internal/contract/` ok; `go mod tidy` leaves no diff;
  `go test ./internal/contract/ -run Bundle` passes unchanged goldens on 1.25.14 and 1.27.4
  (`bundle.golden.json` SHA-256 `77648774a4b6b6b45a941fecbaf0ebce54ca9dc00d7c985a83af584c4a629011`).
- Statement coverage (profile weighted): derived.go 93.8, status.go 97.0, lifecycle.go 89.0,
  ops.go 85.8, validate.go 88.5, bundle.go 85.7; pins.go 91.0; package 92.6.
- Not covered: I/O and policy error branches of the loaders inside these files, the
  defensive "bundle inputs are not loaded" guard, `Env` misuse branches beyond the
  nil-Validator case. Test runtime of the package is about 50 s (race: about 140 s).

### Follow-up corrections — 2026-12-06

Closes the two 002C follow-ups of the coordinator acceptance (notes 1 and 2 of the review).

- Zero `now` (note 1): `CreateFD` (through `create`), `CreateSDD` and `Update` in `ops.go` refuse
  a zero `Now` with `invalid_input` ("now is required: the history time is taken from the request
  only"), the code and text `Transition` already used, right after the reference check and before
  any read or write. Test: `TestOpsRejectZeroNow` (subtests `CreateFD`, `CreateSDD`, `Update`;
  the refused FD create leaves no pair); it failed before the change.
- Over-limit bundle (note 2): a bundle over `MaxBundleBytes` or `MaxBundleDepth` is now the
  `*PreconditionError` with the single rule `bundle_too_large` (a new rule name; the FD and the
  SDD named none) instead of `io_error`. `bundleCanonicalError` maps a canonicalization `depth`
  failure and `bundleLimitError` maps the `document_too_large`, embedded-nesting and depth issues
  of the final schema check; every other failure of those two steps stays `io_error`. MCP and CLI
  use the generic `precondition_failed` mapping of `*PreconditionError` (CLI exit 1 in the SDD-003
  table), so no surface change was needed. Test: `TestBundleOverLimitIsPrecondition`. A valid SDD
  cannot reach the limit through `Bundle` itself (the contract is capped at 256 KiB and depth 32),
  so the test drives the two mapping functions with real limit failures from `CanonicalLimit` and
  `Validate`; the end-to-end path is not exercised.
- Gates (Go 1.25.14 unless stated, all exit 0): `gofmt -l` on the changed files (empty);
  `go vet ./...`; `go test -count=1 ./...`; Go 1.27.4 `go test -count=1` on the changed packages
  and `./tests/...`; `go test -race -count=1` on the changed packages;
  `bash scripts/check-removed-commands.sh`. `tests/fd012_compat_test.go` is unchanged and green.

### Retrospective

### Coordinator acceptance — 2026-12-06

Accepted by the coordinator (Claude Opus 5.5, AI) for 17f0ffb after an
independent code review by a separate Claude Sonnet agent (ACCEPT WITH NOTES,
no required changes; the reviewer reran vet, the full suite on Go 1.25.14, the
contract package on Go 1.27.4 and with `-race` (139.5 s), re-encoded the bundle
golden independently with identical bytes, and probed pending-parent,
pending-pair and malformed-lifecycle states). Follow-ups tracked for a later
correction in this package: reject a zero `now` in CreateFD/CreateSDD/Update
like Transition (note 1); name the over-limit bundle failure as a precondition
instead of `io_error` (note 2); SDD-003 must always pass
`expectedMarkdownRevision` and re-read after a refused identical CreateSDD
retry. Not Gate 2 or release approval; no human signature is attributed.


### Coordinator acceptance of the follow-up corrections — 2026-12-06

Follow-up commit 05748a0 accepted by the coordinator (Claude Opus 5.5, AI)
after an independent code review by a separate Claude Sonnet agent (ACCEPT WITH
NOTES, no required changes; gates exit 0 on Go 1.25.14 and 1.27.4 and with `-race`;
revert probes confirmed the new tests for zero `now`, `pair_recovered` and the
legacy-only board duplicate fail without the fix). Coordinator check: build, vet and
the removed-commands gate exit 0; one run of `go test ./...` failed only in the
pre-existing FD-010 planning timeout test under high local load and passed on rerun.
Note for later: `bundleLimitError` matches validator message text; a rule constant
would be sturdier. Not Gate 2 or release approval.
