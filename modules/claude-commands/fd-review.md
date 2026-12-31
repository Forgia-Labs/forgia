Perform mandatory review of a Feature Design before SDD generation.

## Instructions

Given FD identifier: $ARGUMENTS

0. **Independence.** This command may record a review (`reviewed`, `reviewer`, `status`) only when you are the reviewing agent and are independent of the FD's author: a session that wrote or revised this FD must not approve it. If you authored it, perform no approval and tell the user to run `/fd-review` in a separate reviewer session. Record only a review that actually happened; never record one on someone else's behalf.

1. Read the specified FD file from `.forgia/fd/`
2. Read the project constitution from `.forgia/constitution.md`
3. Read the general conventions from the guides listed in the authoring context (general files)
4. Read principles from the guides listed in the authoring context (clean-code, SOLID, design-patterns)
5. Read language-specific conventions from the guides listed in the authoring context — load ALL language guides listed there
6. Perform the review by checking EVERY item:

### Problem Definition
- [ ] Problem is clearly defined (not vague or too broad)
- [ ] Problem describes WHAT and WHY (not HOW)
- [ ] At least 2 solutions were considered with pros/cons
- [ ] The chosen solution is justified

### Architecture & Mermaid Diagrams (MANDATORY)
- [ ] **Integration Context diagram** is present — shows where the feature sits in the existing system (existing components in grey, new in green)
- [ ] **Data Flow diagram** is present — sequence diagram showing the interaction between components
- [ ] Diagrams are NOT the default template placeholders — they must reflect the actual feature
- [ ] Diagrams use correct Mermaid syntax (flowchart/sequenceDiagram)
- [ ] Components and dependencies are identified in the diagrams
- [ ] Interfaces between components are defined and match the diagrams
- [ ] No significant technical debt introduced

### SDD Planning
- [ ] SDD breakdown is listed (which components become separate SDDs)
- [ ] Each SDD has a clear, isolated scope
- [ ] Interfaces between SDDs are defined (contracts)
- [ ] **Integration Wiring SDD is present or acknowledged** — the last planned SDD must cover: wiring (mod/use/registration), startup path, E2E test from public entry point to inner component. If missing, the FD FAILS this check. If the FD has only 1 SDD (single component), integration wiring can be part of that SDD's scope — but it must be explicitly mentioned.

### Constitution & Security Compliance
- [ ] Respects all principles in constitution.md
- [ ] No violations of code standards
- [ ] Security guardrails reviewed (`.forgia/guardrails/deny.toml`)
- [ ] No proposed interfaces expose or require secrets in plaintext
- [ ] No file patterns in the FD would violate deny.toml read/write/execute rules
- [ ] **Threat model** (advisory) — check if `.forgia/fd/FD-NNN-threat-model.md` exists. If present, note "Threat model available" and verify it covers the FD's components. If missing, flag as advisory: "Threat model not present — consider `/fd-threat-model FD-NNN` for a security analysis." This is NOT a blocker — the FD can still pass review without a threat model.

### Verification
- [ ] Verification criteria are defined and sufficient
- [ ] Each criterion is objectively testable

5. If ALL checks pass (excluding advisory items):
   - Set `reviewed: true` and `reviewer: "<your actual identity, e.g. the agent and model name>"` in frontmatter (use `forgia_vault_fd_update` with the revision you reviewed, or edit the frontmatter directly)
   - Update status to "approved"
   - **Competitive FD check**: if the FD has `competes_with` entries, warn the user:
     "WARNING: Approving FD-NNN automatically rejects the competitors: FD-XXX, FD-YYY. Proceed? (Y/n)"
     If confirmed, set competitor FDs to `status: rejected`, `superseded_by: FD-NNN`, `rejected_reason: "Superseded by FD-NNN after review"`.
     If the user declines, set `reviewed: true` but keep `status: planned` (reviewed but not yet approved — team decision pending).
   - Report: "APPROVED — FD ready for SDD generation. Use /fd-sdd FD-NNN"
   - If any advisory items have recommendations, include them after the approval as "Note advisory" (e.g., missing threat model suggestion)

6. If ANY non-advisory check fails:
   - Keep `reviewed: false`
   - List all failed checks with specific feedback
   - Report: "CHANGES REQUIRED" with action items

## Paired features

Detect the layout first: `forgia_vault_fd_get` and `forgia_vault_sdd_get` return `layout: "paired"` for a paired item (a folder with `<ID>.json`, `<ID>.md` and `lifecycle.json`). The legacy instructions above apply unchanged to a legacy item. This method never runs `forgia archive` and never sets `reviewed`, `reviewer` or an approval.

For a paired FD, the independence fields and the review record go through `forgia_vault_contract_update` (with `expected_revision` and a rationale), and the approval itself is a separate `lifecycle_set` by a person other than the author, which is not part of this method. The planning gate does not exempt this method: a planning run that changes a lifecycle, a record or the contract files of an approved FD is flagged.

## Important

- This is a GATE — the FD CANNOT proceed to SDD generation without passing review
- Be strict: vague problems, missing diagrams, or undefined interfaces are failures
- Always check against the constitution
- Forgia stores the review fields but cannot verify them. Never set `reviewed: true` or an approval status unless every blocking check above passed in this session
