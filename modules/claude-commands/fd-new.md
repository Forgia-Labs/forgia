Create a new Feature Design (FD) in the Forgia vault.

## Instructions

Before writing the FD, resolve its document language from an explicit user/project
decision or the established language of existing FDs and the vault. Ask if there
is no clear convention. Do not switch document language to match a chat or an
issue's wording. Preserve schema keys, IDs, status values, paths, and required
section markers. User-facing messages follow the conversation language; quoted
messages below are examples, not a required output locale.

1. Parse arguments from: $ARGUMENTS
   Format: `[description or GitHub/GitLab issue URL/reference] [--repo owner/repo] [--gitlab-host hostname] [--context path]`
   - First argument can be:
     - A **GitHub issue reference**: URL (`https://github.com/owner/repo/issues/42`), `#42`, or just `42`
     - A **GitLab issue reference**: URL (`https://gitlab.com/owner/repo/-/issues/42`, `https://custom.host/owner/repo/-/issues/42`), or `gl#42`
     - A **free-text description** of the feature/task
     - Omitted — ask the user for a brief description
   - `--repo owner/repo` (optional): target repository for issue fetch. If omitted, infer from `git remote get-url origin`
   - `--gitlab-host hostname` (optional): GitLab host for self-hosted instances when using `gl#N` or bare number with GitLab target. Default: `gitlab.com`. Not needed when a full URL is provided (host is extracted from the URL).
   - `--context path` (optional): additional context file or directory to read

   **Platform detection rules:**
   - Argument matches `https://github.com/...` → GitHub
   - Argument matches `https?://[host]/[path]/-/issues/[0-9]+` → GitLab; extract host, owner/repo path, issue number
   - Argument matches `gl#[0-9]+` → GitLab; use `--gitlab-host` (default `gitlab.com`) and `--repo`
   - Argument matches `#[0-9]+` or bare `[0-9]+` → GitHub (default)
   - Anything else → free-text
   - Reject malformed references with: `"Unrecognized issue reference: <argument>. Use a GitHub/GitLab URL, #N, gl#N, or a text description."`

2. **Pre-flight checks**:
   - Verify `.forgia/fd/` exists. If not, tell the user: "Vault not initialized. Run `/project-init` first."
   - If the argument is a **GitHub issue reference**, verify `gh` CLI is installed by running `command -v gh`. If not found, tell the user: "gh CLI not found. Install GitHub CLI: https://cli.github.com/"
   - If the argument is a **GitLab issue reference**, verify that at least one of the following is available:
     - `GITLAB_TOKEN` environment variable is set (non-empty)
     - `glab` CLI is installed (`command -v glab`)
       If neither is available, tell the user: "A GitLab source requires GITLAB_TOKEN or the glab CLI. Install glab: https://gitlab.com/gitlab-org/cli or export GITLAB_TOKEN." — then stop execution and create no FD file.

### Step 2.5: Check MCP Availability

1. Attempt to call `forgia_vault_fd_list` (or `tools/list`) with a 3-second timeout
2. If successful: note "MCP vault tools available — using forgia_vault_fd_create" and set `MCP_AVAILABLE=true`
3. If failed/timeout: note "MCP vault tools not available — using direct file creation with sequential ID" and set `MCP_AVAILABLE=false`
4. Cache this result — do not re-check MCP on subsequent steps

> MCP communication is local-only (stdio, same user) — no network exposure.

3. **Determine the source** — GitHub issue, GitLab issue, or free-text:

   ### Path A: GitHub issue source

   Fetch the issue data using `gh api`:

   ```
   gh api repos/{owner}/{repo}/issues/{number}
   ```

   - Extract: `title`, `body`, `labels` (array of name strings), `assignee.login`, `milestone.title`
   - Fetch comments: `gh api repos/{owner}/{repo}/issues/{number}/comments`

   ### Path B: GitLab issue source

   URL-encode the project path: replace every `/` in `owner/repo` with `%2F` (e.g. `group/subgroup/repo` → `group%2Fsubgroup%2Frepo`). Use `{host}` extracted from the URL or from `--gitlab-host` (default `gitlab.com`).

   **Primary path — `GITLAB_TOKEN` is set:**

   Fetch the issue:

   ```
   curl -sf \
     -H "PRIVATE-TOKEN: $GITLAB_TOKEN" \
     "https://{host}/api/v4/projects/{owner%2Frepo}/issues/{number}"
   ```

   Fetch the notes (comments):

   ```
   curl -sf \
     -H "PRIVATE-TOKEN: $GITLAB_TOKEN" \
     "https://{host}/api/v4/projects/{owner%2Frepo}/issues/{number}/notes?per_page=20"
   ```

   **Fallback path — `glab` is available (no `GITLAB_TOKEN`):**

   Note: `glab` manages its own authentication. If not yet authenticated, the user must run `glab auth login` first.

   Fetch the issue:

   ```
   glab api projects/{owner%2Frepo}/issues/{number}
   ```

   Fetch the notes:

   ```
   glab api "projects/{owner%2Frepo}/issues/{number}/notes?per_page=20"
   ```

   **API error handling:** If either API call fails, tell the user the HTTP status code and the error — for example: `"GitLab API error: HTTP 401 — invalid or expired token."` / `"GitLab API error: HTTP 404 — issue not found or repository not accessible."` — then stop execution and create no FD file. Never silently continue after an API error.

   Extract from the issue response:

   | GitLab field                     | Maps to                                         |
   | -------------------------------- | ----------------------------------------------- |
   | `title`                          | FD `title`                                      |
   | `description`                    | Problem section body (rewrite, do not dump raw) |
   | `labels[]` (array of strings)    | `tags` frontmatter array                        |
   | `assignees[0].username`          | `assignee` frontmatter                          |
   | `milestone.title`                | Constraint note                                 |
   | notes `body` + `author.username` | Notes section (summarized)                      |

   Never echo or log `$GITLAB_TOKEN` in any output visible to the user. Note: the token is passed via the `curl -H` flag and will be visible in the process list (`/proc/pid/cmdline`) for the duration of the request — this is standard practice for CLI tools and acceptable given the short-lived nature of the call.

   ### Path C: Free-text description

   Use the user's description as the basis for the FD. Ask clarifying questions if the description is too vague.

4. **Discover local context**:
   - Scan for these files and read any that exist:
     - `docs/decisions/*.md` (ADRs)
     - `CONTRIBUTING.md`
     - `ARCHITECTURE.md`, `docs/ARCHITECTURE.md`
     - `.forgia/constitution.md`
     - the guides listed in the authoring context
     - `CODE_OF_CONDUCT.md`
     - `docs/*.md`
   - If `--context` argument was provided, also read files at that path
   - **Actually read the content** of all discovered files — do not just list them

5. **Read the FD template** from `.forgia/fd/_templates/fd-template.md` (fallback: `modules/vault-template/fd/_templates/fd-template.md`) to know the exact section structure. The generated FD MUST have ALL sections from this template.

6. **Determine the FD ID**:

   **If MCP_AVAILABLE**: prefer to pass an explicit `id` to `forgia_vault_fd_create` so an uncertain create can be reconciled with `forgia_vault_fd_get`. In ordinary mode the tool generates a hash-based ID (e.g., `FD-a3f2`) when `id` is omitted; in authoring mode (`--authoring`) an `id` should always be supplied (`FD-<alnum>`, taken from the highest existing number plus one when sequential IDs are used).

   **If MCP_AVAILABLE=false** (fallback):
   - List existing FD files in `.forgia/fd/` (excluding `_templates/`)
   - Find the highest FD number and increment by 1
   - Format: `FD-NNN` (zero-padded to 3 digits)

7. **Build the FD content** — prepare frontmatter values and body sections as described below, regardless of MCP availability. The difference is only in how the file gets created (step 7b).

   ### Frontmatter
   - `id`: the new FD ID
   - `title`: cleaned title (from issue or description)
   - `status`: "planned" (always; never an approval status)
   - `priority`: if from issue — "high" if labels contain "bug", else "medium"; if from description — "medium"
   - `effort`: "medium" (default)
   - `impact`: "medium" (default)
   - `author`: detect automatically — try `git config user.name`, fallback to `gh api user --jq '.login'`, fallback to empty
   - `assignee`: from issue assignee if available, or empty
   - `created`: today's date
   - `reviewed`: false (always)
   - `reviewer`: "" (always empty — only an independent reviewer sets it)
   - `tags`: from issue labels if available, else `[]`
   - `upstream_issue`: if from an issue source, use format `"owner/repo#number"`:
     - GitHub: `"owner/repo#42"`
     - GitLab on `gitlab.com`: `"owner/repo#42"` (same convention)
     - GitLab on a self-hosted instance: prefix with the hostname — `"git.example.com/owner/repo#42"`
     - Omit entirely if from free-text description

   ### Problem / Problema
   - If from issue: restructure the issue body into a clear problem statement. Extract the "what" and "why" — remove implementation details, code snippets, workarounds. Do NOT dump the raw issue body — rewrite it as a proper problem definition.
   - If from description: write a clean problem statement from the user's input.
   - Always write from the user's perspective, technology-agnostic (what, not how).

   ### Solutions Considered / Soluzioni Considerate
   - Identify solutions mentioned in the issue body/comments or user description
   - If only one solution is apparent, propose a second alternative with trade-offs
   - Each option MUST have **Pro:** and **Con / Contro:** items
   - Mark the recommended option as "(chosen) / (scelta)"

   ### Architecture / Architettura
   - Generate a **Integration Context** mermaid flowchart showing where the feature integrates in the existing system
     - Existing components in grey (`fill:#f0f0f0,stroke:#999`)
     - New components in green (`fill:#d4edda,stroke:#28a745`)
   - Generate a **Data Flow** mermaid sequence diagram showing component interactions
   - Base diagrams on information from ARCHITECTURE.md, ADRs, and codebase structure
   - If the architecture cannot be determined from available context, use `<!-- TODO: fill architecture diagram based on codebase analysis -->` and tell the user

   ### Interfaces / Interfacce
   - Define component interfaces based on the proposed solution
   - Fill the interface table: Component, Input, Output, Protocol

   ### Planned SDDs / SDD Previsti
   - Suggest a component breakdown for SDD generation
   - At least 1 SDD must be listed
   - Each entry: `SDD-NNN: description of component scope`

   ### Constraints / Vincoli
   - Include constraints from: CONTRIBUTING.md rules, milestone deadlines, label-implied constraints
   - Add technical constraints from discovered context

   ### Verification / Verifica
   - Create testable verification criteria based on the requirements
   - Each criterion should be a checkbox item

   ### Notes / Note
   - If from issue: link to the upstream issue (`Upstream: owner/repo#number`) and include relevant maintainer comments (summarized, not raw dumps)
   - List all auto-discovered context files as links

   ### 7b. Write the FD file

   **If MCP_AVAILABLE**: call `forgia_vault_fd_create` with these parameters:
   - `title`: the cleaned title
   - `author`: the detected author
   - `priority`: determined priority value
   - `tags`: from issue labels or `[]`
   - `upstream_issue`: the upstream reference (if from issue source)
   - `body`: the complete markdown body (all sections from Problem through Notes, assembled as a single string)

   Do not pass `status`, `reviewed` or `reviewer`: the tool creates the FD as `planned` and unreviewed. The result contains `id`, `path`, `frontmatter`, `body` and `revision`. Use the returned `id` and `path` for subsequent steps.

   **Error handling**: if `forgia_vault_fd_create` fails because the tool is unavailable, fall back to the direct Write path below. If it fails with `conflict` (the ID already exists) or `policy_denied`, report the error and stop instead of writing around it.

   **If MCP_AVAILABLE=false** (or MCP fallback after error): write the file directly using the Write tool at `.forgia/fd/FD-NNN-kebab-title.md` using the sequential ID determined in step 6.

8. **Verify the FD was NOT overwritten**: confirm no existing file was modified — only a new file was created.

9. **Show the user** the created file path and suggest next steps:
   - "FD created: `.forgia/fd/<FD-ID>-kebab-title.md`"
   - "Next step: `/fd-review <FD-ID>` (the reviewer must be independent of the author)"
   - If MCP was used, note: "ID generated with hash: `<FD-ID>`"

## Paired features

Detect the layout first: `forgia_vault_fd_get` and `forgia_vault_sdd_get` return `layout: "paired"` for a paired item (a folder with `<ID>.json`, `<ID>.md` and `lifecycle.json`). The legacy instructions above apply unchanged to a legacy item. This method never runs `forgia archive` and never sets `reviewed`, `reviewer` or an approval.

Paired creation is available: `forgia_vault_contract_create` (`kind: "fd"`) with the FD contract in the input form of the v1 schemas (read `forgia_vault_authoring_context` with `kind: "contract"`). Choose a free FD id from `forgia_vault_fd_list` plus the hash-ID syntax (`FD-<alnum>`); an id occupied in either layout returns `conflict`. List the SDDs you plan in `planned_sdds`: later SDDs can be created only for those ids. The legacy path above remains the default where the vault uses the legacy layout.

## Important

- Never modify existing FD files when creating a new one
- **Never set review or approval fields.** A new FD is always `status: planned`, `reviewed: false`, empty `reviewer`. Approval comes only from an independent `/fd-review`
- Use `.forgia/fd/` as the vault path (project-local)
- Follow the template exactly — do not skip sections. `/fd-review` will reject the FD if sections are missing
- The Problem section must be a clean rewrite, NOT a raw dump of the issue body
- Always include at least 2 solutions with pros/cons — this is a `/fd-review` requirement
- Architecture mermaid diagrams are MANDATORY — `/fd-review` will reject without them
- Actually read discovered context files to inform the FD content — don't just link them
- If any section cannot be determined from available information, use `<!-- TODO: ... -->` markers and tell the user what needs manual input
- The command must fail gracefully when `gh` is not installed (only affects issue path)
