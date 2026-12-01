# Agent Instructions

Read `CLAUDE.md`, `.forgia/constitution.md`, and the relevant FD/SDD before changing
the product. Follow the project review gates and preserve validation evidence.

## Document language

- Follow an explicit project or user language decision. Otherwise preserve the
  language of the document being edited; new SDDs inherit their parent FD's
  language, and new FDs inherit the established vault language.
- If no language is established, ask once before generating substantial documents.
  The language of a chat does not change the language of project artifacts.
- Forgia's own new documentation, FDs, SDDs, reports, and work logs use English.
  Reply to the user in their conversation language.
- Preserve IDs, paths, machine-readable keys, status values, and section markers
  required by parsers. Do not translate historical documents wholesale without a
  separate request.

## Sources of truth and task tracking

FDs, SDDs, architectural decisions, and verification evidence belong in the
versioned Forgia vault. Execution ownership, claims, queues, and attempts belong
to the project's selected coordinator or tracker. Files in Git are not an atomic
job queue for concurrent agents.

Use the existing authoritative tracker for work already registered there. Keep
references to the corresponding FD/SDD rather than creating conflicting copies
of its contract. For a bounded change without a selected tracker, record scope,
progress, evidence, and follow-up in the relevant vault documents and Git review.
Select a coordinator with explicit ownership before dispatching concurrent work.

### Optional Beads integration

Beads (`bd`) and its Dolt backend are optional integrations, not prerequisites for
designing or validating Forgia documents. Use Beads when it has been selected for
the project; the presence of the CLI or `.beads/` alone is not a request to create
new tasks or initialize a database.

- Preserve existing issues, relationships, and backups. Removing or migrating a
  tracker requires a separate instruction and a verified handoff of its records.
- For an existing Beads assignment, inspect and update that assignment with JSON
  output (`bd show`, `bd update`, `bd close`). Never infer completion from an idle
  agent or a successful process exit alone.
- Only synchronize Dolt when a remote is configured and the destination and data
  transfer are authorized. Without a remote, keep a local backup and report that
  limitation; do not make a network push a mandatory completion step.
- Do not assume JSONL synchronization with Git or assume the `beads.enabled` flag
  disables every integration. Existing CLI call sites still detect Beads by
  availability; changing these instructions does not change runtime behavior.

## Non-interactive shell commands

Use non-interactive options for operations already authorized by the user. For
remote copies, use `scp -o BatchMode=yes`; for SSH, use `ssh -o BatchMode=yes`.
Avoid relying on interactive shell aliases. Non-interactive flags do not authorize
deleting data, overwriting unrelated work, or bypassing approvals.

## Session completion

1. Run checks appropriate to the change and the required project gates.
2. Record results, unresolved issues, and the next owner in the selected tracker
   or relevant vault documents. Distinguish delivery from acceptance.
3. Review the diff, preserve unrelated work, and commit using project conventions.
4. When publication is authorized, publish the intended branch, verify the remote
   result, and report any failure. Do not force-push shared history.
5. Remove only temporary resources created for this task after preserving their
   useful work. Never clear another session's stashes or branches as routine cleanup.
6. Hand off the verified state and any material limitations.

## Policy history

2026-12-01: at the user's explicit direction, document language follows the project
and Beads is optional. This replaces the earlier Italian-only documentation rule
and mandatory Beads/Dolt workflow; existing tracker data remains preserved.
