Record the assignment of an SDD to an external executor.

## Instructions

Given SDD identifier and optional executor: $ARGUMENTS
Format: `SDD-001` or `FD-001/SDD-001` or `SDD-001 <executor>`

Forgia does not execute SDDs. Assigning an SDD records who is responsible for it in the SDD frontmatter and prepares the handoff to an external execution environment.

1. Find the SDD file in `.forgia/sdd/`
2. If no executor is specified, ask the user who will implement the SDD, for example:
   - an **agent client** in an external execution environment (coding agent, coordinator, CI job)
   - **manual** — a developer implements it (the SDD serves as the spec)
3. Validate the SDD before the handoff: `forgia validate .forgia/sdd/FD-NNN/SDD-NNN.md`. If validation fails, report the problems and stop.
4. Update the SDD frontmatter (with `forgia_vault_sdd_update` and the current `expected_revision`, or directly):
   - Set `agent: <executor kind>`
   - Set `assigned_to: <name of the agent or person>`
   - Set `status: assigned`
5. Show the handoff summary:
   - The SDD path and parent FD
   - That the executor must read the SDD, implement within its scope and constraints, and fill the Work Log (Agent, Decisions, Output, Retrospective)
   - That acceptance (Gate 2) is done by an independent reviewer outside Forgia
6. If the executor is `manual`:
   - Show the SDD as a reference spec
   - Remind to fill the Work Log when done

## Paired features

Detect the layout first: `forgia_vault_fd_get` and `forgia_vault_sdd_get` return `layout: "paired"` for a paired item (a folder with `<ID>.json`, `<ID>.md` and `lifecycle.json`). The legacy instructions above apply unchanged to a legacy item. This method never runs `forgia archive` and never sets `reviewed`, `reviewer` or an approval.

A paired SDD is assignable only when its stored status is `ready` and its approvals are bound to the current revision (`forgia_vault_lifecycle_get`). It has no frontmatter to edit: the executor records attempts with `attempt_open` and `attempt_report` (the handoff summary says: the executor records attempts, not a Work Log), and a reviewer other than the executor records a review. Use `forgia_vault_contract_export` for the dispatch bundle.

## Important

- An SDD must have status "planned" or "assigned" to be assignable
- Never re-assign an "in-progress" SDD without user confirmation
- The Work Log must be filled regardless of who executes
- Do not set `reviewed`, `reviewer` or any approval status; assignment is not a review
- Do not launch or contact an executor yourself; the handoff to the external environment is performed by the user or their coordinator
