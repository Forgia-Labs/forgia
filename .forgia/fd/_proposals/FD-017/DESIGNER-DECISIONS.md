# FD-017: designer decisions on points the contract left open

Author: Claude Fable integration coordinator (`claude-fable-5-2`), designer of FD-017.
This file is the designer's canonical reference for readings of FD-017 revision 8
(`bb78fd938c0266d8537e914e2ba2a0d3e7fe96ef24d17e3aba252b60182ae152`) that came up during the
execution and independent review of SDD-002. It changes no contract text. Each entry names the
contract sentence it reads, the decision, and the tests that hold it. If a decision here is found
to contradict the contract, the contract wins and the entry is corrected by a contract revision.

## D-1. Which entries the anchored-pattern gate counts (2026-12-31)

**Contract.** "Policy gate", fourth row: "A read pattern anchored at `.forgia/` that matches at
least one existing entry | the original tree | `policy_anchored_read`". "Source head": exactly
four paths are outside the head.

**Decision.** The two rules use different listings.

- The source head excludes exactly `.forgia/.authoring.lock`, `.forgia/archive/.archive.lock`,
  `.forgia/logs/` and `.forgia/run/`.
- The gate counts over every existing entry of the original tree, including entries below
  `.forgia/logs/` and `.forgia/run/`, because those files also move under `forgia/` and a pattern
  written for `.forgia/` stops covering them.
- **Exception: the two lock files are never counted by the gate.** They are artifacts of Forgia
  itself, `apply` creates `.forgia/.authoring.lock` before it recomputes the plan, and they hold
  no project content. A pattern anchored on a lock path is listed with a count of zero.

**Why this is a reading and not a change.** "Existing entries" of "the original tree" means the
project's entries; the lock files are not authored content and are excluded from the head for the
same reason. No policy file and no policy semantics change.

**Tests.** `internal/migration`: `TestAnchoredPatternGateCountsTheWholeOriginalTree` (exact path
below `logs/`, patterns on `run/**` and `logs/**`, a symbolic link counted by name, the two lock
files with count zero and the control `.forgia/archive/other.lock` that blocks) and
`TestSourceHeadExcludesExactlyFourPaths`.

## D-2. Descent into the runtime branches (2026-12-31)

**Contract.** The same row; "Every read goes through the existing store and policy. Content of a
denied path is never read, hashed or printed."

**Decision.**

- The plan lists names below `.forgia/logs/` and `.forgia/run/` only when at least one anchored
  pattern can reach that branch. With no such pattern (the stock 0.9.1 policy) it does not descend
  at all, so an unlistable runtime directory cannot fail the plan and cannot change the head or
  the digest.
- When a pattern can reach the branch and a directory there cannot be listed, the count is
  incomplete. The plan never passes an incomplete count as complete, and it is not an `io_error`:
  - for a **read** pattern anchored at `.forgia/` that is pertinent to the unlistable directory,
    `enable` is false, with a `policy_anchored_read` block that names the pattern and the path,
    and the pattern is marked `incomplete`;
  - for a **write** pattern anchored at `.forgia/` the entry is informative only, as write
    patterns are in the contract: it is listed with its count and marked `incomplete`, and it
    does not block.
- **Inside the source head, two different cases are kept apart.**
  - A directory that **the project policy forbids** Forgia to read: the directory is a manual
    `policy_denied` entry, never listed by any means, and the plan is still printed. If a read
    pattern anchored at `.forgia/` can reach below it, the count for that pattern is incomplete
    and the plan is blocked as above.
  - A directory that **the file system cannot list** (for example mode 000): the head cannot be
    certified, because it must hold every entry. With no pertinent anchored read pattern the
    plan fails with the store's `io_error`, as it did before; it is never enabled over a
    directory it could not read. With a pertinent anchored read pattern the outcome is the
    explicit blocked plan with the incomplete count, which names the pattern and the path.

  This keeps the plan read-only and leaves the behaviour for `logs/` and `run/` as stated: they
  are outside the head, so an unlistable directory there is an error for nobody unless a
  pattern reaches it.
- "Can reach" is decided with the existing policy matching, never with a second glob
  implementation. When it cannot be shown that a pattern does not reach a branch, the pattern is
  treated as reaching it.
- Names are listed relative to the project root with the root-anchored primitives the store
  already has; an absolute-path `Lstat` followed by `ReadDir` is not used, because the directory
  can change in between. File content is never opened. SDD-003 uses the same root identity checks
  in `apply`.

## D-3. What counts as a protocol document of an attempt (2026-12-31)

**Contract.** Reference-kind table, row "A `.forgia/` path stored with a digest in an attempt
record"; constraint "Reuse their readers and validators as they are".

**Decision.** The native inventory (`records.InventoryOf`) is the authority for which files are
records. Beside those records the plan reads `bundle.json` and the two exact contract copies of
the attempt (the FD and the SDD). Any other file in an attempt folder is not a record, whatever
its name or fields: `contract/readings.json`, `evidence/readings.json`, a `review-00.json`, a
`steering-recheck-000000.json`, a folder with an invalid attempt identifier. Such a file is part
of the paired folder: it is copied with the family and counted in the head. Whether the records
verify is the native verdict; the plan adds no stricter check.

An attempt folder that the inventory reports as **incomplete** (a valid identifier, no
`attempt.json`) is examined for `bundle.json` and the two exact contract copies only. No other
file of that folder is read as data.

**Observed with the native inventory (2026-12-31).** For each unexpected file named above the
inventory keeps `Verified` true and reports one `unexpected_entry` warning, so the family is
recovered. A record that is really invalid makes `Verified` false and the family
`records_unverified`.

## D-4. A root-level legacy SDD and a paired family (2026-12-31)

**Contract.** "A root-level SDD whose front matter parses and names this FD with the ID of one of
its SDDs makes the family `ambiguous_id`."

**Decision.** "The family" is any family, paired or legacy.

## D-5. When a migration is completed (2026-12-31)

**Contract.** Step 9: the completion file holds "the SHA-256 of the record, the plan digest, the
source head, the backup name". "Pending state": "no completion file bound to that record".

**Decision.** "Bound" means all of: the record is valid (`forgia.migration/v1`, required members
well formed); the completion file is valid; its `record_sha256` is the digest of the exact record
bytes; its `plan_digest`, `source_head` and backup name equal the record's. A parked original is
recognised only when `<staging>/.forgia` is a directory. Anything else is not completed. A clone
that holds a valid record and a bound completion file and no `forgia/` is completed with the
backup absent.

## D-6. Input pins other than the constitution (2026-12-31)

**Contract.** Reference-kind table, row "`inputs[].ref` of the form `file:.forgia/…`"; plan cases
F-10 and the input half of R-05.

**Finding.** The published schemas fix the `inputs` of an FD to the constitution pin and those of
an SDD to three fixed pins. A contract that validates cannot hold another `file:.forgia/…` input.

**Decision.** The rule stays implemented for any such input and is tested at the level of the
rule with synthetic input. End to end, a contract edited to hold such an input is
`contract_invalid` by the existing validation, and the reachable equivalents are tested through
guidelines. The two plan cases cannot be met literally without a schema change, which the
contract forbids. The independent reviewer confirmed this limit.

## D-7. Presence checks at the project root (2026-12-31)

**Contract.** "Any entry named `forgia` at the project root (file, directory or symbolic link)";
"Only the existence of the `.git` entry is tested; no Git file is read."

**Decision.** Both are `Lstat` checks on the name, never followed and never opened. A dangling
symbolic link named `forgia` gives `backup.state: blocked` like any other entry. `backup.state`
and `enable` are independent in the plan; `apply` refuses a blocked backup with its own rule.

## Note on the candidate of SDD-002 (2026-12-31)

The release coordinator's third snapshot of the production files (manifest
`146dcb49896c04316f1ce766420e0cc88170d2c8f84cd9114ff06d17059021bd`) and the official candidate
(manifest `d58866309d9f784fa5abe73910e1183e0aa9ff9e21a5c239e52a36010c881757`, same 505 production
files) differ in one file, `internal/migration/migration.go`, by the alignment of one struct field
that `gofmt` applied after the snapshot. No statement of that file and no contract text changed
for it; the execution receipt of SDD-002 records the same.
