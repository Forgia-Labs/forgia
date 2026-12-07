Close a completed Feature Design and update project records.

## Instructions

Given FD identifier: $ARGUMENTS

1. Read the specified FD file from `.forgia/fd/`
2. Verify the FD status is "complete" — if not, refuse and suggest `/fd-verify` first
3. Close:
   - Update FD status to "closed" in frontmatter
   - Move related OPS tasks from `ops/active/` to `ops/done/` if they reference this FD
4. Update changelog:
   - If `.forgia/CHANGELOG.md` exists, prepend an entry
   - If not, create it with the first entry
   - Format: `## [FD-NNN] Title — YYYY-MM-DD`
   - Include: summary of changes, SDDs completed, key decisions from Work Logs
5. Compile retrospective:
   - Aggregate "Retrospective" sections from all SDDs
   - Add a summary to the changelog entry
6. Report:
   - Confirmation of closure
   - Changelog entry created
   - Aggregate retrospective insights
   - Suggest `/fd-status` to see updated dashboard

## Paired features

Detect the layout first: `forgia_vault_fd_get` and `forgia_vault_sdd_get` return `layout: "paired"` for a paired item (a folder with `<ID>.json`, `<ID>.md` and `lifecycle.json`). The legacy instructions above apply unchanged to a legacy item. This method never runs `forgia archive` and never sets `reviewed`, `reviewer` or an approval.

For a paired FD: require the derived status `complete` (`forgia_vault_lifecycle_get`); read the current `lifecycle_revision`; set the stored status `closed` with `forgia_vault_lifecycle_set` (`to: "closed"`, `expected_revision`, `actor`); build the changelog entry from the retrospectives of the generated `WORKLOG.md` files and the decisions in the records. Step 3 above applies to ops tasks only. Closing is not archiving: you may mention that `forgia archive pack ... --prune` is an optional, separate step that the user runs; never run it.

## Important

- NEVER close a FD that hasn't been verified (status must be "complete")
- The closed FD stays in `.forgia/fd/` as historical documentation (not moved)
- SDDs stay in `.forgia/sdd/FD-NNN/` as permanent record
- The Work Log retrospectives are the most valuable output — preserve them
