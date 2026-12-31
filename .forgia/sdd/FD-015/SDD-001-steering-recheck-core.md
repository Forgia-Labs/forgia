---
id: "SDD-001"
fd: "FD-015"
title: "Steering recheck core: record, validation and read projection"
status: done
revision: 1
fd_revision: 5
agent: ""
assigned_to: "forgia-092-contracts"
created: "2026-12-30"
started: ""
completed: "2026-12-30"
tags: [go, records, contract, steering, verification]
---

<!-- Legacy layout, like the SDDs of FD-012.
SDD review: PASS by codex-coordinator, independent of the SDD author, on
2026-12-30. Reviewed source SHA-256:
e242a4eebfdff58f6a7d209270cd68bb72d3fb790c183d83e46ba5dfdac9f51c.
G1 to G12, X1 to X3, scope lock, pinned references and Forgia validation checked.
Execution notes under Constraints clarify read integrity and exact retries. -->

# SDD-001: Steering recheck core: record, validation and read projection

> Parent FD: [[FD-015]], revision 5, approved at Gate 1 for the recheck core
> only. Reviewed FD content SHA-256:
> `dd7c7b09ad974f8908cd7c6eb55bf01a7585d6ab7b99574d61c0a4f37fad82b4`.
>
> Sources, pinned (condition 1 of the approval):
> `.forgia/fd/_proposals/FD-015-steering-contract-binding-r4.md`
> (`829c28f47f4b7fefafbd373167eed271ae982275deb356fc45aed9892da6f7f0`, "the source"),
> read with X1 to X3 and G1 to G12 of
> `.forgia/fd/_proposals/FD-015-r4-independent-review.md`
> (`5f93b2cc25fd1351d6f533b0772f9dfcfeba088a0989f138a5857287079ec4ac`, "the review") and
> `.forgia/fd/_proposals/FD-015-core-approval.md`
> (`93c280c1bd52ec0ef368f9a43a3538c4b70185ff6e18238229b213ec67087614`).
> Where the source disagrees with the FD or the review, the FD and the review
> prevail. Base: Forgia `c544e1e`.

## Scope

Add the recheck evidence of FD-015 as a library slice: the record
`forgia.steering-recheck/v1`, its validation on write and on load, the status
derived from it, and the projection `steering_verification` in the attempt
view. The steering selection is read through one port, `contract.SteeringView`;
tests supply a fixed selection and real guide files. The product binary keeps
`Env.Steering` `nil`, so the write is refused and no view gains a key.

Included (the "First SDD" column of the review):

- The port `SteeringView`, its value types, `StaticSteering`, the `Env` member,
  the phase grammar, validation of a resolved list, claims and the required
  set, and the changed verify-only set.
- The schema, the sixth record kind, the write operation with its guards.
- Loader, `Verify`, inventory, the `Derived` method and its six implementers.
- The status function, `steering_verification` in `Show`, the Work Log block.

Write scope. New files:

- `schemas/v1/steering-recheck.schema.json`
- `internal/contract/steering.go`, `internal/contract/steering_test.go`,
  `internal/contract/testdata/steering/**`
- `internal/records/recheck.go`, `internal/records/recheck_test.go`, new golden
  files under `internal/records/testdata/`
- `internal/archive/recheck_pack_test.go`, `internal/mcp/recheck_schema_test.go`

Edited files (X3 of the review):

- `internal/contract/derived.go`: the `Derived` method, `StoredOnly`, `Env.Steering`.
- `internal/records/ids.go`, `scan.go`, `types.go`, `read.go`, `errors.go`,
  `view.go`, `render.go`, `derived.go`, `inventory.go`, `verify.go`.
- The six implementers of `contract.Derived`, one method each: `StoredOnly`
  (`internal/contract/derived.go`), `records.Derived`
  (`internal/records/derived.go`), `stateDerived` (`internal/records/render.go`),
  `catalogDerived` (`internal/archive/derived.go`), `brokenDerived`
  (`cmd/forgia/cmd/derived.go`), `brokenDerived`
  (`internal/mcp/vault_provider_records.go`).
- `docs-site/content/docs/3.mcp/3.schemas.md`: one row for the new schema.
- Helper cases of the tests driven by `records.Kinds`:
  `internal/records/docs_test.go` (`validPayload`, `validRecord`),
  `internal/records/schema_test.go` (`validCases`, `invalidCases`),
  `internal/records/scan_test.go` (field-coverage table).
- Test doubles of `Derived`, one method each, compile only:
  `internal/contract/lc_helpers_test.go`, `internal/records/derived_test.go`,
  `internal/mcp/vault_provider_paired_test.go`.

Scope lock (condition 3 of the approval). Not edited: `evaluate` and the rest
of `internal/contract/validate.go`, `checks.go`, `pins.go`, `lifecycle.go`,
`bundle.go`, `writeRecord` and `writeSpec` in `internal/records/envelope.go`,
every existing schema, every CLI command, every MCP tool, role entry and
catalog count. Work that needs any of these stops and returns to Gate 1.

## Interfaces

### Record

Stored at `attempts/<attempt>/steering-recheck-<six digits>.json` (pattern
`^steering-recheck-([0-9]{6})\.json$`), canonical JSON plus a newline, at most
1 MiB (`MaxRecordBytes`). The schema is closed at every level.

```json
{
  "schema": "forgia.steering-recheck/v1",
  "fd": "FD-015", "sdd": "SDD-001",
  "recorded_at": "2026-12-30T10:00:00Z",
  "attestation": "recorded-claim",
  "sequence": 1,
  "payload": {
    "attempt": "a-1",
    "actor": {"kind": "agent", "name": "reviewer"},
    "reviewed": {"report_sha256": "<64 hex>", "contract_revision": "<64 hex>",
                 "code_revision": {"vcs": "git", "commit": "0123abc", "dirty": false}},
    "guides": [
      {"package": "pcb-example", "document": "cad-review-checklist",
       "path": ".forgia/steering/pcb-example/1.1.0/guides/cad/review-checklist.md",
       "sha256": "<64 hex>",
       "checks": [{"id": "CHK-1", "result": "pass", "evidence": "…"}]}
    ]
  },
  "bindings": {"artifacts": [{"path": "build/board.zip", "sha256": "<64 hex>"}]}
}
```

| Field | Rule |
|---|---|
| `payload.attempt` | existing `id` definition |
| `payload.actor` | `common.schema.json#/$defs/actor` |
| `payload.reviewed` | the three members of a review's `reviewed` |
| `payload.guides` | 1 to 500 entries; `package` and `document` use the existing `id` definition; `path` and `sha256` the existing definitions. There is no `ref` (X1) |
| `guides[].checks` | 1 to 500 entries; `id` is `itemId`; `result` is `pass`, `fail` or `not-run`; `evidence` is `text` |
| `sequence` | integer 1 to 99, written by the server |
| `bindings.artifacts` | 1 to 500 entries of `path` and `sha256`, written by the server |

The payload schema (`#/$defs/payload`) holds no `sequence` and no `bindings`,
so a client cannot supply them. Shared `$defs` are byte-identical to
`review.schema.json`.

### Kind and limits (`internal/records/ids.go`)

`KindSteeringRecheck Kind = "steering-recheck"`, appended to `Kinds`, so the
existing loop of `NewSchemas` compiles it. `RecheckFile(n)` formats the name.
`MaxRechecks = 99` per attempt (G2).

### Selection port and comparison (`internal/contract/steering.go`)

```go
type SteeringView interface {
    Resolved(ctx context.Context, s *vault.Store) (SteeringResolved, error)
    Installed(ctx context.Context, s *vault.Store, path string) (SteeringDocument, bool, error)
}
```

`SteeringResolved`, `SteeringPackage` and `SteeringDocument` carry FD-014's
field names by value. `StaticSteering` is a view over fixed values.
`Env.Steering` is the member; `nil` means no steering and `NewEnv` leaves it
`nil`. `CanonicalPhases` and `ParsePhases` are the phase grammar (`design`,
`implement`, `verify`, in that order, joined by `,`). `MaxGuidelineBytes` is an
exported name for the existing 8 MiB guideline limit, declared here.

`SteeringDrift(ctx, store, view, guidelines)` classifies the guideline records
under `.forgia/steering/` of one consumed bundle. Identity is package plus
document (X1); the version in a path is never compared.

| Result | When |
|---|---|
| not selected | the view is `nil`, or `pins_revision` is `""` |
| unknown | the view returns an error; the list fails `ValidateSteeringResolved` (schema name, `filter.phase` null, package and document entries consistent, clean paths, 64-hex digests, known phases in canonical order, no duplicate path or identity); `Installed` does not know a record's path |
| record `same` | the resolved document of the same identity has the record's digest and the bound document's phases |
| record `verify-changed` | another digest, and the record's `applies`, the bound document's phases and the selected document's phases are each exactly `verify` |
| record `rebind` | the identity is not in the resolved list; another digest with any other phase set; the same digest with other phases |
| set `rebind` | a resolved document that is unscoped in a claimed package, or carries a claimed scope, has no record (claims are read from what the bundle binds) |

The **changed set** is the `verify-changed` records, each with the selected
`package`, `document`, `path` and `sha256`. Selecting the originally bound
digest again makes the record `same`.

`SteeringVerification(drift, evidence, flags)` is the one status function
(G7). It is pure; `Show` and every later reader call it.

### Read seam (`contract.Derived`)

```go
// SteeringEvidence describes the recheck evidence of the latest attempt of an
// SDD for contractRevision. It is a deep read: it hashes reported artifacts.
SteeringEvidence(fd, sdd, contractRevision string) (SteeringEvidence, error)
```

`SteeringEvidence` is a struct of strings, integers and booleans declared in
`contract`: the latest attempt and its state; `Eligible` (the predicate of G1);
the report digest; `ArtifactsVerified`; `Invalid` (a recheck of that attempt
fails a load rule); and the valid rechecks in sequence order, each with its
guides (`package`, `document`, `path`, `sha256`, passed). `records.Derived` and
`stateDerived` call one function that performs its own deep load;
`StoredOnly` and `catalogDerived` answer empty; both `brokenDerived` return
their error. The five existing methods and their shallow load are unchanged.

### Write: `records.SteeringRecheck(ctx, tx, kit, PayloadRequest) (*Result, error)`

A dedicated function in `recheck.go`, built from `parsePayload`, `ScanPayload`,
`loadPairs`, `strictState`, `blockersError`, `buildRecord` and `finish`.
`writeRecord` is not used and not changed: its identical-payload step is keyed
by a target path, and here the path is unknown until the sequence is assigned.

1. Kit, FD and SDD identifiers, non-zero `Now`.
2. Payload schema and canonical form.
3. **Retry (G3).** Under the vault lock, every stored recheck of the attempt is
   compared with the canonical payload, `fd` and `sdd`. A match returns the
   stored record (`written: false`, its `sequence`) and nothing else runs. An
   identical payload is therefore never stored twice; a new result needs new
   evidence text. A different payload is a new record, never a conflict.
4. Secret scan (G10): `freeText[KindSteeringRecheck]` is
   `/guides/*/checks/*/evidence` and the actor texts.
5. Path rule (G10): each `guides[].path` passes `CleanRel`, lies under
   `.forgia/steering/` and passes `Store.CheckRead` (`path_invalid`,
   `policy_denied`).
6. Pairs and strict state; the attempt exists (`attempt_missing`,
   `attempt_incomplete`).
7. Guards, collected into one `precondition_failed`:

| Rule | Refused when |
|---|---|
| `recheck_not_eligible` (G1) | the SDD is finalized, or archived (`Derived.Archived`), or the attempt has a rejected decision |
| `sdd_cancelled`, `fd_terminal` (G1) | the SDD is cancelled; the parent FD is rejected, abandoned or closed |
| `not_latest_attempt` (G1) | another attempt has a higher sequence |
| `report_missing`, `report_not_delivered` (G1) | no report, or its outcome is not `delivered` |
| `attempt_outdated` (G1) | the consumed contract revision differs from the current SDD revision |
| `review_binding` | `reviewed.report_sha256`, `.contract_revision` or `.code_revision` differs from the stored report |
| `reviewer_not_independent` | `actor.name` equals the executor's name in the report |
| `duplicate_id` | a guide identity or `path` twice; a check `id` twice in one guide |
| `artifact_digest_mismatch` (G5) | a reported artifact with a `path` is missing, not a regular file within `MaxArtifactBytes`, or hashes to another digest; a denied path is `policy_denied` |
| `recheck_not_eligible` (X2) | no reported artifact has a `path` outside the `guidelines[].path` of the consumed `bundle.json`. A reported path that equals any consumed guideline path is a reading receipt: it is rehashed and does not count. A Git revision or a URI alone does not count |
| `steering_unselected` | no view, or no `pins.json` |
| `steering_unresolved` | the drift is unknown |
| `recheck_guide` | a guide is not a member of the changed set by `package`, `document`, `path` and `sha256`, or the file at `path` does not hash to `sha256` now (limit `MaxGuidelineBytes`) |
| `recheck_invalid` | a stored recheck of the attempt fails a load rule |
| `max_rechecks` (G2) | the attempt already holds 99 rechecks |

8. Server fields (G2): `sequence` is one more than the highest stored recheck
   of the attempt, starting at 1, assigned under the vault lock;
   `bindings.artifacts` lists every reported artifact with a `path`, receipts
   included, with the digest just verified, sorted by path.
9. Exclusive create, then the Work Log is regenerated.

A record may name part of the changed set and may carry `fail` and `not-run`;
it is stored as given. A recheck of an eligible verify-only guide is stored
also while another guide needs a rebind; the status then stays
`rebind-required`. A dirty or non-Git report is eligible when it has a verified
local artifact that is not a receipt.

### Load and verify (`internal/records/read.go`)

A recheck is valid when: (L1) it satisfies the schema and the size limit; (L2)
`fd`, `sdd` and `payload.attempt` equal its folder; (L3) `sequence` equals the
six digits of the file name and the numbers of the attempt are contiguous from
1; (L4) a delivered report is stored and the three `reviewed` values equal it;
(L5) the actor name differs from the executor's; (L6) `bindings.artifacts`
equals the artifacts with a `path` of the stored report; (L7) no duplicate
guide or check; (L8) at most 99 rechecks. All eight read record files only.

**Isolation (G4).** Rechecks are kept in their own lists on `attemptRec`. They
never enter `Reviews`, the decision bindings or `verifyChain`. A failed rule is
an error-severity issue `recheck_invalid` in a list of its own: `Verify`
returns it, `Show`, `List` and the inventory show it and report
`verified: false`, and the existing archive check therefore refuses to pack the
SDD (`records_unverified`). It is not part of `sddState.corrupt()`: report,
review, decide and finalize of the attempt and the five existing `Derived`
answers do not change. It refuses further rechecks and no status of that
attempt is `current`.

**Trust.** The records trust the completeness of the attempt directory, as
they do for review rounds. A gap in the sequence is `recheck_invalid`; removal
of the newest recheck file cannot be detected, and no protection is added.

### Status and projection (`internal/records/view.go`)

First matching row wins.

| # | Condition | Result |
|---|---|---|
| 1 | no view, or `pins_revision` is `""` | no `steering_verification` key |
| 2 | SDD finalized, archived or cancelled; parent FD terminal; attempt rejected, not the latest, or its consumed revision differs from the current SDD | `historical` |
| 3 | drift unknown, or a recheck of the attempt is invalid | `unknown` |
| 4 | the consumed bundle holds no steering record | `not-applicable` |
| 5 | a record or the set is `rebind`; or the changed set is not empty and the attempt has no delivered report | `rebind-required` |
| 6 | every record is `same` | `current` |
| 7 | (G6) among the valid rechecks whose guides are all members of the changed set by `package`, `document`, `path` and `sha256`, the one with the highest sequence names every member, every check of every guide is `pass`, and `ArtifactsVerified` holds | `current` |
| 8 | otherwise | `recheck-required` |

`ArtifactsVerified` means: every reported artifact with a `path` hashes to its
reported digest now, and at least one of them is not a receipt. It is computed
only by `Show` and `SteeringEvidence` (G7), never by the shallow load that
serves `AttemptsPresent`, `UndecidedAttempt`, `AcceptedFor`, `Finalized`,
`List`, `Render` and status listings.

`Show` adds `steering_verification` with: `status`; per steering record the
pinned and the selected `path` and `sha256` with its state; the deciding
record of row 7 (`path`, `sequence`, `sha256`); the stored rechecks
(`file`, `sequence`, `sha256`); the `recheck_invalid` issues. `recordsView`
lists recheck files after the decision. `AttemptInfo.Files` lists them with
their digests (G11). `renderAttempt` writes a "Steering recheck" block, after
the decision, only for an attempt that has recheck files: sequence, time,
reviewer, report digest, each guide and each check, as recorded history. The
Work Log never shows the status, so it stays a function of the records alone.

## Constraints

- Language: Go 1.25.14, the standard library and the module's existing
  dependencies. No new dependency. `internal/contract` imports no new package.
- Every read goes through `vault.Store`; nothing reads a clock (`Now` comes
  from the request), starts a process or uses the network.
- `Env.Steering` is `nil` wherever `cmd` and `internal/mcp` build an `Env`.
- Existing v1 schemas are not edited. With a `nil` view every existing golden,
  Work Log render and attempt view is byte-identical (G9).
- One visible difference in every vault, stated by the FD: `authoring_context`
  with kind `contract` lists one more embedded schema.
- Messages and issues never contain file content or payload text.
- One writer per checkout; the implementer is not the reviewer.

- An exact retry is a read of an existing valid record, subject to the vault
  read policy. It never writes new evidence. Eligibility gates apply to new
  records, including after finalization. Verify this with new payloads and an
  exact retry of a prior valid payload.
- Deep reads that would claim `current` from recheck evidence must also verify
  the selected guide bytes via the vault before projecting that status. Stale
  or denied guide bytes yield `unknown`. Add a test that mutates a selected
  guide after a passing recheck while leaving the injected selection unchanged.
- The unchanged selection can make the original evidence current only if the
  attempt has an eligible delivered report. With no delivered report and no
  change to assess, the status is `not-applicable`. No status attests that a
  reviewer or executor actually performed the steps they declared.

## Best Practices

- Error handling: fail closed. A failed resolve is `unknown` and
  `steering_unresolved`, never an empty selection. No silent fallback.
- Naming: rule names in `errors.go` as constants; `steering_unselected` and
  `steering_unresolved` keep the names of the source.
- Style: guards collected and sorted through `blockersError`, as in the
  existing writes; table tests in the style of `TestOpenGuards`.

## Test Requirements

Fixture: `internal/contract/testdata/steering/` holds a copy of
`.forgia/fd/_proposals/FD-015-fixture-resolved-pcb.json` plus the variants
`upgrade-verify-changed`, `upgrade-verify-changed-twice` and
`upgrade-verify-phase-moved`. Tests that hash files write the trees
`pcb-example/1.0.0` and `pcb-example/1.1.0` and real artifact files into the
temporary vault and build `StaticSteering` from those bytes.

Existing tests that pass without any edit: contract `TestComputeInputsPins`,
`TestStalenessLocality`, `TestRevalidate`, `TestBundleGolden`,
`TestBundleInvariants`, `TestBundlePreconditions`, `TestRenderGoldens`,
`TestValidateExemptItems`, `TestPrepareStages`; records `TestOpenGuards`,
`TestOpenWritesCommittedAttemptAndConsumedBytes`, `TestOperationsNegative`,
`TestReviewRoundsAndConflict`, `TestFinalizeIdempotentAndConflict`,
`TestRenderGolden`, `TestViewStaleAndRepair`, `TestDerivedStates`,
`TestCorruptRecordFailsClosedAndOtherSDDsKeepWorking`,
`TestVerifyDetectsTampering`, `TestShowAndListShapes`, `TestInventoryOf`, the
crash, race and property suites; mcp `TestContractExport`,
`TestContractRevalidate`, `TestAuthoringContextContract`,
`TestRoleToolSetsAreComputedFromTools`,
`TestOrdinaryCatalogUnchangedWithoutRole`; cmd
`TestSDDExportRevalidateRepairGoldens`, `TestJSONResultEqualsTheMCPResult`;
root `embedded_test.go`; `tests/fd010_e2e_test.go`, `tests/fd011_*`,
`tests/fd012_*`.

New tests:

| ID | Type | What | Gate |
|---|---|---|---|
| S1 | Unit | through the existing harness (`TestRecordSchemasValidAndInvalid`, `TestPayloadSchemaPointersAreRelative`, `TestRecordRoundTripCanonical`, `TestSharedDefsAreByteIdentical`): at least 8 valid and 20 invalid cases of the new kind; a payload with `sequence`, `bindings` or `ref` is refused; `sequence` 0 and 100 are refused | G8, G2 |
| S2 | Unit | `TestScanPayloadFieldCoverage` and `TestScanPayloadCleanEvidencePasses` cover `/payload/guides/0/checks/0/evidence`; a secret there is `policy_denied` and is not echoed; `package`, `document`, `path` and ids are not scanned | G10 |
| S3 | Unit | a guide `path` with traversal, outside `.forgia/steering/`, or denied by the read policy is refused before any state is loaded | G10 |
| M1 | Unit | the fixture `base` loads by value; each malformed list is unknown; phase grammar: order, duplicate, unknown phase | — |
| M2 | Unit | `SteeringDrift` per variant: `base`, `upgrade-identical` all `same`; `upgrade-verify-changed` one `verify-changed`; `upgrade-cad-changed`, `upgrade-verify-phase-moved`, `upgrade-cad-added`, `scope-firmware-dropped`, `selected-empty` are `rebind`; `none` and a `nil` view are not selected; a failing view and an unknown path are unknown; a renamed version directory with the same package and document is the same identity | X1 |
| M3 | Unit | `SteeringVerification`: one case per status row; for row 7 one case per way to fail: a member not named, one check `fail`, one check `not-run`, a guide with two checks of which one fails, artifacts unverified, a later compatible failure after a pass, a later record for another digest ignored | G6, G7 |
| E1 | Integration | eligibility table, one case per clause, each refused with exactly its rule: not the highest sequence; no report; outcome `failed` and `blocked`; consumed revision older than the SDD; rejected decision; finalized SDD; archived SDD; cancelled SDD; parent FD closed. Accepted cases: undecided with a delivered report; accepted for the current revision | G1 |
| W1 | Integration | accepted attempt, checklist upgraded: a passing recheck is stored as `steering-recheck-000001.json` with `sequence` 1 and `bindings.artifacts`; a second payload is `000002`; the stored `sequence` equals the file name; with 99 stored the next is `max_rechecks` | G2 |
| W2 | Integration | the same payload sent again returns `written: false`, the same sequence and digest, and the directory listing is unchanged; also after a later record exists; a payload that differs only in evidence text is a new sequence | G3 |
| W3 | Integration | bindings and provenance, one case per rule: wrong report digest, contract revision, code revision; executor as reviewer; duplicate guide; duplicate check | — |
| W4 | Integration | artifacts: changed, missing and oversized artifact are `artifact_digest_mismatch`; a denied artifact path is `policy_denied`; the limit is `MaxArtifactBytes`; a report with a URI and a Git revision and no local path is refused | G5 |
| W5 | Integration | receipts (X2): a report whose only local artifacts are consumed guideline paths is refused with `recheck_not_eligible`, with and without a `steering-read` description, and for a consumed path outside `.forgia/steering/`; a report with a receipt and a work artifact is accepted, both appear in `bindings.artifacts`, and a changed receipt file refuses the write | G5, X2 |
| W6 | Integration | selection: `nil` view and empty `pins_revision` give `steering_unselected`; a failing view gives `steering_unresolved`; a design guide, an unchanged guide, a guide whose phases moved, a wrong selected digest and guide bytes edited on disk each give `recheck_guide` | — |
| W7 | Integration | a recheck of the verify-only checklist is stored while the layout rules need a rebind; the status stays `rebind-required` | — |
| W8 | Integration | history: SDD JSON and Markdown, lifecycle, `attempt.json`, `bundle.json`, contract copies, report, reviews and decision have the same digests before and after every recheck write | — |
| W9 | Crash, race | a failed create leaves no record and the next write takes the same sequence; two concurrent writers get 1 and 2 | G2 |
| I1 | Integration | isolation: for each of L1 to L8 broken on disk, `Verify` returns `recheck_invalid`; `corrupt()` is false; `AcceptedFor` and `UndecidedAttempt` answer as before; a review, a decision and `Finalize` succeed; a further recheck is refused; the status is `unknown` before finalization and never `current` | G4 |
| I2 | Unit | a recheck file never appears in `Reviews`, in `Bindings.ReviewSHA256` or in a `verifyChain` issue; an unrelated file in the attempt directory is still `unexpected_entry`; a gap in the sequence is `recheck_invalid` | G4 |
| F1 | Integration | FD criterion 1: checklist upgraded after acceptance gives `recheck-required` with the pinned and the selected digest; a passing recheck of every member gives `current`; the SDD, the consumed bundle, the report and the decision are byte-identical | G6 |
| F2 | Integration | a later failure, a partial record, a second upgrade and a changed artifact each give `recheck-required`, and the earlier record stays readable; selecting the original digest again gives `current` without a recheck; a failed resolve gives `unknown` | G6 |
| F3 | Integration | an open attempt without a report is `rebind-required`; a rejected and a finalized attempt are `historical`, list their rechecks and refuse a write; the firmware SDD of the same FD stays `current` | G1 |
| R1 | Unit | deep and shallow readers: after a pass the work artifact is replaced by a directory; `AttemptsPresent`, `UndecidedAttempt`, `AcceptedFor`, `Finalized`, `List` and `Render` return what they returned before; `Show` and `SteeringEvidence` report unverified artifacts and `recheck-required`; `records.Derived` and `stateDerived` give the same `SteeringEvidence` | G7 |
| D1 | Unit | the six implementers: `StoredOnly` and `catalogDerived` empty; both `brokenDerived` return their error; corrupt attempt records are never eligible | X3 |
| N1 | Unit, golden | `nil` view and empty `pins_revision`: `Show` has no `steering_verification` key and equals the existing shape; `List` unchanged; the existing Work Log golden is unchanged | G9 |
| N2 | Unit | `contract.NewEnv`, `newKit` in `cmd` and the MCP provider build an `Env` whose `Steering` is `nil` | G9 |
| V1 | Golden (new) | Work Log of an attempt with a passing and a failing recheck; `view_stale` is false after the write; evidence text cannot forge a heading | — |
| A1 | Integration | `InventoryOf` lists each recheck file with its digest; a finalized SDD with rechecks packs, the pack holds the files with the same digests and verifies; an invalid recheck blocks packing with `records_unverified` | G11 |
| A2 | Integration | `authoring_context` with kind `contract` lists `schemas/v1/steering-recheck.schema.json`; `TestFD012DocsSchemasPublishedAndIDs` passes with the new row | X3 |

Verification commands (G12), each reported as run or not run:
`go vet ./...`; `go test -race ./internal/contract ./internal/records`;
`go test -timeout 30m ./...`; `scripts/check-removed-commands.sh`;
`git status --short -- internal/contract/testdata internal/records/testdata cmd/forgia/cmd/testdata tests/testdata`
showing new files only.

## Acceptance Criteria

Each gate of the review is one sentence here, with the tests that fail
without it.

- [x] **G1 (test: E1, F3)** A recheck is accepted only for the attempt with the
  highest sequence, whose report has outcome `delivered`, whose consumed
  contract revision equals the current SDD revision, which has no decision or
  an accepted one, while the SDD is not finalized, archived or terminal; every
  other state is refused.
- [x] **G2 (test: W1, W9, S1)** The sequence is per attempt, starts at 1, is
  assigned under the vault lock, equals the six digits of the file name, and
  its maximum is 99.
- [x] **G3 (test: W2)** The retry check scans the rechecks of the attempt under
  the lock, so an identical canonical payload is never stored twice and a new
  result needs new evidence text.
- [x] **G4 (test: I1, I2)** A recheck never enters the review list, the
  decision bindings or `verifyChain`; an invalid recheck is reported by
  `Verify`, does not make `sddState.corrupt()` true, does not stop
  finalization, and never yields `current`.
- [x] **G5 (test: W4, W5)** Every reported local artifact is hashed with the
  report's own check and limit, a denied path is `policy_denied`, and a path
  that equals any consumed guideline path is a receipt that is rehashed and
  cannot be the only local artifact.
- [x] **G6 (test: M3, F1, F2)** A guide passes only when every one of its
  checks is `pass`, and the latest compatible record must name every member of
  the changed set.
- [x] **G7 (test: M3, R1)** One status function serves the attempt view and
  every later reader, and artifacts are rehashed by the deep readers only.
- [x] **G8 (test: S1, S2)** The tests driven by `records.Kinds` are extended
  with helper cases for the new kind; no existing case, assertion or threshold
  is changed.
- [x] **G9 (test: N1, N2, the unedited existing tests)** With a `nil` view
  every existing golden, Work Log render and attempt view is byte-identical.
- [x] **G10 (test: S2, S3)** The secret scan covers
  `guides[].checks[].evidence`, and `guides[].path` passes the path rule and
  the read policy.
- [x] **G11 (test: A1)** A recheck is listed in the inventory and packed with
  its attempt.
- [x] **G12 (commands)** `go vet ./...`,
  `go test -race ./internal/contract ./internal/records` and
  `go test -timeout 30m ./...` pass, and the report names each as run.
- [x] **X1 (test: S1, M2, M3)** Guide identity in the record and in
  compatibility is `package`, `document`, `path` and `sha256`; the schema has
  no `ref`.
- [x] **X2 (test: W5)** as in G5.
- [x] **X3 (test: D1, A2, full suite)** The six implementers, the schema row
  and the helper cases are in the diff, and nothing under the scope lock is.
- [x] **FD criteria 1 to 3 (test: F1, F2, W2, W8, I1, A1, A2, N1)**.
- [x] **Review** An independent reviewer checks the implementation against
  this SDD, and that states reported as tested were tested, before acceptance.

## Context

The project constitution is read first; it is write-denied by the guardrails
and is therefore not listed as a path below.

- [ ] `.forgia/fd/FD-015-steering-contract-binding.md`
- [ ] `.forgia/fd/_proposals/FD-015-steering-contract-binding-r4.md`
- [ ] `.forgia/fd/_proposals/FD-015-r4-independent-review.md`
- [ ] `.forgia/fd/_proposals/FD-015-core-approval.md`
- [ ] `.forgia/fd/_proposals/FD-015-fixture-resolved-pcb.json`
- [ ] `schemas/v1/review.schema.json`
- [ ] `internal/records/envelope.go`
- [ ] `internal/records/read.go`
- [ ] `internal/records/paths.go`
- [ ] `internal/records/derived.go`
- [ ] `internal/records/render.go`
- [ ] `internal/records/view.go`
- [ ] `internal/records/finalize.go`
- [ ] `internal/contract/derived.go`
- [ ] `internal/archive/collect_sdd.go`
- [ ] `tests/fd012_docs_test.go`

## Escalation and out of scope

Stop and return to Gate 1 when the work needs a file under the scope lock, a
field outside the record above, or another status value. Out of scope: the
FD-014 resolver and its adapter, `attempt_steering_recheck`, the CLI command,
the reviewer role entry, catalog counts, `guideline_list`, the context
directory, the `steering_review_required` warning, the other `steering_*`
rules, FD-013 architecture, reference documentation beyond the schema row, and
release notes.

Depends on drafts of FD-014 for activation only: the meaning of `pins.json`
and `pins_revision`, a document identifier that is stable across versions,
per-document phases, an old version staying installed, and the field names of
`forgia.steering-resolved/v1`. A change there changes the port types, not the
record.

## Constitution Check

- [ ] Respects code standards (tests required, no silent fallback, no
  backwards-compatibility hack)
- [ ] Respects commit conventions (`feat(FD-015): …`, `Co-Authored-By` when
  AI-generated; commit only when asked)
- [ ] No hardcoded secrets; test secrets are placeholders
- [ ] Tests defined and sufficient (table above; G1 to G12 each have one)
- [ ] Fail-closed: unknown selection, invalid recheck and unverified artifacts
  never read as `current`
- [ ] Guardrails: every new read passes the store's deny policy

---

## Work Log

> Implementation delivered for independent code review. Not accepted: the
> acceptance criteria above are left unchecked for the reviewer. Nothing was
> committed, pushed or released, and no lifecycle state was changed.

### Agent

- **Executor**: contracts-stream agent (Claude, `claude-fable-5-2`), sole writer
  in `/srv/agents/workspaces/forgia-092-contracts`, branch
  `work/forgia-092-contracts`, base `c544e1e`.
- **Started**: 2026-12-30, on this SDD at ready SHA-256
  `302a2eefb49c032f57e320c9c67f5d7387675d218ddb1ca919f967d2953d6000` (the
  digest before this Work Log was written).
- **Completed**: 2026-12-30, product sources frozen at 20:28 UTC; delivered
  for code review at 21:09 UTC with the full suite still running (Evidence).
- **Toolchain**: Go 1.25.14 from mise (`mise exec go@1.25.14 --`).

### Decisions

1. **Dedicated write.** `records.SteeringRecheck` is its own function in
   `recheck.go`, built from the existing helpers. `writeRecord`, `writeSpec`
   and the four existing specs are untouched.
2. **Retry is a read.** The retry step runs a shallow load and matches only a
   stored recheck that passes every load rule. A record that the read policy
   denies or that is invalid is not opened, not returned and not replaced: the
   request goes on to the guards and is refused with `recheck_invalid`.
3. **One eligibility predicate.** `sddState.eligible` and `lifeOf` serve the
   write guards, the attempt view and `SteeringEvidence`. `records.Derived`
   holds no schema validator, so `contract.StoredTerminal` (new, in
   `steering.go`) reads `lifecycle.json` through the store without the schema:
   a missing file is not terminal, an unreadable one counts as terminal (fail
   closed). The SDD did not name this helper.
4. **Status inputs.** `SteeringVerification(drift, evidence, flags)` takes
   `SteeringFlags{Historical, GuidesVerified}`. `contract.VerifySteeringGuides`
   hashes the selected guide files; a status that the evidence would make
   `current` becomes `unknown` when those bytes are stale, missing, denied or
   not a regular file (Constraints).
5. **Row 6 as finalized in Constraints.** An unchanged selection is `current`
   only with an eligible delivered report; without one it is `not-applicable`.
   A changed verify-only guide without an eligible delivered report is
   `rebind-required`.
6. **Corrupt attempt records are not history.** With corrupt attempt records
   the status is `unknown` unless the SDD is closed; `SteeringEvidence` reports
   `Invalid` and is never eligible.
7. **Isolation (G4).** Rechecks live in their own lists on `attemptRec`;
   findings go to `RecheckIssues`, never to `Issues`. `Verify`, `Show`, `List`
   and the inventory append them after the other issues and report
   `verified: false`; `corrupt()` and the five existing `Derived` answers do
   not read them.
8. **Coordinator review finding 1 (denied recheck).** A recheck record that
   the read policy denies is not read: the load reports an isolated
   `recheck_invalid` and continues, so `Verify` and a historical `Finalize`
   work. Before the fix the load returned `policy_denied` and blocked both.
9. **Coordinator review finding 2 (non-regular entry).** Every entry whose
   name is a recheck name counts, whatever it is. A directory or a symlink at
   the path is an isolated `recheck_invalid` and is not opened; before the fix
   it was skipped and an older pass stood as the latest record. Such an entry
   no longer also produces `unexpected_entry`.
10. **Artifacts (G5).** The write uses the report's own check: `CheckRead`,
    then `HashFile` with `MaxArtifactBytes`. A path that is not a regular file
    is the store's `conflict` error, as when a report is recorded. In the deep
    reads (`Show`, `SteeringEvidence`) the same condition is "not verified",
    not an error. The bound artifact list is the report's local artifacts
    without exact duplicates, sorted by path then digest.
11. **Receipts (X2).** A reported path equal to any `guidelines[].path` of the
    consumed `bundle.json` is a receipt. The guard counts reported paths that
    are not receipts; a changed or missing work artifact is therefore only
    `artifact_digest_mismatch`. The deep load keeps the verified `bundle.json`
    bytes (`BundleCopy`) for this.
12. **Maximum.** `MaxRechecks = 99`; the schema caps `sequence` at 99, so the
    count rule L8 is reachable only with a file placed by hand.
13. **`Derived` read is deep.** `records.Derived.SteeringEvidence` and
    `stateDerived.SteeringEvidence` call one function that performs its own
    deep load; `stateDerived` gained the store and the schemas for that. The
    five existing methods keep the shallow load.
14. **`MaxGuidelineBytes`** is declared in `steering.go` as an exported name
    for the unexported limit; `pins.go` and `write.go` are untouched.

### Scope notes

- **One file outside the listed write scope:**
  `cmd/forgia/cmd/recheck_core_test.go` (test only, 49 lines). Tests D1 and N2
  require a test in package `cmd` (`newKit` has no steering view, its
  `brokenDerived` returns its error, no command is named `recheck` or
  `steering`), and the write scope listed no test file there. No CLI command
  file was touched. For the reviewer to accept or reject.
- **Scope lock held.** Not edited: `internal/contract/validate.go`, `checks.go`,
  `pins.go`, `lifecycle.go`, `bundle.go`, `internal/records/envelope.go`, every
  existing schema, every CLI command, MCP tool, role entry and catalog count.
- **Existing test files:** only the six named in the write scope, additive
  (helper cases for the new kind; one method on each test double). No existing
  case, assertion, threshold or golden changed. The new golden is
  `internal/records/testdata/worklog_recheck.golden.md`.
- **Eligibility clauses that cannot occur alone (E1).** An attempt is
  superseded only after a rejection, so "not the highest sequence" is asserted
  together with `recheck_not_eligible`. Closing an FD needs its SDDs finalized
  or cancelled, so the lone parent-FD clause is tested with `abandoned`;
  `closed` and `rejected` are covered by the unit test of `StoredTerminal`.
- **W9.** The store has no fault point before the link of a create, so the
  "failed create" is a create refused by the write policy; the crash is
  injected at `create.after_link` and leaves a whole, valid record. The two
  concurrent writers are goroutines with two stores on one vault (the vault
  lock is `flock` per open file), which avoids editing the helper process of
  `race_test.go`.
- **Fixture.** `internal/contract/testdata/steering/resolved-pcb.json` is the
  companion fixture by value (source digest recorded in `copied_from`) plus
  the three variants the SDD names. Tests that hash files build their own
  trees.

### Output

- **Commit(s)**: none (commit only when asked).
- **PR**: none.
- **Files created**:
  - `schemas/v1/steering-recheck.schema.json`
  - `internal/contract/steering.go`, `internal/contract/steering_test.go`
  - `internal/contract/testdata/steering/resolved-pcb.json`
  - `internal/records/recheck.go`, `internal/records/recheck_test.go`
  - `internal/records/testdata/worklog_recheck.golden.md`
  - `internal/archive/recheck_pack_test.go`
  - `internal/mcp/recheck_schema_test.go`
  - `cmd/forgia/cmd/recheck_core_test.go` (see Scope notes)
- **Files modified** (21):
  - `internal/contract/derived.go`
  - `internal/records/ids.go`, `scan.go`, `types.go`, `read.go`, `errors.go`,
    `view.go`, `render.go`, `derived.go`, `inventory.go`, `verify.go`
  - `internal/archive/derived.go`, `cmd/forgia/cmd/derived.go`,
    `internal/mcp/vault_provider_records.go`
  - `docs-site/content/docs/3.mcp/3.schemas.md`
  - `internal/records/docs_test.go`, `schema_test.go`, `scan_test.go`
  - `internal/contract/lc_helpers_test.go`, `internal/records/derived_test.go`,
    `internal/mcp/vault_provider_paired_test.go`
- **Candidate manifest**: SHA-256
  `e97e02ccafafdcce5fdf31e81a88ba8cc1275a4c173201a78a2568fe850e73f8`, computed
  by the coordinator's `manifest` function (the digests of every changed and
  new file under `internal`, `cmd`, `schemas`, `tests`, `docs-site`).

### Evidence

All runs on the Workbench VM (Linux amd64), Go 1.25.14 from mise. "Candidate"
is the frozen source with manifest
`e97e02ccafafdcce5fdf31e81a88ba8cc1275a4c173201a78a2568fe850e73f8`; every
receipt below records that digest before and after its run. The final vet,
race and full-suite runs were started by the coordinator on that candidate;
the executor ran no duplicate. **G12 is not met at delivery: no full-suite run
has completed on the candidate.**

| Check (G12) | Result | Receipt |
|---|---|---|
| `go vet ./...` | exit 0, on the candidate | `/tmp/forgia-recheck-final-race.9FiM2q/` (`exit-codes` first value 0, empty `vet.log`) |
| `go test -race ./internal/contract` | `ok`, 437.346s, on the candidate | `/tmp/forgia-recheck-final-race.9FiM2q/race.log` |
| `go test -race ./internal/records`, first final run | **failed: timed out** at Go's default 10 minutes (`panic: test timed out after 10m0s`, exit 1) while `TestRecheckStatusOfOpenRejectedAndFinalizedAttempts/rejected` was 1s into its run. The log holds no data race report. It ran while the full suite ran on the same machine. | `/tmp/forgia-recheck-final-race.9FiM2q/race.log` (`exit-codes` second value 1) |
| `go test -race -count=1 -timeout 25m ./internal/records`, retry | `ok`, 349.180s, exit 0, on the candidate, run alone | `/tmp/forgia-recheck-records-race.4kSOJm/` |
| `go test -timeout 30m ./...`, first run | **did not complete: exit 137 (killed)** after three packages (`forgia`, `cmd/forgia`, `cmd/forgia/cmd` reported `ok`). No test failure is in the log. The cause of the kill is not established; it ran at the same time as the race runs on a 12 GB machine without swap. | `/tmp/forgia-recheck-suite.gHO3uB/` |
| `go test -p 1 -parallel 2 -timeout 30m ./...` (`GOMEMLIMIT=2GiB GOMAXPROCS=2`), serial rerun | **did not complete: exit 143**, stopped by the coordinator after about 12 minutes with the same three packages logged. The executor saw the `go` driver without a child process at 3.2 GB resident memory; the coordinator reports it was processing a 2.5 GB test dependency log for the test cache. No test failure is in the log. | `/tmp/forgia-recheck-serial-suite.4RstI1/` |
| `go test -count=1 -p 1 -parallel 2 -timeout 30m -json ./...` (`GOMEMLIMIT=2GiB GOMAXPROCS=2`), uncached run | **running when this Work Log was closed (2026-12-30T21:09Z); no result yet.** At that time `full.jsonl` held a package-level `pass` for 11 packages (`forgia`, `cmd/forgia`, `cmd/forgia/cmd`, `internal/archive`, `beads`, `board`, `boardsync`, `config`, `contract`, `guardrails`, `knowledge`) and no failed test. `internal/mcp`, `planning`, `records`, `scm`, `skill`, `vault` and `tests` had not reported. The coordinator records the final result and the acceptance from `exit-code` and the digests. | `/tmp/forgia-recheck-uncached-suite.JMp7It/` |
| `scripts/check-removed-commands.sh` | `removed-commands gate: ok`, on the candidate | run by the executor, 2026-12-30T20:47Z |
| `git status --short -- internal/contract/testdata internal/records/testdata cmd/forgia/cmd/testdata tests/testdata` | two untracked entries only: `internal/contract/testdata/steering/` and `internal/records/testdata/worklog_recheck.golden.md`; no existing golden modified | run by the executor on the candidate |
| Scope lock | `git diff --name-only` names none of `validate.go`, `checks.go`, `pins.go`, `lifecycle.go`, `bundle.go`, `envelope.go` and no existing schema | run by the executor on the candidate |

Earlier runs by the executor, for the record and **not** evidence for the
candidate:

- `go vet ./...` exit 0 and `go test -race -count=1 -timeout 60m
  ./internal/contract ./internal/records` (`ok` 190.285s and `ok` 472.454s,
  exit 0), log `/tmp/claude-1001/s/929576218615/scratchpad/g12.5o8mU4/vet-race.log`.
  `recheck.go` and `recheck_test.go` were edited after this run started
  (decision 6 and two test additions), so it does not describe the candidate.
- Targeted runs of the new tests in `internal/contract`, `internal/records`,
  `internal/archive`, `internal/mcp` and `cmd/forgia/cmd` passed during
  development; one full `go test ./internal/records` (`ok`, 94.988s) ran
  before the schema and scan helper cases and the new tests existed.
- The coordinator's two review tests
  (`go test -overlay /tmp/forgia-recheck-review.XgvVXM/overlay.json
  ./internal/records -count=1 -run '^TestCoordinatorReview' -v`) passed after
  decisions 8 and 9; they failed for the reported reasons before.
- Temporary mutations, each reverted (file digests compared afterwards), each
  caught by the named tests: recheck issues added to the attempt issues (G4);
  receipts counted as work artifacts (X2); retry disabled (G3); a failed check
  still passing its guide (G6); non-regular entries skipped (finding 2);
  coverage of the whole changed set not required (G6); selected guide bytes
  not verified before `current`; a rejected attempt eligible (G1). These ran
  before decision 6 was implemented.

Not run by anyone: macOS; the docs-site build and its smoke test.

### Test map

| SDD test | Go test |
|---|---|
| S1 | `TestRecordSchemasValidAndInvalid`, `TestPayloadSchemaPointersAreRelative`, `TestRecordRoundTripCanonical`, `TestSharedDefsAreByteIdentical` (new helper cases) |
| S2 | `TestScanPayloadFieldCoverage`, `TestScanPayloadCleanEvidencePasses`, `TestRecheckSecretScan` |
| S3 | `TestRecheckGuidePathRule` |
| M1 | `TestPhaseGrammar`, `TestSteeringResolvedFixtureAndValidation` |
| M2 | `TestSteeringDriftVariants` |
| M3 | `TestSteeringVerificationRows`, `TestSteeringVerificationNeverCurrentWithoutEvidence` |
| E1 | `TestRecheckEligibility` |
| W1 | `TestRecheckSequenceAndBindings` |
| W2 | `TestRecheckExactRetry` |
| W3 | `TestRecheckBindingsAndProvenance` |
| W4 | `TestRecheckArtifacts` |
| W5 | `TestRecheckReceipts` |
| W6 | `TestRecheckSelectionAndGuides` |
| W7 | `TestRecheckStoredWhileAnotherGuideNeedsRebind` |
| W8 | `TestRecheckLeavesHistoryUntouched` |
| W9 | `TestRecheckFailedCreateAndCrash`, `TestRecheckConcurrentWritersGetDistinctSequences` |
| I1 | `TestInvalidRecheckIsIsolated`, `TestUnreadableNewestRecheckWithholdsCurrentAndIsolates` |
| I2 | `TestRecheckNeverEntersTheReviewChain` |
| F1 | `TestRecheckMakesAnUpgradedVerifyGuideCurrent` |
| F2 | `TestRecheckStatusAfterLaterEvidenceAndUpgrades`, `TestRecheckPartialEvidenceOverTwoGuides` |
| F3 | `TestRecheckStatusOfOpenRejectedAndFinalizedAttempts` |
| Constraints | `TestRecheckExactRetry` (retry after finalization, denied record), `TestRecheckStatusVerifiesSelectedGuideBytes`, `TestRecheckStatusOfOpenRejectedAndFinalizedAttempts` (no delivered report) |
| R1 | `TestRecheckArtifactsAreRehashedByDeepReadersOnly` |
| D1 | `TestStoredOnlyAndEnvHaveNoSteering`, `TestCatalogDerivedHasNoSteeringEvidence`, both `TestBrokenDerivedAnswersSteeringEvidenceWithItsError`, `TestSteeringEvidenceOfEmptyAndCorruptRecords` |
| N1 | `TestNoSteeringViewNoProjection`, the unedited existing tests |
| N2 | `TestStoredOnlyAndEnvHaveNoSteering`, `TestRecheckCoreIsInactiveInTheCLI`, `TestRecheckCoreIsInactiveInTheMCPServer` |
| V1 | `TestRenderRecheckGolden` |
| A1 | `TestInventoryListsRechecks`, `TestRecheckRecordsAreInventoriedAndPacked`, `TestBadRecheckEvidenceBlocksPacking` |
| A2 | `TestAuthoringContextListsTheRecheckSchema`, `TestFD012DocsSchemasPublishedAndIDs` |

### Limits

- The selection in every test is a fixed `StaticSteering`; no code of FD-014
  ran. `Env.Steering` is `nil` in `cmd` and `internal/mcp`, so in the binary
  the write is refused and no view gains a key.
- The removal of the newest recheck file cannot be detected (documented trust
  in the completeness of the attempt directory).
- No status attests that a reviewer or executor performed the steps they
  declared.
- macOS was not run; every check ran on Linux.

### Retrospective

- **What worked**: writing the guards as one collected list with exact rule
  sets in the tests; building the scenario on real guide and artifact files;
  temporary mutations to confirm that a test fails without the behaviour.
- **What didn't**: the first load treated a recheck entry as either a regular
  readable file or nothing. The coordinator's review found the two cases in
  between (denied, non-regular). Source edits made while the first race run
  was building made that run's evidence inexact; the final receipts come from
  runs on the frozen candidate.
- **Suggestions for future FDs**: name the test files of every package a
  required test lives in when the write scope is listed; state for each new
  record kind what a present but unreadable entry means.


### Independent code review and acceptance

Codex coordinator accepted this SDD locally at 2026-12-30T21:14:32Z. The executor's
Work Log above records the delivery state and earlier incomplete runs. The
frozen candidate is based on `c544e1e` and its source manifest is
`e97e02ccafafdcce5fdf31e81a88ba8cc1275a4c173201a78a2568fe850e73f8`.
The exact candidate passed vet, the contract race suite and the records-only
race retry. The full uncached suite passed with 17 test packages, zero package
failures and exit code 0 in `/tmp/forgia-recheck-uncached-suite.JMp7It/`.
The source manifest matched before and after the full suite and the race runs.

The review inspected write admission, retry, load isolation, the history and
freshness projections, archive retention, and schema compatibility. Two
temporary independent overlay tests reproduced the denied-record and
non-regular-record defects and passed after the fixes. Matching permanent tests
are in `internal/records/recheck_test.go`. The reviewer also reran the focused
records, contract, archive, MCP and schema documentation tests. The scope lock,
unchanged baseline goldens, SDD validation and removed-command gate were checked.

The test-only addition `cmd/forgia/cmd/recheck_core_test.go` is accepted as
coverage for D1 and N2. For a reported path that is a non-regular file, the write
retains the store's `conflict` error, which matches existing report ingestion.
The path is refused and cannot establish current verification. The deep view
returns an unverified artifact. This accepts the stated W4 diagnostic variance
without broadening the production scope.

This completes the core SDD. Runtime steering selection, the CLI and MCP write
surfaces and the contract warning require their follow-up increments. The test
evidence is Linux amd64. No Git revision or release was published through this
acceptance.
