Verify implementation of a Feature Design after all SDDs are complete.

## Instructions

Given FD identifier: $ARGUMENTS

1. Read the specified FD file from `.forgia/fd/`
2. Read all SDDs in `.forgia/sdd/FD-NNN/`
3. Read the constitution from `.forgia/constitution.md`
4. Read principles from the guides listed in the authoring context (clean-code, SOLID, design-patterns)
5. Read language-specific conventions from the guides listed in the authoring context — use them to validate code style and patterns
5. For each SDD, verify:
   - Status is "done"
   - Work Log is filled (Agent, Decisions, Output, Retrospective sections)
   - All Acceptance Criteria are checked
   - Commit references exist and are valid
5. For the FD, verify:
   - All verification criteria in the FD's "Verifica" section are met
   - All listed SDDs have been completed
   - Run actual validation where possible (tests, linting, build)
6. Check constitution compliance:
   - Commit conventions followed
   - Code standards respected
   - No security violations
7. If ALL verifications pass:
   - Update FD status to "complete"
   - Report: "VERIFICATO — FD completato. Usa /fd-close FD-NNN per archiviare"
8. If ANY verification fails:
   - Keep FD status as "in-progress"
   - List all failures with specific issues
   - Identify which SDDs need rework
   - Report: "VERIFICA FALLITA" with action items

## Paired features

Detect the layout first: `forgia_vault_fd_get` and `forgia_vault_sdd_get` return `layout: "paired"` for a paired item (a folder with `<ID>.json`, `<ID>.md` and `lifecycle.json`). The legacy instructions above apply unchanged to a legacy item. This method never runs `forgia archive` and never sets `reviewed`, `reviewer` or an approval.

For a paired FD, replace steps 2 and 5 by reading records instead of the Work Log:

- `forgia_vault_lifecycle_get` for the FD and for each planned SDD: every planned SDD must be `finalized` or `cancelled`, and at least one `finalized`; report any `approval_stale` flag.
- `forgia_vault_attempt_list` for each SDD: the latest attempt is accepted, and the records verify.
- Read `WORKLOG.md` of each finalized SDD: its Retrospective must be present (a generated view; never edit it).
- Check each acceptance criterion against the review of the accepted attempt (`forgia_vault_attempt_get`).
- Report the derived status of the FD. If everything is in order, report that the FD is `complete` and suggest `/fd-close FD-NNN`; the stored status `closed` is set only there. Do not update the FD status in this method.

## Important

- Run actual validation commands where possible (test suites, build, lint)
- Every SDD must have a completed Work Log — this is non-negotiable
- This is the final gate before a FD can be closed
