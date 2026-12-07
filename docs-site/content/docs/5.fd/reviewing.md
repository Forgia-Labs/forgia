---
title: "Reviewing an FD"
description: "What /fd-review checks, why it's a mandatory gate, and how to fix failures."
navigation:
  title: "Reviewing"
---

# Reviewing an FD

```
/fd-review FD-001
```

`/fd-review` is a **mandatory gate**. An FD cannot proceed to SDD generation without passing it.

## What gets checked

### Problem definition
- Problem is clearly defined — not vague or too broad
- Describes WHAT and WHY, not HOW
- At least 2 solutions considered with pros/cons
- Chosen solution is justified

### Architecture diagrams (mandatory)
- **Integration Context** diagram present — shows where the feature sits in the existing system (existing components grey, new ones green)
- **Data Flow** diagram present — sequence diagram showing component interactions
- Diagrams are not template placeholders — they reflect the actual feature
- Mermaid syntax is correct

### SDD planning
- SDD breakdown listed (one per component/service)
- Each SDD has a clear, isolated scope
- Interfaces between SDDs are defined
- Last SDD covers integration wiring and E2E verification

### Constitution & security
- Respects all rules in `constitution.md`
- No proposed interfaces expose secrets
- No file patterns would violate `guardrails/deny.toml`

### Verification
- Acceptance criteria are present and objectively testable

## On pass

A passing review does not change the FD status. A person then records the approval in the FD frontmatter (`status: approved`, `reviewed: true`, `reviewer`). Work can proceed to `/fd-sdd` once that is recorded.

## On failure

The review lists every failed check with specific feedback. The FD stays in `planned`. Fix the issues and re-run.

Common failures:
- **Vague problem**: add concrete user impact, not just "the system is slow"
- **Missing diagrams**: draw the actual component topology, not the template placeholder
- **Missing integration wiring SDD**: add a final SDD that wires everything together and includes an E2E test

## Planning gate for paired FDs

When a planning method runs through `forgia skill`, changes to a paired FD's lifecycle, to records, or to the contract files of an approved FD are flagged, and `fd-review` is not exempt: a review never writes an approval. For a paired FD the independence fields and the review record go through `contract_update` and a new approval with `lifecycle_set`, by a person other than the author. See [`forgia skill`](/docs/cli/skill) and [`forgia lifecycle`](/docs/cli/lifecycle).
