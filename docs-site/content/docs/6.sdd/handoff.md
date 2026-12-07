---
title: "Handing off an SDD"
description: "Validate an SDD and give it to an external execution environment."
navigation:
  title: "Handoff"
---

# Handing off an SDD

Forgia plans, validates and hands off. It does **not** execute SDDs: there are no
`exec`, `batch` or `watch` commands. Implementation happens in an external execution
environment that you choose: an agent client, a coordinator, a CI job, or a developer
working by hand.

## 1. Validate

```bash
forgia validate .forgia/sdd/FD-001/SDD-001.md
forgia validate FD-001          # every SDD of the FD
```

`forgia validate` checks the frontmatter, the required sections, the guardrails and the
boundaries. It loads `.forgia/guardrails/deny.toml` first and stops with an explicit
error if the policy cannot be read or parsed. Through an agent client the same check is
`forgia_vault_validate`. Validation is structural: it does not prove that the SDD is a
good one.

## 2. Record the assignment

In an agent client:

```
/sdd-assign SDD-001
```

This sets `agent`, `assigned_to` and `status: assigned` in the SDD frontmatter. It does
not start anything and it never sets `reviewed`, `reviewer` or an approval status.

## 3. Hand it to the executor

Give the executor the SDD file. It is self-contained: scope, interfaces, constraints,
test requirements, acceptance criteria and context. An executor that can speak MCP can
read and update the SDD through [`forgia mcp serve`](/docs/cli/mcp), using the revision it
read for every update.

The executor must:

- stay within the SDD scope and constraints;
- run the tests the SDD requires;
- not read or write anything denied by `.forgia/guardrails/deny.toml`;
- fill the Work Log (legacy SDD), or record an attempt report (paired SDD).

## 4. Work Log expectations

For a **paired** SDD the executor does not edit a Work Log: it records an attempt (`forgia attempt open`, `attempt report`), a reviewer other than the executor records a review, and a decider records the decision. `WORKLOG.md` is generated from those records, and finalization requires a retrospective. See [`forgia attempt`](/docs/cli/attempt). The rest of this section describes the legacy Work Log.

The Work Log is mandatory and is part of the evidence for acceptance:

| Section | Content |
|---------|---------|
| **Agent** | Who implemented it (agent client and model, or person), when, how long |
| **Decisions** | Choices and deviations from the plan, with reasons |
| **Output** | Files created or changed, commands run and their results |
| **Retrospective** | What worked, what did not, what the next executor should know |

Record only what happened. Forgia stores the values a client sends and cannot verify
them. An SDD with an empty Work Log fails `/fd-verify`.

## 5. Acceptance

The executor delivers its work for review; it does not accept it. Acceptance is done by
a reviewer who is independent of the executor, outside Forgia, followed by `/fd-verify`
(Gate 2) and `/fd-close` (Gate 3). `forgia status` and `/sdd-status` show what the vault
records; Forgia cannot see whether an external executor is still running.
