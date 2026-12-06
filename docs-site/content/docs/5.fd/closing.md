---
title: "Closing an FD"
description: "Verify all SDDs are done, then close the FD with /fd-close. Closing never archives."
navigation:
  title: "Closing"
---

# Closing an FD

## Verify first

```
/fd-verify FD-001
```

Before closing, `/fd-verify` checks that:
- All SDDs under `FD-001/` have status `done`
- Every Work Log is filled (Agent, Decisions, Output, Retrospective sections)
- Acceptance criteria from the FD are met

If any SDD is still in progress or its Work Log is empty, verification fails. Fix it before closing.

For a **paired** FD, `/fd-verify` reads the derived statuses from the lifecycle (`lifecycle_get` for the FD and each SDD: every planned SDD `finalized` or `cancelled`, at least one finalized), the attempt records (`attempt_list`) and the generated `WORKLOG.md` (a retrospective must be present), and checks the criteria against the accepted attempt's review. It reports the derived status and, if everything is in order, suggests `/fd-close`. It never sets a status itself.

## Close

```
/fd-close FD-001
```

`/fd-close` performs:
1. Closes the FD (`status: closed`)
2. Updates the project changelog
3. Aggregates retrospectives from all Work Logs into a summary
4. Optionally syncs the board card to "Closed"

For a paired FD, `/fd-close` requires the derived status `complete`, sets the stored status `closed` through `lifecycle_set` with the current `expected_revision`, and builds the changelog entry from the retrospectives in `WORKLOG.md`. **Closing is not archiving.** Archiving is a separate, optional step (`forgia archive pack`, see [`forgia archive`](/docs/cli/archive)); the method may suggest it but never runs it.

## Rejecting an FD

If a competitive review selects a different approach:

```
/fd-close FD-001 --reject
```

The FD is closed with `status: rejected` and `superseded_by: FD-NNN`. It serves as a negative ADR — a record of the path not taken and why.

## After closing

The Work Log retrospectives feed back into future FDs. Patterns that worked well, failure modes discovered, and interface corrections are stored in `.forgia/learnings/` for the intelligent gate to reference when reviewing future proposals.
