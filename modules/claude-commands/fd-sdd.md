Generate execution specs (SDDs) from an approved Feature Design.

## Instructions

Given FD identifier: $ARGUMENTS

Generated SDD prose and subsequent work logs inherit the parent FD's language
unless the user/project explicitly selects another language. Preserve required
section markers, schema keys, IDs, status values, and paths. Do not use the chat
language as an implicit override. Apply the same rule to file and MCP creation.

1. Read the specified FD file from `.forgia/fd/`
2. Verify the FD has `reviewed: true` and `status: approved`. If not, refuse and suggest `/fd-review` first

### Step 2.5: Check MCP Availability

1. Attempt to call `forgia_vault_sdd_list` (or `tools/list`) with a 3-second timeout
2. If successful: note "MCP vault tools available — using forgia_vault_sdd_create for SDD creation" and set `MCP_AVAILABLE=true`
3. If failed/timeout: note "MCP vault tools not available — using direct file creation" and set `MCP_AVAILABLE=false`
4. Cache this result — do not re-check MCP on subsequent steps

> MCP communication is local-only (stdio, same user) — no network exposure.

3. Read the SDD template from `.forgia/sdd/_templates/sdd-template.md`
4. Read the constitution from `.forgia/constitution.md`
5. Read the general conventions from the guides listed in the authoring context (general files)
6. Read principles from the guides listed in the authoring context (clean-code, SOLID, design-patterns)
7. Read language-specific conventions from the guides listed in the authoring context — load only the guides relevant to each SDD's language/stack
8. Read guardrails from `.forgia/guardrails/deny.toml` — include the deny list in each SDD's constraints
9. **Read threat model** (if present):
   - Check if `.forgia/fd/FD-NNN-threat-model.md` exists (where `FD-NNN` matches the FD identifier from step 1)
   - If the file exists, read it and extract the `## 4. Recommendations for SDDs` section
   - Parse each recommendation line (format: `N. **SDD-NNN**: <mitigation description>`)
   - Store the mapping of SDD numbers to their security mitigations for use in step 10
   - If the file does not exist, skip silently — no error, no warning. Proceed with SDD generation normally.
10. For each component listed in "SDD Previsti" in the FD, create an SDD.

   **Prepare the SDD content** for each component (same regardless of MCP availability):
   - Populate each SDD with:
     - **Scope**: derived from the FD's component description
     - **Interfaces**: from the FD's interface definitions
     - **Constraints**: language, framework, versions from the FD's architecture
       - If threat model mitigations were found in step 9 for this SDD number, add a `### Security (from threat model)` subsection at the end of the Constraints section. Each injected constraint is a bullet point ending with `(source: threat model)`. Example:
         ```
         ### Security (from threat model)
         - Add input sanitization for title/description (source: threat model)
         ```
       - If no mitigations match this SDD number, do not add the subsection
       - Mitigations are additive — never remove or modify existing constraints
     - **Best Practices**: from the guides listed in the authoring context + constitution + the language conventions among those guides
     - **Test Requirements**: specific to this component
     - **Acceptance Criteria**: verifiable, derived from FD verification criteria
     - **Context**: files to read, existing code to understand
     - **Constitution Check**: pre-filled from constitution.md
     - **Work Log**: empty, ready to be filled by the agent

   **MANDATORY: The last SDD must always be an Integration Wiring SDD.**
   This SDD is automatically added even if the FD does not list it. Its scope:
   - **Wiring**: `pub mod`, `use`, component registration, dependency injection setup
   - **Startup path**: who calls what, in what order — trace from entry point to leaf
   - **E2E test**: the complete flow from the public entry point (IPC, API, CLI) to the innermost component
   - **Acceptance criteria**: NOT "component X works" but "the user calls Y and Z happens"

   Why: without this SDD, each component is tested in isolation but never verified together.
   Pattern observed: code compiles, unit tests pass, but nothing works end-to-end because
   modules are never wired, functions are never called from the startup path, and integration
   is left as an implicit assumption that nobody verifies.

   ### Write each SDD file

   **If MCP_AVAILABLE**: for each SDD, call `forgia_vault_sdd_create` with these parameters:
   - `fd`: the FD identifier (e.g., `FD-006` or `FD-a3f2`)
   - `title`: the SDD title
   - `body`: the complete SDD Markdown body (without frontmatter) with all required sections (`## Scope`, `## Interfaces`, `## Constraints`, `## Test Requirements`, `## Acceptance Criteria`, `## Context`, `## Constitution Check`, `## Work Log`); in ordinary mode the optional `scope`, `constraints` and `acceptance_criteria` fields may be used instead of a full body
   - `tags`: from FD tags or `[]`

   The tool requires a parent FD that is reviewed and `approved` (or `in-progress`), creates the SDD as `planned`, and allocates the next sequential SDD ID unless an `id` is given. Do not pass `status`, `agent` or `assigned_to`. Use the returned paths when reporting to the user. Afterwards call `forgia_vault_validate` with the `fd` to check the SDD structure.

   **Error handling**: if `forgia_vault_sdd_create` is unavailable, fall back to the direct Write path for that SDD. If it fails with `conflict`, `policy_denied` or a parent-FD error, report it and stop instead of writing around it.

   **If MCP_AVAILABLE=false** (or MCP fallback after error):
   - Create directory `.forgia/sdd/FD-NNN/`
   - Create `SDD-001-kebab-name.md`, `SDD-002-kebab-name.md`, etc. using the Write tool directly

11. Update the FD status to "in-progress" (this is a lifecycle change, not a review: leave `reviewed` and `reviewer` exactly as the independent review recorded them)
12. **Optional Beads integration** (only when the project has selected Beads for
    this work and `bd` is available with an initialized `.beads/`):
   - Create a bd epic for the FD: `bd create "FD-NNN: <title>" --type=epic`
   - For each SDD, create a bd subtask: `bd create "SDD-NNN: <title>" --parent=<epic-id>`
   - Add dependencies between SDDs if they have interface contracts
   - Tag each bd task with the SDD id for cross-reference
13. Show the user:
   - List of generated SDDs with file paths
   - Beads epic and task IDs (if created)
   - Suggested next steps:
     - Review each SDD for completeness
     - Validate each SDD: `forgia validate .forgia/sdd/FD-NNN/SDD-001.md` (or `forgia_vault_validate` through an agent client)
     - Hand off each validated SDD to your external execution environment (agent client, coordinator or developer); Forgia does not execute SDDs. See the handoff guide in the documentation
     - If Beads is the selected tracker, check ready tasks: `bd ready`

## Paired features

Detect the layout first: `forgia_vault_fd_get` and `forgia_vault_sdd_get` return `layout: "paired"` for a paired item (a folder with `<ID>.json`, `<ID>.md` and `lifecycle.json`). The legacy instructions above apply unchanged to a legacy item. This method never runs `forgia archive` and never sets `reviewed`, `reviewer` or an approval.

For a paired FD, create each SDD with `forgia_vault_contract_create` (`kind: "sdd"`) only for an id already listed in the FD's `planned_sdds`; an id that is occupied in either layout or in the archive catalog returns `conflict`. The eight-section list above applies to legacy bodies; a paired SDD is a JSON contract (see `forgia_vault_authoring_context` with `kind: "contract"`) whose Markdown is generated. The FD must already be approved by a person other than its author; do not approve it here.

## Important

- NEVER generate SDDs from an unapproved FD
- **Never set review or approval fields.** Do not set or change `reviewed`, `reviewer` or an approval `status` on the FD or an SDD; only an independent reviewer records them
- Each SDD must be self-contained — an agent should be able to execute it without reading the FD
- The SDD is an agent-ready prompt, not traditional documentation
- Include enough context that the agent can work autonomously
- Cross-reference interfaces between SDDs so they produce compatible code
- Beads tasks mirror SDDs — they are NOT a replacement, they add dependency tracking
- Do not initialize Beads, create a second task queue, or require Dolt synchronization
  merely because a CLI is installed. Preserve existing assignments and use the
  project's selected coordinator for execution ownership.
