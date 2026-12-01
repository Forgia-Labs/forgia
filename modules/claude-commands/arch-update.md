Update architecture and context files with what was actually implemented, based on SDD Work Logs from a closed FD.

## Instructions

Given FD identifier: $ARGUMENTS

1. **Parse the FD identifier**:
   - Extract the FD number from `$ARGUMENTS` (e.g., `FD-010`)
   - If no argument is provided, refuse: "Specify an FD identifier (for example `/arch-update FD-010`)."

2. **Pre-flight checks**:

   a. Verify that authored architecture exists: `forgia_vault_architecture_get` must report at least one slot with `state: "authored"` (without the vault tools: `.forgia/architecture/` contains at least one `.yaml` file that is not the untouched scaffold template). If not, refuse and tell the user:
      "No authored architecture found. Run `/arch-init` to create the project architecture."
      — then stop. Do NOT continue.

   b. Read the FD file from `.forgia/fd/FD-NNN*.md` (match the FD number from the argument).
      If the file does not exist, refuse: "FD not found: FD-NNN."

   c. Read the FD frontmatter and check the `status` field.
      If the status is NOT "closed", refuse:
      "FD-NNN is not closed. Run `/fd-close FD-NNN` first."
      — then stop. Do NOT continue.

3. **Check MCP Availability** (Step 0.5):

   The knowledge step is optional and is used only if the knowledge-graph tools (for example `forgia_arch_coherence`) are available; the native authoring tools do not provide them.

   a. Attempt to call `forgia_arch_coherence` (or `tools/list`) with a 3-second timeout.
   b. If successful: note "Knowledge graph available — using MCP composite skills for enhanced architecture analysis" and set `MCP_AVAILABLE=true`.
   c. If failed/timeout: note "Knowledge graph not available — using Work Log reading only (no code analysis)" and set `MCP_AVAILABLE=false`.
   d. Cache this result — do not re-check MCP on subsequent steps.

   > MCP communication is local-only (stdio, same user) — no network exposure.

4. **Read SDD Work Logs**:

   a. Find all SDD files in `.forgia/sdd/FD-NNN/SDD-*.md`
   b. For each SDD file, read the full content and extract:
      - The **Decisions / Decisioni** section (numbered list of decisions)
      - The **Retrospective / Retrospettiva** section (what worked, what didn't, suggestions)
      - The **Output** section (files created/modified)
   c. If ALL SDD Work Logs still contain only template placeholders (e.g., `<!-- decision 1: what and why -->` or `<!-- timestamp -->`), warn:
      "No data found in the Work Logs — nothing to update."
      — then stop. Do NOT continue.
   d. Collect all filled Work Log entries into a structured list for analysis.

5. **Read current architecture and context files** with `forgia_vault_architecture_get` and `forgia_vault_context_get` (keep the returned revisions), or directly from `.forgia/` when the vault tools are not available:

   - Read all `.forgia/architecture/*.yaml` files:
     - `system-context.yaml`
     - `containers.yaml`
     - `technology-decisions.yaml`
     - `quality-attributes.yaml`
     - `constraints.yaml`
     - `glossary.yaml`
   - Read all `.forgia/contexts/*.yaml` files (excluding `_template.yaml`)
   - Do NOT read files matching guardrail deny patterns: `**/.env`, `**/*.pem`, `**/*.key`, `**/.ssh/id_*`, `**/.aws/credentials`

6. **Analyze Work Logs and compute changes**:

   **If MCP_AVAILABLE**: use `forgia_arch_coherence` to detect drift between actual call paths in code and documented architecture. Use `forgia_context_map` to map code changes (from Work Log output files) to their bounded contexts. Combine MCP findings with Work Log analysis to produce more accurate change sets.

   **If MCP_AVAILABLE=false** (or fallback): analyze Work Logs and compute changes manually from text.

   For each filled Work Log entry, determine what architecture updates are needed based on these rules:

   | Work Log content | Target file | Update action |
   |-----------------|-------------|---------------|
   | New container/service introduced | `architecture/containers.yaml` | Add container entry following the schema: name, technology, description, bounded_context, ports, depends_on |
   | Container removed or renamed | `architecture/containers.yaml` | Update or remove the entry |
   | Interface was different than planned | `contexts/<name>.yaml` interfaces | Update interface contract, protocol, direction |
   | New dependency between contexts | `contexts/<name>.yaml` dependencies | Add to `depends_on` / `depended_by` |
   | Technology decision changed | `architecture/technology-decisions.yaml` | Update existing decision or add new one (next sequential ID: TD-NNN) |
   | Quality attribute measured | `architecture/quality-attributes.yaml` | Update with actual measured values |
   | New term introduced | `architecture/glossary.yaml` | Add term + meaning to the `terms` list |
   | Bounded context scope changed | `contexts/<name>.yaml` responsibilities | Update responsibilities list |

   For each potential change, record:
   - The **source**: which SDD and which Work Log excerpt motivated the change
   - The **target**: which file and field will be updated
   - The **action**: add, update, or remove
   - The **details**: the exact values to write

7. **Safety check — preview significant changes**:

   If more than 3 files will be modified, present the planned changes to the user BEFORE applying them:
   ```
   === Planned changes from FD-NNN ===

   File: .forgia/architecture/containers.yaml
     + Added container: <name> (from SDD-XXX: "<excerpt>")

   File: .forgia/contexts/<name>.yaml
     ~ Updated interface with <other>: protocol http → grpc (from SDD-YYY: "<excerpt>")

   Apply these changes? (Y/n)
   ```
   Wait for user confirmation before proceeding.

   If 3 or fewer files are affected, proceed directly.

8. **Apply updates**:

   For each change identified in step 6, modify the target YAML file. Write with `forgia_vault_architecture_write` (`path` relative to `.forgia`, e.g. `architecture/containers.yaml`) or `forgia_vault_context_write` (`name`), using `mode: "update"` and the `expected_revision` you read in step 5; the content is the complete updated YAML document. A `conflict` error means the file changed since you read it: read it again and recompute the change, never retry blindly. Without the vault tools, edit the files directly under the same rules. Read each slot back after writing and compare `content` and `revision`.

   - **YAML modification rules**:
     - Read the current file content before modifying
     - Preserve existing structure — add/update fields, never rewrite the entire file
     - Preserve comments in YAML files
     - Use 2-space indentation (no tabs)
     - Quote strings that contain special characters (`:`, `#`, `{`, `}`, `[`, `]`, `,`, `&`, `*`, `?`, `|`, `-`, `<`, `>`, `=`, `!`, `%`, `@`, `\`)
     - Empty arrays: `[]` on the same line
     - No trailing whitespace

   - **Adding a container** to `containers.yaml`:
     ```yaml
     - name: "<container-name>"
       technology: "<tech>"
       description: "<description from Work Log>"
       bounded_context: "<context-name>"
       ports: []
       depends_on: []
     ```

   - **Adding a technology decision** to `technology-decisions.yaml`:
     ```yaml
     - id: "TD-NNN"           # next sequential ID
       title: "<title>"
       status: "accepted"     # it was actually implemented
       date: "<date from Work Log>"
       context: "<context from Work Log>"
       decision: "<what was decided>"
       alternatives: []
       consequences: []
     ```

   - **Adding a glossary term** to `glossary.yaml`:
     ```yaml
     - term: "<term>"
       meaning: "<meaning from Work Log>"
     ```

   - **Updating a context** in `contexts/<name>.yaml`:
     - For interfaces: update or add the interface entry in the `interfaces` list
     - For dependencies: add to `depends_on` or `depended_by` as appropriate
     - For responsibilities: add or update items in the `responsibilities` list
     - For ubiquitous_language: add new terms if introduced

   - **Updating quality attributes** in `quality-attributes.yaml`:
     - If an attribute was measured, update its `target` or add a new field `actual` with the measured value

9. **Report changes**:

   After all updates are applied, produce a detailed report:

   ```
   === Architecture update from FD-NNN ===

   Applied changes:

   1. [containers.yaml] Added container "<name>"
      Reason (SDD-XXX Decisions #N): "<excerpt from Work Log>"

   2. [contexts/<name>.yaml] Updated interface with <other>
      Reason (SDD-YYY Decisions #M): "<excerpt from Work Log>"

   3. [glossary.yaml] Added term "<term>"
      Reason (SDD-ZZZ Decisions #K): "<excerpt from Work Log>"

   Total: N files modified, M changes applied.
   ```

   Each change MUST include the Work Log excerpt that motivated it — the user must see exactly what changed and why.

   If no changes were detected after analyzing all Work Logs:
   "Architecture is up to date — no changes needed from the FD-NNN Work Logs."

10. **Trigger architecture review**:

   After all updates are applied and reported, automatically run `/arch-review` to validate the updated architecture:
   "Running `/arch-review` to validate the coherence of the updated architecture..."

   Then execute the `/arch-review` skill to perform the coherence checks.

## Important

- This skill **MODIFIES vault files** — unlike `/arch-review` (read-only), this skill writes to `architecture/` and `contexts/`
- Before modifying any YAML file, always read its current content first — never blindly overwrite
- Preserve existing YAML structure and comments — add/update fields, never rewrite entire files
- Each update must be traceable: report the SDD and Work Log excerpt that motivated it
- NEVER close or modify the FD file itself — this skill only updates architecture and context files
- **Never set review or approval fields.** Do not change `reviewed`, `reviewer` or any approval status in any document (including the `status.reviewed` field of a context); review is performed by an independent reviewer outside this command
- Do NOT read files matching guardrail deny patterns: `**/.env`, `**/*.pem`, `**/*.key`, `**/.ssh/id_*`, `**/.aws/credentials`
- Do NOT write to: `.forgia/constitution.md`, `.forgia/config.toml`, `.forgia/guardrails/deny.toml`
- If a Work Log mentions something ambiguous, prefer NOT updating over making a wrong update — report it as a suggestion instead
- Generated/updated YAML must conform to the schemas in `modules/vault-template/`
