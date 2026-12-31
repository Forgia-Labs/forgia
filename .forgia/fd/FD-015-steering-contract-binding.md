---
id: "FD-015"
title: "Recheck a delivered artifact against a new steering revision"
status: approved
revision: 6
priority: high
effort: medium
impact: medium
author: "contracts-stream and codex-coordinator"
assignee: ""
created: "2026-12-30"
reviewed: true
reviewer: "vault-stream (Claude Fable 5.2, independent Gate 1)"
tags: [contracts, steering, verification]
---

# FD-015: Recheck a delivered artifact against a new steering revision

## Problem and outcome

A Forgia SDD pins every guideline by path, phase and SHA-256. An attempt records
the exact SDD and its consumed inputs. A change to a verify-only guide calls for
fresh evidence about the delivered artifact. The preceding attempt and its
decision remain valid evidence of work under the preceding guide. The same
artifact can be rechecked when its reported bytes still match.

## Approach

Implement the record and status core from the independently reviewed recheck
slice of revision 4 with the X1–X3 corrections. The source design is
`_proposals/FD-015-steering-contract-binding-r4.md` and the review evidence is
`_proposals/FD-015-r4-independent-review.md`. The scope here is the subset in
the review's “First SDD” table and G1–G12. Current contract, bundle, lifecycle
and attempt record schemas continue to apply.

- Use one steering selection port for the selected and installed manifests.
  Tests use a fixed selection and real guide files. Compare identities by
  package and document. A recheck applies only when both phase sets equal
  `verify`. A failed resolver yields unknown. Restoring the original digest
  removes the drift. Rebind is required for changes in scope or phase that
  exceed a verify-only recheck.
- Store append-only `forgia.steering-recheck/v1` evidence beside the attempt.
  Require the last eligible delivered report for the current SDD revision,
  binding the exact report digest, contract and code revisions. The declared
  reviewer differs from its executor. Rehash every reported local artifact
  through the vault and require at least one path that is outside the consumed
  guideline paths. Guideline receipts remain evidence of reading. Code
  revisions and URI artifacts are claims. The current guide bytes must match
  their selected digests.
- Allocate monotonically increasing, six-digit sequences per attempt under
  the vault lock. Canonical identical payloads return the existing record.
  Keep partial, failed and unrun checks. The newest compatible record must
  cover the whole changed set with passing checks before the status can say
  `current`. A later compatible incomplete record or changed artifact can
  withhold that status. An invalid recheck is reported independently in
  verification and cannot overturn the original attempt decision or prevent
  finalization of an otherwise valid attempt.
- The records view and Work Log link to the evidence. Rechecking ends at
  finalization and history survives archiving. With no steering port, existing
  vaults retain their record and view behavior. Contract authoring context lists
  the new embedded schema alongside the existing schemas.

## CLI and MCP activation

The activation addendum passed scoped independent Gate 1 for Step A with F1–F5
in `_proposals/activation/FD-015-ACTIVATION-REVIEW.md` (SHA-256
`0af5d3ae633cd781832b392e7cba9a87585158ba128fdc4d3ced218d93e52a49`).

Step A wires the existing record operations and a selectable view. The default
has no selection. `forgia attempt steering-recheck <FD> <SDD> --payload FILE|-`
and the ordinary MCP tool `attempt_steering_recheck` use the same record
operation. The tool is available to the reviewer and coordinator roles. The
attempt JSON views display the existing `steering_verification` projection.
The ordinary catalog gains one tool and the authoring catalog stays at 20.

Step B uses the FD-014 `steering.View` value as the default after the producer
passes its independent review and both port methods are verified inside the
vault lock. A vault with no `pins.json` retains its existing results, with the
new command and tool available to report the absence of steering selection.

## Boundaries

The first increment covers the selection port required for verify-only drift,
the schema, write, read and archive paths, and an isolated integration test.
The live FD-014 resolver, CLI and MCP tools, contract validation warnings,
additional authoring and handoff rules and FD-013 architecture stay in the
broader revision 4 proposal. Step A exposes the command and tool. They require a selection for recheck.
Step B wires the real resolver after its review and integration.

## Acceptance criteria

1. A fixture upgrades a verify-only guide of a delivered attempt. A separate
   valid record makes its status current while the SDD, consumed bundle,
   executor report and decision stay byte-identical.
2. Tests show identity, permissions and provenance checks, report and guide
   hash mismatches, receipt-only refusal, replay, later failure and partial
   evidence, another upgrade, terminal attempts, and corrupt recheck isolation.
3. Inventory and archive keep validated evidence. The nil-port vault fixtures
   remain byte-identical. The documented schema is included in authoring
   context.
4. The full Go suite, vet and the contract/records race tests pass. An
   independent reviewer checks the final implementation against the SDD before
   acceptance.
