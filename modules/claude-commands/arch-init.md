Initialize the project's DDD architecture from a human-provided brief.

## Instructions

Given arguments: $ARGUMENTS

1. **Parse arguments**:
   - Extract the human brief (everything except flags)
   - Detect `--enrich` flag: if present, enable codebase-memory-mcp enrichment
   - If no brief is provided and no `--enrich` flag, treat as empty project (generate templates with TODOs)

2. **Pre-flight checks**:

   a. Verify `.forgia/` exists. If not, tell the user: "Vault not initialized. Run `/project-init` first."

   b. Determine whether authored architecture already exists. Call `forgia_vault_architecture_get` and `forgia_vault_context_get` (no arguments). Each slot reports a `state`:
      - `missing` or `template` (the file is absent or byte-for-byte the untouched scaffold template): the slot is **initializable**. A vault that was just scaffolded contains only template files, so this is the normal starting point.
      - `authored`: someone has already written content in the slot.

      If **any** architecture slot or any context is `authored`, **refuse** and tell the user:
      "Architecture already exists in `.forgia/architecture/`. Use `/arch-update` to change it."
      — then stop. Do NOT overwrite authored files.

      If the tools report `conflict: true` (legacy architecture data such as `architecture/system.yaml` is present), stop and tell the user to resolve the legacy files first; do not write.

      If the Forgia vault tools are not available in this session, inspect `.forgia/architecture/*.yaml` and `.forgia/contexts/*.yaml` directly instead: a file whose bytes equal the scaffold template in `modules/vault-template/` counts as initializable, any other content counts as authored.

3. **Check MCP Availability** (Step 0.5):

   The knowledge step is **optional**. It is used only if the knowledge-graph tool `forgia_arch_init` is available; the native authoring tools (`forgia_vault_*`) do not provide it.

   a. Attempt to call `forgia_arch_init` (or `tools/list`) with a 3-second timeout.
   b. If successful: note "Knowledge graph available — using MCP composite skills for enhanced architecture extraction" and set `MCP_AVAILABLE=true`.
   c. If failed/timeout/not registered: note "Knowledge graph not available — the design is brief-driven (built from the brief and the files read in the next steps)" and set `MCP_AVAILABLE=false`. This is the normal case in authoring mode and when the planning method runs from the shell; do not treat it as an error.
   d. Cache this result — do not re-check MCP on subsequent steps.

   > MCP communication is local-only (stdio, same user) — no network exposure.

4. **Read project context** — scan for these files and read any that exist:
   - `.forgia/constitution.md`
   - `README.md`
   - `ARCHITECTURE.md`, `docs/ARCHITECTURE.md`
   - `docs/*.md`
   - `go.mod` (detect Go stack)
   - `package.json` (detect Node/React stack)
   - `Cargo.toml` (detect Rust stack)
   - `pyproject.toml`, `requirements.txt` (detect Python stack)
   - `pom.xml`, `build.gradle` (detect Java stack)
   - `.forgia/config.toml`
   - Actually **read the content** of discovered files — do not just list them.

5. **Read the rules and templates** — they define the exact YAML structure for output. Call `forgia_vault_authoring_context` with `kind: "architecture"`: it returns the constitution, the deny policy, the developer guides, the six architecture files, `contexts/_template.yaml` and every authored context, with their revisions. Without the Forgia vault tools, read these files directly from `.forgia/` (the schema templates are also in `modules/vault-template/architecture/` and `modules/vault-template/contexts/_template.yaml` in the Forgia source).

6. **Optional enrichment** — only if `--enrich` flag was provided:

   a. Check if codebase-memory-mcp is available by attempting to call `list_projects`.
   b. If available, call these MCP tools to enrich the architecture:
      - `list_projects` — discover existing project structure
      - `get_architecture` — retrieve existing architecture knowledge
      - `search_graph` with relevant terms from the brief — find relationships, routes, packages, call paths
   c. If codebase-memory-mcp is NOT available, warn the user:
      "codebase-memory-mcp not available. Continuing without code enrichment."
      — then continue without enrichment. Do NOT fail.
   d. Merge enrichment data with the brief: enrichment fills gaps, brief takes precedence for explicit choices.

7. **Analyze the brief** and determine:

   **If MCP_AVAILABLE**: use `forgia_arch_init` to extract architecture knowledge from the codebase knowledge graph. The tool maps the output to `.forgia/architecture/` YAML structure (system-context, containers, technology-decisions). Merge MCP results with the brief — brief takes precedence for explicit choices, MCP fills gaps.

   **If MCP_AVAILABLE=false** (or fallback): the design is brief-driven — analyze the brief and the project context manually. Say so in the final report.

   Determine:
   - **System name**: inferred from README, project directory, or brief
   - **Actors**: who/what interacts with the system (users, external systems, APIs)
   - **Containers**: services, databases, frontends, message queues mentioned in the brief
   - **Technology decisions**: languages, databases, protocols, frameworks mentioned
   - **Bounded contexts**: distinct domain areas implied by the brief
   - **Glossary terms**: domain-specific terms from the brief

   If the brief is empty or not provided, generate placeholder structures with TODO markers for every field.

8. **Generate architecture files** — write these files in `.forgia/architecture/`.

   Write each file with `forgia_vault_architecture_write`: `path` is relative to `.forgia` (for example `architecture/system-context.yaml`), `mode` is `initialize`, and `expected_revision` is the revision returned by `forgia_vault_architecture_get` for that slot (`"absent"` for a missing file). `initialize` replaces an untouched template or creates the file and refuses authored content. After writing, read the slot back and compare `content` and `revision` with what you sent. Without the vault tools, write the files directly under the same rules.

   ### `.forgia/architecture/system-context.yaml`
   ```yaml
   # C4 Level 1: System Context
   # Generated by /arch-init from brief. Review and refine.

   name: "<system-name>"
   description: "<one-sentence description from brief>"

   actors:
     - name: "<actor-name>"
       type: "<person | system>"
       description: "<who/what this actor is>"
       interactions:
         - target: "<container or system part>"
           protocol: "<http | grpc | event | cli | file>"
           description: "<what the interaction does>"
   ```
   - Generate one actor entry per detected actor from the brief
   - If no actors detected, create one placeholder with TODO comments

   ### `.forgia/architecture/containers.yaml`
   ```yaml
   # C4 Level 2: Container Diagram
   # Generated by /arch-init from brief. Review and refine.

   containers:
     - name: "<container-name>"
       technology: "<e.g. Go, Python, PostgreSQL>"
       description: "<what this container does>"
       bounded_context: "<context-name>"
       ports: []
       depends_on: []
   ```
   - Generate one container entry per detected service/process/database
   - Link each container to its bounded context
   - If no containers detected, create one placeholder with TODO comments

   ### `.forgia/architecture/technology-decisions.yaml`
   ```yaml
   # Technology Decisions (ADR-style)
   # Generated by /arch-init from brief. Review and refine.

   decisions:
     - id: "TD-001"
       title: "<short description>"
       status: "proposed"
       date: "<today's date YYYY-MM-DD>"
       context: "<why this technology was chosen>"
       decision: "<what was decided>"
       alternatives: []
       consequences: []
   ```
   - Generate one decision per technology choice mentioned in the brief (language, database, protocol, framework)
   - Number sequentially: TD-001, TD-002, etc.
   - If no technology decisions detected, create one placeholder with TODO comments

   ### `.forgia/architecture/quality-attributes.yaml`
   ```yaml
   # Quality Attributes
   # Generated by /arch-init from brief. Review and refine.

   attributes:
     - name: "<!-- TODO: define quality attribute -->"
       description: "<!-- TODO: describe what this means for the system -->"
       target: "<!-- TODO: measurable goal -->"
       priority: "medium"
       rationale: "<!-- TODO: why this target -->"
   ```
   - Always generate with TODO placeholders — quality attributes require human input
   - If the brief mentions specific NFRs (latency, uptime, etc.), pre-fill those

   ### `.forgia/architecture/constraints.yaml`
   ```yaml
   # Constraints
   # Generated by /arch-init from brief. Review and refine.

   constraints:
     - name: "<!-- TODO: constraint name -->"
       type: "<!-- TODO: budget | team | timeline | compliance | technical -->"
       description: "<!-- TODO: what the constraint is -->"
       impact: "<!-- TODO: how this affects architecture decisions -->"
   ```
   - Always generate with TODO placeholders — constraints require human input
   - If the brief mentions specific constraints, pre-fill those

   ### `.forgia/architecture/glossary.yaml`
   ```yaml
   # Glossary — Ubiquitous Language
   # Generated by /arch-init from brief. Review and refine.

   terms:
     - term: "<domain-term>"
       meaning: "<definition in project context>"
   ```
   - Extract domain-specific terms from the brief
   - If no terms detected, create one placeholder with TODO comments

9. **Generate bounded context files** — write one file per detected context in `.forgia/contexts/` with `forgia_vault_context_write` (`name` is the kebab-case context name, `mode` is `initialize`, `expected_revision` from `forgia_vault_context_get`, `"absent"` for a new context). The YAML `name` must equal the requested `name`:

   ### `.forgia/contexts/<context-name>.yaml`
   ```yaml
   # Bounded Context: <Context Name>
   # Generated by /arch-init from brief. Review and refine.

   name: "<context-name>"
   responsibilities:
     - "<what this context owns>"

   ubiquitous_language:
     - term: "<context-specific term>"
       meaning: "<definition>"

   interfaces:
     - with: "<other-context-name>"
       protocol: "<http | grpc | event | shared-db>"
       contract: "<!-- TODO: define contract -->"
       direction: "<inbound | outbound | bidirectional>"

   dependencies:
     depends_on: []
     depended_by: []

   status:
     reviewed: false
     fd_created: false
     fd_completed: false
   ```
   - Name files in kebab-case: `<context-name>.yaml`
   - Each context must have `reviewed: false`
   - If no bounded contexts can be detected from the brief, create one placeholder context named `core.yaml`

10. **YAML formatting rules** — apply to ALL generated files:
   - 2-space indentation (no tabs)
   - Quote strings that contain special characters (`:`, `#`, `{`, `}`, `[`, `]`, `,`, `&`, `*`, `?`, `|`, `-`, `<`, `>`, `=`, `!`, `%`, `@`, `\`)
   - No trailing whitespace
   - Empty arrays: `[]` on the same line
   - Comment header at the top of each file

11. **Report results** to the user:
    - List all created files
    - Show counts: "Created N containers and M bounded contexts."
    - State whether the design was brief-driven (no knowledge graph) or enriched
    - Suggest next step: "Next step: review the generated files, then run `/arch-review` to validate them."

## Important

- **Never overwrite authored** `.forgia/architecture/` or `.forgia/contexts/` files — if any is authored, refuse and suggest `/arch-update`. Untouched scaffold templates are not authored content and are initialized normally
- **Never set review or approval fields.** Do not change `reviewed`, `reviewer` or any approval status anywhere; every generated context keeps `reviewed: false`. Review is performed by an independent reviewer outside this command
- The brief is the primary input — generate best-effort architecture from it
- With `--enrich`, codebase-memory-mcp is supplementary — brief always takes precedence
- Without `--enrich`, do NOT attempt to use codebase-memory-mcp
- On empty project (no brief, no context files): generate all files with TODO placeholders throughout
- Generated YAML must conform exactly to the schemas in `modules/vault-template/`
- Do NOT read files matching guardrail deny patterns: `**/.env`, `**/*.pem`, `**/*.key`, `**/.ssh/id_*`, `**/.aws/credentials`
- Do NOT write to: `.forgia/constitution.md`, `.forgia/config.toml`, `.forgia/guardrails/deny.toml`
- All generated files should have a comment header noting they were generated by `/arch-init` and should be reviewed
