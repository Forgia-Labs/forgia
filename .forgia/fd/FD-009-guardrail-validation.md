---
id: "FD-009"
title: "SDD validation: explicit errors when loading guardrails"
status: closed
revision: 2
reviewed: true
reviewer: "claude"
priority: high
effort: small
impact: medium
created: "2026-12-01"
author: "codex-coordinator"
tags: [go, cli, validation, guardrails]
---

# FD-009 — Reliable guardrail validation

## Problem and objective

`forgia validate` can report an SDD as valid even when it cannot read or parse
`.forgia/guardrails/deny.toml`: `runValidate` logs a warning, ignores the parser
error, and replaces the policy with empty rules. The command must instead stop
validation with an explicit error, without declaring SDDs valid when they have
not been checked against the project's policy.

This small change exercises the specification, isolated execution, verification,
and correction cycle. It does not implement the entire new FD/SDD contract model.

## Alternatives and proposed decision

1. **Warning and empty policy:** current behavior; rejected because it implicitly
   turns a configuration error into an absence of constraints.
2. **Stop on a read or parse error:** proposed choice. It reuses existing
   interfaces, preserves the error cause, and prevents document processing from
   starting without a successfully loaded policy.
   Drawback: vaults without deny.toml must restore the file before using the
   command; the previous successful outcome is not preserved.

A policy that is present and syntactically valid, even if empty, retains the
current semantics of `guardrails.Parse`. Rejecting empty policies, unknown fields,
or invalid globs would require a separate decision on the policy format.

## Architecture and interfaces

```mermaid
flowchart LR
  C[forgia validate] --> V[vault.Open]
  V --> R[GuardrailsRaw]
  R --> P[guardrails.Parse]
  P --> S[Single SDD or FD validation]
  R -->|error| E[Explicit error, no valid result]
  P -->|error| E
  classDef existing fill:#e5e7eb,stroke:#6b7280,color:#111827
  classDef added fill:#dcfce7,stroke:#16a34a,color:#14532d
  class C,V,R,P,S existing
  class E added
```

```mermaid
sequenceDiagram
  participant C as runValidate
  participant V as Vault
  participant P as guardrails.Parse
  participant S as validateSDD
  C->>V: GuardrailsRaw(ctx)
  alt read error
    V-->>C: error
    C-->>C: return contextualized error
  else successful read
    V-->>C: policy bytes
    C->>P: Parse(bytes)
    alt parse error
      P-->>C: error
      C-->>C: return contextualized error
    else valid policy
      P-->>C: guardrails loaded
      C->>S: validate documents against policy
      S-->>C: validation results
    end
  end
```

The signatures of `runValidate`, `Vault.GuardrailsRaw`, and `guardrails.Parse`
remain unchanged. Loading precedes both validation modes. The coordinator runs
tests and builds; the implementer changes only the assigned files.

## Scope and limitations

- Application changes: `cmd/forgia/cmd/validate.go` and its tests.
- Documentation: a behavior note in `README.md`, near the validate command.
- No changes to the constitution, deny list, shared parser, runners, MCP,
  dependencies, SDD format, or vault topology.
- No claim that this check proves the semantic correctness of the code or the
  runtime's ability to enforce every constraint.
- Permissive loading in `cmd/forgia/cmd/exec.go` and `cmd/forgia/cmd/mcp.go`
  remains out of scope and requires a separate change, recorded in the tracker
  as `forgia-7c9`.
  Documentation must explicitly state that this fix concerns `forgia validate`
  and does not guarantee equivalent checks in other commands.

## SDD plan

A single SDD covers fail-closed loading in `validate.go`, tests in
`validate_test.go`, the README note, and the Work Log. Integration wiring is
included: the existing Cobra command continues to call `runValidate`, without
new registrations or flags; tests of the real code path and a CLI binary check
demonstrate the path from the public entry point to policy reading and parsing.
The coordinator runs builds, tests, and CLI checks; there are no dependencies on
other SDDs.

## Review and revisions

First AI review: FAIL; the coordinator added the SDD plan and wiring,
frontmatter consistent with the current model, a sequence diagram, the README
destination, and limitations of the exec/MCP paths. Second Claude Opus review:
PASS on 1 December 2026. No human signature attributed.

## Acceptance

- Missing or unreadable policy file, or malformed TOML: an explicit error and
  no successful validation result, for both an SDD and an FD.
- The error distinguishes reading from parsing and preserves its cause through
  Go error wrapping.
- Valid policy: accepting an allowed SDD and rejecting a forbidden path both
  continue to work. Valid empty policy: unchanged semantics.
- Tests exercise the real `runValidate` path, rather than only simulating helpers.
- No writes to vault files during validation.
- Go formatting, tests, vet, and builds pass; independent review and the Work Log
  record observed results, issues, and actual corrections.

## Constitution Check

Specification before code; execution in a dedicated worktree; no bypassed gates;
explicit errors; meaningful tests; no secrets or expanded permissions; commits
with an FD reference and AI attribution. Gate 1 passed on revision 2.

## Verification and closure

Gate 2 verified on 1 December: SDD-001 completed; the full Go 1.25.14 suite,
command tests/vet/build on Go 1.27.4, 18 CLI cases, and independent review passed.
The pre-existing MCP suite incompatibility with Go 1.27.4 was reproduced on the
baseline and tracked separately as `forgia-c2z`. Gate 3: the Work Log and
retrospective were aggregated in `.forgia/CHANGELOG.md`. This is the pilot's
technical closure; it does not attest to a published release or implementation
of the future contract framework.
