Scaffold a Forgia vault in the current project.

## Instructions

1. Check if `.forgia/` already exists in the current working directory
2. If it exists, ask the user if they want to update templates (non-destructive: never overwrite existing FDs/SDDs)
3. Create the directory structure:
   ```
   .forgia/
     constitution.md
     _dashboard.md
     fd/_templates/fd-template.md
     sdd/_templates/sdd-template.md
     ops/_templates/ops-task.md
     ops/active/
     ops/done/
     dev-guide/
       coding-conventions.md
       commit-conventions.md
       review-process.md
   ```
   The `dev-guide/` entry belongs to an unmanaged vault only. A managed vault (`forgia init --steering`, which writes `.forgia/steering.toml`) has no Dev Guide: its guides come from steering packages (`forgia steering`).
4. Copy templates from the forgia repo's `modules/vault-template/` directory (for a managed vault, every template except `dev-guide/`)
5. If the forgia repo is not found, use the built-in templates embedded in this command
6. Resolve document language from an explicit user/project decision or existing
   project documentation and vault content; ask once if no convention is clear.
   Preserve existing documents' language and record the convention in
   `constitution.md`. A chat language does not override the project convention.
   Ask the user to customize the remaining project-specific rules as needed.
7. Show next steps:
   - `/fd-new "feature name"` to create the first Feature Design
   - `forgia doctor` to verify the setup

## Important

- Never overwrite existing FDs, SDDs, or OPS tasks
- Always create the full directory structure even if some dirs are empty
- The `.forgia/` directory should be committed to version control
- Add `.forgia/ops/` to `.gitignore` if the user prefers private task tracking
