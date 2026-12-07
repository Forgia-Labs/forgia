Show the status of all SDDs as recorded in the vault.

## Instructions

1. Read all SDD files from `.forgia/sdd/*/SDD-*.md`
2. Parse frontmatter and Work Log section
3. Display status for each SDD:

### Format

```
=== SDD Status ===

FD-001: My Feature
  SDD-001  [done]         component-a     external    2h 15m   3 commits
  SDD-002  [in-progress]  component-b     claude-code started 10m ago
  SDD-003  [planned]      component-c     (unassigned)

FD-002: Another Feature
  SDD-001  [assigned]     setup           external    (not started)

Summary: 4 SDDs — 1 done, 1 in-progress, 1 assigned, 1 planned
```

4. For completed SDDs, show Work Log summary:
   - Duration
   - Number of commits
   - Any issues from Retrospective

5. Highlight problems:
   - SDDs "in-progress" for more than 4 hours without Work Log updates
   - SDDs "done" with empty Work Log
   - SDDs "assigned" but never started

## Paired features

Detect the layout first: `forgia_vault_fd_get` and `forgia_vault_sdd_get` return `layout: "paired"` for a paired item (a folder with `<ID>.json`, `<ID>.md` and `lifecycle.json`). The legacy instructions above apply unchanged to a legacy item. This method never runs `forgia archive` and never sets `reviewed`, `reviewer` or an approval.

For a paired SDD show the derived status (`forgia_vault_lifecycle_get`: `ready`, `in-progress`, `accepted`, `finalized`, `cancelled`) with its flags (`approval_stale`), the attempts (`forgia_vault_attempt_list`: state, rounds, verification) and the retrospective from `WORKLOG.md` for finalized SDDs. Report archived SDDs with the count from `forgia status`.

## Important

- This is a READ-ONLY operation
- Status is what the SDD files record (frontmatter and Work Log). Forgia does not run or monitor executors, so it cannot tell whether an external executor is still running; treat a stale "in-progress" as something to ask the executor about
