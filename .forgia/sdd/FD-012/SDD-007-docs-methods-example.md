---
id: "SDD-007"
fd: "FD-012"
title: "Documentation, method texts, templates, scripted demonstration and the getting-start example"
status: done
revision: 1
fd_revision: 4
agent: ""
assigned_to: ""
created: "2026-12-06"
started: ""
completed: "2026-12-08"
tags: [docs, methods, site, schemas, demo, release, getting-start, e2e]
---

# SDD-007: Documentation, methods, example and demonstration

> Parent FD: [[FD-012]], revision 4, Gate 1 PASS WITH NOTES by an independent
> Claude Sonnet reviewer (AI). Reviewed FD content SHA-256:
> `037a804644127cb23c0e5cc78431dd9de42b6b6b3f3c21a56e6a5906dc64779d`.
> Depends on SDD-001..SDD-006 (002A, 002B, 002C, 003, 004, 005A, 005B, 006) being
> accepted and integrated: every command, flag, tool, rule ID, JSON shape and limit
> documented here is taken from the merged code and `--help`, never from the drafts.
> Where a draft and the merged code differ, the code wins and the difference goes to the
> Work Log. This is the last SDD: it closes FD acceptance 1 (scripted sequence), 10
> (site gates), 11 (docs and example) and prepares the publication of mandate
> "Explicit release instruction" (v0.9.0).

## Scope

Make the delivered feature usable and verifiable by people who did not write it, and
stage its publication. Nothing in this SDD changes Go behavior.

1. **Documentation (English, generic, no private consumer names):** README entry,
   Getting Started path with paired creation, five CLI reference pages, MCP reference
   (authoring and ordinary catalogs, roles, `precondition_failed`, schemas), an example,
   a v0.8 to v0.9 migration guide, architecture, `native-mcp-authoring.md`, release notes
   `docs/release-notes/v0.9.0.md`, CONTRIBUTING import graph, a third-party notices file.
2. **Published JSON Schemas** under `/schemas/v1/` of the site (decision 1).
3. **Method texts and templates** that read records for paired SDDs and keep legacy
   behavior; closing is never archiving; the constitution is not amended (decision 3).
4. **The scripted full demonstration** (FD acceptance 1) on the built binary, with
   captured output as evidence (decision 2).
5. **The `Forgia-Labs/getting-start` update** (separate repository, separate
   publication after the release): example `02-paired-contract`, verified against the
   released binary.
6. **Publication order and gates** (Interfaces 8) and the CI changes that enforce them.

Out of scope: any Go change outside tests, Git operations, the tag, release assets,
Pages deployment, the getting-start push (the coordinator performs them; this SDD
prepares and verifies), a constitution amendment, converting legacy documents, remote
storage, a new CLI command.

### Owned files (disjoint from every other SDD; edits listed are the only ones)

- Repository docs: `README.md`, `CONTRIBUTING.md`, `CLAUDE.md` (key concept 5 only),
  `docs/architecture.md`, `docs/native-mcp-authoring.md`, `docs/release-notes/v0.9.0.md`
  (new), `THIRD_PARTY_NOTICES.md` (new), `.gitignore` (one line: `docs-site/public/schemas/`).
- Site content `docs-site/content/docs/**`: edits of `index.md`, `1.getting-started/{index,
  2.first-feature,3.lifecycle,4.migration}.md`, `2.cli/{index,3.status,4.validate,5.skill,
  8.mcp}.md`, `3.mcp/{index,1.authoring}.md`, `4.examples/index.md`, `5.fd/{index,creating,
  reviewing,closing}.md`, `6.sdd/{index,generating,handoff}.md`, `7.constitution/index.md`;
  new pages: `1.getting-started/5.paired-features.md`, `1.getting-started/6.migrate-0-9.md`,
  `2.cli/9.contract.md`, `2.cli/10.lifecycle.md`, `2.cli/11.attempt.md`,
  `2.cli/12.finalize.md`, `2.cli/13.archive.md`, `3.mcp/2.paired-tools.md`,
  `3.mcp/3.schemas.md`, `4.examples/2.paired-contract.md`. `docs-site/README.md` (schema
  sync note).
- Site tooling: `docs-site/scripts/smoke-test.sh` (page list, schema check),
  `docs-site/scripts/sync-schemas.sh` (new), `docs-site/package.json` (`pregenerate`,
  `predev`, `prebuild` hooks only), `.github/workflows/ci.yml` (jobs `demo` and the Go
  1.27.4 subset; no other job changes).
- Methods: `modules/claude-commands/{fd-verify,fd-close,fd-feedback,fd-status,sdd-status,
  sdd-assign,fd-sdd,fd-new,fd-review}.md` (and `sdd-dry-run.md` only if decision 7
  requires); templates `modules/vault-template/{fd,sdd}/_templates/*` and
  `.forgia/{fd,sdd}/_templates/*` (kept identical, see Interfaces 3);
  `.forgia/dev-guide/review-process.md` and `modules/vault-template/dev-guide/
  review-process.md` (Gate 2 and Gate 3 wording, kept in sync);
  `.forgia/dev-guide/coding-conventions.md` and its module twin only for `/fd-verify`
  wording. Not edited: `.forgia/constitution.md`, `modules/vault-template/constitution.md`,
  `docs/history/**`, `docs/release-notes/v0.8.0.md`, `.forgia/CHANGELOG.md` history.
- Tests and scripts: `scripts/demo-fd012.sh` (new), `tests/fd012_demo_test.go`,
  `tests/fd012_docs_test.go` (new), `tests/testdata/fd012-demo/**`,
  `tests/testdata/fd012-docs/**` (new), assertions of `internal/skill/embedded_test.go`
  that pin method text content (edit limited to digests or lines naming changed texts).
- Separate repository `workspaces/forgia-getting-start` (one writer, own branch, own
  publication): `README.md`, `FORGIA_VERSION`, `scripts/smoke-test.sh`,
  `scripts/mcp_replay.py` (generalized, Interfaces 6), `examples/02-paired-contract/**`
  (new), `examples/01-task-list/**` (unchanged byte for byte), `.github/workflows/smoke.yml`
  (unchanged in shape).
- This SDD's Work Log only.

**Checkpoints** (each ends with a Work Log line "<X> green" and a coordinator check):
**A** (reference docs and schemas on the site, rows A), **B** (method texts, templates,
architecture, CONTRIBUTING, notices, release notes, rows B), **C** (demo, docs test, CI,
evidence, rows C), **D** (getting-start, after the release exists, rows D; D is a
separate Work Log entry and may be accepted days after A..C).

### Hand-off checklist (every hand-off to SDD-007, collected; each item has a test row)

H = documented where the Interfaces say; "T" = verified by the docs test or the demo.

| # | From | Item | Where |
|---|---|---|---|
| 1 | 002A | Notices file for `jsonschema/v6` v6.0.3 (Apache-2.0) and `golang.org/x/text` (BSD-3-Clause) with the license texts and copyright lines recorded in the 002A Work Log | `THIRD_PARTY_NOTICES.md`; README |
| 2 | 002A, 002B | CONTRIBUTING edges `contract -> vault`, `contract -> guardrails` | CONTRIBUTING, architecture |
| 3 | 002A | Extension-value restrictions (decision 9: `extensions` strict, integers only, no NUL or lone surrogates, FD: integers only) | MCP schemas page, authoring doc |
| 4 | 002A | Rendering formats (pair Markdown blocks, canonical JSON, `rationale`, `json_not_canonical` warning, `pair_block_drift`, `pair_unbound`) | architecture, authoring doc, contract CLI page |
| 5 | 002A/003 | `contract_update` requires `rationale` after a hand edit; `contract_repair` outcomes (`lifecycle_missing`) | contract CLI page, paired tools page |
| 6 | 003 | Catalog 20 authoring and 20 ordinary tools names (plus 3 archive read tools and the records tools in ordinary only; see decision 8 for the literal counts) | authoring doc table, paired tools page |
| 7 | 003 | `authoring_context kind contract`, `layout`/`flags` keys, legacy-tool refusals, `precondition_failed` with `details[]` | authoring doc, paired tools page |
| 8 | 003 | Ordinary-only tools and arguments; number-normalization limitation (003 decision 7) | paired tools page |
| 9 | 003 | CLI reference: all commands, flags, exit-code table, `--json` envelope, paired `validate` and `status` | CLI pages |
| 10 | 003 | Planning gate paragraph (lifecycle, records, paired files, planning runs only, `fd-review` not exempt) | architecture, `5.skill.md`, `5.fd/reviewing.md` |
| 11 | 003 | Migration: v0.8 binary must not write a paired vault; duplicate IDs are `conflict`; 15-tool authoring pin must accept five new tools | migration guide, release notes |
| 12 | 003 | `CLAUDE.md`/`AGENTS.md` mentions, release notes 0.9.0 additive | CLAUDE.md, notes |
| 13 | 004 | Layout tree with FD copies under `contract/`; six record tools and `forgia attempt`, `forgia sdd finalize` | architecture, attempt and finalize pages |
| 14 | 004 | Payload shapes with the e2e payloads; operations table with rule IDs; `precondition_failed` details; idempotent retry (`written:false`); `attempt repair` | attempt page, examples |
| 15 | 004 | `--role` is a convenience, not a security boundary; attribution is a recorded claim; secret scan and token-boundary limitation; artifact reference | paired tools page, architecture |
| 16 | 004 | `WORKLOG.md` is a generated view; Work Log interpretation; decisions 1-13 where user-visible; methods read records | architecture, constitution page, methods |
| 17 | 005A | Archive layout, identity syntax, packability (rejected/abandoned FDs: both orders work; legacy duplicate IDs; `_` files left), `verify` (takes the archive lock; creates empty `archive/.archive.lock`), `resolve`, `extract` (layout, target rules), release indexes | archive page |
| 18 | 005A | Limits: 2,000 members, 32 MiB member, 1 GiB pack, ratio 1,000 with Store fallback, 240-byte paths; first read of an archived file hashes the whole pack once per process; archiving shrinks the active vault, not Git history | archive page, architecture |
| 19 | 005B | `pack` selection, prune, order, one-run prune, refusal rule IDs, `restore`/`catalogued`, `prune_kept_*`; `recover` journal rows, orphans, quarantine, retired, never deleted; conflicted pack recovered into `aborted` then repeat `pack`; `repack`; transient window of an interrupted prune; lock behavior (writers wait only short steps; `pack` and `verify` wait up to 15 s) | archive page, recovery guide |
| 20 | 006 | Eight archive commands (flags, JSON, exit table, `--lock-wait`, `archive_locked`, `journal_unfinished`), three MCP tools (schemas, windows, base64, policy re-check, read-only), after-prune behavior (`archived` rule, active wins, mutation refusals), `status` archived line, role sets (`archive_resolve` coordinator-only under `--role`) | archive page, paired tools page |
| 21 | 006 | Release cookbook (pin `identity@rev`, resolve after repack); interruption and recovery guide using the E2E-A commands; snapshot limitation (same size and mtime); crash hook is test-only and tagged | archive page, architecture |
| 22 | 006 | Scripted demonstration repeating E2E-A on the release binary | `scripts/demo-fd012.sh`, Interfaces 4 |
| 23 | FD | Compatibility list: no rewrite, opt-in, coexisting layouts, closed legacy features archivable verbatim, no synthesized records, in-flight legacy SDDs, version 0.9.0, tag v0.8.0 untouched | migration guide, release notes |
| 24 | survey 6 | Every Work Log, closing and archiving text (Interfaces 3 table) | methods, site, repo docs |

The coordinator-owned items of 006 (call-site grants, `archive_resolve` in executor and
reviewer role sets, "six" versus seven record tools) are read from the merged code; this
SDD documents the final state and records any mismatch in the Work Log (escalation).

### Decisions for review (FD ambiguous or silent; fail-closed choice)

1. **Schemas on the site by build-time copy, checked.** `docs-site/scripts/
   sync-schemas.sh` copies `schemas/v1/*.schema.json` into `docs-site/public/schemas/v1/`
   before `generate`, `dev` and `build` (npm `pre` hooks); the copies are untracked
   (`.gitignore`), so they cannot drift. The smoke test compares file names and bytes
   (`cmp`) of `.output/public/schemas/v1/` with `../schemas/v1/` and fails on any
   difference or missing file; the URL `https://forgia-labs.github.io/forgia/schemas/v1/
   <name>.schema.json` equals the `$id` in each schema (checked). Option: commit the
   copies; rejected (two sources of truth). The script uses `cp` into a directory it
   recreates with `mkdir -p`; it removes nothing and the executor never runs `rm`
   (stale files are detected by the smoke set comparison; a clean CI checkout has none).
2. **The demonstration is a standalone Go test plus a wrapper script**, not a
   reference to the SDD-004/006 e2e suites. `tests/fd012_demo_test.go` (`TestFD012Demo`)
   drives the **release-shaped binary** named by `FORGIA_DEMO_BIN` (default: built from the
   checkout with the release ldflags into a temp directory) through FD acceptance 1 using
   CLI and MCP; `scripts/demo-fd012.sh <binary> <output-dir>` runs it with
   `go test -run TestFD012Demo -v -count=1` and writes `demo-fd012.log` and a normalized
   transcript. Reason: the release gate needs the same steps on the **uploaded artifact**,
   and the SDD-004/006 suites use test-built binaries and the crash build. The e2e suites
   remain the evidence for crash points; the demo repeats the user-visible path.
3. **Constitution principle 3 is not amended.** The docs state the interpretation
   (FD "Work Log transition"): for a paired SDD, `WORKLOG.md`, generated from immutable
   records with Agent, Decisions, Output and Retrospective content, is its Work Log, and
   finalization requires a retrospective. The proposed clarification ("execution records or
   Work Log") is shown in `7.constitution/index.md` and in the release notes as **proposed,
   needing explicit project consensus and versioning (principle 4)**; the two constitution
   files are byte-unchanged (asserted by test). The PO decision is a release-notes open item.
4. **Closing, finalizing and archiving are three words.** "Finalize" is `sdd_finalize`
   (an SDD is accepted and bound), "close" is the FD stored status `closed`
   (`lifecycle_set`/`/fd-close`), "archive" is only `forgia archive pack` (ZIP packs and
   catalog). `/fd-close` never archives; for legacy FDs the word "Archive:" in the method
   becomes "Close:". Archiving is an optional later step the method may suggest, never run.
5. **Dashboard and CHANGELOG stay unchanged in format.** `.forgia/_dashboard.md` is a
   Dataview over frontmatter; paired Markdown carries identity keys only, so a paired item
   shows through `forgia status`. The executor documents the limitation in the CLI status
   page and does not edit `_dashboard.md` (option for review: derive a dashboard view).
   The `.forgia/CHANGELOG.md` entry format fixed by `fd-close.md` is kept for both layouts.
6. **Release notes are not a draft in the file.** `docs/release-notes/v0.9.0.md` has no
   date and no "draft" banner (a banner would need a post-tag edit); draft status is
   process: the PR is a draft until Linux CI is green and the release gate passes. The
   notes name the release by version only.
7. **Method count and wording.** The embedded method set stays 19; no new method is added
   (`review-process.md` keeps "19 embedded slash commands"). `sdd-dry-run.md` changes only
   if the token-estimate sentence naming the Work Log must mention `WORKLOG.md`.
8. **Catalog counts are written from the merged code.** The FD says the authoring catalog
   grows from 15 to 20 and the ordinary catalog follows the SDD-003 formula; the docs
   list names (generated from `tools/list` by the docs test), and any literal total in
   text is asserted by the docs test against the binary, never typed from a draft. If the
   merged totals differ from the hand-off wording ("20/20", "six" versus seven record
   tools), the code wins and the difference is reported to the coordinator.
9. **Doc examples are executed, not trusted.** Examples are files under
   `tests/testdata/fd012-docs/` embedded in pages through marker comments
   (`<!-- example: <file> -->` before a fenced block); the docs test checks byte equality
   and runs the scenario (Interfaces 5). Plain prose commands outside markers are limited
   to `forgia ... --help`-verifiable syntax.
10. **Getting-start example 02 uses only CLI and the recorded-file MCP replay**, no model;
    the Python replay is generalized to a scenario table, not duplicated (Interfaces 6).
11. **`FORGIA_VERSION` changes only after the release exists.** The getting-start branch is
    prepared and tested against the locally built binary with `FORGIA_BIN`, but the pinned
    version file and the CI download are exercised only against the published `v0.9.0`
    asset; the push waits for it.

## Interfaces

### 1. Repository documents

- **README.md:** keep the short style. Add under "Using Forgia" a bullet "Paired contracts,
  records and archives (0.9)": FD/SDD pairs (Markdown for people, JSON for tools),
  `forgia contract|lifecycle|attempt|sdd finalize|archive`, MCP tools, link to the site
  pages; add 0.9 to "Upgrading" with the guide link; add a License section line pointing to
  `THIRD_PARTY_NOTICES.md` (Forgia itself stays MIT). The removed-commands gate must pass.
- **docs/architecture.md:** update "Lifecycle and gates" (stored statuses versus **derived**
  statuses: `in-progress`, `delivered`, `accepted`, `finalized`, `complete`, `approval_stale`
  and their precedence as implemented in `internal/records` and `internal/contract`), "The
  vault" (layout of a paired feature including the FD copies under `contract/`, `attempts/`,
  `finalization.json`, `WORKLOG.md`; `.forgia/archive/` tree: `packs/`, `catalog/`,
  `releases/`, `journal/`, `retired/`, `quarantine/`, `tmp/`, `.archive.lock`), a new
  "Archive model" section (immutable ZIP packs, indexes, catalog identity and revision,
  releases, journal and recovery, repack and retire, lock order archive then vault) and
  "Package map" (`contract`, `records`, `archive` and the import graph). A **"What compression
  does and does not do"** paragraph: ZIP shrinks the working tree and gives integrity checks
  and stable references; it does not remove Git history, does not hide denied content (policy
  is re-checked on reads), does not delete retired or quarantined packs, and the first read of
  an archived file hashes its whole pack once per process (up to 1 GiB); limits listed in
  one table (item 18). State the accepted limitations: no signatures, attribution is a claim,
  same-size same-mtime pack rewrite is not seen by planning runs, TOCTOU window of the FD.
- **CONTRIBUTING.md:** replace the import list by the one produced by
  `go list -deps`-style facts of the merged code (executor computes it, test row B): expected
  `contract -> guardrails, vault`; `records -> contract, guardrails, vault`; `archive ->
  contract, records, vault` (and `guardrails` if imported); `mcp -> board, config, contract,
  records, archive, vault`; `cmd -> ... plus the three`. Extend the layout tree
  (`internal/contract`, `internal/records`, `internal/archive`, `schemas/v1`) and the
  testing section (docs test, demo test, crash build tag `fd012crash`, never in release).
  Disambiguate "archived history" (`docs/history`) from the archive feature (item 24); the
  line "Update the Work Log in the SDD file when done" gets "(paired SDDs: records)".
- **CLAUDE.md:** key concept 5 becomes "Work Log in SDD is mandatory (legacy) / generated
  `WORKLOG.md` from attempt records (paired)"; stack list adds the archive; nothing else.
- **docs/native-mcp-authoring.md:** catalog table (authoring 20 tools: the five new names
  `contract_create`, `contract_get`, `contract_update`, `contract_validate`, `lifecycle_get`
  plus `contract_repair` as the merged code and FD refinement define it), text for each,
  `precondition_failed` in the error-code list and envelope with `details[]` `{rule, path,
  message, repair}`, `authoring_context kind contract` (2 MiB budget), the `layout` and
  `flags` keys, legacy-tool refusals on paired IDs, a paired step ("Step 5b") and the Step 6
  resume sample for a paired SDD (reads, no Work Log edit), "Ordinary mode changes" extended
  by the ordinary-only tools, a note that legacy `validate FD-x` on a paired ID is refused.
  Pinned-catalog clients: "accept five new tools".
- **`THIRD_PARTY_NOTICES.md`:** module, version, license, copyright holders and full license
  text for each distributed third-party module, taken from the 002A Work Log and verified
  against `go list -m all` of the merged `go.mod` (a test, row B, fails when a direct or
  indirect module in `go.mod` has no entry). Referenced by README and the release notes.
- **`docs/release-notes/v0.9.0.md`:** headings as v0.8.0: Summary; Additive changes
  (commands, tools, schemas, error code `precondition_failed`, role flag, archive);
  **No breaking changes** with the exact compatibility list (23); Behavior to know (v0.8
  binaries must not write a paired vault; catalog pins; lock waits; first-read pack hash;
  limits); Open items (constitution clarification proposed, PO decision); Upgrade link;
  Verification line naming the gates. The word "removed" appears only for `exec/batch/watch`
  if at all (release-notes is outside the gate but the file stays generic).

### 2. Site content

Every new page has the front matter of its siblings, English, generic placeholders, and
links written `/docs/...` (never `/forgia/docs/`).

| Page (route under `/docs/`) | Content |
|---|---|
| `getting-started/paired-features` | Path: init, `contract_create` (FD), approve through `lifecycle set`, create SDD, mark ready, attempt open/report/review/decide, finalize, close, archive; MCP-first with the CLI equivalent; how paired and legacy differ in one table |
| `getting-started/migrate-0-9` | Item 23, plus: how to tell layouts apart (`layout` key, `forgia status`), "finish in legacy" versus "re-plan as paired referencing the old one" for in-flight SDDs, archiving closed legacy features (`forgia archive pack legacy-fd:...`), checking a mixed vault with `forgia validate --json`, rollback (v0.9 can read both; do not run v0.8 on a paired vault) |
| `cli/contract`, `cli/lifecycle`, `cli/attempt`, `cli/finalize`, `cli/archive` | One section per subcommand: purpose, synopsis, flags, input JSON, `--json` result keys, exit codes, errors with rule IDs, one example each (marked, Interfaces 5). `archive` also: recovery guide (E2E-A commands), release cookbook, limits table, lock behavior, `journal_unfinished`, retired and quarantine are never deleted by Forgia |
| `mcp/paired-tools` | Authoring versus ordinary catalogs (names generated from the binary), ordinary-only tools, roles (`--role executor|reviewer|coordinator`, which tools each set holds, not a security boundary), `precondition_failed` envelope, idempotent retry, archive read tools, windows and base64, limits |
| `mcp/schemas` | Table of the published schemas (name, `$id`, purpose, link `/schemas/v1/<name>`), how clients validate, the number rules (integers only, +-(2^53-1)), extension values, versioning promise (`v1` immutable; additions need `v2`) |
| `examples/paired-contract` | The generic example of Interfaces 6 with the commands and payload files |

Edits of existing pages (item 24): `getting-started/index` and `2.first-feature` (handoff
sentence: "the executor records attempts" for paired, Work Log for legacy), `3.lifecycle`
(add derived states; fix the non-existent `verified`; "Archive the Feature" becomes "Close
the Feature"; spell table "Archive and consolidate" becomes "Close and consolidate"; new
"Finalize and archive" subsection), `4.migration` (pointer to `migrate-0-9`), `2.cli/index`
(command list and the method list line), `3.status` (archived line, paired items, derived
status), `4.validate` (eight required sections apply to legacy; paired documents are
validated by schema and pair rules, `--json`), `5.skill` (arch-update reads Work Logs or
records; planning gate), `8.mcp` (`--role`), `3.mcp/index` and `1.authoring` (catalog,
sequence example for paired), `5.fd/closing` (verify, close, `--reject`, learnings; closing
does not archive), `5.fd/index`, `creating`, `reviewing` (gate paragraph), `6.sdd/index`
(Work Log row and statuses), `generating` ("Work Log empty" line for legacy; paired SDDs
are created through `contract_create`), `handoff` (section 4 expectations: records),
`7.constitution/index` (principle 3 interpretation and the proposed amendment text, marked
"proposed, not in force"), `4.examples/index`.

### 3. Method texts and templates

Rules for all methods: detect the layout with the read tool the method already uses
(`fd_get`/`sdd_get` return `layout: "paired"`); paired branch uses the contract, lifecycle,
attempt tools (names from the merged catalog); legacy branch text is **unchanged**; no
method sets `reviewed`, `reviewer` or an approval; no method runs `forgia archive`.

| Method | Paired behavior | Legacy |
|---|---|---|
| `fd-verify` | read `lifecycle_get` for the FD and each SDD (`finalized`/`cancelled`, at least one finalized), `attempt_list`, `WORKLOG.md` retrospective present, criteria checked from the accepted attempt's review; report derived status; if all ok suggest `/fd-close` (the stored `closed` is set there) | Work Log checks unchanged |
| `fd-close` | requires derived `complete`; sets stored `closed` through `lifecycle_set` with `expected_revision`; changelog entry from `WORKLOG.md` retrospectives; "Close", never "Archive"; may suggest `forgia archive pack ... --prune` as a separate, user-run step | step 3 heading renamed "Close"; behavior unchanged |
| `fd-feedback` | reads retrospectives and Decisions from `WORKLOG.md` and records (failed and superseded attempts, escalations); placeholder detection stays for legacy | unchanged |
| `fd-status`, `sdd-status` | show derived statuses and flags (`approval_stale`, `stale pins`), attempt counts, archived counts | unchanged |
| `sdd-assign` | "the executor records attempts with `attempt_open`/`attempt_report`, not a Work Log"; assignable only when the stored status is `ready` and approvals are bound | text unchanged ("Work Log must be filled") |
| `fd-sdd` | for a paired FD, SDDs are created with `contract_create` for an ID in `planned_sdds`; eight-section list applies to legacy bodies | unchanged |
| `fd-new` | paired creation is available (`contract_create`); legacy path remains the default text where the vault is legacy | unchanged |
| `fd-review` | independence fields and the review record for paired FDs go through `contract_update` and a new approval; the planning-gate warning is not exempt | unchanged |

Templates: `fd-template.md` and `sdd-template.md` (both copies, plus `sdd-template.yaml`)
get one top comment "legacy layout; paired features are created with `contract_create`,
which generates the Markdown". The `.forgia` and module copies of `sdd-template.md` are
made **byte-identical** (they drift at the Work Log heading line today); the diff stat
goes to the Work Log. The Work Log headings and section list stay (legacy validators need
them). `review-process.md` (both copies, identical edit): Gate 2 and Gate 3 text says
"Work Log or generated `WORKLOG.md`/records", and "Before archiving" becomes "Before
closing" (item 24); the 19 methods count stays.

### 4. Scripted demonstration (FD acceptance 1)

`TestFD012Demo` in a temp project and temp `HOME`, `sentinelEnv` clean, no network, no
model, the binary from `FORGIA_DEMO_BIN`. Steps, each recorded as command, exit code and
`--json` key set in `tests/testdata/fd012-demo/transcript.golden` (revisions and times
normalized, `-update` flag only): (1) create an FD pair, approve; create two SDD pairs, mark
ready; validate. (2) Rejections: block edit (`pair_block_drift`), unbound rationale edit
(`pair_unbound`), stale `expected_revision` (`conflict`), an SDD update widening permissions.
(3) `attempt_open`, failed report with designer escalation, `decide rejected`; contract
update; `attempt_open` refused until the SDD is `ready` again; superseding attempt;
deliver, review, accept. (4) Finalize refused after a further contract change, then
revalidate and finalize without drift. (5) `archive pack --prune`; two `release create`
citing the same item revision; `resolve` through both. (6) A **new** `forgia mcp serve`
process reads the item, `finalization.json` and the superseded consumed contract snapshot
with digest checks, then `repack --all`, a second new process repeats every read byte for
byte. (7) The production-binary interruption (SIGKILL at the journal `planned` state by
polling, `recover`, retry; roll-forward tolerated, as in E2E-A step 6; skipped under
`-short`). Runtime under 120 s. `scripts/demo-fd012.sh` checks the binary exists and
prints its `forgia version`, then runs the test; exit code is the test's.

CI (`.github/workflows/ci.yml`): new job `demo` (`needs: build`, downloads artifact
`forgia-binary`, `chmod +x`, runs the script, uploads the log as artifact), added to the
`release` job's `needs`. The Go 1.27.4 job subset is extended to the new packages:
`go test -count=1 -timeout 300s ./internal/contract/... ./internal/records ./internal/archive
./internal/vault ./internal/mcp ./internal/planning ./cmd/...` and `./tests -run
'FD010|FD011|FD012'`; job timeouts raised only as needed (recorded).

### 5. Docs test (`tests/fd012_docs_test.go`, offline)

1. **Coverage both ways:** every command path of the built binary's Cobra tree and every
   name in `tools/list` (authoring and ordinary, with and without `--role`) occurs in the
   pages meant to document it (map in `tests/testdata/fd012-docs/coverage.json`), and every
   `forgia <path>` in a fenced block resolves in the Cobra tree; unknown commands fail,
   unless listed in an explicit allowlist for removed commands inside release notes.
2. **Examples:** every `<!-- example: F -->` block equals `F` byte for byte; the scenario
   file `scenario.json` replays the examples in page order on a temp project (CLI and MCP)
   and compares exit codes and `--json` key sets to the page text; JSON payload examples
   validate against the embedded schemas.
3. **Counts:** any numeral of the form "N tools" in the repo docs equals the computed
   catalog size; `docs` mentions `precondition_failed` and the role flag.
4. **Hygiene:** no private consumer names (denylist file in testdata), no `/forgia/docs/`,
   no secret-looking strings, English only for new pages (no non-ASCII word lists), the
   constitution files unchanged (digest), `THIRD_PARTY_NOTICES.md` covers `go.mod`.
5. **Schemas:** `sync-schemas.sh` output equals `schemas/v1` and each `$id` equals the
   published URL.

### 6. getting-start example `02-paired-contract` (separate repository)

Generic synthetic content (a small "notes" project; author `example-author`, reviewer
"example-reviewer (synthetic)", as example 01). Layout: `BRIEF.md`;
`recorded/` with the **inputs** (FD and SDD contract JSON payloads, attempt report,
review and decision payloads, release names) never generated files; `scenario.json`
(ordered steps: tool or command, payload file, expected rule or result keys).
`scripts/mcp_replay.py` becomes table-driven: `EXPECTED_TOOLS` is read per scenario
(example 01 expects exactly the 15 tools of 0.8, example 02 the 20 of 0.9) so that
01 still replays on its pinned expectations; the legacy example check message
"exactly 15 authoring tools" is parameterized, not removed. Example 02 flow (no model):
authoring server creates the FD pair and SDD pair; the ordinary server and CLI approve,
mark ready, open an attempt, report, review, accept, finalize; `forgia archive pack
--prune`; `release create r-1`; `archive resolve --release r-1`; a **new** server process
reads the item through `archive_get` with the digest check. `scripts/smoke-test.sh`
extended: example 01 section unchanged, then example 02 sections, then the credential
hygiene check over the whole tree; `forgia version` must be at least `FORGIA_VERSION`;
runtime under 60 s; never writes into the checkout. `README.md`: "What is in here" table
adds the example, the requirement becomes Forgia v0.9.0+, the pinned version is
`v0.9.0`. `FORGIA_VERSION`: `v0.9.0` (decision 11). `smoke.yml`: same shape, no change.

### 7. Docs-site tooling

`smoke-test.sh` `PAGES` gains: `docs/getting-started/paired-features/index.html`,
`docs/getting-started/migrate-0-9/index.html`, `docs/cli/contract/index.html`,
`docs/cli/lifecycle/index.html`, `docs/cli/attempt/index.html`, `docs/cli/finalize/index.html`,
`docs/cli/archive/index.html`, `docs/mcp/paired-tools/index.html`, `docs/mcp/schemas/index.html`,
`docs/examples/paired-contract/index.html`. A new block compares
`.output/public/schemas/v1/*` with `../schemas/v1/*` (names and bytes; an empty source
directory fails) and checks each published file is valid JSON with `$id` ending in its own
path. Link and anchor checks stay as they are and now cover the new pages. The numeric
prefixes `9.` to `13.` in `2.cli/` must sort after `8.`: the executor generates the site,
inspects the CLI navigation order and, if `10.`..`13.` sort before `2.`, renames the
existing eight pages to two-digit prefixes (routes are unchanged because prefixes are
stripped; the smoke page list proves it).

### 8. Publication order (prepared here, performed by the coordinator)

Weekday-before-18 Git and publication restriction applies on weekdays (no Git operation or
publication before 18:00 local time Monday to Friday); weekends are free. Order, each step
requires the previous one verified:

1. Branch with SDD-001..SDD-007 code and docs; PR created as draft.
2. Linux CI green on the PR: test, build, `demo`, test-go127, removed-commands gate, site
   (generate, smoke with new pages and schema files); local gates repeated (Go 1.25.14 full
   suite, vet, Go 1.27.4 subset, `GOOS` vet, site generate and smoke, `bash -n`).
3. Independent review of SDD-007 and the coordinator acceptance record; merge (no force push).
4. Tag `v0.9.0` on the merged commit (never moving `v0.8.0`); the tag workflow builds
   assets, uploads the Pages artifact and releases. Version 0.9.0 per the FD compatibility
   decision (additive, no removal).
5. Release assets verified (four binaries; `forgia version` prints `v0.9.0`;
   `demo-fd012.sh` run on the downloaded linux-amd64 asset, log kept as evidence).
6. Pages deployed; the new pages and `/schemas/v1/*.schema.json` fetched from the live URL
   and compared (names, bytes) with the tag's `schemas/v1`.
7. getting-start branch: `FORGIA_VERSION` to `v0.9.0`, PR or push per that repository's
   convention (no force push); its `smoke` workflow passes against the release asset.
8. Coordinator checkpoint records acceptance separately from delivery. No human signature
   is attributed. A tag alone does not complete the mandate.

## Constraints

- Go 1.25 toolchain facts only: no Go code outside `tests/`; no `go.mod` change; no
  dependency (the docs test uses stdlib, the embedded schemas and the existing validator).
- English for all new documentation; generic placeholders; no private consumer, person or
  organization data (organization names, internal paths, session names); no secrets or tokens in
  examples (placeholders such as `<YOUR_API_KEY>` only); the removed-commands gate passes
  on README, CLAUDE.md, CONTRIBUTING, `docs`, `docs-site/content` and `modules/claude-commands`.
- No file outside the owned list changes. Nothing is deleted by this SDD; the executor
  never runs `rm`; no Git operation (no add, commit, branch, push, tag, release).
- Documentation states only behavior present in the merged code and tests; a statement
  without a test or a code reference is removed or marked as a limitation.
- Legacy documents, `docs/history/**`, `docs/release-notes/v0.8.0.md` and the
  constitution files are byte-unchanged (asserted by digest).
- The getting-start repository is written only on its own branch by one writer, with no
  force push and no change to example 01 bytes; the release version file waits (decision 11).
- No network or model in any test. The only network use is the coordinator's publication
  steps and the getting-start CI download of the release asset.

## Best Practices

- Generate tables of commands, tools and rule IDs from the binary (`--help`, `tools/list`,
  the embedded schemas) into the Work Log first, then write pages from that output.
- Prefer one canonical page per fact (the CLI page) and link from the others; do not repeat
  the limits table in five places.
- Keep examples minimal and runnable; every command example shows its exit code and the
  `--json` keys the page promises.
- Run the site generate and smoke test after each page; fix link and anchor errors at once.
- Write the "what compression does not do" and "attribution is a claim" statements plainly;
  do not oversell safety.

## Test Requirements

All tests use temp directories and a temp `HOME`; none uses a network or a model.

| Level | Required behavior |
|---|---|
| Docs test (A, B) | `tests/fd012_docs_test.go` rows 1-5 of Interfaces 5, at least 25 cases: command and tool coverage (both directions), every marked example byte-equal and replayed, counts, hygiene, constitution digests unchanged, notices cover `go.mod`, schemas equal published copies and `$id` URLs. A new command or tool without a page entry fails the suite. |
| Site (A) | `pnpm install --frozen-lockfile`, `pnpm run generate`, `pnpm run smoke`: all old and the ten new pages exist, links and anchors resolve, `schemas/v1` names and bytes equal; the order check of Interfaces 7 recorded in the Work Log. A deliberately altered schema copy in the output makes the smoke test fail (negative test run once, recorded). |
| Methods (B) | `go test ./internal/skill/` passes with updated pins; a test over the embedded texts asserts: each of the nine methods names the paired branch tools and keeps its legacy section lines byte-identical to a committed copy of the v0.8 text (diff limited to the listed lines); no method text contains "Archive:" as a closing step or runs `forgia archive`; the `.forgia` and module `sdd-template.md` are identical; the two `review-process.md` copies differ only in their pre-existing intentional differences (list in the Work Log). |
| Gate (B) | `bash scripts/check-removed-commands.sh` prints "removed-commands gate: ok"; `bash -n` on every changed shell script; constitution files unchanged. |
| Demo (C) | `TestFD012Demo` passes on (a) the checkout build and (b) the CI `build` artifact; transcript golden matches; the test fails when a step's exit code or rule changes (mutation check of two steps, recorded). Evidence: `demo-fd012.log` and the normalized transcript attached to the Work Log. |
| CI (C) | `ci.yml` parses (`python3 -c yaml` or the workflow linter available locally, otherwise a careful diff review in the Work Log); only the named jobs changed; action versions pinned as existing. Linux CI green is a coordinator-verified fact, not claimed from a local run. |
| Regression (C) | `go vet ./...`, `gofmt -l` on owned Go files, `go test ./...` on Go 1.25.14; the 1.27.4 subset of Interfaces 4; `GOOS=windows|linux|darwin go vet ./...`; `go.mod`/`go.sum` unchanged; `git diff --stat` (read-only) limited to owned files. |
| getting-start (D) | In that repository: `scripts/smoke-test.sh` passes with `FORGIA_BIN` set to the **released** linux or darwin asset (not a local build) for both examples; example 01 outputs unchanged; the credential-pattern check passes; `mcp_replay.py` for 01 still expects 15 tools and for 02 expects 20 (computed from the asset); CI `smoke` green on the pushed branch; a deliberately wrong expected rule makes the replay fail (negative test recorded). Before the release exists, the same smoke runs against the CI artifact binary and is labelled "pre-release". |

## Acceptance Criteria

- [ ] AC-1: the 24 checklist items each have a located statement (page, section) and a test
  or demo step; a table item-to-file goes to the Work Log; none is deferred silently.
- [ ] AC-2: five CLI pages, the MCP paired-tools and schemas pages, the getting-started
  path, the migration guide v0.8 to v0.9, the example and architecture exist, state the
  limits and non-guarantees, and pass the docs test and site smoke (FD acceptance 11).
- [ ] AC-3: schemas are published under `/schemas/v1/` from `schemas/v1` by build-time copy
  and the smoke test proves byte equality; `$id` URLs resolve to them.
- [ ] AC-4: the nine methods and templates handle paired features through records and
  leave legacy text unchanged; "archive" is disambiguated; the constitution files are
  unchanged and the interpretation and proposed amendment are documented as such.
- [ ] AC-5: `TestFD012Demo` and `scripts/demo-fd012.sh` run FD acceptance 1 on the built
  and on the CI-built binary, with output captured; the `demo` CI job gates the release.
- [ ] AC-6: README, CONTRIBUTING (import graph, layout), CLAUDE.md, native-mcp-authoring,
  release notes v0.9.0 and `THIRD_PARTY_NOTICES.md` are updated, generic and correct against
  the merged code; the removed-commands gate passes.
- [ ] AC-7: the getting-start example 02 and its smoke test are ready and verified against
  the local binary; the final verification against the **released** v0.9.0 asset and its
  green CI are recorded by the coordinator (rows D), separately from delivery.
- [ ] AC-8: no file outside the owned list changed; no Git operation performed; no
  deletion; `go.mod`/`go.sum` unchanged; independent review by an agent other than the
  executor, acceptance recorded separately; no human signature attributed.

## Context

- [ ] FD-012 (sections "Compatibility and migration", "Work Log transition", "Planned SDDs"
  item 7, acceptance 1, 10, 11, 12, and every review-state refinement)
- [ ] `operations/forgia/contracts-results-archive-mandate.md` ("Delivery and evidence",
  "Explicit release instruction")
- [ ] `operations/forgia/contracts-results-archive/s2-artifact-survey.md`, section 6
- [ ] The hand-off paragraphs of `SDD-002A`, `002B`, `002C`, `003`, `004`, `005A`, `005B`,
  `006` in this folder, and their Work Logs (notices data, final names and counts)
- [ ] Current docs: README, CONTRIBUTING, CLAUDE.md, `docs/architecture.md`,
  `docs/native-mcp-authoring.md`, `docs/release-notes/v0.8.0.md`, `docs-site/content/docs/**`,
  `docs-site/scripts/smoke-test.sh`, `scripts/check-removed-commands.sh`,
  `.github/workflows/ci.yml`, `modules/claude-commands/*.md`, templates, `review-process.md`
- [ ] Public example: `workspaces/forgia-getting-start` (README, `FORGIA_VERSION`,
  `scripts/smoke-test.sh`, `scripts/mcp_replay.py`, `examples/01-task-list`, `smoke.yml`)
- [ ] The merged code and tests of SDD-001..006 (`tests/fd012_*`, `cmd/forgia/cmd/*.go`,
  `internal/mcp/vault_provider*.go`, `schemas/v1`)

## Escalation and out of scope

- A documented behavior that the merged code does not have, a rule ID or tool name that
  differs from the hand-off, or a missing test for a documented example: stop and report
  (route: designer). Never document a draft.
- A needed Go change, a constitution edit, a new command, or an `archive list`: stop
  (route: designer or human). The constitution amendment is a PO decision.
- A private name or personal data found in a public artifact: remove from the artifact and
  report; never copy it into the Work Log.
- Release steps (tag, assets, Pages, getting-start push) and any weekday-before-18 conflict:
  route coordinator; the executor does none of them.
- A getting-start CI failure against the released asset: report with the log; do not
  alter the pinned version or the release.
- At most two correction cycles after independent review before escalation.

## Constitution Check

- [x] Approved FD revision and review provenance recorded (FD-012 r4, Gate 1).
- [ ] Tests specified for every behavior (Test Requirements).
- [ ] Fail-closed: docs generated from or checked against the binary, hand-offs
  enumerated, constitution untouched, publication steps ordered and gated, no private data
  (tick the unticked boxes on acceptance).
- [ ] No hardcoded secrets; no new dependency.

---

## Work Log

> Commit identifiers in this Work Log refer to the local development and audit
> history of FD-012. The public repository carries FD-012 as one release commit,
> so these identifiers are not published and have no public link.

### Agent

- Executor: Claude Sonnet 5.5 (AI), single writer of checkpoints A, B and C and single
  integration owner of the new Getting Started pages (run assigned by the coordinator).
- Started: 2026-12-06
- Completed: checkpoint D (the getting-start repository) is not part of this run.

### Decisions

- Coordinator, before handoff (review sdd007-r1, both blocking items resolved
  here, binding):
  - B1: checklist item 25 and the `fd-new`/`fd-sdd` rows: method texts tell
    planners to choose a free FD id from `fd_list` plus the hash-ID syntax, to
    create paired SDDs only for ids already listed in the FD's
    `planned_sdds`, and that an occupied id returns `conflict`.
  - B2: the CI `demo` job runs on the `build` artifact and never asserts the
    version string; it gates the `release` job through `needs`. The step-5
    demo on the published release assets runs after the tag as verification
    only; any failure after the tag is fixed by a corrective patch release
    (v0.9.1), never by moving or deleting the tag.
  - Notes: AGENTS.md needs no change (say so in item 12); renaming existing CLI
    page prefixes is allowed in this SDD's owned list if the navigation order
    requires it; the unchanged-legacy method test allows the `fd-close.md`
    title change from "Archive" to "Close"; `TestFD012Demo` skips unless
    `FORGIA_DEMO_BIN` is set (so the generic `test` job does not run it) and
    has an explicit timeout; getting-start's `FORGIA_VERSION` switches to
    v0.9.0 in the same commit that adds example 02, pushed only after the
    v0.9.0 release assets exist, and its version comparison accepts
    `forgia v0.9.0`; no private-name denylist is committed to any public
    repository — the private-name scan runs only in the coordinator workspace.

- Coordinator grants and decisions for this run (recorded as "coordinator grant/decision"):
  1. **CI `test-go127` (coordinator decision).** Extended to the FD-012 packages:
     `./internal/contract/... ./internal/records/... ./internal/archive/... ./internal/vault/...
     ./internal/mcp/... ./internal/planning/... ./cmd/...` and `./tests -run
     'FD010|FD011|FD012'`, with `go test -count=1 -timeout 30m` and `timeout-minutes: 40`.
     The SDD text says `-timeout 300s`; that is too short (the archive package takes about
     437 to 561 seconds locally). The `test` job already has 40 minutes and a 30 minute test
     timeout; no other existing job changed. The new `demo` job follows Interfaces 4 and the
     coordinator decision B2 above (artifact `forgia-binary`, no version assertion, in the
     `release` job's `needs`).
  2. **Getting Started rewrite (coordinator grant).** Ownership extended to the new pages
     `1.getting-started/7.from-intent-to-contract.md` and `8.bmad-workflow.md`, the
     reconciled `1.getting-started/index.md`, `1.installation.md` version strings, and a
     prominent link to the BMAD workflow guide repository on the docs landing page
     `docs-site/content/docs/index.md` (the site home `app/pages/index.vue` was not
     touched). The reviewed draft was integrated with the r2 integrator to-do: N1 wording
     (AD-3 has no technology decision; it appears as NFR-2 and an SDD constraint; the guide
     does not cross-reference by ID), every `[REVIEW]` line stripped, one plain-text
     diagram only (`#traceability` verified in the built site), page A tutorial commands run
     for real (below), BMAD named and presented as an optional external workflow (not a
     dependency, not a native integration), the agent host of the workflow guide not named,
     claims about the guide kept v0.8.0-specific, and the honest limits kept (the recorded
     demo does not prove model-driven BMAD planning, real FD approval, a Codex run or a live
     Linux agent run). The "v0.9.0" box now links to the real pages and says the release is
     being prepared and that the documentation test and the demonstration run the commands.
     The draft directory and the reviews were not edited.
  3. **Version strings (coordinator grant).** Per the release plan: installation page,
     examples page, `blob/v0.8.0` links in the MCP pages, README and architecture links to
     the 0.9.0 notes. Not edited: `docs/history/**`, `tests/testdata/fd012-compat/**`,
     `tests/fd012_compat_test.go`, the "v0.8" catalog comments in `internal/mcp`. Release
     notes: no draft banner, no date (decision 6).
  4. **Doc notes accepted from the SDD-006 and SDD-005B reviews (coordinator grant).**
     Documented on the archive, CLI and MCP pages: failing `archive verify` and `recover`
     print `{"ok":false,"result":...}`; `ArchivedGuard` leaves the operation's own not-found
     when the archive or contract environment cannot be built (no write follows); a
     never-existing SDD ID under a pruned legacy FD is refused as `archived` with the legacy
     FD item; an interrupt while waiting for the archive lock is `conflict`, exit 3, without
     `archive_locked` (lock-wait expiry is `archive_locked`); `--lock-wait` bounds only the
     wait; `verify` off darwin and linux runs without the named lock; the crash hook is
     test-only (`-tags fd012crash`); J-O2 quarantines a pack-less foreign index after a
     J-P9c abort; in-lock prune deferral takes one prune lock; and every SDD-002A, 003 and
     004 hand-off note (extension-value restrictions, rationale and hand edits,
     `pair_unbound` for lock-free readers, number normalization over MCP, planning gate,
     secret-scan token-boundary limit, attribution as a claim).
  5. **Scope rule.** Nothing outside SDD-007's owned files plus these grants was changed. A Go
     behaviour that contradicts the docs is documented as the code behaves (decision 8) and
     listed under "Mismatches" below; no Go code was changed.
- Executor decisions:
  - Site pages are written with examples as files under `tests/testdata/fd012-docs/` embedded
    after `<!-- example: FILE -->` markers; the docs test checks byte equality and replays
    the command examples of `scenario.json` in order (exit code and `--json` key set
    stated in each example). `forgia init` runs in a clean environment because init looks
    for the optional tracker.
  - Schema links on the schemas page are absolute URLs (the site's `baseURL` would turn a
    root-relative `/schemas/...` link into a client route, which is not a page).
  - Existing CLI pages `1.` to `8.` were renamed to two-digit prefixes (`01.` to `08.`) with
    `git mv`, because `10.` to `13.` sorted before `2.` in the generated sidebar (observed in
    the built output). Routes are unchanged (the smoke test proves it). The frozen v0.8.0
    release notes still name the old file path `2.cli/5.skill.md` in a text reference; they are
    not edited.
  - `.forgia` and module `sdd-template.md` were made byte-identical by copying the module
    copy: the real difference was the `Executor` comment line (the `.forgia` copy named a
    removed runtime), not the Work Log heading. The legacy-layout comment is placed after
    the frontmatter so that frontmatter parsing is unaffected. `coding-conventions.md`
    needed no change.
  - The paired branch of each method is an added "## Paired features" section; the legacy
    lines are untouched, except the two `fd-close` lines allowed by the coordinator (title
    and step 3 "Archive:" became "Close"). A test keeps the v0.8 texts in
    `tests/testdata/fd012-docs/v08-methods/` and fails on any lost or reordered legacy line or
    any line added outside the section.
  - The demo test sets the package binary path to `FORGIA_DEMO_BIN` for its duration (so the
    shared helpers drive the release-shaped binary), skips without it, and records a
    transcript of commands, exit codes and key sets; variable outcomes of the kill step
    (which journal state the kill lands in) are not recorded.

### Output

#### Checkpoint A (reference docs, site pages, schemas)

A ready for coordinator check (2026-12-06). Committed on `feat/fd012-sdd007-docs`:

- New site pages: `getting-started/{5.paired-features,6.migrate-0-9,7.from-intent-to-contract,8.bmad-workflow}`, `cli/{09.contract,10.lifecycle,11.attempt,12.finalize,13.archive}`, `mcp/{2.paired-tools,3.schemas}`, `examples/2.paired-contract`; edits of the existing pages listed in Interfaces 2 (item 24 words: "Archive the Feature" is "Close the Feature", "Archive and consolidate" is "Close and consolidate", the non-existent `verified` state is gone).
- Site tooling: `docs-site/scripts/sync-schemas.sh` (build-time copy, no removal; `SCHEMA_DEST` override for the test), `predev`/`pregenerate`/`prebuild` hooks, `.gitignore` line, smoke test (ten new pages plus the Getting Started pages, a schema block comparing names and bytes and checking each `$id`), `docs-site/README.md` notes.
- Gates for A, all run on the final content (logs in the coordinator's scratch area; exit codes and durations):
  - `pnpm install --frozen-lockfile`: exit 0, 7 s. `pnpm run generate`: exit 0, 32 s (the `pregenerate` hook copied 14 schemas). `pnpm run smoke`: exit 0, 1 s, "35 pages, 48 internal links and 14 schemas verified". pnpm 10.33.0 and Node 22 were called directly (the mise shim refuses this worktree's config; `mise trust` was not run).
  - Link check of the generated output (every `href` of the 42 HTML pages): 1,986 internal links and anchors checked, 0 errors, including `/docs/getting-started/from-intent-to-contract#traceability` (the heading id exists in the built page and the BMAD page links to it).
  - Navigation order: before the rename, the generated CLI sidebar read init, lifecycle, attempt, finalize, archive, doctor, ... contract (as feared in Interfaces 7); after renaming `1.` to `8.` to `01.` to `08.` it reads init, doctor, status, validate, skill, skills, sync, mcp, contract, lifecycle, attempt, finalize, archive.
  - Negative smoke test (once, in a scratch copy of the output): a tampered `fd.schema.json` made `smoke-test.sh` exit 1 with "SCHEMAS: fd.schema.json differs from ../schemas/v1/fd.schema.json".
  - External links (read-only `curl -sS -o /dev/null -w '%{http_code}' -L`): 200 for the getting-start repository, the workflow guide, its limitations page, BMAD, the GitHub CLI and the other pre-existing links (9 in all); 403 for `https://claude.ai/claude-code` (known bot block, unchanged page link); 404 for the 14 `https://forgia-labs.github.io/forgia/schemas/v1/*.schema.json` URLs and three `github.com/Forgia-Labs/forgia/blob/...` links to `v0.9.0` and the release notes. Those 17 exist only after the tag and the Pages deployment; the coordinator checks them in release step 6.
- Getting Started tutorial (page A, steps 1 to 7) run for real against the release-ldflags binary (`forgia v0.9.0`) in a temporary project and HOME: `forgia version` (exit 0), `forgia init` (exit 0; scaffold as described: `constitution.md`, `config.toml`, six architecture YAML files, `contexts/`, `fd/`, `sdd/`, `dev-guide/`, `guardrails/`, `ops/`, `learnings/`, `_dashboard.md`), `forgia doctor` with the `[planning]` profile of step 4 (vault, config, guardrails and git `✓`; `claude-commands` `✗` as the page says; the profile line is `✗` here only because no `claude` executable was on the test PATH, and `✓` with one), `forgia skill show fd-new` (exit 0), then, instead of the model steps 5 (not run: they need a configured planning harness), the FD and SDD were authored through the authoring MCP server (`fd_create`, `fd_update` with the approval fields, `sdd_create`), then `forgia validate .forgia/sdd/FD-001/SDD-001.md` and `forgia validate FD-001` (both exit 0, "SDD-001.md - valid") and `forgia status` (FD approved, SDD planned). The agent steps (`forgia skill arch-init|fd-new|fd-review|fd-sdd`) were not run.
- Docs test rows for A (commands both ways, tools both ways, examples byte-equal and replayed, counts, hygiene, schemas): see checkpoint B and C.

#### Checkpoint B (methods, templates, repo docs, notices, release notes, docs test)

B ready for coordinator check (2026-12-06). Committed on `feat/fd012-sdd007-docs`:

- Methods: `modules/claude-commands/{fd-verify,fd-close,fd-feedback,fd-status,sdd-status,sdd-assign,fd-sdd,fd-new,fd-review}.md` each gained a "## Paired features" section (layout detection through `layout: "paired"`, the paired tools, no approval, no `forgia archive` run). `fd-close`: title and step 3 say "Close". The planner rule of coordinator decision B1 is in `fd-new` and `fd-sdd` (free FD id from `fd_list` plus the hash-ID syntax, paired SDDs only for ids in `planned_sdds`, an occupied id is `conflict`). The method set stays at 19 (`sdd-dry-run.md` unchanged: its token-estimate sentence does not name the Work Log).
- Templates: legacy-layout comment added to `fd-template.md`, `sdd-template.md` and `sdd-template.yaml` (module copies; the `.forgia` copies of the two Markdown templates are byte-identical to them). Diff stat of the identity fix: `.forgia/sdd/_templates/sdd-template.md` 4 lines (comment plus the `Executor` line that named a removed runtime), `.forgia/fd/_templates/fd-template.md` 2 lines. `review-process.md` (both copies, identical edits): "Work Log (a paired SDD: the generated `WORKLOG.md` and the attempt records)", "Before closing". The two copies keep their 39 pre-existing differing lines (the module copy lacks the intro sentence on external handoff, the architecture-review and threat-model sections and the MCP enhanced-analysis section); the 19-methods sentence is untouched.
- Repo docs: `README.md` (0.9 bullet, Upgrading, notices line), `CONTRIBUTING.md` (import graph from `go list`, layout, testing, "archived history" disambiguation, paired SDD records line), `CLAUDE.md` (key concept 5 and the archive in the stack), `docs/architecture.md` (stored and derived statuses, planning gate, paired layout, archive model, "What compression does and does not do", limits table, accepted limitations, package map), `docs/native-mcp-authoring.md` (20 authoring tools, `precondition_failed` and `details[]`, `authoring_context kind contract`, `layout`/`flags`, legacy refusals, Step 5b, resume of a paired SDD, ordinary-mode additions, role flag), `THIRD_PARTY_NOTICES.md` (the eight modules of `go.mod` with the license texts shipped in the module cache), `docs/release-notes/v0.9.0.md` (no date, no banner). `AGENTS.md` needs no change (item 12): it names neither the Work Log nor the archive.
- Docs test `tests/fd012_docs_test.go` (offline, uses the built binary): command coverage both ways, fenced `forgia` commands resolve against the Cobra tree (self-checked), tool coverage both ways for the authoring catalog and the ordinary catalog with and without `--role`, marked examples byte-equal, scenario replay (27 commands plus an MCP read), counts, hygiene, frozen files (digests of the constitution files, `docs/history`, the v0.8.0 notes), notices cover `go.mod`, schemas published and `$id` URLs, methods keep the v0.8 text, template identity, item 24 words. 226 passing subtests.
- Gates for B: `go test -count=1 ./internal/skill/...` exit 0; docs test exit 0 (Go 1.25.14, 5 s and Go 1.27.4, 13 s with the demo skipped); `bash scripts/check-removed-commands.sh` prints "removed-commands gate: ok"; `bash -n` on every changed shell script exit 0; constitution files byte-unchanged (digest test).

#### Checkpoint C (demonstration, docs test, CI, evidence)

C ready for coordinator check (2026-12-06). Committed on `feat/fd012-sdd007-docs`:

- `scripts/demo-fd012.sh <binary> <output-dir>`: checks the binary, prints `forgia version`, runs `TestFD012Demo` (exit code is the test's), writes `demo-fd012.log` and `demo-fd012-transcript.txt` to the output directory, removes nothing.
- `tests/fd012_demo_test.go` (`TestFD012Demo`, unix build tag): skips unless `FORGIA_DEMO_BIN` is set; drives that binary through (1) an FD pair, approval and two SDD pairs ready and validated; (2) rejections: block edit (`pair_block_drift`), unbound prose edit (`pair_unbound`), stale revision (`conflict`, exit 3), an SDD that widens the FD permissions (`permission_widening`); (3) a failed attempt with a designer escalation and `decide rejected`, a contract update, `attempt open` refused while the approval is stale (`approval_stale`), ready again, a superseding attempt, deliver, review, accept; (4) finalization refused after a further contract change (`contract_changed`), the contract restored to the accepted revision, finalization without drift, the second SDD cancelled, the FD closed; (5) `archive pack --all --prune`, two releases citing the same item revision, `resolve` through both, `verify --deep`; (6) a new `forgia mcp serve --role coordinator` process reads the three items, `finalization.json` and the superseded attempt's consumed contract snapshot with digest checks, `repack --all`, a second new process repeats all 35 reads byte for byte; (7) the production binary is killed with SIGKILL by polling (journal `planned` and a temporary file written), `recover`, resolve and verify (roll-forward is tolerated as in the end-to-end suite). Transcript golden: `tests/testdata/fd012-demo/transcript.golden` (`-update-demo` rewrites it).
- `ci.yml` (only the named jobs changed): `test-go127` extended (see Decisions 1), new `demo` job (`needs: build`, downloads artifact `forgia-binary`, `chmod +x`, runs the script, uploads the log artifact; no version assertion), `demo` added to the `release` job's `needs`. `actions/download-artifact` is pinned to the commit of v4.3.0 (checked read-only against the GitHub API; the other actions keep their existing pins). YAML parse: exit 0 (Ruby `YAML.load_file`); job list `test, build, test-go127, demo, removed-commands-gate, site, release, pages`; `git diff` reviewed: no other job line changed. Linux CI is a coordinator-verified fact and is not claimed from the local runs.
- Demo evidence: on the release-ldflags binary (`forgia v0.9.0`, built with the same `-X ...cmd.Version` flag as the release job): `bash scripts/demo-fd012.sh <binary> <dir>` exit 0 in 10 s (test 9.2 s); the transcript written by the run is byte-identical to the committed golden. Run on the checkout build as well through the same test (Go 1.25.14 and 1.27.4 docs and demo gate: the demo skips there as designed). The run on the CI `build` artifact is the CI `demo` job (coordinator).
- Mutation check of two steps (scratch copies, not the worktree): renaming the rule `contract_changed` in `internal/records/errors.go` made the demo fail at step 4 ("finalize must be refused with contract_changed ..."); renaming `permission_widening` in `internal/contract` made it fail at step 2 ("widening: ..."). Both exit non-zero as required.

#### Gates (checkpoints A, B, C)

| Gate | Result |
|---|---|
| Go 1.25.14 `go build ./...` | exit 0, 1 s |
| Go 1.25.14 `go vet ./...` | exit 0, under 1 s (cached) |
| `gofmt -l` (1.25.14) on `tests/fd012_docs_test.go`, `tests/fd012_demo_test.go` | exit 0, nothing listed |
| Go 1.25.14 `go test -count=1 -timeout 30m ./...` (includes the whole `./tests/...`) | exit 0, 492 s (archive 489 s, records 305 s, mcp 171 s, contract 106 s, tests 70 s, cmd 62 s) |
| Go 1.25.14 `go test -count=1 -timeout 30m ./tests -run 'FD012Docs|FD012Demo'` | exit 0, 9 s (the demo skips without `FORGIA_DEMO_BIN`) |
| Go 1.27.4 `go test -count=1 -timeout 30m ./tests -run 'FD012Docs|FD012Demo'` | exit 0, 13 s |
| `go test -count=1 ./internal/skill/...` (embedded method digests) | exit 0 |
| `bash scripts/demo-fd012.sh` on the release-ldflags binary | exit 0, 10 s; transcript equals the golden |
| `bash scripts/check-removed-commands.sh` | exit 0, "removed-commands gate: ok" |
| `bash -n` on `scripts/demo-fd012.sh`, `docs-site/scripts/sync-schemas.sh`, `docs-site/scripts/smoke-test.sh`, `scripts/check-removed-commands.sh` | exit 0 each |
| `GOOS=linux` and `GOOS=darwin` `go vet ./...` | exit 0 each; `GOOS=windows go vet ./cmd/... ./internal/...` exit 0 (`./tests` for windows fails on `syscall.Kill` in the FD-010 test, known and outside this SDD; the demo test has a `unix` build tag) |
| Site: `pnpm install --frozen-lockfile` / `pnpm run generate` / `pnpm run smoke` | exit 0 / 0 / 0 (7 s / 32 s / 1 s) |
| Link check of the generated site | 1,986 internal links and anchors, 0 errors; external codes in checkpoint A |
| Negative smoke test (tampered schema copy) | exit 1 as required |
| `ruby -ryaml` parse of `ci.yml` | exit 0 |
| Grep of all changed files for private names, absolute local paths and internal coordination tool names | no hit except the literal `/Users/` pattern inside the hygiene test and the `SDD-007` reference in test comments |
| `go.mod`, `go.sum` | unchanged |
| Not run locally | the Go 1.27.4 package subset of Interfaces 4 (CI job; the archive package alone takes about 8 minutes), `GOOS=windows go vet ./tests` |

#### Items not done in this run (by instruction)

Checkpoint D (the getting-start repository, AC-7 final verification against the released asset), the tag, the release assets and the Pages deployment belong to the coordinator and happen after the release exists. The 404 external links listed in checkpoint A resolve only then. No SDD status was set to done and no review or acceptance is recorded here.

#### Mismatches between the hand-off wording and the merged code (decision 8: the code wins)

1. The authoring catalog has 20 tools (the 15 of 0.8 plus `contract_create`, `contract_get`, `contract_update`, `contract_validate`, `lifecycle_get`); `contract_repair` is **ordinary-only**, not in the authoring catalog as Interfaces 1 says.
2. The ordinary catalog serves **30** `forgia_vault_*` tools (plus the knowledge tools when a provider is configured), not "20"; role sets: executor 14, reviewer 13, coordinator 30. The records tools are **seven** (`attempt_open`, `attempt_report`, `attempt_review`, `attempt_decide`, `sdd_finalize`, `attempt_get`, `attempt_list`), not "six". `archive_resolve` is coordinator-only under `--role`, as the hand-off said.
3. Derived statuses: the code derives `in-progress`, `accepted`, `finalized` (SDD) and `in-progress`, `complete` (FD) plus the flag `approval_stale`; there is no `delivered` status as the SDD text lists.
4. `forgia validate FD-x` and `forgia validate <paired contract path>` **do** validate paired items with the pair rules (exit 0 or 1); the refusal with `paired_layout` is the legacy MCP tool `forgia_vault_validate`. The migration page and `4.validate` say so.
5. `layout` is always present on `fd_get`, `sdd_get`, `fd_list` and `sdd_list`; `flags` only when the status carries any.
6. The contract copies an attempt consumed live under `attempts/<ID>/contract/` (FD and SDD, JSON and Markdown), not under the SDD folder.
7. `archive pack` of an FD needs its SDDs selected in the same call or archived first (`sdd_not_archived`); `items[].action` is `new`, `catalogued` or `restore` as in `internal/archive/plan.go`. After a prune, `contract show` of an archived item is refused with `archived` (exit 1), and `attempt list` lists no attempts.
8. A failing `contract validate` also prints `{"ok":false,"result":...}` (like `archive verify`/`recover`), exit 1.

#### Hand-off checklist (AC-1): item, where documented, test or demo step

| # | Documented in | Verified by |
|---|---|---|
| 1 | `THIRD_PARTY_NOTICES.md`, README License section | `TestFD012DocsNoticesCoverGoMod` |
| 2 | `CONTRIBUTING.md` import graph, `docs/architecture.md` package map | go list output pasted from the merged tree; hygiene test |
| 3 | `3.mcp/3.schemas.md` (number and string rules), `docs/native-mcp-authoring.md` | docs test (schemas page, number rules text) and the scenario |
| 4 | `docs/architecture.md` (layout and rendering), `2.cli/09.contract.md` (Rendering formats, validate) | scenario `ex-contract-validate-fd`; demo step 2 (`pair_block_drift`, `pair_unbound`) |
| 5 | `2.cli/09.contract.md` (update, repair), `3.mcp/2.paired-tools.md` | demo step 2 and 3; tool coverage test |
| 6 | `3.mcp/2.paired-tools.md` catalog table, `docs/native-mcp-authoring.md` | `TestFD012DocsToolCoverage`, `TestFD012DocsToolCounts` |
| 7 | `docs/native-mcp-authoring.md`, `3.mcp/2.paired-tools.md` | tool coverage; legacy refusals checked by hand (see Mismatches 4) |
| 8 | `3.mcp/2.paired-tools.md` (ordinary-only tools, Number normalization) | coverage test |
| 9 | `2.cli/09` to `13`, `04.validate`, `03.status`, `index` | `TestFD012DocsCommandCoverage`, `TestFD012DocsFencedCommandsResolve`, scenario replay |
| 10 | `docs/architecture.md` (Planning gate), `2.cli/05.skill.md`, `5.fd/reviewing.md` | read from `internal/planning/snapshot.go`; hygiene |
| 11 | `1.getting-started/6.migrate-0-9.md`, release notes | docs test (page exists, fenced commands resolve) |
| 12 | `CLAUDE.md`, release notes; `AGENTS.md` needs no change | hygiene |
| 13 | `docs/architecture.md` layout tree, `2.cli/11.attempt.md`, `12.finalize.md` | scenario replay; demo steps 3 and 4 |
| 14 | `2.cli/11.attempt.md` (payload examples, operations table, idempotent retry, repair) | scenario replay with the payload files; demo |
| 15 | `2.cli/11.attempt.md` (Not a security boundary, scan), `3.mcp/2.paired-tools.md` | hygiene |
| 16 | `docs/architecture.md`, `7.constitution/index.md`, `5.fd/closing.md`, methods | `TestFD012DocsMethods*`, frozen constitution digest |
| 17 | `2.cli/13.archive.md` (layout, identity, packability, verify, resolve, extract, releases) | scenario replay (`archive-*`); demo step 5 |
| 18 | `2.cli/13.archive.md` Limits, `docs/architecture.md` | hygiene; limits are the constants of `internal/archive/limits.go` |
| 19 | `2.cli/13.archive.md` (pack, recover, repack, locks, transient window) | scenario replay; demo steps 5 to 7 |
| 20 | `2.cli/13.archive.md`, `3.mcp/2.paired-tools.md`, `03.status.md` | `ex-mcp-archive-get` replay; tool coverage; demo step 6 |
| 21 | `2.cli/13.archive.md` (cookbook, interruption guide, limits) | demo step 7 (production-binary kill, recover) |
| 22 | `scripts/demo-fd012.sh`, `tests/fd012_demo_test.go` | demo run (checkpoint C) |
| 23 | `6.migrate-0-9.md`, `docs/release-notes/v0.9.0.md` | docs test (pages, hygiene) |
| 24 | methods, site, repo docs (Interfaces 3 table) | `TestFD012DocsWordsArchiveCloseFinalize`, `TestFD012DocsMethods*` |

#### Correction round after reviews tech-r1 and content-r1

Ready for coordinator check. Status is unchanged. Two commits on `feat/fd012-sdd007-docs` (a test commit and a docs commit); no Go production code changed.

Technical:

- T1: `TestFD012DocsFencedCommandsResolve` now also checks the flag names of every fenced `forgia` command against the flag set of the resolved command (own and global flags, parsed from its `--help`). Quoted text, shell operators, a bare `-` and `--` are skipped; `--flag=value` is split. The self-check gained flag cases. The reviewer's mutant m2 (`--expected-revision` renamed to `--expected-rev` at `2.cli/09.contract.md:105`) now fails with `unknown flag "--expected-rev" of "contract update"`. No page needed a change.
- T2 (decision 2): without `FORGIA_DEMO_BIN`, `TestFD012Demo` builds `./cmd/forgia` into `t.TempDir()` with the release ldflags (`-X .../cmd.Version=v0.0.0-demo`), using `runtime.GOROOT()/bin/go` if it exists, else `go` on PATH, else it fails with a clear message. It no longer skips.
- T3: when the test built the binary, `forgia version` must print exactly `forgia v0.0.0-demo`. With an external `FORGIA_DEMO_BIN` the prefix check `forgia ` stays, unless `FORGIA_DEMO_VERSION` is set, in which case it is asserted exactly. The CI demo job keeps using the dev build of the `build` artifact (prefix check only); no CI change.

Content:

- C1: the installation page now says v0.8.0 or later for planning profiles, `forgia skill` and native MCP authoring, and v0.9.0 or later for paired contracts, attempt records and the archive (as the Getting Started index does).
- C2: release notes (Additive changes) and the migration guide list the `forgia sync` behavior with paired items (a paired FD is pushed as a card with its effective status, paired SDDs are never cards, a pull on a paired FD or SDD is refused with `precondition_failed`, read from `internal/boardsync/adapter.go`) and `forgia validate --json` with paired targets. `2.cli/07.sync.md` gained a "Paired features" section (coordinator grant).
- C3: `2.cli/04.validate.md` no longer says there are no flags besides `-h`.
- C4: the Getting Started index no longer states a future extension as fact ("does not yet cover paired features"); the release-notes open item says the example is planned, with no date.
- C5: "which is being prepared" and "Forgia v0.8.0 provides revisions" were reworded to read correctly before and after the tag.
- C6: the README links the external workflow guide next to the getting-start link, as an optional BMAD workflow guide for an agent host (host not named).
- C7: the knowledge tools are described as the 7 knowledge-layer tools, listed in the ordinary catalog whether or not a knowledge provider is configured or starts (calling one needs the `code` provider); `--role` serves only the `forgia_vault_*` tools (from `cmd/forgia/cmd/mcp.go`, `internal/skill/composite.go`).
- C8: the `verified` step is not restored. No FD status `verified` exists in `internal/vault/fd.go` (statuses: planned, approved, complete, closed, rejected, abandoned); `/fd-verify` sets `complete` and `/fd-close` requires `complete`. The base diagram's `verified` was already stale; the current line is `(all SDDs done) -> closed`. Left as is.

Gates (Go 1.25.14 unless noted; exit code and duration):

| Gate | Exit | Duration |
|---|---|---|
| `go build ./...`, `go vet ./...` | 0, 0 | 1 s, 1 s |
| `gofmt -l` on the two changed Go files | 0, nothing listed | under 1 s |
| `go test -count=1 -timeout 30m ./tests -run 'FD012Docs\|FD012Demo'`, `FORGIA_DEMO_BIN` unset (builds and runs the demo) | 0 | 19 s |
| same, `FORGIA_DEMO_BIN` set to a release-ldflags binary (`v0.9.0`) and `FORGIA_DEMO_VERSION=v0.9.0` | 0 | 17 s |
| same on Go 1.27.4 (`FORGIA_DEMO_BIN` unset) | 0 | 13 s |
| `bash scripts/demo-fd012.sh <release binary> <new dir>`; transcript `cmp` with the golden | 0; identical | 13 s |
| `bash scripts/check-removed-commands.sh` | 0 | under 1 s |
| site in a `git archive` copy: `pnpm install --frozen-lockfile`, `generate`, `smoke` | 0, 0, 0 | 14 s, 28 s, 1 s |
| link check of the generated output | 0 | 1,989 internal links and anchors, 0 errors |

Mutants (each in a fresh copy of the commit): m2 flag rename in an unmarked block fails (`TestFD012DocsFencedCommandsResolve`); a demo version mismatch with the self-built binary (ldflags `v9.9.9-other`) fails (`TestFD012Demo`: prints `forgia v9.9.9-other`, wants exactly `forgia v0.0.0-demo`); one character changed in a marked example fails (`TestFD012DocsExamplesAreByteEqual`).

### Coordinator acceptance: checkpoints A, B and C (2026-12-06 20:32 CET)

A green. B green. C green.

Checkpoints A (4778680), B (b9b50aa) and C (fda036e) and the correction round
(d6aa41b, 0a68693, f0cb7f0) are ACCEPTED. Independent reviews, each accept with
notes and no open blocker: technical r1 (flags of unmarked command blocks, demo
self-build, exact version: fixed), content r1 (installation wording, compatibility
list with `forgia sync` and `validate --json`, validate page, tag-proof wording,
README link to the workflow guide, knowledge-tools condition: fixed; the legacy
`verified` step does not exist in code) and the focused re-review r2 (remaining
notes: continuation lines and commands after shell operators are not flag-checked,
prose is not tested; accepted). The Getting Started draft was reviewed twice before
integration. Coordinator gates on fda036e and f0cb7f0, exit 0 each: build, vet,
`GOOS=linux` vet, ci.yml YAML, removed commands, `bash -n`, no `rm` in the added
scripts, docs and demo tests on Go 1.25.14 and Go 1.27.4, `internal/skill`, all of
`./tests`, the demo script on a release-ldflags binary (transcript equal to the
golden), site install, generate and smoke, and the exact `test-go127` commands on
Go 1.27.4 (packages 498 s, tests 36 s). The coordinator replaced an organization
name in the Constraints section with a generic wording. Checkpoint D (the
getting-start repository) follows the release; the SDD stays in progress until D.

### Coordinator acceptance: checkpoint D (2026-12-08 16:35 CET)

D green.

The `Forgia-Labs/getting-start` repository was updated for the released v0.9.0 and published through
[pull request #1](https://github.com/Forgia-Labs/getting-start/pull/1), merge commit 406a525. The update covers:

- example `02-paired-contract`;
- the table-driven replay, with example 01 still pinned to its 15 v0.8 authoring tools or those plus exactly the
  five v0.9 additions;
- `FORGIA_VERSION` set to `v0.9.0`;
- the README upgrade notes;
- a separate `evidence/v0.9.0-smoke.md`.

Independent reviews: example 02 r1 asked for one fix (`01` mode keeps a v0.8.0 minimum), which was made; r2 and the
v0.9.0 refresh review accepted with notes and no open blocker. The refresh review's two findings and two of its three
notes were applied in a final documentation-only commit (fac3882) that changes no script or input; the note about
building from source with a version number was left open. The r1 review ran the negative check required by the D
rows (a wrong expected rule) on a pre-release build, plus extra ones (a widened write permission, a wrong revision,
a tampered digest), each failing as expected. Checks, each with the expected result:

| Binary | Run | Exit |
|---|---|---|
| Released `forgia-darwin-arm64` (reports `forgia v0.9.0`) | full smoke test | 0 |
| Released `forgia-darwin-arm64` | `01` | 0 |
| v0.8.0 build | full smoke test (version message) | 1 |
| v0.8.0 build | `01` | 0 |
| `forgia dev` build | full smoke test | 1 |

On GitHub Actions (ubuntu-latest), the smoke workflow installs the released v0.9.0 asset, checks its version and
passes on the pull request and on `main` after the merge. AC-7 is met. The site pages about the examples were
aligned in the same change as this entry.

### Retrospective

- Executing the documentation (replaying every command example, comparing key sets, running the tutorial) found the places where the hand-off wording and the code differ (catalog sizes, `delivered`, `validate` on paired IDs, where the consumed contracts live) before any page claimed them.
- Numeric file-name prefixes sort as strings in the generated sidebar: `10.` precedes `2.`. The site build, not the file list, is the check.
- A single scenario file used by both the page text and the test keeps examples honest: an edited page example fails the byte-equality test, and an edited command fails the replay.
- A shell helper that appends to a script path can silently write outside the scratch directory; commands that touch system paths were refused by the environment and were not retried.
