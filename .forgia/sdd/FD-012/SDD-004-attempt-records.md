---
id: "SDD-004"
fd: "FD-012"
title: "Attempt records: schemas, rules, WORKLOG view, CLI, MCP tools and derived state"
status: done
revision: 2
fd_revision: 4
agent: ""
assigned_to: ""
created: "2026-12-05"
started: ""
completed: "2026-12-06"
tags: [go, records, attempts, json-schema, mcp, cli, idempotency, crash-recovery]
---

# SDD-004: Attempt records

> Parent FD: [[FD-012]], revision 4, Gate 1 PASS WITH NOTES by an independent
> Claude Sonnet reviewer (AI). Reviewed FD content SHA-256:
> `037a804644127cb23c0e5cc78431dd9de42b6b6b3f3c21a56e6a5906dc64779d`.
> Depends on SDD-001 (accepted), SDD-002A/B/C and SDD-003 being accepted and
> integrated (it uses the exported names of their revision 2 drafts: `Bundle`,
> `LoadForWrite`, `Canonical`, `PreconditionError`, `Derived`, `Env`; a small rename
> is absorbed in this SDD's own files, never by editing theirs). SDD-005 and SDD-007
> consume this SDD. Review notes assigned here: r4 O-1 (FD `closed` becomes
> reachable once records are wired), O-4 (parent FD bound at `attempt_open`), O-5
> (gate rule untouched), r3 N-D and N-E, r2 N-1, N-2, N-8, N-9.

## Scope

Implement FD-012 section 7: (1) `internal/records`: the five record schemas, the
idempotent write rules for `attempt_open`, `attempt_report`, `attempt_review`,
`attempt_decide` and `sdd_finalize`, the attempt directory write order with crash
recovery (`attempt repair`), verification, the generated `WORKLOG.md`, and the
records implementation of `contract.Derived`; (2) `guardrails.ScanText`; (3) MCP
tools in `vault_provider_records.go` (ordinary mode only) and the `--role` flag of
`forgia mcp serve`; (4) `forgia attempt open|report|review|decide|show|list|render|repair`
and `forgia sdd finalize`, all with `--json`; (5) wiring of the records `Derived`
into `mcp` and `cmd` (the two functions SDD-003 hands off). No archive, catalog,
packing or documentation code. Forgia stores and gates records; it never
executes, dispatches or verifies identities (`attestation` is always
`recorded-claim`).

Owned files (disjoint from SDD-001, 002A/B/C, 003 except the five edits named):

- `schemas/v1/{attempt,executor-report,review,decision,finalization}.schema.json`
  (new; the `embedded.go` of 002A embeds the directory, no edit there).
- `internal/records/{doc,errors,ids,types,paths,scan,schema,envelope,open,repair,
  report,review,decide,finalize,read,verify,derived,render,view,inventory}.go`, their
  `_test.go` files, `internal/records/testdata/**` (new package).
- `internal/guardrails/scan_text.go`, `scan_text_test.go` (new; `guardrails.go` is
  not edited).
- `internal/mcp/vault_provider_records.go` (fills `recordsTools()` and
  `dispatchRecords`), `vault_role.go` (new), `vault_derived.go` (edit `derived()`
  only), tests `vault_provider_records_test.go`, `vault_role_test.go`.
- `cmd/forgia/cmd/attempt.go`, `sdd_finalize.go` (new), `derived.go` (edit
  `derived()` only), `mcp.go` (edit: the `--role` flag, its validation, and the
  restricted registry), tests `attempt_test.go`, `mcp_role_test.go`,
  `testdata/attempt/**`.
- `tests/fd012_records_test.go`, `tests/testdata/fd012-records/**` (new).
- This SDD's Work Log only.

**Ownership grant: schema-count assertions (coordinator decision, FD-012 review
state).** Adding schema files to `schemas/v1` must not break count assertions, and
this SDD lands before SDD-005A, so it owns the conversion for every later SDD. It is
granted two narrow edits of 002A-owned tests, nothing else in those files:
`internal/contract/schema_test.go`, function `TestMetaSchemas` (the assertion
`len(set.docs) != 5` becomes "each of the named contract schemas is present", an
explicit expected-name set; no count) and the root `embedded_test.go`, function
`TestSchemasFSMatchesDisk` (the assertion `len(embeddedNames) != 5` becomes "each named
file is present in the embedded FS and equals the disk bytes", no count; the
disk-versus-embedded equality over every file stays). After this SDD no test in the
repository asserts the number of files in `schemas/v1`. Each later SDD (005A and any
other) asserts only the presence of **its own** schema names in its own tests and
never edits these two tests for a count. The diff of the two files is limited to
those assertions (checked in the Work Log with the diff stat).

**Internal checkpoints** (ownership unchanged; each ends with a Work Log line
"<X> green" and the coordinator may request a review per checkpoint):

- **A (schemas, envelope, scan):** the five schemas, `types`, `ids`, `paths`,
  `scan`, `schema`, `envelope`, `ScanText`. Acceptance: Test rows tagged A pass,
  coverage of A files >= 85%.
- **B (rules and state):** `open`, `repair`, `report`, `review`, `decide`,
  `finalize`, `read`, `verify`, `derived`, `render`, `view`, `inventory`.
  Acceptance: rows tagged B pass including crash and race rows.
- **C (surfaces):** MCP tools, role flag, CLI, wiring, e2e. Acceptance: rows tagged C.

### Decisions for review (FD ambiguous or silent; fail-closed choice)

1. **Envelope.** Every record file is `{schema, fd, sdd, payload, recorded_at,
   attestation}` plus server-written fields: `attempt.json` adds `sequence` and
   `consumed`; `decision.json` adds `bindings`. `fd` and `sdd` are repeated from the
   path and must equal it on read. Server fields are not part of the idempotency
   comparison (they are functions of server state); only `payload` is.
2. **Explicit arrays.** Every array field of a payload is required (an empty array
   states "none"); no server-side defaulting, so the canonical comparison of a retry
   is always over exactly what the client sent.
3. **`supersedes` is required** when any committed attempt exists (it must name the
   attempt with the highest `sequence`, which is decided because no undecided one
   may exist); absent for the first attempt. The FD says "if given".
4. **Decision bindings are server-computed** (`bindings`: `contract_revision`,
   `report_sha256?`, `review_sha256[]`, `code_revision?`); the client supplies
   `reviewed_rounds`, the number of reviews it saw, which must equal the stored count
   (closes the race "review arrives while the coordinator decides"). It is required
   on every decision (0 when no review exists).
5. **Accepting is refused** (`attempt_outdated`) when the attempt's consumed
   contract revision is not the current one, and when the decision actor's name
   equals the executor's name. Rejecting is allowed at any time. The FD only
   requires independence between reviewer and executor.
6. **`sdd_finalize` also requires** the SDD pair valid and not stale, the SDD not
   stored `cancelled`, the parent FD stored status not `rejected`, `abandoned` or
   `closed`, and the accepted attempt to be the one with the highest `sequence`.
   It does not require the FD approval to be bound (the work is done; an FD change
   that narrows permissions already makes the SDD stale).
7. **Reviews are limited to rounds 1..99** (`review-NN.json`); the schema bounds
   `round` to 1..99, so round 100 or more is `invalid_input`. There is no
   `round_limit` rule ID (it was unreachable).
8. **Artifact and change paths** passing the path rule but denied for read by the
   deny policy are rejected (`policy_denied`), because records never contain files
   denied for read; the executor names such a change in `deviations` text instead.
9. **Schema failures** of a payload are `invalid_input` (first three JSON Pointers
   in the message), not `precondition_failed`; guard failures are
   `precondition_failed` with the rule IDs of the operations table; a differing
   payload for an existing record, a stale `contract_revision` and a stale
   `bundle_sha256` are `conflict`. **Mixed classes:** when guard blockers of both
   classes occur in one call (for example `contract_revision_stale` plus
   `attempt_undecided`), the error is `precondition_failed` listing every blocker
   sorted; the conflict-class ones keep their rule IDs and appear as details. The
   code `conflict` is returned only when a conflict-class rule is the sole
   blocker, or for the differing-payload check of section 3 step 2, which answers
   before any guard runs.
10. **`independence`** (review) is `{statement}` with a non-blank statement of at
    most 2048 bytes; the FD gives no shape. Executor tests are not cross-checked
    against `verification.commands` ids (reviewers judge evidence); acceptance
    criteria are: for outcome `delivered` the report lists every consumed
    acceptance id exactly once, for other outcomes any subset without duplicates.
    Review `criteria[].id` must be unique and a subset of the acceptance ids of
    the consumed contract (`unknown_criterion`, `duplicate_id`); a review need not
    cover all of them.
11. **`WORKLOG.md` write failure** after a committed record is not an error of the
    operation: the result carries `view_stale: true` (and a warning); records stay
    authoritative. A hand-edited `WORKLOG.md` is overwritten by the next render.
12. **The `--role` filter hides every non-vault provider tool and composite
    skill**; `executor` and `reviewer` see only the read tools plus their one record
    tool, `coordinator` sees the unrestricted catalog. `--role` with `--authoring` is
    a usage error.
13. **Schemas are validated by a validator owned here** (`records.Schemas`, same
    library and issue mapping as 002A, offline loader over `SchemasFS()`), because
    `contract.Validator` compiles only the four contract schemas. If the executor
    finds that `contract.Validator.Validate` accepts any registered `forgia.*/v1`
    name, using it is allowed and recorded in the Work Log; behavior must not differ.
    A parity test runs shared cases (the `actor` definition, issue mapping of JSON
    Pointers and keywords) through both validators and requires equal issues.
    `NewSchemas` and `contract.NewEnv` are constructed once per process in
    `derived()` (one shared `Kit`); no code path compiles validators twice.

### Coordinator-acknowledged refinements of the FD

These are stricter than FD section 7 and are accepted by the coordinator, who
records them in the FD review state (not edited here): (a) decision 3,
`supersedes` required once a committed attempt exists (FD: "if given"); (b)
decision 5, accepting needs the decider name to differ from the executor's name
(an addition to the FD, which requires only reviewer independence); (c) the
consequence of decision 6: `sdd_finalize` does not require a bound FD approval, and
a stale pin after acceptance (the SDD or contract changed) makes `sdd_finalize`
fail with `contract_changed`; the only way forward is `contract_revalidate` (a new
revision), `ready` again and a new attempt. Nothing else in these decisions
weakens the FD.

## Interfaces

### 1. Record files and schemas

Layout under `.forgia/fd/<FD>/sdd/<SDD>/` (the layout tree of FD section "Layout" is
updated by SDD-007 to show the FD copies; this SDD writes them):

```
attempts/<id>/contract/<SDD>.json, <SDD>.md, <FD>.json, <FD>.md   byte copies
attempts/<id>/bundle.json  attempt.json  executor-report.json
attempts/<id>/review-01.json ... review-99.json  decision.json
finalization.json    WORKLOG.md (generated view)
```

All JSON is `Canonical(doc) + "\n"`, schema `forgia.<kind>/v1`, at most 1 MiB
(`document_too_large`), created once with `Tx.Create`, never replaced. `<id>` matches
`[a-z0-9][a-z0-9._-]{0,63}`. The schemas follow 002A conventions (draft 2020-12,
`$id` under the 002A prefix equal to the file name, `additionalProperties: false`
except an optional `extensions` object, integers with `minimum`/`maximum`, no
`format`, 002A's meta-test over `schemas/v1` applies to these files). Shared defs
(`sha256` `^[0-9a-f]{64}$`; `id`; `time` `^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}Z$`;
`text` 1..8192 runes plus the 8 KiB byte rule in Go; `path`; arrays
`maxItems: 500`) are repeated in each file; a test asserts the copies are
byte-identical. `actor` is **not** redeclared: each file uses
`{"$ref": "common.schema.json#/$defs/Actor"}` (the 002A definition, embedded under
`schemas/v1`, resolved offline by the loader; it carries 002A's no-control-character
and no-leading/trailing-whitespace rules). A parity test (decision 13) runs the same
actor cases through `records.Schemas` and `contract.Validator`.

| File | `payload` (all required unless marked `?`) | Server fields |
|---|---|---|
| `attempt.json` | `attempt`, `contract_revision` (sha256), `actor`, `bundle_sha256?`, `supersedes?` | `sequence` (int >= 1), `consumed{contract_revision, fd_contract_revision, bundle_sha256, files[{path,sha256}] sorted}` |
| `executor-report.json` | `attempt`, `contract_revision`, `actor`, `outcome` (`delivered\|failed\|blocked`), `code_revision{vcs: git\|none, commit (hex 7..64, or "" when vcs none), dirty bool}`, `changes[{path, change: added\|modified\|deleted, sha256?}]`, `environment{os, arch, toolchains[{name,version}]}`, `tests[{id, command, result: pass\|fail\|not-run, evidence}]`, `criteria[{id, claim: met\|not-met\|not-verified, evidence}]`, `decisions[{what,why}]`, `missing_evidence[text]`, `deviations[text]`, `problems[text]`, `escalations[{when, route: executor\|designer\|human, status: raised\|resolved}]`, `artifacts[{uri xor path, sha256, description}]` | none |
| `review-NN.json` | `attempt`, `round` (1..99), `actor`, `reviewed{contract_revision, code_revision (same shape), report_sha256}`, `verdict` (`accept\|changes-required\|reject`), `criteria[{id, verdict: met\|not-met\|not-verified, evidence}]`, `tests_rerun[{id, command, result, evidence}]`, `findings[{severity: blocker\|major\|minor\|note, text, path?}]`, `independence{statement}` | none |
| `decision.json` | `attempt`, `decision` (`accepted\|rejected`), `actor`, `human_approval` (bool, a claim), `reason` (text, may be empty only when accepted), `reviewed_rounds` (int 0..99) | `bindings{contract_revision, report_sha256?, review_sha256[], code_revision?}` |
| `finalization.json` | `attempt`, `decision_sha256`, `contract_revision`, `actor`, `retrospective{worked, didnt_work, suggestions}` (strings, <= 8 KiB each, at least one non-blank after trimming) | none |

`recorded_at` is the caller's UTC clock truncated to seconds (the surfaces pass
`p.now()` / `cmd_io.now`; the package never reads a clock); `attestation` is the
constant `recorded-claim`. Payload objects are parsed with `contract.ParseStrict`
(duplicate keys and non-integers rejected) and stored via `contract.Canonical`.
Go rules that schemas cannot express carry stable rule IDs (`string_too_long`,
`path_invalid`, `uri_scheme`, `duplicate_id`, `criteria_incomplete`, `reason_required`,
`retrospective_empty`).

**Text and path rules (FD section 7).** (a) `ScanText` on the **free-text** string values of the
payload (JSON Pointer as the field name): every `text`-typed field (`evidence`,
`description`, `reason`, `what`, `why`, `statement`, `findings[].text`,
`missing_evidence`, `deviations`, `problems`, `retrospective.*`, `escalations[].when`),
`tests[].command`, `environment` names and versions, and the actor `model`,
`harness`, `session`. Structural strings (attempt ids, `sdd`/`fd`, paths, URIs,
digests, enum values, times, `commit`, actor `name`) are never scanned: they are
validated by their own rules. A hit is `policy_denied` naming the field
and never echoing the text: "reference the evidence as an artifact". (b) Paths
(`changes[].path`, `findings[].path`, `artifacts[].path`) pass `records.CleanRel`,
the same rule as the store's `cleanRel` (non-empty, no NUL or backslash,
`fs.ValidPath`, not `.`) plus at most 1024 bytes, and are then checked with
`Store.Policy().CheckReadPaths` (decision 8). (c) `artifacts[].uri` parses with
`net/url`, scheme exactly `https`, non-empty host, no userinfo, at most 2048 bytes;
any other scheme is `uri_scheme`. Exactly one of `uri` and `path` is present; for
`path` the file is hashed with `Store.HashFile(…, 32 MiB)` and must equal `sha256`
(`invalid_input`, `artifact_digest_mismatch`); a `uri` digest is a claim. These
checks run only after the identical-payload check of section 3.

```go
// internal/guardrails/scan_text.go
// ScanText checks one in-memory string against the same secretPatterns as
// ScanForSecrets, but a match counts only on token boundaries: the byte before
// the match start and the byte after its end are not [A-Za-z0-9_] (so `sk-` plus
// 20 alphanumerics inside a longer identifier is not a hit; the same text as a
// standalone token is). It returns at most one Violation{Type:"secret", Pattern,
// Target: field}; the text is never copied into the result. guardrails.go is not
// edited and ScanForSecrets keeps its behavior.
func ScanText(field, text string) []Violation
```

### 2. Package API (`internal/records`)

All mutating functions run under the caller's vault lock (`Tx`), take the library
`contract.Env` (Validator, Checks, Derived) plus `*Schemas`, and `now` explicitly.

```go
type Schemas struct{ /* compiled */ }
func NewSchemas(fs fs.FS) (*Schemas, error)
type Kit struct{ Env contract.Env; Schemas *Schemas }       // passed everywhere below
type OpenRequest struct{ FD, SDD, Attempt, ContractRevision, BundleSHA256, Supersedes string; Actor contract.Actor; Now time.Time }
type PayloadRequest struct{ FD, SDD string; Payload []byte; Now time.Time } // report, review, decide, finalize
type Result struct{ Kind, FD, SDD, Attempt, File, Path, RecordSHA256, RecordedAt string
	Written, ViewStale bool; Record map[string]any; Warnings []string }
func Open(ctx, tx *vault.Tx, k Kit, r OpenRequest) (*Result, error)
func Report(ctx, tx, k, PayloadRequest) (*Result, error)
func Review(ctx, tx, k, PayloadRequest) (*Result, error)
func Decide(ctx, tx, k, PayloadRequest) (*Result, error)
func Finalize(ctx, tx, k, PayloadRequest) (*Result, error)
func Show(ctx, s *vault.Store, k Kit, fd, sdd, attempt string) (map[string]any, error)   // attempt_get shape
func List(ctx, s *vault.Store, k Kit, fd, sdd string) (map[string]any, error)            // attempt_list shape
func Verify(ctx, s *vault.Store, k Kit, fd, sdd string) ([]contract.Issue, error)
func RepairAttempts(ctx, tx *vault.Tx, k Kit, fd, sdd string) (map[string]any, error)
func Render(ctx, s *vault.Store, k Kit, fd, sdd string) ([]byte, error)                  // pure
func RenderWrite(ctx, tx *vault.Tx, k Kit, fd, sdd string) (map[string]any, error)
type Inventory struct{ Attempts []AttemptInfo; Incomplete, Undecided, Temps []string; Finalized, ViewStale bool }
func InventoryOf(ctx, s *vault.Store, k Kit, fd, sdd string) (Inventory, error)           // for SDD-005
func NewDerived(s *vault.Store, sc *Schemas, inner contract.Derived) *Derived             // inner nil = StoredOnly{}
```

`Result.Record` is the stored envelope as a parsed tree; `RecordSHA256` is
`vault.Revision` of the stored bytes (clients quote it in later payloads:
`reviewed.report_sha256`, `decision_sha256`). `View` functions (`view.go`) are the
only place result keys are built; MCP and CLI never build them by hand. Keys:
`attempt_get`: `{fd, sdd, attempt, state (open|reported|accepted|rejected), sequence,
attempt_record, report?, reviews[], decision?, records[{file, sha256}], verified,
issues[], view_stale}`; `attempt_list`: `{fd, sdd, attempts[{attempt, sequence?, state (open|reported|accepted|rejected|invalid),
outcome?, rounds, supersedes?, contract_revision, recorded_at, verified, issues[]}], incomplete[],
finalization?, verified, issues[], view_stale}`. Top-level `verified` is true only
when every attempt, the finalization and the directory verify; top-level `issues`
is the union of the per-attempt issues plus directory-level ones (`temp_leftover`,
finalization). An attempt whose `attempt.json` is unreadable or schema-invalid is
still listed with `state: "invalid"`, `verified: false`, its issues and only the
fields that could be read; it does not stop the listing. A warning issue
(`temp_leftover`) leaves `verified` true; an error issue makes it false. Write results: `Result` as above plus `sequence`, `bundle_sha256` for
open and `warnings[]`. `issues` use `contract.IssuesView` (the same issue shape as contract validation).

### 3. Rules

**Order inside every write** (all under one vault lock): (1) argument parsing,
schema validation and canonicalization of the payload (`invalid_input`); (2)
**identical-payload check first (r2 N-1)**: when the target record file exists, the
canonical payload equals the request payload and the envelope `fd`/`sdd`/attempt match,
return the stored record unchanged (`written: false`, original `recorded_at`; no
other rule runs: no scan, path, URI or artifact hashing, no guard, no file written,
`WORKLOG.md` untouched); a different payload for an existing file is `conflict`. An
identical repeat still returns a `view_stale` computed read-only as in section 5 (it
does not repair the view); (3) only for a new record: `ScanText`, path, URI and
artifact digest rules (`policy_denied`, `path_invalid`, `uri_scheme`,
`artifact_digest_mismatch`); (4) recovery and loading (`contract.LoadForWrite` of
the SDD and parent FD pair) and the strict derived check (`Derived.Check`, section 4);
(5) guards, collected into one `*contract.PreconditionError` listing every blocker
(mixed classes: decision 9); (6) writes; (7) `RenderWrite` of the view. A
lost-response retry therefore succeeds even if the artifact file changed or moved,
the deny policy changed, or the contract changed. `round` and `attempt` are inside
the payload, so two reviews of different rounds never deduplicate.

**attempt_open.** Guards: `contract.Bundle(…)` must succeed (it already enforces pair
valid, SDD and FD not stale, parent FD approved and bound to its current revision
(O-4), SDD stored `ready` bound to the current revision, not finalized or
cancelled, no unresolved dependency) and its blockers are returned unchanged;
`contract_revision` equals the current one (`contract_revision_stale`, conflict class);
`UndecidedAttempt` false (`attempt_undecided`); no incomplete directory of another id
(`attempt_incomplete`, repair `forgia attempt repair`); `AcceptedFor(current)` false
(`already_accepted`, repair `sdd_finalize`); committed attempts < `limits.max_attempts`
of the consumed SDD (`max_attempts`; repair: raise the limit by `contract_update` then
mark ready again, or cancel); `supersedes` per decision 3 (`supersedes_required`,
`supersedes_mismatch`); `bundle_sha256`, if given, equals `BundleSHA256` of the
recomputed bytes (`bundle_mismatch`, conflict class). `sequence` = highest committed + 1.

**Write order** (D = `attempts/<id>/`). Every step is a `Tx.Create` (or `Mkdir`),
reported by the SDD-001 fault hook:

| Step | Writes | State if a crash follows |
|---|---|---|
| O1 | `Mkdir(D/contract)` (`mkdir.after_component` after `attempts`, after `attempts/<id>`, after `contract`) | after `attempts` only: no attempt directory (the empty `attempts/` is a Forgia-created parent, not an incomplete attempt); after `attempts/<id>` only: empty `D`, no `contract/`, no `attempt.json`: **incomplete**, repair removes `D` (`RemoveEmptyDir`); after `contract`: incomplete |
| O2-O5 | `contract/<SDD>.json`, `<SDD>.md`, `<FD>.json`, `<FD>.md` (bytes of the loaded pairs) | incomplete, partial copies |
| O6 | `bundle.json` (exact `Bundle` bytes) | incomplete |
| O7 | `attempt.json` | **committed** (marker); `WORKLOG.md` possibly stale |
| O8 | `WORKLOG.md` (`Create` the first time, else `Replace`; fault `replace.after_rename` leaves the new view bytes and the read-back is skipped) | committed, view current (stale after `create.after_link`, see below) |

`Create` crash leftovers (`.tmp-*`, `create.after_link`) stay in the same directory.
For a committed attempt (a crash at O7 or at any later record or view write with
`create.after_link`) the `.tmp-*` leftover sits next to a committed record:
`Verify` reports it as `temp_leftover` (warning) and `RepairAttempts` removes it
(below).
A directory without `attempt.json` is **incomplete**: invisible to `Show`, `List`
(listed under `incomplete`), `Derived` and status; a repeated identical open
**completes** it (existing files must equal the expected bytes, else `conflict`;
missing files are written in order); `attempt_get` of its id is
`precondition_failed` `attempt_incomplete`. The identical retry runs the guards, so
after a contract change it fails with `contract_revision_stale` and the id is freed
by repair. `consumed.files` lists the four copies and `bundle.json` with digests; the
attempt may later be verified against them.

**attempt repair** (`RepairAttempts`, under the lock, no actor): first
`RemoveTemps` on every committed attempt directory `D`, on `D/contract` and on the
SDD directory (the `WORKLOG.md` temp); it removes only Forgia's own `.tmp-*` files and
never a record file. Then, for every incomplete directory: `RemoveTemps` on `D` and `D/contract`, then for each known
file (`contract/*`, `bundle.json`) `HashFile` + `Remove(rel, digest, max, false)`,
then `RemoveEmptyDir(D/contract)` and `RemoveEmptyDir(D)`. Any other entry (an
unexpected file, a subdirectory, a record file such as `executor-report.json` without
`attempt.json`) is a blocker: nothing in that directory is removed beyond what was
listed and the report names it. Committed record files are never touched. Result:
`{removed[], blockers[], incomplete_before[]}`; running it twice is a no-op. The
only deletions in this SDD are these: `.tmp-*` files, known files of incomplete
directories and their empty directories (FD section 8 list, r3 N-D); a test asserts
it. A crash inside repair (`remove.before_unlink` or another removal point) leaves
a subset removed and running repair again converges.

**Operations table** (FD section 7; every row also needs the attempt committed and
the actor valid; "decided" means `decision.json` exists):

| Operation | Allowed when | Rule IDs on failure | File |
|---|---|---|---|
| `attempt_report` | not decided (a second report with a different payload is `conflict` at step 2, not a rule); `payload.contract_revision` equals the consumed one; for `delivered` the criteria cover every acceptance id of the consumed SDD exactly once, ids known and unique | `attempt_decided`, `consumed_mismatch`, `criteria_incomplete` | `executor-report.json` |
| `attempt_review` | report exists, not decided; `round` = existing rounds + 1 (read under the lock); `reviewed.report_sha256` equals the report digest; `reviewed.contract_revision` and `code_revision` equal the report's; `actor.name` differs from the report `actor.name` (exact, case-sensitive; declared names only); `criteria[].id` unique and among the consumed acceptance ids | `report_missing`, `attempt_decided`, `round_gap` (round above n+1; a round at or below n with a different payload is `conflict`), `review_binding`, `reviewer_not_independent`, `unknown_criterion`, `duplicate_id` | `review-NN.json` |
| `attempt_decide` `rejected` | not decided; any time, also without report (crashed or abandoned executor); `reason` non-blank; `reviewed_rounds` equals the count | `reason_required`, `reviews_changed` | `decision.json` |
| `attempt_decide` `accepted` | not decided; report outcome `delivered`; at least one review and the latest has verdict `accept`; consumed revision equals the current one; `actor.name` differs from the executor's; `reviewed_rounds` equals the count | `report_not_delivered`, `review_not_accept`, `attempt_outdated`, `decider_not_independent`, `reviews_changed` | `decision.json` |
| `sdd_finalize` | no finalization (an existing one is the identical check or `conflict`); the highest-`sequence` attempt has an accepted decision whose digest (`vault.Revision` of the stored bytes) equals `payload.decision_sha256` and whose `bindings.contract_revision` equals both the current contract revision and `payload.contract_revision`; SDD pair valid and not stale (`contract.ValidateSDD`, `contract.Staleness`, called on the `Tx`'s embedded `*Store`); stored status not `cancelled`; parent FD not `rejected`, `abandoned`, `closed`; retrospective has a non-blank part | `decision_missing`, `decision_not_accepted`, `decision_hash_mismatch`, `not_latest_attempt`, `contract_changed`, `sdd_stale`, `sdd_cancelled`, `fd_terminal`, `retrospective_empty` | `finalization.json` |

Every rule ID in this table and in the `attempt_open` guards is reachable and has a
negative test. A second decision after one exists is `conflict` (step 2) or an
identical repeat. Dead ends
were checked: rejected -> contract update -> `ready` (002C re-ready with attempts) ->
`attempt_open`; a `max_attempts` stop is escapable by `contract_update` or cancel.

### 4. `Derived` (records part) and wiring

`records.Derived` implements `AttemptsPresent` (any directory under `attempts/` with
`attempt.json`), `UndecidedAttempt` (any committed without `decision.json`),
`AcceptedFor(fd, sdd, rev)` (the highest-`sequence` attempt has a schema-valid
`decision.json` that is `accepted` with `bindings.contract_revision == rev`),
`Finalized` (a schema-valid `finalization.json` whose attempt's `decision.json` is
accepted and hashes to `decision_sha256`; the envelope `fd`/`sdd` match) and
`Archived`, which delegates to `inner` (SDD-005 supplies the catalog). Missing
directories or files mean false. A corrupt record (unreadable, unparsable or
schema-invalid) is handled in two ways, both fail closed. Mutating guards (every
write function here, through `Derived.Check(fd, sdd) error`, rule `attempt_corrupt`)
fail with `precondition_failed`. The read side (the `Derived` methods used by
`status`, `fd_list`, `sdd_list` and lifecycle listings) never errors for that SDD:
it reports `AttemptsPresent` true, `UndecidedAttempt` true, `AcceptedFor` and
`Finalized` false, so the SDD cannot advance, while every other SDD keeps listing.
`attempt_get`, `attempt_list` and `Verify` show the condition as
`attempt_corrupt`/`record_schema` issues with `verified: false` (`state: "invalid"`
in the list). A test corrupts one SDD in a vault of three and asserts status and
both list tools still return the other two. If the coordinator prefers a per-item
`invalid` flag from 002C/003 list tools, that is a hand-off (route: designer), not
an edit of their files. It reads only; it is safe without the lock.

`vault_derived.go: derived()` and `cmd/forgia/cmd/derived.go: derived()` change
from `contract.StoredOnly{}` to `records.NewDerived(store, schemas, contract.StoredOnly{})`
(SDD-005 replaces the third argument). `recordsTools()` returns the seven tools of
section 5; `dispatchRecords` handles them. With the wiring the effective statuses
`in-progress`, `accepted`, `finalized` and FD `complete`/`closed` become reachable
(O-1): listings, `status`, `lifecycle_set closed` and dependency checks need no edit.

**Verify** (`verify.go`, used by `show`, `list`, `forgia attempt show`): committed
attempt has the four copies and `bundle.json` with the digests in `consumed.files`;
`bundle.json` digest equals `consumed.bundle_sha256`; each record parses, passes its
schema, and its `fd`, `sdd` and `payload.attempt` equal the path; report
`contract_revision` equals consumed; review `report_sha256` equals the report; the
decision `bindings` equal the stored digests; a finalization matches its decision.
Failures are issues (rule `attempt_corrupt`, `record_binding`, `record_schema`) with
`verified: false`; nothing is repaired. A `.tmp-*` file in an attempt directory,
`contract/` or the SDD directory is reported as `temp_leftover` (warning;
`verified` stays true); `InventoryOf` lists them (`Temps`), and **SDD-005 packing
refuses an SDD with leftovers** until `attempt repair` removes them (hand-off).

### 5. WORKLOG.md view (`render.go`)

`Render` is deterministic from records plus the SDD's effective status
(`contract.EffectiveSDD`). Content: frontmatter `id`, `fd`, `status` (mirror, FD
section 6), a generated notice comment, `## Work Log`, then for each attempt in
`sequence` order `### Attempt <id>` with `#### Agent` (executor, model, harness,
session, opened and reported times, supersedes), `#### Decisions` (report `decisions`
and `deviations`), `#### Output` (outcome, code revision, changes, tests, criteria,
problems, escalations, artifacts, missing evidence), `#### Review` (one block per
round) and `#### Decision`; finally `### Retrospective` (finalization text, or
`Not finalized.`). Every client text line is emitted as a blockquote line (`> `
prefix) inside list items, so no field can forge a heading or frontmatter. The view
is written after each record write by `RenderWrite` (`Create` when absent, else
`Replace` with the revision just read). **Stale view**: `view_stale` is true when the
file is absent while attempts exist, or its bytes differ from `Render` (including a
status change by `lifecycle_set`). Reads (including the identical-repeat result of a write) only report it; the next new record write or
`forgia attempt render` repairs it. SDDs without attempts have no `WORKLOG.md`.
Principle 3 is met by interpretation, recorded in the FD (Work Log transition).

### 6. MCP tools (`vault_provider_records.go`, ordinary only)

Names `forgia_vault_<tool>`; `args.only` allow-lists, `additionalProperties: false`,
`actor` object as in SDD-003. `payload` is an object validated by the schemas (same
limitation as `contract`, SDD-003 decision 7: numbers arrive decoded, integral values
within 2^53-1 are normalized); the tool re-serializes it without HTML escaping.

| Tool | Allowed arguments (required in bold) | Call |
|---|---|---|
| `attempt_open` | **fd, sdd, attempt_id, contract_revision, actor**, bundle_sha256, supersedes | `Open` |
| `attempt_report`, `attempt_review`, `attempt_decide` | **fd, sdd, payload** | `Report`, `Review`, `Decide` |
| `sdd_finalize` | **fd, sdd, payload** | `Finalize` |
| `attempt_get` | **fd, sdd, attempt_id** | `Show` |
| `attempt_list` | **fd, sdd** | `List` |

For the payload tools the actor lives in `payload.actor` (schema-required); there is
no top-level `actor`. Unknown key: `invalid_input`, tree unchanged. A
`*contract.PreconditionError` uses SDD-003's `precondition_failed` envelope. The
mutating tools run under `WithLock` and never call another provider. The authoring
catalog has none of these names; the SDD-003 catalog test needs no edit.

**Roles** (`vault_role.go`, `--role executor|reviewer|coordinator`, ordinary mode
only, default none): `mcp.RestrictRole(reg *ProviderRegistry, role Role)
(*ProviderRegistry, error)` returns a registry whose `AllTools`, `Call` and `Resolve` expose only
the allowed names (a hidden name is `ErrUnknownTool` from `Call` and unresolved from
`Resolve`, exactly as an unknown tool; one per-namespace wrapping provider covers the
three); all non-vault providers are hidden. With `--role`, `cmd` does not call
`WireProviders` (no subprocess provider is spawned and then hidden) and passes a nil
`SkillDispatcher`, so no skill is wired. Allowed:
`executor` = vault tools whose name ends in `_get` or `_list`, plus `contract_validate`,
`contract_export`, `attempt_report`; `reviewer` = the same reads plus `attempt_review`;
`coordinator` = no restriction. The sets are computed from `Tools()`, so tools added
by SDD-006 (`archive_get`, `release_get`) are included without edits. `--role` with
`--authoring`, an empty value or any other value is a usage error before any file
access. Documented (SDD-007) as a convenience, not a security boundary.

### 7. CLI (`attempt.go`, `sdd_finalize.go`)

Conventions of SDD-003 section 6 apply (`--json` one canonical line `{"ok":…}`, the
exit codes 0/1/2/3/4, `Error:` text, `cmd_io.go` clock, strict input parsing with
size limits, `-` for stdin, at most one `-`).

| Command | Flags | Output (`--json` result) |
|---|---|---|
| `forgia attempt open <FD> <SDD>` | `--attempt`, `--contract-revision` (required), `--bundle-sha256`, `--supersedes`, `--actor`, `--actor-kind`, `--model`, `--harness`, `--session` | `Open` result |
| `forgia attempt report\|review\|decide <FD> <SDD>` | `--payload FILE\|-` (required; the actor is inside) | `Result` |
| `forgia sdd finalize <FD> <SDD>` | `--payload FILE\|-` | `Result` |
| `forgia attempt show <FD> <SDD> <ATTEMPT>` | `--part attempt\|report\|review-NN\|decision\|bundle` prints exact stored bytes | `attempt_get` shape |
| `forgia attempt list <FD> <SDD>` | none | `attempt_list` shape |
| `forgia attempt render <FD> <SDD>` | none (no actor, like `contract repair`) | `{path, replaced_sha256?, written}` |
| `forgia attempt repair <FD> <SDD>` | none | repair report |

`sdd` is a new Cobra group holding only `finalize`. Exit 1 for `precondition_failed`,
3 for `conflict`, 2 for `invalid_input`, 4 for `policy_denied`; a text-mode failure
prints one detail line per blocker. `attempt show` and `list` exit 1 when the result's `verified`
is false (text mode prints one line per issue; warnings alone exit 0). An idempotent repeat exits 0 with `written: false`.

## Constraints

- Go 1.25 language level; Go 1.25.14 and 1.27.4. Imports: stdlib, `internal/vault`,
  `internal/contract`, `internal/guardrails`, and the already pinned schema library
  (no `go.mod` change). `records` never imports `mcp`, `cmd`, `archive` or the root
  package (the schema FS is passed in). No `init()`, no package-level mutable state,
  no clock read, no network, no process spawn.
- Writes only through `*vault.Tx`; record files are only ever created, never
  replaced; `WORKLOG.md` is the only replaced file. No file is removed except by
  `RepairAttempts` (`.tmp-*` leftovers, incomplete directories).
- Records never contain denied content: scan and policy checks run before any write;
  errors never echo payload text.
- Legacy behavior frozen: no legacy tool, listing or status output changes in a vault
  without paired items; the 15-tool authoring catalog and its 20-tool successor are
  unchanged.

## Best Practices

- One shared fixture builder (`records/fixtures_test.go`) creating an approved FD and
  ready SDD through the `contract` library; goldens only with `-update`; tree digests
  (path, mode, SHA-256) compared before and after every refusal.
- Table-driven rule tests generated from the operations table, one positive and at
  least one negative case per row and rule ID.
- Fault tests use `Store.WithFaultHook` with a recording pass first to enumerate the
  points, then one run per point; no sleeps, no wall clock.

## Test Requirements

| Level | Required behavior |
|---|---|
| Unit (A) | Schemas: per file at least 8 valid and 20 invalid documents (every required field, every enum, limits at and above each bound, extra key, wrong `schema`, non-canonical `time`, float); shared defs byte-identical across files; 002A's meta-test passes on the five files. At least 100 cases. |
| Unit (A) | `ScanText`: each of the 12 existing patterns hits as a standalone token, near-misses do not, text never in the result, field in `Target`; parity with `ScanForSecrets` on standalone-token strings. False positives: an attempt id, path, URI, digest or `commit` containing `sk-` plus 20 alphanumerics inside a longer token is accepted; the same token standalone in `evidence` is `policy_denied`. Record scan: a secret in a nested array field is `policy_denied` naming the pointer; clean evidence passes. At least 40 cases. |
| Unit (A) | Paths and URIs: `CleanRel` agrees with the store rule on 40 generated paths; denied-read path rejected; `https` accepted, `http`, `file`, `javascript`, userinfo, empty host, 2049 bytes rejected; `path` artifact digest match and mismatch, `uri` unverified. |
| Property (A/B) | Idempotency, seed fixed in the test: 1,000 generated payloads per record kind; a retry with reordered keys, added whitespace or `é` escapes returns the stored record, `written:false`, tree digest unchanged and runs no guard (a contract change between the two calls does not matter); a mutation of any one leaf (a generator that visits every leaf) is `conflict` and leaves the tree unchanged. A retry after the artifact file changed or moved, after the deny policy changed, and after a contract change still returns the stored record (`written:false`). |
| Unit (B) | `attempt_open`: every guard of section 3 positive and negative (at least 30 cases including: derived `in-progress` or `accepted` does not satisfy ready; FD edit after ready -> `fd_approval_stale` from `Bundle`; stale pins; unresolved dependency; max attempts; `supersedes` required, wrong, and absent for the first; `bundle_sha256` stale; already accepted; undecided attempt; another incomplete directory; all blockers returned together in sorted order); `sequence` assignment; `consumed` bytes. |
| Unit (B) | Operations table: each row with positive and every listed rule ID negative (at least 45 cases), incl. every rule ID of the table in the negative direction, reviewer name equals executor name (case differs: allowed), review round n+1 under the lock, `round_gap`, round 100 is `invalid_input`, `unknown_criterion`, duplicate review criteria, finalize `decision_hash_mismatch`, a mixed-class call (`contract_revision_stale` plus `attempt_undecided` is `precondition_failed` listing both, conflict-class ID kept), decided-without-report rejection with reason and without reason, accept without review or with latest `changes-required`, accept of an outdated attempt, decider equals executor, `reviewed_rounds` mismatch, finalize after each guard failure, finalize idempotent, finalize with empty retrospective. |
| Crash (B) | Every row of the crash table maps to a run: O1 (one run per `mkdir.after_component`: after `attempts`, after `attempts/<id>` only, after `contract`), O2-O6, O7 (`create.after_link` and any other reported point), O8 (`create.after_link` and `replace.after_rename`). Attempt open: a recording pass lists every fault point; one run per point (at least 24): an empty `D` after `mkdir.after_component` of `attempts/<id>` is incomplete and `RepairAttempts` removes it; reads show no attempt before O7 and the attempt after; identical retry (contract unchanged) ends byte-identical to an uninterrupted run except `recorded_at`; retry after a contract change fails and `RepairAttempts` removes the directory, frees the id and leaves the tree equal to a never-started tree except Forgia-created parent directories; repair with an unexpected file in the directory removes nothing unknown (blocker) and a second run is a no-op. Report, review, decide, finalize and `RenderWrite` are crashed after `create.after_link`: retry returns the record; the leftover `.tmp-*` is reported as `temp_leftover` by `Verify` and removed by `RepairAttempts` (no committed record file touched, second run a no-op); view stale detected and repaired by the next write and by `render`. `RenderWrite` crashed at `replace.after_rename`: new view bytes present, read-back skipped, state consistent, a following render leaves `view_stale` false. `RepairAttempts`: a recording pass lists every point it uses (`remove.before_unlink` and the points of `RemoveTemps` and `RemoveEmptyDir`); one run per point, then a second repair converges to the clean tree; a crash between two removals leaves committed record files untouched and the next repair finishes; the digest of all committed record files is equal before and after every run. |
| Race (B) | Cross-process (helper child pattern of SDD-001, 25 iterations each): two processes `attempt_open` with different ids on one ready SDD: exactly one wins and the other is `attempt_undecided`; same id and identical payload: both succeed, one `written:true`; same id, different payload: one winner, one `conflict`; two reviewers on one round with different payloads: one winner, one `conflict`; report versus reject: both orders yield a valid state (`Verify` clean). Never a state where two attempts are undecided. |
| Unit (B) | `Derived`: every method over fixtures: none, incomplete only, open, reported, rejected, accepted, accepted then contract changed (`AcceptedFor` false, `in-progress`), finalized, corrupt records (`Check` errors, read side fail closed, other SDDs unaffected, status and both list tools still list them, `attempt_list` shows `state: invalid`); a `.tmp-*` leftover is `temp_leftover` and in `Temps`; `inner` delegation; `Verify` flags tampered copy, tampered bundle, mismatched binding, record with wrong `fd`; `InventoryOf`. With the wiring, `EffectiveSDD`/`EffectiveFD` reach `in-progress`, `accepted`, `finalized`, `complete`, and `lifecycle_set closed` succeeds after all SDDs are finalized (O-1). |
| Unit (B) | `Render`: golden for a fixture with two attempts (failed, then delivered with two review rounds), finalized and not finalized; deterministic across two runs; injection test (a text with `### Attempt x`, `---`, `## Work Log`) cannot create a heading or frontmatter; `view_stale` for absent, hand-edited, and status-changed views; `render` repairs; no `WORKLOG.md` without attempts; write failure yields `view_stale:true`, not an error. |
| Unit (C) | MCP: each of the seven tools one success, unknown key, missing required, wrong type, three tool-specific preconditions, envelope details (at least 40 cases); authoring catalog lacks all seven names and `Call` in authoring is `ErrUnknownTool`; `authoringToolNames()` (skill.go) contains none, so a planning run cannot call record tools; ordinary catalog size equals the SDD-003 formula with `len(recordsTools()) == 7`. |
| Unit (C) | Roles: `executor`, `reviewer`, `coordinator`, none: exact tool-name sets computed from `Tools()`; hidden tool call equals unknown tool and `Resolve` of a hidden name equals an unknown name; non-vault tools and skills hidden under a role and `WireProviders` not called (a counting fake spawns nothing); usage errors (`--role` with `--authoring`, empty, `admin`); ordinary-without-role catalog unchanged. |
| CLI golden (C) | Text and `--json` for every command, success and failure, stdin payload, `show --part` byte equality, exit-code table (at least 12 cases), JSON result key set equal to the MCP result for the same fixture; at least 24 goldens. |
| E2E (C) | `tests/fd012_records_test.go`, built binary, `sentinelEnv`/`assertNoSentinelCalls` clean, CLI and MCP mixed (FD acceptance 1, records part): create an approved FD and two ready SDDs; open `a-1`; report `failed` with a designer escalation; `decide rejected`; `contract_update` (designer fix); `attempt_open` refused (`sdd_not_ready`, `approval_stale`) until `lifecycle set ready`; open `a-2` superseding `a-1`; report `delivered`; review as another name, round 1 `accept`; decide `accepted`; a further `contract_update` -> `sdd_finalize` refused (`contract_changed`); `ready` again, open `a-3` (`supersedes a-2`), deliver, review, accept; finalize succeeds; FD `closed` after the second SDD is finalized or cancelled; `WORKLOG.md` golden; `attempt list` from a new process shows everything and `verified: true` (key set equal to the MCP `attempt_list`, with `verified` and `issues`); a tampered copy (test edits the file) makes `show` exit 1. A second scenario: authoring server cannot list or call record tools and the tree is unchanged. |
| Unit (C) | AC-7: a grep-style golden assertion over all CLI and MCP outputs and the `WORKLOG.md` golden finds `human_approval` only echoed as a claim (`recorded-claim`), never as a verified or signed attribution. |
| Regression | `go vet ./...`, `gofmt -l` clean on owned files; `go test ./...` on Go 1.25.14; `go test ./internal/records/ ./internal/guardrails/ ./internal/mcp/ ./cmd/...` on Go 1.27.4; `go test -race ./internal/records/ ./internal/mcp/`; statement coverage of every new file >= 85%; `GOOS=windows|linux|darwin go vet ./...`; `go.mod`/`go.sum` unchanged; legacy tests unchanged. |

All tests use temp directories and a temp `HOME`; none uses a network or a model.

## Acceptance Criteria

- [ ] AC-1: the five schemas, envelope rules, limits, `ScanText`, path and URI rules
  behave as specified; the schemas are embedded without editing `embedded.go`.
- [ ] AC-2: every row of the operations table and every `attempt_open` guard holds with
  the stated rule IDs; blockers are collected; identical payloads return the stored
  record before any guard; differing payloads conflict (property test green).
- [ ] AC-3: the attempt write order, commit marker, completion by identical retry,
  invisibility of incomplete directories and `attempt repair` match the crash table at
  every fault point; repair removes only Forgia's own uncommitted files and `.tmp-*` leftovers; every crash row has a test.
- [ ] AC-4: `records.Derived` is wired in `mcp` and `cmd`; derived statuses and FD
  `complete`/`closed` are reachable; `Verify` detects tampering and `.tmp-*` leftovers.
- [ ] AC-5: `WORKLOG.md` is generated, injection-safe, stale-detected and repaired.
- [ ] AC-6: seven MCP tools (ordinary only), `--role` sets, `forgia attempt ...` and
  `forgia sdd finalize` with `--json` and goldens; the authoring catalog has no record
  tool and no planning run can call one.
- [ ] AC-7: races (two processes) give exactly one winner and valid state; FD
  acceptance 1 (records part), 3, 4 (attempt open), 8 and 12 are covered by the e2e and
  race rows; no output attributes a human signature.
- [ ] AC-8: coverage and toolchain thresholds met; no file outside the owned list
  changed except the five edits named; `go.mod`/`go.sum` unchanged.

## Context

- [ ] `.forgia/fd/FD-012-contracts-results-archive.md` (sections 6, 7, 8 deletion list, 9, Work Log transition, review state)
- [ ] `.forgia/sdd/FD-012/SDD-001-store-extensions.md` and `internal/vault/store_ext.go` (Create, Mkdir, Remove, RemoveTemps, RemoveEmptyDir, HashFile, fault points)
- [ ] `.forgia/sdd/FD-012/SDD-002A-contract-foundation.md`, `002B`, `002C` (`Canonical`, `ParseStrict`, `LoadForWrite`, `Bundle`, `Derived`, `EffectiveSDD`, `PreconditionError`, meta-test)
- [ ] `.forgia/sdd/FD-012/SDD-003-contract-surfaces.md` (seam, envelope, CLI conventions, `args.only`, catalog test)
- [ ] `internal/guardrails/guardrails.go` (`secretPatterns`, `ScanForSecrets`), `internal/mcp/mcp.go` (`ProviderRegistry`, `ErrUnknownTool`), `cmd/forgia/cmd/mcp.go`, `cmd/forgia/cmd/skill.go`
- [ ] `tests/fd011_authoring_test.go` (`sentinelEnv`, client helpers)
- [ ] review notes `fd012-r4-gate1.md` (O-1, O-4, O-5), `fd012-r3-gate1.md` (N-D, N-E), `fd012-r2-gate1.md` (N-1, N-2, N-8, N-9)

## Escalation and out of scope

- A needed change in a 001, 002A/B/C or 003 file (including `embedded.go` not embedding
  the new schema files, `contract.Bundle` lacking one of the blockers above, a missing
  or renamed export): stop and report (route: designer).
- A rule here that contradicts a contract-library rule, or a case where the FD
  operations table and these guards disagree: stop (route: designer); never weaken a
  guard. A need for a human decision (for example attributing acceptance): route human.
- If a legacy output would change in a vault without paired items: stop (designer).
- Out of scope: archive, catalog, packing and releases (SDD-005/006); planning gate
  rules (already in SDD-003, records are gated there); all documentation, methods and
  templates (SDD-007); identity verification or signatures; executing SDDs.
- At most two correction cycles after independent review before escalation.

**Hand-off to SDD-005 (packability).** Use `records.InventoryOf` (`Finalized`,
`Undecided`, `Incomplete`, `ViewStale`, per-attempt file lists) and `records.Verify`:
an SDD is packable only when finalized, with no undecided or incomplete attempt (an
incomplete directory or any `Temps` leftover blocks with the repair text `forgia attempt repair`); the member
set is the whole SDD folder including `attempts/`, `finalization.json` and `WORKLOG.md`.
`NewDerived(..., inner)` takes the catalog `Derived` as `inner`; SDD-005 edits only
the two `derived()` functions.

**Hand-off to SDD-007 (documentation).** Update the layout tree (FD copies under
`contract/`, r3 N-E); CLI and MCP references for the seven tools, `forgia attempt`,
`forgia sdd finalize`, payload shapes (examples with the e2e payloads), the
operations table with rule IDs, `precondition_failed` details, idempotent retry
(`written:false`), `attempt repair`, `--role` (convenience, not a security boundary),
`WORKLOG.md` as a generated view and the Work Log interpretation, attestation as a
recorded claim, the secret scan and artifact reference, decisions 1-13 where
user-visible, method texts reading records, and release notes (additive).

## Constitution Check

- [x] Approved FD revision and review provenance recorded (FD-012 r4, Gate 1).
- [ ] Tests specified for every behavior (Test Requirements).
- [ ] Fail-closed: identical-payload first, collected blockers, incomplete directories invisible, unparsable records error, no human attribution (tick the unticked boxes on acceptance).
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

- Coordinator, before handoff (review sdd004-r2, APPROVED WITH NOTES): on the
  read side only parse, schema and binding corruption degrades to fail-closed
  values; I/O errors propagate as errors (note B). `ScanText` token boundaries
  mean a secret glued to a word character (for example `token_sk-...`) is not
  detected in free text; add a test documenting that miss (note A; recorded in
  the FD review state). The `attempt_decided` rule-ID test uses a reject without
  report followed by a report attempt (note D). Constitution Check boxes are
  ticked at acceptance (note C).

### Output

- Executor (Claude Sonnet 5.5, AI) of checkpoints A and B; checkpoint C waits for SDD-003.
  Base 80d0084, branch feat/fd012-sdd004-records, contract SHA-256 aa4e4da9...dad7 verified.
- Implementation notes (A): the actor definition in `common.schema.json` is
  `$defs/actor` (lower case), so the five schemas use
  `common.schema.json#/$defs/actor` (the contract text says `Actor`). The record schemas
  carry no `extensions` member (the table lists none; it would be an unscanned channel).
  `consumed.files[].path` is relative to the attempt directory (`bundle.json`,
  `contract/<ID>.json|md`). `records.Schemas` compiles the payload subschema
  (`#/$defs/payload`) and the full record schema per kind; `contract.Validator` accepts
  only four names, so decision 13 applies (own validator, parity test on the actor cases).
  The two granted assertion conversions are in `internal/contract/schema_test.go`
  (`TestMetaSchemas`) and `embedded_test.go` (`TestSchemasFSMatchesDisk`).
- A green: schemas (5 files, 100+ cases), envelope, `ScanText`, paths, URIs, scan.
- Implementation notes (B), choices inside the fail-closed envelope of the SDD:
  `Derived` read side reads the record files (parse, schema, bindings) but does not
  re-hash the consumed files (the four contract copies and `bundle.json`), so status
  listings stay cheap; `Derived.Check` (every mutating guard), `Verify`, `Show`, `List`
  and `InventoryOf` are deep and flag a tampered or missing consumed file as
  `attempt_corrupt` (precondition_failed on writes, `verified: false` on reads). `Check`
  is a method of `*records.Derived`, not of `contract.Derived`. Rule IDs added to the
  table: `attempt_missing` (a payload operation names an attempt with no committed
  directory), `secret_detected` (the rule of the `policy_denied` text scan error),
  `record_schema`, `record_binding`, `attempt_corrupt`, `temp_leftover`,
  `unexpected_entry`. A report with criteria problems uses `criteria_incomplete` for
  unknown, duplicate and missing ids. `sdd_finalize` also lists the error issues of
  `contract.ValidateSDD` next to `sdd_stale`. Failures carry their rule IDs in
  `*records.IssueError` (code + details; unwraps to the `*vault.Error` of the code), the
  conflict-only case of decision 9 is an `IssueError` with code conflict; surfaces map
  both it and `*contract.PreconditionError`. `records.IssuesView` renders issues (the
  contract package has no such helper). `RepairAttempts` removes known files and temps
  of an incomplete directory even when an unexpected entry blocks removing the
  directory itself, so a second run is a no-op. An identical repeat never repairs the
  view: after a crash at O7 the retry returns the record and `WORKLOG.md` is repaired by
  the next record write or `attempt render`.
- B checks (Go 1.25.14 unless stated): gofmt clean on owned files; `go vet ./...` clean;
  `GOOS=windows|linux|darwin go vet ./internal/records/ ./internal/guardrails/` clean.
  Coverage per file of `internal/records`: every file >= 86% (decide 94.1, derived 100,
  envelope 90.8, errors 100, finalize 91.8, ids 100, inventory 95.8, open 92.8, paths 96.9,
  read 91.5, render 94.4, repair 86.1, report 94.7, review 94.9, scan 100, schema 94.9,
  verify 94.4, view 95.6); package 93.7%. The records package takes about 3.3 minutes
  (1,000 payloads per kind, 25-iteration cross-process races, one run per fault point);
  `go test ./...` 1.25.14 green (records 208 s); 1.27.4 green on `. ./internal/records/... ./internal/guardrails/ ./internal/contract/`;
  `go test -race -count=1 -timeout 60m ./internal/records/` green (444 s).
- B not verifiable here (belongs to C): the tool-level `status` and list tools with a
  corrupt SDD (B asserts the same with `contract.CollectSDDStates`/`EffectiveSDD`),
  `lifecycle_set closed` as an MCP tool (B asserts `contract.Transition` to `closed`).
- B green.
- Checkpoint C (executor Claude Sonnet 5.5, AI), base c90627b (A+B accepted, merged with
  the accepted SDD-003 surfaces). Binding decisions of the A/B acceptance:
  (1) artifact `uri` values are scanned with `guardrails.ScanText` through the free-text
  pointer table (`/artifacts/*/uri`); a hit is `policy_denied` with rule `secret_detected`
  (tests: `TestScanArtifactURI`, field coverage, the structural false-positive test no
  longer puts a token in a uri; an MCP test checks the envelope). (2) The secret-shaped
  literals of `internal/records/scan_test.go` and `internal/guardrails/scan_text_test.go`
  are assembled at run time (`"sk-" + "..."`). (3) `mcp.ErrorBody` (single mapping of the
  MCP envelope and the CLI) maps `*records.IssueError` next to
  `*contract.PreconditionError`: the error code is the IssueError code (conflict,
  invalid_input, policy_denied, precondition_failed) with the `details` list of
  `{rule, path, message, repair}`; `TestErrorBodyMapsIssueErrors`.
- C implementation. `internal/mcp/vault_provider_records.go`: `RecordsOps` (Open, Report,
  Review, Decide, Finalize, Show, List, Render, Repair; shared by the MCP tools and the
  CLI, one clock read per call, one `records.Kit` per process or provider) and the
  tools. `vault_derived.go: derived()` returns `records.NewDerived(store, schemas,
  contract.StoredOnly{})` (a `brokenDerived` that fails every answer if the embedded
  schemas cannot compile). `vault_role.go`: `Role`, `ParseRole`, `RestrictRole` (a
  per-namespace wrapping provider; `Tools`, `Call` and therefore `Resolve` are filtered;
  hidden tool = `ErrUnknownTool`, hidden `Resolve` = the unknown-name error; every
  non-vault provider and skill hidden; the coordinator keeps the whole vault catalog).
  CLI: `attempt.go` (open, report, review, decide, show with `--part`, list, render,
  repair), `sdd_finalize.go` (the `sdd` group with `finalize`), `derived.go`
  (`derived(store, schemas)` and `newKit`), `mcp.go` (`--role`, `serveOrdinaryRole`,
  `wireProviders` test seam; with a role no `WireProviders` call, no config load, nil
  skills). `show` and `list` results are `ok:false` and exit 1 when `verified` is false.
- C deviations and decisions:
  1. **Seven record tools, not six.** The spec text says six but its table, the parent FD
     and the role text name seven (`attempt_open`, `attempt_report`, `attempt_review`,
     `attempt_decide`, `sdd_finalize`, `attempt_get`, `attempt_list`); all seven are
     implemented and tested (`len(recordsTools()) == 7`).
  2. **Edits outside the owned list that the integration forced (all minimal):**
     `internal/mcp/vault_provider.go` (one struct field `rec recordsState`, the `records`
     import and `ErrorBody` handling of `*records.IssueError` via a shared
     `issueDetails`; binding decision 3 lives in this file) and `cmd/forgia/cmd/cmd_io.go`
     (`surface` gains `kit`, `openSurface` and `openPairedVault` call `newKit(store)`
     instead of `derived()` because the records Derived needs the store; no behaviour
     change). The `derived()` signature in `cmd` therefore became `derived(store, schemas)`.
  3. **Granted edits of SDD-003-era tests** (assertions converted to names, nothing else
     weakened; each breaks only because the records add schemas, tools, commands or a flag):
     `internal/mcp/vault_provider_paired_test.go` (`schemas != 5`: the five contract schema
     names are present and the set equals the embedded `SchemasFS` listing),
     `tests/fd012_surfaces_test.go` (the same assertion), `tests/integration_vault_mcp_test.go`
     (`vaultTools != 20` and the total: exact name set of the 27 vault tools, shared as
     `ordinaryVaultToolNames`), `tests/integration_mcp_test.go` (the 27-tool total derives
     from that name set plus the 7 composite skills), `tests/fd012_compat_test.go` (the
     documented-difference filters: root help lists `attempt` and `sdd`, `mcp serve --help`
     gains `--role`, and the extra-tool check allows the `attempt_*` and `sdd_finalize`
     names). `contract` schema tests of 002A were already converted in A.
  4. `attempt render` result is `{path, written, replaced_sha256?}`; `attempt repair`
     result is the library report `{removed[], blockers[], incomplete_before[]}`.
     `contract_revision` is validated with its own message (`contract_revision must be a
     lowercase SHA-256 hex digest`), not the `expected_revision` text of
     `vault.ValidateRevision`.
  5. Role servers do not load `config.toml` (no provider is configured or spawned); the
     role is validated before any file access (`--role` with `--authoring`, empty,
     `admin`, wrong case are usage errors; with `--authoring` the combination error wins).
  6. `internal/planning` `TestSignalsMapToExitCodes` (no diff from the base) is a timing
     race of the test itself: it signals the child as soon as the `childpid` file exists,
     before the shell has written the pid (`childpid: EOF`). Under the load of the default
     parallel `go test ./...` it failed in 3 of 4 runs after C, and passed in every
     isolated run (`-count=10`, the package alone) and in the serial run below; at the base
     tree the parallel run passed that package (its own failures there were the two known
     integration failures that this checkpoint fixes). It is not touched here (route:
     designer, a test-only fix in `internal/planning`).
- C tests: `internal/mcp/vault_provider_records_test.go` (catalog, authoring unknown,
  one success per tool, argument errors on every tool, preconditions, envelope details and
  secret never echoed, identical repeat, derived statuses `in-progress`, `accepted`,
  `finalized`, FD `complete` and `lifecycle_set closed` through the tools, accepted then
  contract changed, corrupt SDD of two while the other lists), `vault_role_test.go` (exact
  tool-name sets per role computed from `Tools()`, hidden = unknown, non-vault hidden,
  errors), `cmd/forgia/cmd/attempt_test.go` (42 goldens under `testdata/attempt`, byte
  equality of every `--part`, exit-code table, JSON key parity with MCP, tampered show and
  list exit 1, repair no-op, AC-7 grep over outputs and the generated view, planning
  allow-list), `mcp_role_test.go` (flag combinations, no `WireProviders` call and no
  sentinel spawn with a role, tool sets over stdio, no-role still wires),
  `tests/fd012_records_test.go` (FD acceptance 1 records part with the CLI and MCP mixed
  over a built binary and sentinel PATH; `WORKLOG.md` golden in
  `tests/testdata/fd012-records/` with digests and times normalized; role servers; the
  authoring server has no record tools and the tree is unchanged).
- C coverage (Go 1.25.14, per file): `vault_role.go` 100%, `vault_provider_records.go`
  above 90% (Render and Repair are covered by `TestRecordsOpsRenderAndRepair` and the CLI),
  `attempt.go` functions 81-100%, `sdd_finalize.go` 100%, `derived.go` (cmd) and
  `vault_derived.go` above 70%/83% (the remaining branches are the schema-compile failure).

- C gates (Go 1.25.14 and Go 1.27.4 toolchains, each step `cmd > log 2>&1; echo exit=$?`):
  `gofmt -l` on every changed file: empty (the files already unformatted at the base,
  `internal/guardrails/guardrails.go`, `guardrails_test.go` and some `internal/mcp` tests,
  are not touched); `go vet ./...` exit 0; `GOOS=linux go vet` and `GOOS=darwin go vet` of
  `./internal/mcp/ ./internal/records/ ./internal/guardrails/ ./cmd/... ./tests/` exit 0;
  `GOOS=windows go vet ./internal/mcp/ ./internal/records/ ./internal/guardrails/ ./cmd/...`
  exit 0 and `GOOS=windows go vet ./tests/` exit 1 at `tests/fd010_e2e_test.go:143`
  (`syscall.Kill`, known and identical at the base, not fixed here);
  `go test -count=1 -p 1 ./...` exit 0 (every package ok, records 199 s); the same command
  without `-p 1` exit 1 only through the `internal/planning` race of item 6;
  `go test -count=1 ./internal/mcp/... ./internal/records/... ./cmd/... ./tests/... .` on
  Go 1.27.4 exit 0; `go test -race -count=1 ./internal/mcp/` exit 0;
  `bash scripts/check-removed-commands.sh` exit 0; `go.mod` and `go.sum` unchanged.
- C green (every gate exit 0 except the known windows vet of `./tests` and the parallel
  `internal/planning` timing race recorded above; the serial full run is exit 0).

### Retrospective

### Coordinator acceptance of checkpoints A and B — 2026-12-06

Checkpoints A (0193f11) and B (6c9b2e5) accepted by the coordinator
(Claude Opus 5.5, AI) after an independent code review by a separate Claude
Sonnet agent (ACCEPT WITH NOTES, no required changes; the reviewer reran vet, the
listed packages on Go 1.25.14 and 1.27.4, `-race` on `internal/records` (538 s),
probed a tampered consumed copy, RepairAttempts with an unknown entry and an
artifact URI carrying a secret-shaped query). Coordinator rerun of build, vet and
tests with recorded exit status: all exit 0. All 11 executor deviations accepted.
The SDD stays open: checkpoint C (surfaces, roles, CLI, wiring, e2e) follows after
SDD-003 is accepted.

Binding decisions for checkpoint C (coordinator):
1. Artifact `uri` values are scanned with `guardrails.ScanText` like other text
   fields; a hit is `secret_detected` (review note N1; keeps "records never
   contain denied content").
2. Secret-shaped literals in tests (`internal/records/scan_test.go`,
   `internal/guardrails/scan_text_test.go`) are assembled at run time (N3).
3. Surfaces map `*records.IssueError` as well as `*contract.PreconditionError` (N6).
Tracked elsewhere: the wider `ScanText` token-boundary miss (a key followed by `_`
or an extra alphanumeric, N2) is added to the FD-012 review state at integration;
WORKLOG rendering does not neutralize wikilinks, raw HTML or Dataview inline
syntax inside blockquotes (N4), documented by SDD-007. Not Gate 2 or release
approval; no human signature is attributed.

### Coordinator acceptance of checkpoint C — 2026-12-06

Checkpoint C (f0986c1..f8fef34) accepted by the coordinator (Claude Opus
5.5, AI) after an independent code review by a separate Claude Sonnet agent (ACCEPT
WITH NOTES, no required changes; gates exit 0 including `go test ./...` on Go 1.25.14
at default parallelism and with `-p 1`, Go 1.27.4, `-race` on mcp; the v0.8.0
compatibility filters were confirmed additive only). All five deviations accepted,
including seven record tools (the "six" in the text is an error) and the granted test
conversions. The merge into the integration branch resolved a conflict in
`cmd_io.go` and was verified with build, vet, removed-commands, the full suite on Go
1.25.14 and the surface packages on Go 1.27.4, all exit 0. Follow-ups: pin the exact
`approval_stale` blocker at the surface level in `tests/fd012_records_test.go`;
`ErrorBody` maps an `IssueError` code even without details; `attempt show --part`
with `--json` is refused or honoured rather than ignored; the `--role` compatibility
filter matches the exact flag line; "six" becomes "seven" in this SDD and the
`recordsTools` comment. Not Gate 2 or release approval; no human signature is
attributed.

### Follow-up corrections (C) — 2026-12-06

Implemented by Claude Sonnet 5.5 (AI) on `fix/fd012-followups-2`, from the checkpoint C
acceptance follow-ups:

1. `tests/fd012_records_test.go`: the refused `attempt_open` after a contract update
   must report exactly `[approval_stale]` (the records guard reports no other blocker
   for an updated ready SDD). The same exact pin is added at the MCP level
   (`TestAttemptOpenAfterContractUpdateIsApprovalStale` in `internal/mcp`) and the CLI
   level (same name in `cmd/forgia/cmd`).
2. `mcp.ErrorBody` maps a `*records.IssueError` without details explicitly to its own
   code with the code as message (previously it relied on `Unwrap`); test extended to
   all four codes, wrapped and unwrapped. The new test passes before and after (the
   behavior was already correct through `Unwrap`; the mapping is now explicit).
3. `forgia attempt show --part X --json` is refused as a usage error (exit 2,
   `invalid_input`) because the SDD defines no JSON shape for a part (fail-closed).
   Golden `cmd/forgia/cmd/testdata/attempt/show-part-json.golden`; the test failed
   before the change (exit 0, the part was ignored).
4. `tests/fd012_compat_test.go`: the `mcp serve --help` filter drops only the exact
   `--role` flag line; v0.8.0 goldens untouched.
5. "six" became "seven" for the record tools in this SDD (AC-6, the Unit (C) row, the
   `recordsTools()` sentence, the reference sentence) and in the `recordsTools` comment.

Gates: gofmt -l, `go vet ./...`, `go test -count=1 ./...` (Go 1.25.14), the surface
packages on Go 1.27.4, `go test -race -count=1 ./internal/mcp/` and
`scripts/check-removed-commands.sh`, all exit 0 (see the checkpoint report).
