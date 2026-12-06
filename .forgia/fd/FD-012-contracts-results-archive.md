---
id: "FD-012"
title: "Paired contracts, attempt records and shared archives"
status: approved
revision: 4
priority: high
effort: large
impact: high
author: "coordinator"
assignee: "coordinator"
created: "2026-12-05"
reviewed: true
reviewer: "claude/Sonnet (independent Gate 1, revision 4)"
tags: [contracts, json-schema, results, review, archive, mcp, cli]
---

# FD-012: Paired contracts, attempt records and shared archives

## Problem

Forgia 0.8 hands a validated SDD to an external executor, but the SDD file is
simultaneously the contract, the executor log, the review log and the
acceptance record. Evidence from the project's own vault (FD-009, FD-010,
FD-011) shows the consequences:

- The consumed contract is not frozen. The same Markdown file mutates through
  delivery, fix rounds and acceptance, so nobody can later prove which contract
  revision an executor actually received.
- Operational facts that an agent needs (scope and exclusions, writable paths,
  interfaces, dependencies, rule provenance, acceptance criteria, verification
  environment, escalation conditions) exist only as prose with diverging
  headings. `forgia validate` checks eight heading substrings and nothing else.
- Attempts have no identity. Delivery, independent review, acceptance and
  closure are prose conventions; failed attempts are mixed into one growing Work
  Log; acceptance boxes stay unchecked on SDDs marked `done`.
- "Closing archives the FD" only flips a status. Completed history stays in the
  active vault, and releases have no machine index of the specifications they
  shipped.

The FD-009 pilot retrospective asked for the verification environment, rule
revisions, evidence provenance and acceptance authority to be part of the
contract, with delivery kept distinct from acceptance.

**Objective.** Add three coupled capabilities without breaking v0.8.0 vaults:

1. **Paired contracts.** Each new FD and SDD has a human Markdown file and a
   machine JSON file, validated by versioned JSON Schemas, with one coherent
   identity and pair revision and exact detection of disagreement.
2. **Attempt records.** Per attempt: an immutable snapshot of the consumed
   contract, an executor report, reviewer reports and a coordinator decision; per
   SDD a finalization. Machine-verifiable JSON with a generated readable view.
3. **Shared archive.** Explicit, verified packing of completed revisions into
   shared ZIP archives, an immutable catalog resolving identity and revision to
   archive members, and lightweight release indexes.

Forgia stores, validates and gates these records. It still does not execute
SDDs, dispatch agents, verify identities or accept work on anyone's behalf.

## Solutions considered

### A. Frontmatter-only contracts

Structured fields in the YAML frontmatter of the existing Markdown. Rejected:
lifecycle updates already edit the frontmatter, so the contract revision would
change on every status edit; nested YAML in Markdown is fragile and has no JSON
Schema story.

### B. JSON only, Markdown generated entirely

Rejected: the user wants human rationale preserved as authored prose.

### C. Paired files, JSON authoritative for operational fields (chosen)

The JSON is authoritative for identity and every operational field and is
validated by a versioned schema. The Markdown is authoritative for rationale
prose and contains **generated blocks** rendering the operational fields. The
JSON binds the exact Markdown bytes by SHA-256. Disagreement is detectable
exactly for operational content (a block differs from its rendering) and for any
edit (digest mismatch). Prose outside generated blocks is not compared
semantically; that remains a review duty, and every validation result says so.

Lifecycle, execution records and views live in separate files, so the contract
revision changes only when the contract changes.

### Archive alternatives

One ZIP per release was rejected (the user requires many-to-many). Moving files
into an uncompressed tree was rejected (no integrity unit). A single mutable
catalog file was rejected (2 MiB store limit, write contention). Chosen:
immutable packs, each with an immutable pack index, plus immutable catalog item
files; resolution maps item files to any pack that holds the same digests.

## Architecture

### Layout of a paired feature

The legacy layout (`fd/FD-x.md`, `sdd/FD-x/SDD-y.md`) is unchanged.

```
.forgia/
  fd/
    FD-0007.md                       legacy FD (v0.8, unchanged)
    FD-3fa2/                         paired FD folder
      FD-3fa2.md                     human view: rationale + generated blocks
      FD-3fa2.json                   FD contract (forgia.fd/v1)
      lifecycle.json                 planning status + history (forgia.lifecycle/v1)
      sdd/
        SDD-001/
          SDD-001.md
          SDD-001.json               SDD contract (forgia.sdd/v1)
          lifecycle.json
          WORKLOG.md                 generated view of execution records
          attempts/
            a-20261205-01/
              contract/SDD-001.json  byte copies of the consumed SDD pair
              contract/SDD-001.md
              contract/FD-3fa2.json  byte copies of the parent FD pair at open
              contract/FD-3fa2.md
              bundle.json            consumed bundle (forgia.bundle/v1)
              attempt.json           commit marker of attempt_open
              executor-report.json
              review-01.json
              decision.json
          finalization.json
  sdd/FD-0007/SDD-001.md             legacy SDDs (unchanged)
  archive/
    .archive.lock                    serializes archive maintenance
    packs/pack-<date>-<8hex>.zip     immutable
    packs/pack-<date>-<8hex>.index.json   immutable pack index (commit marker)
    catalog/fd/FD-3fa2/<rev>.json    immutable catalog item
    catalog/sdd/FD-3fa2/SDD-001/<rev>.json
    releases/<name>.json             immutable release index (+ <name>.md view)
    journal/<txn>.json               transaction journal
    tmp/<txn>/                       build area owned by one transaction
    quarantine/                      packs that failed verification during recovery
    retired/                         packs and indexes removed from resolution
```

A directory under `fd/` is not an FD candidate for v0.8 or v0.9 native listing
(only `FD-*.md` files are) and `FileVault.FDs` skips directories, so the paired
layout does not break existing listings. A v0.8 binary cannot see paired
features and could create a duplicate legacy ID; documentation states that a
vault with paired features must be written only by v0.9 or later, and v0.9
detects any duplicate as `conflict`.

### Integration context

```mermaid
flowchart LR
  subgraph clients[Clients]
    PH[Planning harness<br/>authoring MCP]
    CO[Coordinator<br/>CLI or ordinary MCP]
    EX[Executor]
    RV[Reviewer]
  end
  subgraph forgia[Forgia]
    CLI[CLI commands]
    MCP[MCP tools]
    C[internal/contract]
    R[internal/records]
    A[internal/archive]
    P[internal/planning<br/>gate detection]
    S[internal/vault Store<br/>+ new primitives]
  end
  PH --> MCP
  CO --> CLI
  CO --> MCP
  EX --> MCP
  RV --> MCP
  CLI --> C & R & A
  MCP --> C & R & A
  P --> C
  C --> S
  R --> C
  R --> S
  A --> C
  A --> S
  style C fill:#d4edda
  style R fill:#d4edda
  style A fill:#d4edda
```

Import graph additions: `contract -> vault`; `records -> contract, vault`;
`archive -> contract, records, vault`; `mcp -> contract, records, archive`;
`planning -> contract`; `cmd -> all`. `vault` never imports the new packages:
its listing changes match folder names only. No `init()` in `internal/`.

**Derived-state seam.** `internal/contract` defines an interface `Derived`
(attempts present, latest decision per revision, finalized, catalog lookup of
an identity or item revision). Contract rules (FD `complete`/`closed`,
dependency resolution, effective status in listings) take a `Derived`.
SDD-002 and SDD-003 ship a stored-status implementation (no attempts, nothing
archived) and test the rules with fakes; SDD-004 implements the records part
and SDD-005 the catalog part; `mcp` and `cmd` compose them. No package imports
a later one.

### Data flow of one SDD

```mermaid
sequenceDiagram
  participant P as Planner (authoring MCP)
  participant F as Forgia
  participant C as Coordinator (CLI / ordinary MCP)
  participant E as Executor
  participant R as Reviewer
  C->>F: lifecycle_set FD approved (reviewer, FD revision)
  P->>F: contract_create SDD
  C->>F: lifecycle_set ready (expected_revision)
  C->>F: contract_export -> bundle or repair list
  C->>F: attempt_open a-1 (contract_revision, bundle_sha256)
  C->>E: hand off bundle (outside Forgia)
  E->>F: attempt_report a-1 (failed, escalation: designer)
  C->>F: attempt_decide a-1 rejected
  P->>F: contract_update -> new contract_revision (approval_stale)
  C->>F: lifecycle_set ready (new revision)
  C->>F: attempt_open a-2 (supersedes a-1)
  E->>F: attempt_report a-2 (delivered)
  R->>F: attempt_review a-2 round 1 (accept)
  C->>F: attempt_decide a-2 accepted
  C->>F: sdd_finalize (consumed == current revision)
  C->>F: archive pack, release create (CLI)
```

## Public interfaces

### 1. Schemas, identifiers and canonical JSON

Schemas use JSON Schema draft 2020-12, are embedded in the binary, published
under `schemas/v1/` in the repository and on the site, and every document
carries a short `schema` value:

| `schema` | Document | Owner SDD |
|---|---|---|
| `forgia.fd/v1`, `forgia.sdd/v1`, `forgia.lifecycle/v1`, `forgia.bundle/v1` | contracts | SDD-002 |
| `forgia.attempt/v1`, `forgia.executor-report/v1`, `forgia.review/v1`, `forgia.decision/v1`, `forgia.finalization/v1` | records | SDD-004 |
| `forgia.catalog-item/v1`, `forgia.pack-index/v1`, `forgia.release-index/v1`, `forgia.journal/v1` | archive | SDD-005 |

- `additionalProperties: false` everywhere except an optional `extensions`
  object of namespaced keys that Forgia never interprets. An unknown `schema`
  value is `unsupported_format`. A future `v2` is a new set; v1 stays readable.
- Numbers are integers only. Size limits: contract JSON 256 KiB, Markdown 1 MiB
  (existing body limit), record JSON 1 MiB, every array at most 500 items,
  strings at most 8 KiB unless stated.
- Validation uses a pinned JSON Schema library (proposed
  `github.com/santhosh-tekuri/jsonschema/v6`; license, Go 1.25.14 and 1.27.4
  compatibility and deterministic error ordering are verified in SDD-002). Rules
  a schema cannot express are Go checks with stable rule IDs.
- **Canonical JSON** is RFC 8785 (JCS) restricted to integers: keys sorted by
  UTF-16 code units, no insignificant whitespace, JCS string escaping. Forgia
  implements it itself (test vectors from RFC 8785) so digests do not depend on
  the Go version. Forgia writes every JSON file it creates in canonical form
  followed by a newline.

Three revision notions are kept distinct:

- **store revision** (`revision` in MCP results): SHA-256 of a file's bytes, as
  in v0.8; used for `expected_revision`.
- **contract revision** (`contract_revision`): the store revision of a contract
  JSON. Because the JSON binds the Markdown digest, it identifies the pair.
- **item revision**: SHA-256 of the canonical manifest of an archived item (see
  section 8).

The legacy integer `revision:` in hand-written frontmatter is not interpreted.

### 2. Contract fields

FD (`forgia.fd/v1`); arrays may be empty but are required, so "none" is explicit:

```json
{
  "schema": "forgia.fd/v1",
  "id": "FD-3fa2",
  "title": "Task list",
  "markdown": {"path": "FD-3fa2.md", "sha256": "<hex>"},
  "goal": "One sentence outcome.",
  "scope": {"includes": ["..."], "excludes": ["..."]},
  "permissions": {"write": ["internal/tasks/**", "cmd/tasks/*.go"], "forbidden": ["internal/tasks/testdata/golden/**"]},
  "guidelines": [{"path": ".forgia/architecture/constraints.yaml", "sha256": "<hex>", "applies": "all"}],
  "interfaces": [{"name": "tasks.Store", "kind": "provides", "description": "..."}],
  "planned_sdds": [{"id": "SDD-001", "title": "Storage"}],
  "acceptance": [{"id": "AC-1", "text": "...", "verification": "test"}]
}
```

SDD (`forgia.sdd/v1`):

```json
{
  "schema": "forgia.sdd/v1",
  "id": "SDD-001", "fd": "FD-3fa2", "title": "Storage",
  "markdown": {"path": "SDD-001.md", "sha256": "<hex>"},
  "goal": "...",
  "scope": {"includes": ["..."], "excludes": ["..."]},
  "permissions": {"write": ["internal/tasks/store*.go"], "forbidden": []},
  "interfaces": [{"name": "...", "kind": "provides|consumes", "description": "...", "ref": "SDD-002"}],
  "dependencies": [{"sdd": "SDD-000", "requires": "finalized"}],
  "guidelines": [{"path": ".forgia/dev-guide/coding-conventions.md", "sha256": "<hex>", "applies": "..."}],
  "inputs": [{"ref": "fd:/permissions/write#covering", "sha256": "<hex>"}],
  "acceptance": [{"id": "AC-1", "text": "...", "verification": "test|review|inspection|demo"}],
  "verification": {
    "environment": {"os": ["linux", "darwin"], "toolchains": [{"name": "go", "version": "1.25.14"}], "notes": ""},
    "commands": [{"id": "unit", "run": "go test ./internal/tasks/...", "expect": "exit 0"}],
    "required_tests": [{"id": "T-1", "level": "unit", "what": "..."}]
  },
  "escalation": [{"when": "a file outside permissions.write must change", "route": "designer", "action": "stop and report"}],
  "limits": {"max_attempts": 3}
}
```

`route` is `executor` (implementation defect), `designer` (contract defect) or
`human` (decision not delegated). `inputs` is computed by Forgia and rejected if
a client supplies a value that differs from the computation.

### 3. Pair rules

- JSON is authoritative for identity and operational fields; Markdown only for
  prose outside generated blocks.
- Forgia writes the Markdown: frontmatter `id`, `title`, `schema` (plus `fd` for
  SDDs), the client's rationale body, and one generated block per operational
  field between `<!-- forgia:generated <field> -->` and
  `<!-- forgia:end <field> -->`, rendered deterministically. A paired Markdown
  needs no legacy heading set; the client's rationale must not contain generated
  markers.
- **Write protocol** (one vault lock, Store primitives of SDD-001):
  - *create*: make the folder (`Mkdir`), create `.<ID>.md.pending`, create the
    JSON binding the pending digest (create-only), rename the pending file to
    `<ID>.md` (no-replace), then create `lifecycle.json` with status `planned`.
  - *update*: create `.<ID>.md.pending`, replace the JSON (`expected_revision`),
    then atomically replace `<ID>.md` with the pending file (`RenameReplace`
    with the expected digest of the current Markdown).
  - Recovery runs only under the lock, in `forgia contract repair` and at the
    start of any write to that pair; reads only report `pair_pending`. A pending
    file whose digest equals the JSON binding is renamed into place (roll
    forward); a pending file not bound by the JSON is removed as Forgia's own
    temporary file (roll back); a missing `lifecycle.json` is read as `planned`
    and created by the next lifecycle write. The previous Markdown is never lost
    before the JSON commits.
- `contract_update` requires `expected_revision` of the JSON and a currently
  bound pair. If the Markdown was edited by hand (`pair_unbound`), the caller
  must also pass `expected_markdown_revision` equal to the current Markdown
  revision to acknowledge replacing that edit.
- Validation reports, each with rule ID, location and repair: `pair_missing`,
  `pair_identity`, `pair_unbound`, `pair_block_drift`, `pair_block_missing`,
  `pair_block_unknown`, `pair_pending`, schema errors with JSON Pointers. Every
  result includes the limitation that prose outside generated blocks is not
  semantically compared.

### 4. Pins, staleness and invalidation

Pins (`inputs`) are recomputed on every contract write:

| Source | Pinned by | Pin value |
|---|---|---|
| Parent FD write patterns that cover this SDD's write patterns | every SDD | canonical digest of the covering subset |
| Parent FD `/permissions/forbidden` | every SDD | canonical digest |
| Constitution (`.forgia/constitution.md`) | every FD and SDD | file digest |
| Each declared guideline (architecture slot, context, dev-guide or any vault file) | the declaring contract | file digest |

- The deny policy is not pinned: it is evaluated live on every validation and
  every store access, and it can only remove effective permissions.
- A contract is **stale** when a pin no longer matches. Staleness is computed,
  never written: a rule change rewrites nothing. Only contracts pinning the
  changed source become stale. Adding an FD write pattern that covers nothing in
  an SDD leaves that SDD valid; adding an FD forbidden pattern makes all its
  SDDs stale (conservative, documented).
- An FD is stale when its constitution or guideline pins changed. A stale FD
  blocks `contract_create` of SDDs and the FD `approved` transition. A stale SDD
  blocks `ready`, `contract_export` and `attempt_open`. Repair: review, then
  `contract_revalidate`, which re-pins and yields a new contract revision.
- Finalized SDDs and archived items are exempt: they record the revision and
  pins they consumed and are never re-evaluated.

### 5. Permission narrowing

- **Grammar** (contract permissions only): root-relative, `/`-separated
  segments. A segment is a literal, `*`, `*<suffix>` (for example `*.go`) or
  `**`. Literals and suffixes use characters other than `*?[]{}\` and `/`. `*` matches one or more characters other than `/`; `**` matches zero or
  more whole segments, so `a/**` matches `a` and `a/b/c`. No `..`, `.`, empty
  segments, absolute paths or backslashes.
- **Coverage** of child pattern c by parent pattern p is decided by dynamic
  programming over segments: literal by equal literal, `*` or `*sfx` when the
  literal ends with `sfx` and is longer; `*` by `*`; `*s2` by `*` or by `*s1`
  when `s2` ends with `s1`; a child `**` only by a parent `**`; a parent `**`
  consumes any child segment sequence. Anything not proven is not covered. The
  rule is sound for this grammar; property tests compare it with brute-force
  matching on generated paths (including `*.go` vs `*o`, `*b` vs `ab`,
  `a/**` vs `a`, `**/x` vs `x`, `*` vs `**`).
- **Effective permissions** = `write` minus `forbidden` minus the project deny
  policy. Forbidden always wins; a path in both is forbidden.
- **Narrowing rule**: every SDD `write` pattern must be covered by at least one
  FD `write` pattern; the SDD's effective forbidden set is its own list united
  with the FD list (inheritance is automatic, no exact-string rule). Failure is
  `permission_widening` naming the pattern and the parent patterns compared.
- **Deny policy**: Forgia never claims a grant overrides deny. Validation warns
  (`permission_denied_by_policy`) when a literal write pattern is fully denied,
  and the export bundle lists the deny write patterns in effect. Contract globs
  are anchored and segment-wise; the deny matcher keeps its own semantics
  (basename match, `!` exceptions); the two are never mixed in a proof.
- Permissions are declarations for the external execution environment; Forgia
  does not enforce them at execution time.

### 6. Lifecycle

Only planning statuses are stored (`lifecycle.json`, one file, `expected_revision`,
append-only `history` of `at`, `from`, `to`, `actor`, `reason`,
`contract_revision`). Execution statuses are **derived from records**, so there
is no multi-file status to keep consistent.

FD stored statuses: `planned`, `approved`, `rejected`, `abandoned`,
`closed`. FD derived statuses: `in-progress` (approved and any SDD has an
attempt), `complete` (approved, every planned SDD finalized or cancelled,
active or archived). `closed` requires `complete`.

SDD stored statuses: `planned`, `ready`, `cancelled`. Derived, in precedence
order: `finalized` (valid finalization exists), `accepted` (an accepted
decision bound to the current contract revision), `in-progress` (any committed
attempt), otherwise the stored status.

**Bound approvals.** `approved` (FD) and `ready` (SDD) store the
`contract_revision` they were granted for. When the current contract revision
differs, the effective status is `planned` with the flag `approval_stale`; every
guard that requires `approved` or `ready` (`contract_create` of an SDD,
`ready`, `contract_export`, `attempt_open`) requires it bound to the current
revision. A contract change therefore always needs a new approval or readiness
transition by a non-planning actor. As in v0.8, creating an SDD requires a
reviewed and approved parent FD.

| Transition | Guard |
|---|---|
| SDD `planned → ready` | pair valid, not stale, FD `approved` bound to its current revision and not stale; records `ready` for the current SDD revision |
| SDD `ready → planned` | no committed attempt |
| SDD `planned → ready` again after a contract change | allowed with attempts present; binds the new revision |
| SDD `planned/ready → cancelled` | not finalized; open attempts must be decided first |
| FD `planned → approved` | pair valid, not stale, reviewer (actor and optional review reference with SHA-256) recorded in the `lifecycle.json` history entry, actor differs from FD author; records the approved revision |
| FD `approved → closed` | derived `complete` |
| FD `planned/approved → rejected/abandoned` | no SDD finalized |

A contract update after acceptance returns the derived status to `in-progress`
because the acceptance no longer matches; a new attempt is required. After
`finalized`, contract updates are refused.

Status in listings: `fd_list`, `sdd_list` and `forgia status` show paired items
with `layout: "paired"` and their effective status (paired SDD values `ready`,
`accepted`, `finalized` appear only on paired items; the legacy `sddStatuses`
enum used by legacy updates is unchanged). Board sync handles FDs only and keeps
the FD vocabulary (`in-progress` and `complete` map as today). Because paired Markdown
carries no status, `WORKLOG.md` frontmatter mirrors `status` for Obsidian
dashboards; it is a view.

**Mode separation.** `lifecycle_set` is not available in authoring mode, so a
planning run cannot approve an FD or mark an SDD ready. The planning change
report treats as a gate change, with the existing gate warning: any created or
modified `lifecycle.json` (except one created with status `planned` by
`contract_create`), record or finalization; and any change to the contract of
an FD whose stored status is `approved` or an SDD whose stored status is
`ready`. Bound approvals make such a change ineffective until re-approved; the
warning makes it visible.

### 7. Attempt records

All record files are created once and never replaced. Each write appends no
other authoritative file; `WORKLOG.md` is a view.

**Idempotency.** Every record stores `payload` (the client's JSON, canonical,
including identifiers such as `attempt` and `round`) and `recorded_at` (server
UTC clock, RFC 3339). The identical-payload check runs **before** every other
guard: when the target record exists and its canonical payload equals the
request, Forgia returns the existing record (with the original `recorded_at`)
and changes nothing. A different payload for an existing record is `conflict`.
A client that lost a response repeats the same request.

**attempt_open**(fd, sdd, attempt_id, contract_revision, bundle_sha256?,
supersedes?, actor): IDs match `[a-z0-9][a-z0-9._-]{0,63}`. Guards: current
contract revision equals `contract_revision`; pair valid and not stale; stored
status `ready` bound to the current contract revision (derived statuses never
satisfy this guard); no undecided attempt exists (one
attempt at a time); no accepted decision bound to the current revision; total
attempts below `limits.max_attempts`; `supersedes`, if given, names the latest
decided attempt; `bundle_sha256`, if given, equals the recomputed bundle.
Writes, in order: `contract/` byte copies of the SDD JSON and Markdown and of
the parent FD JSON and Markdown, `bundle.json`, then `attempt.json` as the
commit marker. A directory without `attempt.json` is incomplete: it is invisible
to reads, a repeated identical open completes it, and `forgia attempt repair`
removes it (Forgia's own uncommitted files) when the open cannot complete, for
example after a contract change. Archiving refuses an SDD with an incomplete
attempt directory.

**Bundle** (`forgia.bundle/v1`, canonical JSON, no timestamps, deterministic):
`fd`, `sdd`, `contract_revision`, `markdown_sha256`, `contract` (parsed SDD
JSON), `fd_contract_revision`, `effective_permissions` (write, forbidden incl.
inherited, deny write patterns in effect), `guidelines` and `pins` with
digests, `dependencies` with their resolution (active or catalog item
revision). Guideline contents are not embedded; the executor reads them at the
code revision. `contract_export` returns exactly these bytes or a
`precondition_failed` repair list.

| Operation | Allowed when | File |
|---|---|---|
| `attempt_report` (executor) | attempt committed, no report, no decision; `contract_revision` equals the consumed one | `executor-report.json` |
| `attempt_review` (reviewer) | report exists, no decision; `round` = existing rounds + 1; binds report SHA-256; reviewer actor name differs from executor actor name | `review-NN.json` |
| `attempt_decide` rejected | no decision; any time (also without report, for a crashed or abandoned executor; `reason` required) | `decision.json` |
| `attempt_decide` accepted | no decision; report outcome `delivered`; latest review verdict `accept` bound to that report | `decision.json` |
| `sdd_finalize` | latest accepted decision whose consumed revision equals the current contract revision; no finalization | `finalization.json` |

Fields:

- Executor report: `attempt`, `contract_revision`, `actor`, `outcome`
  (`delivered`, `failed`, `blocked`), `code_revision` (`vcs`, `commit`, `dirty`),
  `changes[]` (`path`, `change`, `sha256?`), `environment` (os, arch,
  toolchains), `tests[]` (`id`, `command`, `result` pass/fail/not-run,
  `evidence`), `criteria[]` (acceptance ID, claim met/not-met/not-verified,
  evidence), `decisions[]` (`what`, `why`), `missing_evidence[]`,
  `deviations[]`, `problems[]`, `escalations[]` (`when`, `route`, `status`),
  `artifacts[]` (`uri` with scheme `https` or vault-relative `path`, `sha256`,
  `description`).
- Review: `attempt`, `round`, `actor`, `reviewed` (consumed contract revision,
  code revision, executor report SHA-256), `verdict` (`accept`,
  `changes-required`, `reject`), `criteria[]`, `tests_rerun[]`, `findings[]`,
  `independence`.
- Decision: `attempt`, `decision`, `actor`, SHA-256 bindings to report, reviews,
  code revision and contract revision, `human_approval` (boolean claim),
  `reason`.
- Finalization: `attempt`, `decision_sha256`, `contract_revision`, `actor`,
  `retrospective` (`worked`, `didnt_work`, `suggestions`, at least one
  non-empty).
- Actors: `{kind: human|agent|service, name, model?, harness?, session?}`.
  Every record carries `attestation: "recorded-claim"`. Forgia does not verify
  identity; independence checks compare declared names only.
- Paths in records pass the store's relative-path rule. Text fields are checked
  with a string-based secret scan (`guardrails.ScanText`, added by SDD-004 next
  to the existing file scanner) and rejected with `policy_denied` naming the
  field; evidence that trips the scanner is referenced as an artifact instead.
- `forgia mcp serve --role executor|reviewer|coordinator` (optional, ordinary
  mode) restricts the whole catalog: `executor` gets read tools
  (`*_get`, `*_list`, `contract_validate`, `contract_export`) plus
  `attempt_report`; `reviewer` gets the same read tools plus `attempt_review`;
  `coordinator` gets everything. Without the flag every tool is available.
  Documented as a convenience, not a security boundary.

**WORKLOG.md** is regenerated after each record write: frontmatter (`id`, `fd`,
`status`), `## Work Log`, then per attempt `### Attempt <id>` with Agent,
Decisions, Output, Review and Decision subsections, and `### Retrospective` from
the finalization. A stale view is reported (`view_stale`) and repaired by the
next write or `forgia attempt render`. Records are authoritative.

### 8. Archive

**Store extensions** (SDD-001) are prerequisites. All are policy-checked,
root-bound and refuse symlink components; each has a fault-injection point:

- `CreateStream`: exclusive create from a reader with size limit, fsync and
  digest verification against an expected SHA-256;
- `OpenRead`: read handle (`io.ReaderAt`, size) on a regular file with a limit;
- `Remove`: remove a regular file whose digest equals an expected SHA-256;
- `RemoveEmptyDir` and `Mkdir` (mode 0700, parents as today);
- `RenameNoReplace`: move inside the vault, failing if the target exists;
- `RenameReplace`: atomic replace of an existing target whose digest equals an
  expected SHA-256 (rename(2) after the check, under the vault lock; a writer
  that bypasses the lock can still race the check, an accepted limitation shared
  with v0.8 `Replace`);
- `WithNamedLock`: the existing flock mechanics on a second fixed lock file
  (`archive/.archive.lock`), independent of the vault lock.

Mutations remain unix-only (darwin, linux); other platforms return the existing
unsupported-platform error for every mutation and a build test covers the stub.
Extraction outside the vault (`archive extract --to DIR`) is performed by
`internal/archive` through an `os.Root` bound to the newly created target
directory, never through the vault store.

**Items and revisions.** An archive item is a completed paired SDD (folder
including attempts, records and views), a closed paired FD (FD files and
lifecycle; its SDDs are separate items), or a closed legacy FD (its
`fd/<ID>.md`, slugged `fd/<ID>-*.md` files including threat models, and every
regular file in `sdd/<ID>/` not starting with `_` or `.`). Item revision =
SHA-256 of the canonical manifest `{kind, id, fd?, files: [{logical_path,
sha256, size}]}` sorted by path. Identity syntax: `fd:FD-3fa2@<rev>`,
`sdd:FD-3fa2/SDD-001@<rev>`, `legacy-fd:FD-0007@<rev>`.

Packable only: paired SDD derived `finalized` (or stored `cancelled`) with no
undecided or incomplete attempt; paired FD `closed`, `rejected` or `abandoned`
whose SDDs are all packable and archived or packed in the same transaction;
legacy FD `closed`, `rejected` or `abandoned` whose SDD files all have status
`done`, `cancelled` or `failed`, with exactly one FD file declaring the ID. Anything
else is refused with the list of blockers. Current rules (constitution, policy,
architecture, contexts, dev-guide, templates) are never packed. Files denied for
read are never packed (refusal, not silent omission).

**Catalog and resolution.** ZIP member names are
`<item_revision>/<logical_path>`, so two revisions of one identity never share a
name, a repack keeps names unchanged, and the duplicate-name rule applies to
these names. Every pack has an immutable index (`pack-index`: pack SHA-256 and
size, members with member name, logical path, SHA-256 and size; at most 2,000
members, which keeps the index well under the 2 MiB document limit). Every item
has an immutable catalog item file. Resolution of an item: read its catalog
item, then find each file digest in the indexes under `packs/`; any member
that verifies resolves it. An index whose pack is missing or does not match the
recorded size and digest is skipped with a warning, reported by
`archive verify` and handled by `archive recover`. No mutable catalog exists,
so concurrent packing touches disjoint files.

**Release indexes** (`releases/<name>.json`, created once): `release`,
`summary`, `items[]` of `{identity, item_revision}`; every item must resolve at
creation. Many releases may cite one item revision; one pack may serve many
releases. A generated `<name>.md` summarizes it.

**Transaction.** Archive maintenance commands take `archive/.archive.lock`
(flock, waits up to 15 s, then `conflict`) for their whole run, so pack,
repack and recover never interleave; the vault lock is taken only for the short
plan and commit steps, so ordinary writers are not blocked during the build.

| Journal state | Next step | Recovery (`forgia archive recover`) |
|---|---|---|
| `planned` (items, file digests, pack name, prune flag) | build pack in `tmp/<txn>/` | remove `tmp/<txn>/` (Forgia's own temporary files); mark `aborted` |
| `built` (pack digest recorded) | under vault lock: verify sources unchanged, no-replace rename into `packs/`, fsync, reopen and verify all members | if the pack is in `packs/` and verifies, continue; if it fails verification, move it to `quarantine/` and mark `aborted`; if still in `tmp/`, re-verify and continue |
| `published` | create pack index (commit marker), then catalog item files (identical existing items are accepted) | create missing index and items |
| `committed` | if prune: for each active file, remove only if its digest equals the catalogued digest; then remove empty directories | continue pruning; already removed files are fine |
| `done` / `aborted` | none | none |

- Journals are replaced with `expected_revision` at each transition and kept
  (small) as history. A `pack` that finds an unfinished journal refuses and asks
  for `recover`. Items already catalogued with the same revision are skipped;
  a different revision for an identity that is still active is a new item.
- `forgia archive repack` uses the same journal with kind `repack`:
  `planned` (source packs, target member lists) → `built` → `published` (new
  packs and indexes, verified) → `retiring` (for each old pack: move its index
  to `retired/` first, then the pack) → `done`. Recovery: `planned`/`built`/
  `published` rows as for pack; in `retiring`, an old index already in
  `retired/` whose pack is still in `packs/` is completed by moving the pack;
  a pack left in `packs/` without an index is ignored by resolution and moved to
  `retired/` by recover. Because the index moves first, no index in `packs/`
  ever points to a retired pack. Retired packs are never deleted by Forgia.
- An index under `packs/` whose pack is missing (outside these transactions,
  for example a manual move) is moved to `quarantine/` by recover and reported.
- Forgia deletes only: its own `tmp/<txn>/` and pending files, incomplete
  attempt directories (no `attempt.json`) via `forgia attempt repair`, empty
  paired folders left by an interrupted create via `forgia contract repair`,
  and pruned active files whose catalogued copies verified. Nothing else.
- Lock order is always the archive lock, then the vault lock, never the
  reverse; `archive/` is created before the archive lock is opened. Recovery
  finishes unfinished journals before handling packs without an index.
- Pack production is not promised to be byte-reproducible; integrity rests on
  member digests and the pack digest in the index.

**ZIP safety.** Reading rejects absolute names, `.` or `..` segments,
backslashes, drive letters, duplicate or case-insensitively duplicate names,
non-regular entries, symlinks, encrypted entries, more than 2,000 members,
members over 32 MiB, totals over 1 GiB and compression ratio over 1,000. Pack
creation applies the same limits before commit (a large set is split into
several packs). `forgia archive extract --to DIR` requires that `DIR` does not
exist and that its parent exists and is not a symlink; it extracts into `DIR`
created with mode 0700, verifies every digest, and on failure removes only what
it created. `archive_get` and `extract` re-check the current read policy for
each logical path.

**After prune.** Active read tools report only active items. `contract_get`,
`fd_get` and `sdd_get` for an archived ID return `precondition_failed` with the
catalog identity and `archive_get` as repair. `forgia status` shows archived
counts. Dependency checks (`requires: finalized`) and FD `complete` consult the
catalog. ID allocation consults active folders, legacy files and the catalog,
so archived IDs are never reused.

Compression reduces active-vault noise only. It does not shrink Git history and
does not synthesize reusable knowledge; documentation says so.

### 9. CLI and MCP surface

CLI (every command supports `--json`; updates require `--expected-revision`;
inputs are JSON files or stdin):

| Command | Purpose |
|---|---|
| `forgia contract create\|update\|show\|validate\|export\|revalidate\|repair` | pairs |
| `forgia lifecycle show\|set` | stored transitions |
| `forgia attempt open\|report\|review\|decide\|show\|list\|render\|repair` | records |
| `forgia sdd finalize` | finalization |
| `forgia archive pack\|verify\|resolve\|extract\|recover\|repack` | archive |
| `forgia archive release create\|show` | release indexes |

`forgia validate` also validates paired documents and gains `--json`; legacy
behavior is unchanged.

MCP (`forgia_vault_*`); nested JSON arguments (`contract`, `payload`) are
validated by the schemas, top-level arguments keep the strict allow-list:

- Authoring and ordinary: `contract_create`, `contract_get`, `contract_update`,
  `contract_validate`, `lifecycle_get`. The authoring catalog grows from 15 to
  20 tools.
- Ordinary only: `lifecycle_set`, `contract_export`, `contract_revalidate`,
  `attempt_open`, `attempt_report`, `attempt_review`, `attempt_decide`,
  `attempt_get`, `attempt_list`, `sdd_finalize`, `archive_resolve`,
  `archive_get`, `release_get`. Archive mutation is CLI-only.
- Legacy tools on paired IDs: reads include paired items (`layout: "paired"`);
  `fd_update`, `sdd_create`, `sdd_update` and legacy `validate FD-x` on a paired
  ID return `precondition_failed` pointing to the contract tools.
- New error code `precondition_failed` with `details[]` of `{rule, path,
  message, repair}`. Existing codes and envelopes are unchanged.

## Compatibility and migration from v0.8.0

- No existing file is rewritten and no legacy document is converted. Legacy
  reads, writes, validation, status and board sync behave as in v0.8.0, and the
  legacy Work Log rule still applies to legacy SDDs.
- Paired features are opt-in through `contract_create`. Both layouts coexist;
  a vault with paired features must not be written by v0.8 binaries.
- Closed legacy features can be archived as they are, Work Logs preserved
  verbatim. No attempt records are synthesized for old tasks.
- Converting an in-flight legacy SDD is out of scope; the migration guide
  explains finishing it in the legacy format or re-planning it as a new paired
  feature referencing the old one.
- Schemas ship in the binary; existing vaults need no new files.
  `authoring_context` also returns the v1 contract schemas (within its 2 MiB
  budget).
- Clients pinning the 15-tool authoring catalog must accept five new tools.
- Version **0.9.0**: additive commands, tools and error code; no removal.
  v0.8.0 and its tag are untouched.

### Work Log transition (decision for the PO)

Constitution principle 3 requires a completed Work Log before an SDD closes. For
paired SDDs, the Work Log is `WORKLOG.md`, generated from immutable records,
with the template's Agent, Decisions, Output and Retrospective content; the
finalization requires a retrospective. This meets the existing text **by
interpretation**; Gate 1 records the interpretation for the PO. A clarifying
amendment ("execution records or Work Log") is a separate change requiring the
project's explicit consensus and versioning (principle 4); this FD does not
depend on it. Method texts (`fd-verify`, `fd-close`, `fd-feedback`,
`fd-status`, `sdd-status`) learn to read records for paired SDDs.

## Planned SDDs

One writer per checkout; each SDD is reviewed by an agent independent from its
implementer before the next one that depends on it starts.

1. **SDD-001: store extensions** — `internal/vault` primitives of section 8,
   platform stub build test. Precedes all others.
2. **SDD-002: contract core** — `internal/contract`: contract, lifecycle and
   bundle schemas, schema validation with the pinned library, canonical JSON,
   pair rendering and write protocol, pins and staleness, permission grammar and
   coverage with property tests, lifecycle rules over the `Derived` seam (with a
   stored-status implementation), bundle computation, error code.
3. **SDD-003: contract surfaces** — paired listing and identity (native and
   legacy readers, allocator, duplicates), legacy-tool refusals, MCP contract and
   lifecycle tools, `forgia contract`, `forgia lifecycle`, `forgia validate
   --json`, planning gate detection for lifecycle and records, provider
   registration seam (`recordsTools()`, `archiveTools()` in their own files, and a
   catalog test computed from per-file lists). Owns the gate-rule changes in
   `internal/planning/snapshot.go`.
4. **SDD-004: attempt records** — `internal/records`, record schemas, rules of
   section 7, `WORKLOG.md`, `forgia attempt`, `forgia sdd finalize`, `--role`,
   tools in `vault_provider_records.go`, CLI in `cmd/forgia/cmd/attempt.go`,
   string secret scan `guardrails.ScanText`, the records implementation of
   `Derived` and its wiring in `mcp` and `cmd`.
5. **SDD-005: archive core** — `internal/archive`: archive schemas, items and
   manifests, packing, indexes, catalog, releases, journal and recovery, repack,
   verify, resolve, extract (zip64 accepted when within limits), ZIP safety,
   fault injection through an internal step hook interface, the catalog
   implementation of `Derived` and its wiring.
6. **SDD-006: archive surfaces** — `forgia archive` commands
   (`cmd/forgia/cmd/archive.go`) and MCP read tools
   (`vault_provider_archive.go`); planning snapshot treatment of packs.
7. **SDD-007: documentation, methods, example and demonstration** — README,
   Getting Started, CLI and MCP references, examples, migration, architecture,
   CONTRIBUTING import graph, release notes, method texts and templates, site
   smoke page list, the scripted full demonstration, and the
   `Forgia-Labs/getting-start` update verified against the delivered binary.

The SDDs run sequentially: SDD-005 depends on SDD-004 because packability uses
the derived `finalized` state from `internal/records`. The registration seam
keeps their MCP and CLI files disjoint, so each stays a small, reviewable change.

**Planning snapshots** (SDD-006, after SDD-003 changed the gate rules in the
same file): files under `.forgia/archive/packs/`, `retired/`, `quarantine/` and
`tmp/` are recorded by path, size and modification time only (packs are
immutable and verified by their indexes); every other file keeps content
hashing. A vault whose only large
content is packs no longer exceeds the 256 MiB budget. The 20,000-file limit is
unchanged and documented; pruning keeps active file counts bounded.

## Acceptance and verification

Gate 2 requires all of the following, evidence in attempt records where the
binary is available and in the coordinator checkpoint:

1. **Full sequence with the real binary** (scripted, CLI and MCP, isolated temp
   project): create an FD pair, approve it, create two SDD pairs and mark them
   ready; validate; reject a block edit
   (`pair_block_drift`), an unbound rationale edit (`pair_unbound`) and a stale
   `expected_revision` (`conflict`); reject an SDD widening permissions; open an
   attempt, record a failed report with a designer escalation, reject it; update
   the contract; show that `attempt_open` is refused until the SDD is marked
   ready again; open a superseding attempt; deliver, review, accept; refuse a
   finalization after a further contract change, then finalize without drift;
   archive with `--prune`; create two release indexes citing the same item
   revision; resolve it through both; read it, including the superseded consumed
   contract snapshot, from a new MCP session in a new process with digest checks.
2. **Compatibility**: a copy of a v0.8.0 vault fixture (legacy YAML SDD,
   duplicate IDs, slugged names, threat model) stays byte-identical and gives
   identical `status`/`validate` output after every read command and every
   refused write of the new binary; the v0.8 test suites pass unchanged except
   the pinned tool-catalog lists.
3. **Idempotency and concurrency**: identical record resubmissions return the
   original record; differing ones conflict; two processes racing on
   `attempt_open`, `attempt_review` rounds, `lifecycle_set`, `contract_update` and
   `archive pack` yield exactly one winner and valid state.
4. **Crash recovery**: injected interruption at every Store primitive's
   fault point and every step of the pair create and update protocols,
   `attempt_open`, and each pack and repack journal state (including an index
   moved without its pack) recovers as specified, with no loss of active or
   archived content. Two revisions of one identity in one pack and across a
   repack resolve independently, and release indexes keep resolving after
   repack and retire.
5. **Corruption and traversal**: truncated packs, tampered members, tampered
   indexes and catalog items, traversal and dot-segment names, case-insensitive
   duplicates, symlink entries, zip bombs and an existing or symlinked extract
   target are rejected with precise errors; nothing is written outside targets.
6. **Staleness locality**: changing a guideline file stales exactly its
   declaring contracts; removing a covering FD write pattern stales the SDDs it
   covered and no others; changing the deny policy stales nothing and changes
   effective permissions; finalized and archived items stay valid.
7. **Permissions**: property tests of coverage against brute force, and the
   listed counterexamples.
8. **Mode separation and bound approvals**: authoring mode has no
   `lifecycle_set` or record tools; a planning run that writes `lifecycle.json`
   directly, or updates the contract of an approved FD or ready SDD, produces the
   gate warning; after such an update the effective status is `planned`
   (`approval_stale`) and export, `attempt_open` and SDD creation are refused
   until re-approval.
9. **Scale and limits**: 2,000 archived items across several packs resolve
   within the store limits; a 2,000-member pack index stays under 2 MiB;
   a vault with 300 MiB of packs keeps planning change detection active; each
   schema size and array limit is enforced.
10. **Gates**: Go 1.25.14 build, vet and full suite; Go 1.27.4 CI subset
    extended to the new packages; removed-commands gate; site generate and smoke
    with new pages; no network or model in any test; platform stub build.
11. **Docs and example**: every new command and tool documented in English with
    examples exercised by the e2e suite or site smoke; `getting-start` smoke
    passes in CI against the released 0.9.0 binary.
12. **Review**: each SDD reviewed by an agent independent from its implementer;
    the coordinator records acceptance separately from delivery. No human
    signature is attributed.

## Constraints and non-goals

- No execution, dispatch, scheduling, sandbox or agent selection in Forgia.
- No identity verification or signatures; attribution is a recorded claim.
- No automatic conversion of legacy documents, no synthesis of evidence or
  knowledge, no Git history rewriting, no remote storage.
- Forgia deletes only its own temporary and uncommitted files (section 8 list)
  and verified pruned files.
- Records and archives never contain files denied for read by the project policy.
- Public documentation and examples are generic, with no private consumer names.

## Risks

- **Dependency**: one new third-party module; pinned, license and toolchain
  checks in SDD-002, `go mod tidy` commit.
- **Lock contention**: plan and commit hold the vault lock briefly; ordinary
  writers may see `vault is locked` during a commit; documented.
- **Two-file writes**: pairs, attempt directories and views are not atomic
  across files; pending files, commit markers and idempotent repetition make
  every intermediate state detectable and recoverable.
- **Mixed binaries**: v0.8 binaries cannot see paired features; documented, and
  duplicates are detected by v0.9.
- **Attribution**: an ordinary-mode client can call any record tool unless the
  optional role flag is used; records are claims and documentation says so.

## Review state

Revision 4, 2026-12-05. Review history (all independent Gate 1 reviews by AI
agents; reports kept by the coordinator):

- Revision 1 (`d4eec083…9350`): CHANGES REQUIRED, 13 blocking, 14 notes.
- Revision 2 (`fd807f85…cb31`): 11 of 13 resolved; CHANGES REQUIRED, 5 new
  blocking (store primitives and create protocol, bound approvals, ZIP member
  names, repack recovery, SDD order), 13 notes.
- Revision 3 (`a5b6c1b8…5859`): BLOCK-1, 3, 4 resolved; CHANGES REQUIRED, 2 new
  blocking (`attempt_open` accepted derived `in-progress` instead of a bound
  `ready`; derived state needed below the packages computing it), 9 notes.

Revision 4 fixes both (bound `ready` guard, diagram and acceptance step; the
`Derived` seam) and the FD-level notes (lock order, deletion list, FD copies in
the layout, reviewer location, approval in the sequence, accepted TOCTOU
limitation). SDD-level notes are carried into the SDDs. An independent Gate 1
review is required before any SDD is generated.

Gate 1 **passed for revision 4** on 2026-12-05: **PASS WITH NOTES**, no blocking
findings, by an independent Claude Sonnet reviewer (AI) separate from the
author. The reviewed document had SHA-256
`037a804644127cb23c0e5cc78431dd9de42b6b6b3f3c21a56e6a5906dc64779d`; the
coordinator checked that hash before applying this review metadata. This is not
a human signature, implementation verification, Gate 2 or release approval.

Coordinator decisions on the review notes, binding for the SDDs:
`attempt_open` also requires the parent FD `approved` and bound to its current
revision (note O-4); listings show `in-progress` with the `approval_stale`
flag for an SDD with prior attempts and a stale approval (O-3); `Derived`
returns primitive types and includes catalog identity lookup (O-2); FD
`closed` is tested with fakes until SDD-004 wires records (O-1); an SDD
archived while its FD is active counts as finalized (O-6); remaining notes
are assigned to the SDDs named in the review.

Coordinator refinement during SDD review (2026-12-05, recorded without changing
the reviewed design text above): pair creation writes `lifecycle.json` first
(status `planned`, author entry) and the contract JSON last as the commit
marker; Repair rolls back an uncommitted create and never invents an author for
a committed pair whose `lifecycle.json` was deleted externally. This supersedes
"created by the next lifecycle write" in sections 3 and 6 as a stricter,
fail-closed refinement. SDD-002 is split into SDD-002A (foundation), SDD-002B
(permissions and pins) and SDD-002C (lifecycle and bundle).

Further refinements accepted at SDD review (2026-12-05): an FD is `complete`
only when every planned SDD is finalized or cancelled **and at least one is
finalized**; an SDD can be created only for an ID listed in the FD's
`planned_sdds`, so adding an SDD is an FD contract change that requires a new
bound approval; terminal items (FD `closed`/`rejected`/`abandoned`, SDD
`cancelled`) are exempt from staleness like finalized and archived items.

The coordinator acknowledges an ordinary-mode MCP tool `contract_repair`
(the same operation as `forgia contract repair`) as a refinement of section 9;
the ordinary catalog then lists 20 tools after SDD-003.

Refinements accepted at SDD-004 review (stricter than section 7, coordinator
acknowledged): `supersedes` is required whenever a committed attempt exists;
an `accepted` decision requires the decider's name to differ from the
executor's; after acceptance, a stale pin forces `contract_revalidate` and a new
attempt before finalization; the secret scan matches on token boundaries, so a
secret glued to a word character is not detected in free text (documented and
tested as a limitation).

Decisions at SDD-005 review (2026-12-05): SDD-005 is split into SDD-005A
(archive read side) and SDD-005B (archive transactions). Archive schemas may
list up to 2,000 array items. Hash-heavy archive reads run under the archive
lock only. Prune removes SDD items before FD items in one run. A member whose
deflate ratio exceeds 1,000:1 is stored uncompressed. The catalog `sequence`
is assigned at plan time under the archive lock, which is equivalent to
assignment at catalog commit. SDD-006 owns the archived-ID refusals and the
archived counts in files that SDD-003 created.
