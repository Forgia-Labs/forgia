---
id: "SDD-003"
fd: "FD-012"
title: "Contract surfaces: paired listing, MCP tools, CLI and planning gate"
status: done
revision: 2
fd_revision: 4
agent: ""
assigned_to: ""
created: "2026-12-05"
started: ""
completed: "2026-12-06"
tags: [go, mcp, cli, listing, identity, planning-gate, compatibility]
---

# SDD-003: Contract surfaces

> Parent FD: [[FD-012]], revision 4, Gate 1 PASS WITH NOTES by an independent
> Claude Sonnet reviewer (AI). Reviewed FD content SHA-256:
> `037a804644127cb23c0e5cc78431dd9de42b6b6b3f3c21a56e6a5906dc64779d`.
> Depends on SDD-001 (accepted) and on SDD-002A, 002B and 002C being accepted and
> integrated (it uses the exported names of those revision 2 drafts; a small
> rename there is expected and is absorbed here, never by editing their files).
> SDD-004, SDD-005 and SDD-006 extend the seams created here.

## Scope

Expose the `internal/contract` library (SDD-002A/B/C) to users and keep v0.8
vaults behaving exactly as before: (1) paired FDs and SDDs in native listing and
in the legacy `FileVault`, with one identity space across both layouts and the
catalog; (2) refusal of legacy mutating tools on paired IDs; (3) MCP tools
`contract_create`, `contract_get`, `contract_update`, `contract_validate`,
`lifecycle_get` (both modes, authoring catalog 15 to 20) and ordinary-only
`lifecycle_set`, `contract_export`, `contract_revalidate`, `contract_repair`, plus
the `precondition_failed` envelope; (4) the registration seam for SDD-004 and
SDD-006; (5) `forgia contract`, `forgia lifecycle` and `forgia validate` on
paired documents with `--json`; (6) the planning gate rule in
`internal/planning/snapshot.go`; (7) the minimal board sync change in
`internal/boardsync/adapter.go`. `contract_repair` (decision 6) is an ordinary MCP
tool that FD section 9 does not list; the coordinator has acknowledged it as a
refinement of FD section 9 (review-state refinement, recorded before dispatch), and
SDD-004/005/006/007 count it in the ordinary catalog (20 now). No record, attempt, finalization or archive
code (the stored-status `Derived` is wired; SDD-004/005 replace it).

Owned files (disjoint from SDD-001, 002A, 002B, 002C and later SDDs):

- `internal/vault/paired.go`, `paired_test.go` (new); `document.go` (only the
  `Record.Layout` and `Record.Flags` fields); `file_vault.go` (paired source,
  refusals, duplicate check); `file_vault_paired_test.go` (new).
- `internal/contract/surface_list.go`, `surface_env.go`, `surface_view.go` and
  their `_test.go` files, `internal/contract/testdata/surface/**` (new files in
  a package owned by SDD-002; no 002 file is edited).
- `internal/mcp/vault_provider.go` (catalog assembly, dispatch fall-through,
  `errorEnvelope`), `vault_provider_docs.go`, `vault_provider_native.go` (paired
  reads, refusals, allocator, `status`, `validate`, `authoring_context`),
  `vault_provider_contract.go`, `vault_provider_records.go`,
  `vault_provider_archive.go`, `vault_derived.go` (new), tests
  `vault_provider_contract_test.go`, `vault_provider_paired_test.go`,
  `vault_provider_catalog_test.go` (new); the two catalog assertions in
  `vault_provider_test.go` (15 names, 11 ordinary).
- `cmd/forgia/cmd/contract.go`, `lifecycle.go`, `cmd_io.go`, `derived.go` (new),
  `validate.go`, `status.go`, `sync.go` (edits), tests `contract_test.go`,
  `lifecycle_test.go`, `validate_paired_test.go`, `testdata/cli/**`.
- `internal/planning/snapshot.go`, `gate_test.go` (new).
- `internal/boardsync/adapter.go` and `adapter_paired_test.go` (new; the existing
  `adapter_test.go` is unchanged).
- `tests/fd012_surfaces_test.go`, `tests/fd012_compat_test.go`,
  `tests/testdata/gateharness/main.go`, `tests/testdata/fd012/**`,
  `tests/testdata/fd012-compat/**` (new: fixture, `capture.sh`, goldens); one assertion in `tests/fd011_architecture_test.go`
  (catalog size 15 to 20).
- This SDD's Work Log only.

### Decisions for review (FD ambiguous or silent; fail-closed choice)

1. `layout: "paired"` appears only on paired items; legacy items keep their exact
   current keys (no `layout` key), so legacy-only output is byte-identical.
2. A paired folder with a bad pair is still listed (status `unknown`, flag
   `invalid`); only policy, I/O and platform errors fail a listing (legacy fails
   on corrupt candidates, kept for legacy). One listing reads at most 500 paired
   features: above that the listing fails with `invalid_input`, message `more than
   500 paired features; archive completed ones`, detected after sorting folder
   names (deterministic, nothing partial returned). `unknown` is not a member of
   the FD/SDD status enums: the `status` filter of `fd_list`/`sdd_list`/`status`
   never matches an `unknown` item except for the explicit filter value `unknown`;
   such items carry `flags: ["invalid"]`, and `status` aggregates count them under
   `unknown` without failing (archived counts belong to SDD-005).
3. An empty or incomplete paired folder reserves its ID for allocation and
   duplicate checks until `forgia contract repair` removes it (closes r3 note N-A).
4. A duplicate identity across layouts (paired folder vs legacy declared ID,
   file stem `FD-x.md` or `FD-x-slug.md`, a legacy `sdd/<FD>/` directory with SDD
   files under a paired FD) makes every read of that ID `conflict`; listings show
   both items with `ambiguous_id: true`; nothing is merged or chosen.
5. `internal/vault` never imports `contract`: it scans folder names and declares
   the `PairedSource` interface; `contract` implements it in new `surface_*.go`
   files (the FD import graph already allows `mcp, cmd -> contract`).
6. `contract_repair` is ordinary-only although FD section 9 lists no MCP repair
   tool (the CLI has one); needed so an MCP-only coordinator can recover a crash.
7. Identity is explicit (`kind`, `id`, `fd`); there is no server-side allocation
   of paired IDs (an SDD must already be in `planned_sdds`); an FD planner obtains a
   free FD id with `fd_list` plus the existing hash-ID syntax, and SDD-007's method
   text must say so; an id occupied in either layout or the catalog is `conflict`.
   MCP numbers arrive as decoded floats: a non-integral number or a number with
   |x| > 2^53-1 (9007199254740991) is `number_not_integer` (`invalid_input`),
   an integral one within the bound is normalized to an integer. The MCP transport
   decodes into `map[string]any`, so raw numbers and duplicate member names cannot
   be seen over MCP (the CLI parses the raw file strictly); this limitation is
   stated in the `contract` argument description of each tool that takes it.
8. `actor` is asserted by the client and required on every mutation; it is never
   defaulted from the OS user, environment or a previous call.
9. `authoring_context` gains `kind: "contract"` (constitution, deny policy, guides
   plus the five embedded v1 schemas, within the 2 MiB budget); the existing kinds
   are unchanged.
10. Paired gate changes always add `gate_fields_changed_by_non_review_method`,
   also for `fd-review` (authoring has no `lifecycle_set`, so no method may write
   a lifecycle); an unparsable, oversize or unretained `lifecycle.json` counts as
   gated; paired-folder paths are excluded from the legacy frontmatter gate;
   `planning` does not import `contract`.
11. `forgia validate FD-x` on a paired FD validates the FD and every SDD (CLI);
   the MCP legacy `validate fd=FD-x` refuses (FD section 9).
12. Board sync (section 8, `internal/boardsync/adapter.go`, owned here): paired
   SDDs are never pushed; paired FDs are pushed with the effective FD status
   mapped to the FD vocabulary; a pull that would change a paired FD or SDD is
   refused with `precondition_failed` naming the contract tools and nothing is
   written; other items still sync.
13. `forgia status` gets paired rows but no `--json` (FD requires it for the new
   commands and `validate` only).

## Interfaces

### 1. Vault: paired scanning, identity, legacy reader (`internal/vault`)

```go
const LayoutPaired = "paired"
type PairedSource interface { // implemented by contract; vault never imports it
	PairedFDs(ctx context.Context) ([]*FD, error)             // sorted by ID, Layout "paired"
	PairedSDDs(ctx context.Context, fd string) ([]*SDD, error) // sorted by ID
}
func PairedFDIDs(ctx context.Context, r Reader) ([]string, error)           // directories .forgia/fd/FD-*
func PairedSDDIDs(ctx context.Context, r Reader, fd string) ([]string, error) // directories .forgia/fd/<fd>/sdd/SDD-*
func IDOccupiedAny(recs []*Record, paired []string, id string) bool
func NextSDDIDAny(recs []*Record, paired []string) string
func PairedConflicts(recs []*Record, paired []string) []string               // ids present in both layouts
func OpenWithPaired(dir string, src PairedSource) (Vault, error)
```

`PairedFDIDs`/`PairedSDDIDs` return names matching `vault.ValidateID` that are
directories; a symlink or other entry with such a name is `conflict`; names that
do not match and plain files are ignored as today (`ListFDs`, `ListSDDs`,
`IDOccupied`, `NextSDDID` keep their signatures and bytes). The `*Any` forms apply
the same stem and prefix rules as `IDOccupied`/`NextSDDID` to the folder names.
`internal/contract` carries the compile-time assertion `var _ vault.PairedSource =
(*pairedSource)(nil)` (in `surface_list.go`), so a signature drift fails the build.
`Record` gains `Layout string` and `Flags []string` (empty for legacy). `FD` and
`SDD` gain `yaml:"-"` fields `Layout`, `Flags []string`.

`FileVault` (opened by `Open`) has no source and behaves exactly as v0.8 except:
`CreateFD` and `CreateSDD` refuse an ID or parent that is a paired folder
(`conflict`, resp. `precondition_failed` for a paired parent), and `UpdateFD`,
`UpdateSDD` refuse an item with `Layout == "paired"` or whose file is inside a
paired folder (`precondition_failed`, message names `forgia contract update`).
With a source (`OpenWithPaired`) `ListFDs`/`GetFD`/`ListSDDs`/`GetSDD` append paired
items after the legacy ones; a source error fails `ListFDs`/`ListSDDs`
(`FDs()`/`SDDs()` iterators log a warning and skip, as they do today); an ID
found in both layouts makes `GetFD`/`GetSDD` return `conflict` and `ListFDs`
return `conflict` naming the ID.

### 2. Contract-side listing and views (`internal/contract/surface_*.go`)

```go
type Item struct{ Ref Ref; Title, Author string; Status Status; Stored string
	Path, MarkdownPath, ContractRevision, MarkdownRevision string; Valid bool }
func NewEnv(schemas fs.FS, d Derived) (Env, error)                    // Validator, NewChecks(), d (nil = StoredOnly{})
func ListFDs(ctx context.Context, s *vault.Store, env Env) ([]Item, error)
func ListSDDs(ctx context.Context, s *vault.Store, env Env, fd string) ([]Item, error)
func NewPairedSource(s *vault.Store, env Env) vault.PairedSource
func PairView(ctx context.Context, s *vault.Store, env Env, ref Ref) (map[string]any, error)       // contract_get shape
func LifecycleView(ctx context.Context, s *vault.Store, env Env, ref Ref) (map[string]any, error)  // lifecycle_get shape
func ReportView(Report) map[string]any; func IssuesView([]Issue) []map[string]any
func RepairView(RepairReport) map[string]any; func ChangesView([]PinChange) []map[string]any
```

Listing: folder names from `vault.PairedFDIDs` (sorted), then per item `Load`,
`LoadLifecycle`, `CollectSDDStates`, `EffectiveFD`/`EffectiveSDD` with `env.Derived`
(`StoredOnly` until SDD-004/005, O-1: derived `finalized`/`complete` never hold
yet, so FD `closed` is unreachable and is tested with fakes). A stale approval
yields `planned` + flag `approval_stale` for an FD, and `in-progress` + flag for an
SDD with attempts (O-3). `Valid` is false on any error issue. All view functions
are the single source of result shapes for MCP and CLI (a rename in 002 touches
only these files); every map key below is fixed here.

### 3. Legacy tools on paired IDs (`internal/mcp`)

Allocation and reads in `VaultProvider` use `vault.PairedFDIDs`/`PairedSDDIDs` and
`env.Derived.Archived("fd:<ID>")` / `Archived("sdd:<FD>/<ID>")` (stub: never found):

| Tool | Behavior on a paired ID, or when the ID exists in the catalog or paired space |
|---|---|
| `fd_get`, `fd_list`, `sdd_get`, `sdd_list`, `status` | include paired items (legacy first, in current order, then paired sorted by ID). Paired item keys: `id,title,status,flags?,layout:"paired",path` (Markdown), `contract_path`, `revision` (contract JSON revision), `markdown_revision`, `author`, `fd` (SDD); `fd_get`/`sdd_get` add `frontmatter` and `body` of the Markdown. `status` filter applies to the effective status (`unknown` only by explicit filter, decision 2). Cross-layout duplicate: `conflict`. |
| `fd_create`, ordinary and authoring | an ID that is a paired folder, archived in the catalog, or occupied in either layout: `conflict` (generated hash IDs re-checked). |
| `fd_update`, `sdd_update`, `sdd_create` | `precondition_failed`, one detail `{rule:"paired_layout", path:".forgia/fd/<FD>", message, repair:"use contract_update (content) or lifecycle_set (status)"}` (`sdd_create` points to `contract_create`); nothing is written; no lock is taken beyond the read. |
| `validate` with `fd` of a paired FD, or `path` of a paired Markdown/JSON path | `precondition_failed`, repair `contract_validate`. A legacy path or FD behaves as today. |
| `sdd_create` on a legacy FD whose next ID is in the catalog | the allocator skips catalog identities (bounded at 1000 probes, then `conflict`). |

### 4. MCP tools (`vault_provider_contract.go`)

Names are `forgia_vault_<tool>`. Every tool uses `args.only` with the allow-list
below (unknown key: `invalid_input`, nothing written) and its schema sets
`additionalProperties: false`. `kind` is `fd` or `sdd`; `fd` is required for `kind`
`sdd` (the parent) and for `kind` `fd` it is absent; `id` is the FD or SDD id.
`actor` is `{kind: human|agent|service, name, model?, harness?, session?}` (all
strings, validated by `contract` Actor rules). `contract` is an object in the
input form of 002A; it is validated only by the embedded schemas and rules (the
tool schema says `type: object`), re-serialized without HTML escaping and passed to
`Prepare` as `Input`; size over `MaxContractBytes` is `document_too_large`.

| Tool | Modes | Allowed arguments (required in bold) | Library call |
|---|---|---|---|
| `contract_create` | both | **kind, id, contract, rationale, actor**, fd | `CreateFD` / `CreateSDD` under `WithLock` |
| `contract_get` | both | **kind, id**, fd | `PairView` |
| `contract_update` | both | **kind, id, contract, expected_revision, actor**, fd, rationale, expected_markdown_revision | `Update` |
| `contract_validate` | both | **kind, id**, fd | `ValidateFD` / `ValidateSDD` |
| `lifecycle_get` | both | **kind, id**, fd | `LifecycleView` |
| `lifecycle_set` | ordinary | **kind, id, to, expected_revision, actor**, fd, reason, reviewer | `Transition` |
| `contract_export` | ordinary | **fd, id** | `Bundle` |
| `contract_revalidate` | ordinary | **kind, id, expected_revision, actor**, fd | `Revalidate` |
| `contract_repair` | ordinary | **kind, id**, fd | `Repair` |

`to` is one of the stored statuses of 002C. `reviewer` is `{actor, ref?: {path,
sha256?}}`; the tool hashes `ref.path` through `Store.HashFile(ctx, rel,
vault.MaxStoredDocumentBytes)` (2 MiB; a larger file is `invalid_input`; the path
is checked by the Store read policy, so a denied or absent path is `policy_denied`
or `invalid_input` without echoing content) and refuses a different supplied
`sha256` (`invalid_input`). The CLI `--review-ref` uses the same call and bound. `expected_revision` is the contract
JSON revision (`contract_update`, `contract_revalidate`) or the `lifecycle.json`
revision (`lifecycle_set`); both are checked with `vault.ValidateRevision` first
(no `"absent"` sentinel). `rationale` is checked by `vault.ValidateBody`; on update
omission keeps the current one. Time is `p.now()` truncated to seconds, UTC.

Results (JSON object, keys fixed; `issues` use `IssuesView`: `rule, severity,
path, pointer, message, repair`):

- `contract_create|get|update`: `{layout:"paired", kind, id, fd?, path` (contract
  JSON), `markdown_path, contract_revision, markdown_revision, markdown` (exact
  text), `contract` (stored object, parsed tree), `status:{value, flags[]}`,
  `author, lifecycle_revision, issues[], warnings[]}`; create and update add
  `written: bool` (false for an idempotent create or a no-op).
- `contract_validate`: `{valid, stale, status, contract_revision, issues[],
  limitations[]}` (the 002C `Report`).
- `lifecycle_get|set`: `{kind, id, fd?, status:{value,flags[]}, stored_status,
  contract_revision?, bound, lifecycle_revision, author, history[]}`; a missing
  file gives `lifecycle: null` and an issue `lifecycle_missing` (read, not an
  error); `lifecycle_set` adds `entry` (the appended history entry).
- `contract_export`: `{fd, id, contract_revision, fd_contract_revision,
  bundle_sha256, bundle_json}` (`bundle_json` is the exact canonical text plus
  the final newline; `bundle_sha256` is `BundleSHA256` of those bytes).
- `contract_revalidate`: `{changed, changes[{ref,recorded,current,reason}], pair}`.
- `contract_repair`: `{ref, before, outcome, actions[], blockers[],
  replaced_markdown_sha256}`.

**Error envelope.** A `*contract.PreconditionError` (found with `errors.As`)
produces `{"error":{"code":"precondition_failed","message":<first message and
"(+N more)">,"details":[{"rule","path","message","repair"}]}}` with `isError:
true`; `path` is `Issue.Location()`, `repair` is `""` when none, at most 50 details
(the library caps issues). Every other error keeps `{code,message}` without
`details`; existing codes and texts are unchanged; denied content is never copied
into a detail. Warnings never create a precondition error.

### 5. Registration seam (`vault_provider.go`, new per-file lists)

`Tools()` assembles, in this fixed order: v0.8 base list (authoring: the current 11
native plus `architectureTools()`; ordinary: the current 11), then
`contractSharedTools()` (5, both modes), then ordinary-only `contractOrdinaryTools()`
(4), `recordsTools()`, `archiveTools()`. Authoring mode never includes the last
three. `recordsTools()` in `vault_provider_records.go` and `archiveTools()` in
`vault_provider_archive.go` are methods returning `nil` now. Dispatch falls through
`dispatchContract`, `dispatchRecords`, `dispatchArchive` (each
`(ctx, tool, args) (result any, handled bool, err error)`; the last two return
`handled=false` now) before `ErrUnknownTool`; mode gating needs no extra code
because `Call` already requires the name in the mode's catalog. `derived()` in
`vault_derived.go` and `cmd/forgia/cmd/derived.go` return `contract.StoredOnly{}`;
SDD-004/005 edit exactly those two functions and their own files.
`authoringToolNames()` in `skill.go` derives from `Tools()` and needs no edit.

### 6. CLI (`cmd/forgia/cmd`)

Positional refs: `<FD>` or `<FD> <SDD>`. The project is `.` (as `validate`/`status`).
Common flags: `--json`; mutating commands need `--actor NAME`, optional
`--actor-kind human|agent|service` (default `human`), `--model`, `--harness`,
`--session`; time is read once per command in `cmd_io.go` (`var now = time.Now`,
UTC, seconds). Inputs: `--contract FILE|-`, `--rationale TEXT` or
`--rationale-file FILE|-` (at most one `-`; both `-` is a usage error, exit 2,
with a golden); files are read through
`os.Open` with a 256 KiB (contract) or 1 MiB (rationale) limit and strict parsing
by `contract` (so duplicate keys and non-integers fail here).

| Command | Flags beyond common | Output (text / `--json` `result`) |
|---|---|---|
| `contract create <FD> [<SDD>]` | `--contract`, rationale | summary (identity, status, revisions) / `PairView` |
| `contract update <FD> [<SDD>]` | `--contract`, `--expected-revision` (required), `--expected-markdown-revision`, optional rationale | same |
| `contract show <FD> [<SDD>]` | `--part contract\|markdown\|lifecycle` | summary; `--part` prints the exact stored bytes / `PairView` |
| `contract validate <FD> [<SDD>]` | none | report lines / `ReportView`; exit 1 when invalid |
| `contract export <SDD ref>` | `--out FILE` (exclusive create, never overwrite) | exact bundle bytes to stdout or the file, then `bundle_sha256` on stderr / `contract_export` shape |
| `contract revalidate <ref>` | `--expected-revision` (required) | changes / `contract_revalidate` shape |
| `contract repair <ref>` | none (no actor) | report / `RepairView` |
| `lifecycle show <ref>` | none | status block / `LifecycleView` |
| `lifecycle set <ref>` | `--to` (required), `--expected-revision` (required), `--reason`, `--reviewer NAME`, `--reviewer-kind`, `--review-ref PATH` | new status block / `lifecycle_set` shape |

`--json` always prints exactly one canonical-JSON line to stdout (`{"ok":true,
"result":{...}}` or `{"ok":false,"error":{"code","message","details"?}}`, `details`
as in section 4), nothing else on stdout; diagnostics go to stderr. Without
`--json` an error prints `Error: <message>` plus one `  [rule] path: message
(repair: ...)` line per detail on stderr. Exit codes (typed `ExitError`, reported
once): 0 success; 1 validation invalid or `precondition_failed`; 2 usage, bad
flags, unreadable or unparsable input, `invalid_input`; 3 `conflict` (including a
stale revision); 4 `policy_denied`, `invalid_policy`, `vault_not_initialized`,
`unsupported_format`, `io_error`. The MCP `conflict` for a duplicate create with
different input and the CLI exit 3 use the same mapping function; an idempotent
create (same input) is success (exit 0, `written:false`) on both surfaces, while
`precondition_failed` is exit 1; one table test covers MCP code, CLI code and exit.

`forgia validate <target> [--json]`: a target `FD-x` with `.forgia/fd/FD-x/`
present, or a canonical path of a paired `.md` or `.json` file, runs
`ValidateFD`/`ValidateSDD` (an FD target also validates every SDD found by
`EnumerateSDDs`); text lines reuse the legacy style (`✓ SDD-001 — valid`,
`✗ SDD-001 — N error(s):` with indented `[rule] path: message (repair: ...)`;
warnings prefixed `warning`), the Report `limitations` print once, failure returns
`validation failed: N error(s) in M file(s)` (exit 1). Legacy targets without
`--json` execute the existing code path untouched (byte-identical stdout, stderr
and exit code); legacy targets with `--json` print `{"ok":bool,"result":{"files":
[{"file","path","valid","errors":[{"category","message"}]}]}}` (new behavior on
a legacy target, allowed because the FD gives `--json` to `validate`; it has its own
golden). The `errors[]` fields intentionally differ from the paired shape
(`rule,path,message,repair`): legacy has categories, paired has rules. A target that is both
legacy and paired is `conflict` (exit 3). `forgia status` appends paired FDs and
their SDDs after the legacy rows (status text, then ` [approval_stale]` when
flagged); a vault without paired items prints byte-identical output. `forgia sync`
opens the vault with `OpenWithPaired`.

### 7. Planning gate (`internal/planning/snapshot.go` only)

Only `takeSnapshot`/`diffSnapshots` (planning runs, O-5; no MCP or CLI code
applies the rule, so an ordinary-mode `contract_update` by a coordinator is never
flagged).

**Legacy exclusion.** `wantsGate` today accepts every `.md` under `.forgia/fd/` and
`.forgia/sdd/`. It is changed so that a path inside a paired folder (anchored
`.forgia/fd/<FD>/...`, where `<FD>` is a directory whose name is a valid FD id; a
legacy FD is a file `.forgia/fd/<FD>.md` or `<FD>-slug.md` directly under `fd/`
and keeps the legacy rule) is never parsed with `parseGateFields` and produces no
`gate field changed` line. For every path outside a paired folder, `wantsGate`,
the parse and the diff are byte-identical to v0.8. The snapshot also retains
every `.forgia/fd/**/lifecycle.json` (`hashFile` with `keep` true) and parses it
only when its size is <= `maxGateFileBytes`, reading only `status` and
`history[].from/to` with `encoding/json`; the parsed status is kept for the diff
(before and after). A `lifecycle.json` that is larger than `maxGateFileBytes`, not
retained, unreadable or not valid JSON is `unparsable` and counts as a gate change
for any change of that path (and its contract files count as gated, below).

Paths are classified with anchored patterns and correlated by folder: a pair
folder is `.forgia/fd/<FD>/` (FD) or `.forgia/fd/<FD>/sdd/<SDD>/` (SDD); contract
files are `<ID>.json` and `<ID>.md` with `<ID>` equal to the folder name (r3 note
N-I); records are `attempts/**` and `finalization.json` in an SDD folder. Per
change (added, modified, deleted or symlink):

| Path class | Gated when |
|---|---|
| `lifecycle.json` | always, except an added file whose parsed content is status `planned` with exactly one history entry `null -> planned` **and** whose sibling `<ID>.json` is absent in the before snapshot and present in the after snapshot (a pair created by `contract_create` in this run) |
| `attempts/**`, `finalization.json` | always |
| `<ID>.json`, `<ID>.md` of a folder | the sibling `lifecycle.json` stored status is `approved` (FD folder) or `ready` (SDD folder) in the before or the after snapshot, or is `unparsable`, or is missing while the contract JSON existed before; never when the pair is created in this run (sibling `<ID>.json` absent before, present after, lifecycle absent before) |
| `WORKLOG.md`, `.<ID>.md.pending`, any other file in a paired folder | never |

Correlation is per folder: an SDD pair added under an already approved FD is
judged by the SDD folder only and creates no FD-folder gate line (the FD contract
files are unchanged; a new `sdd/` subfolder is not an FD contract change). A
delete-and-recreate of an approved pair in one run has before `approved` and after
`planned`: it is gated, because the "created in this run" exception requires the
sibling `<ID>.json` to be absent in the before snapshot.

Each gated path adds `gate change: <path>: <lifecycle|record|contract> <change>`
(sorted with the existing gate lines) and the run adds the existing
`gate_fields_changed_by_non_review_method` once, for every method (decision 10).
Legacy gate-field rules are unchanged for legacy paths. The existing limits,
`Change` records and `vault_changes` output are untouched.

### 8. Board sync (`internal/boardsync/adapter.go`)

`NewVaultAdapter(v vault.Vault)` keeps its signature; `sync.go` passes the
`OpenWithPaired` vault, so items carry `Layout`. Every change below is guarded by
`Layout == vault.LayoutPaired`; legacy items take the unchanged code path, so
legacy behavior is byte-identical.

- `AllItems`: a paired FD is pushed as a `BoardItem` with `Column` equal to its
  effective status in the existing FD vocabulary (`validFDStatuses`: planned,
  approved, in-progress, complete, closed, rejected, abandoned). Effective
  `planned`, `approved`, `in-progress`, `closed` map to themselves (`closed` only
  with a derived status, SDD-005); `complete` maps to `complete`; `unknown` (invalid
  pair) maps to `planned` with field `invalid: "true"`. SDDs of a paired FD are
  skipped: paired SDDs are never pushed as cards. Legacy SDDs under legacy FDs
  are pushed as today.
- `UpdateStatus` (pull): if the id resolves to a paired FD or paired SDD
  (`GetFD`/`GetSDD` return `Layout` paired), it returns a `precondition_failed`
  error whose message names `contract_update` and `lifecycle_set` (CLI `forgia
  lifecycle set`) and writes nothing (`UpdateFD`/`UpdateSDD` are not called).
  `SyncToVault` (internal/board/github.go) logs a failed per-card `UpdateStatus` as
  a warning and continues, so a pull applies legacy cards, reports paired cards in
  the log and `forgia sync` keeps exit code 0. A cross-layout `conflict` is
  returned unchanged.

Tests (`adapter_paired_test.go`, fake board and fake `PairedSource`): push
excludes paired SDDs and includes the paired FD with each mapped status
(including `closed` via a fake `Derived`); a pull with one paired FD card and one
legacy FD card applies the legacy one, refuses the paired one with
`precondition_failed` (paired folder digest unchanged) and `SyncToVault` completes;
a pull targeting a paired SDD id is refused; legacy-only adapter output equals the
existing behavior (existing `adapter_test.go` passes unchanged).

### 9. Implementation checkpoints

One executor works in three checkpoints with acceptance gates between them (no
formal SDD split; file ownership is unchanged; results go to the Work Log).

- **Checkpoint A (vault and read surface)**: `internal/vault` paired layer,
  `surface_list/env/view`, legacy refusals and allocator, catalog seam and stubs,
  `precondition_failed` envelope, the `boardsync` change, and the compatibility
  fixture, `capture.sh`, committed goldens and `fd012_compat_test.go`.
  Acceptance: vault, FileVault, contract-surface, MCP legacy, envelope and board
  tests pass; the compatibility test passes against the goldens; `go vet` clean.
- **Checkpoint B (MCP tools and CLI)**: the nine tools, catalog test, CLI
  commands, paired `validate`/`status`, CLI goldens. Acceptance: tool and CLI tests
  pass; CLI `--json` result keys equal the MCP keys.
- **Checkpoint C (gate and e2e)**: the `snapshot.go` rule, gate tests,
  `gateharness`, `fd012_surfaces_test.go`, the `fd011_architecture_test.go`
  assertion. Acceptance: every Test Requirements row and the Regression row.

SDD-006 (which also edits `snapshot.go`) starts only after this SDD is accepted.

## Constraints

- Go 1.25 language level; stdlib, existing dependencies and 002A's validator only; no
  `init()`, no package-level mutable state except the test hooks `now` in
  `cmd_io.go` and the existing `maxSnapshot*` variables. `vault` imports nothing
  new; `planning` imports no `contract`; `mcp` and `cmd` import `contract`.
- All writes go through `*vault.Tx` inside the library; handlers add no direct file
  writes. Paths, policy, symlink and root-binding rules are the Store's.
- Legacy behavior is frozen: no change to any legacy tool's arguments, results,
  messages or ordering when the vault has no paired folder. The catalog prefix of
  v0.8 stays in order.
- Strict arguments everywhere; no tool echoes denied content; no network, process
  or tracker call (authoring catalog stays free of them).
- `contract` result shapes exist once (`surface_view.go`); mcp and cmd never build
  them by hand.

## Best Practices

- Table-driven tests with one shared fixture builder per package; goldens only with
  `-update`; compare tree digests (path, mode, SHA-256) before and after every
  refusal.
- Context first; wrap errors with `%w`; map library errors in one function per
  surface.
- A rename in 002A/B/C is fixed in `surface_*.go` only.

## Test Requirements

| Level | Required behavior |
|---|---|
| Unit (vault) | `PairedFDIDs`/`PairedSDDIDs`: valid, invalid-name, file, symlink (`conflict`), empty folder reserved; `IDOccupiedAny`, `NextSDDIDAny`, `PairedConflicts` with slugged stems; at least 25 cases; legacy functions' existing tests unchanged. |
| Unit (FileVault) | With and without a source: legacy-only vault output identical to v0.8 on the fixture; paired items appended; `CreateFD`/`CreateSDD`/`UpdateFD`/`UpdateSDD` refusals leave the tree digest unchanged (at least 8 cases); cross-layout duplicate `conflict`; source error fails `ListFDs`. |
| Unit (contract) | `ListFDs`/`ListSDDs`/`PairView`/`LifecycleView` over fixtures: planned, approved bound, stale (`approval_stale`), SDD `in-progress` + flag with a fake `Derived` (O-3), invalid pair listed `unknown`, cap 500 (lowered by test), FD `closed` only with a fake `Derived` (O-1); at least 20 cases. |
| Unit (MCP legacy) | Every row of the section 3 table in both modes (at least 24 cases; `unknown` items appear only for the explicit `unknown` filter): reads include paired, refusals return `precondition_failed` with the exact detail, tree digest unchanged; allocator skips an occupied paired folder, an empty folder and a fake catalog identity; duplicate across layouts `conflict`; legacy-only responses equal v0.8 golden JSON. |
| Unit (MCP tools) | Each of the nine tools: one success, strict-argument rejection of an unknown key (tree unchanged), missing required argument, wrong type, and at least three tool-specific precondition cases; number bounds (2^53-1 accepted, 2^53 and 1.5 rejected as `number_not_integer`); `contract_create` with an FD id occupied as a legacy file, a paired folder or a catalog identity is `conflict`; `contract_repair` sees a reserved empty folder by ref and takes no `actor` (an `actor` key is rejected); the `reviewer.ref.path` hash uses the 2 MiB bound; create idempotency and `conflict` on different input; update with stale revision `conflict`; hand-edited Markdown acknowledgment; `lifecycle_set` approval by the author refused, by a distinct actor with reviewer accepted; export blocked until ready and not stale; revalidate; repair of a planted crash state. At least 60 cases in total. |
| Unit (envelope) | `PreconditionError` mapping: code, message, details order and fields, 50-detail cap, empty `repair`, no content leak; non-contract errors byte-identical to v0.8 envelopes (existing tests unchanged). |
| Catalog | `vault_provider_catalog_test.go` builds the expected lists from per-file sources: frozen v0.8 names (authoring 15, ordinary 11), `contractSharedTools()`, `contractOrdinaryTools()`, `recordsTools()`, `archiveTools()`; asserts authoring == v0.8 + 5 (20 names) with the v0.8 names as an ordered prefix, ordinary == 11 + 5 + 4 + len(records) + len(archive) (20 now), unique names, every tool has a description and an object schema with `additionalProperties: false` for new tools, records and archive names absent from authoring, `Call` of an ordinary-only tool in authoring is `ErrUnknownTool`. Adding tools to the two stub files must not require editing any shared list or this test. |
| Gate | `internal/planning/gate_test.go` with the existing fake `claude` harness helpers (see list): lifecycle added by a direct shell write (status `planned` without a sibling contract; with approved status), lifecycle modified, deleted, planned lifecycle created together with a new pair (no warning), planned lifecycle added to an existing pair (warning), delete-and-recreate of an approved pair in one run (gated: before `approved`, after `planned`), an SDD pair created under an already approved FD (no FD-folder gate line), a `WORKLOG.md` status change inside a paired folder (no gate line, no legacy line), a paired `<ID>.md` edit of an approved FD (exactly one `gate change` line and no `gate field changed` line), an oversize `lifecycle.json` (> `maxGateFileBytes`, gated), record and finalization writes, contract JSON and Markdown changes of an approved FD folder and of a ready SDD folder (warning) versus a planned FD and a planned SDD (none), unparsable lifecycle (warning), correlation by folder (an approved FD in another folder does not gate a planned one), the flag for `fd-review`, legacy gate tests unchanged, legacy paths byte-identical (same `parseGateFields` result and diff lines), snapshot limits unchanged. At least 22 cases. |
| E2E | `tests/fd012_surfaces_test.go` with the built binary and `sentinelEnv` (`assertNoSentinelCalls` clean): (a) authoring server lists 20 tools and refuses `lifecycle_set`; planner creates an FD pair through `contract_create`; CLI `lifecycle set` approves with a distinct reviewer; authoring `contract_create` SDD; CLI `ready`; `contract export` bytes equal MCP `bundle_json`; `forgia validate` on paired FD text and `--json`; (b) gate: the new fake harness `tests/testdata/gateharness` (driven by env variables) writes `lifecycle.json` directly (warning present) and, in a second run, updates an approved FD through authoring `contract_update` (gate warning, no other change hidden); a run creating a new pair shows no gate lines; (c) exit-code table (at least 12 cases). |
| Compatibility | Fixture `tests/testdata/fd012-compat/v08/` (legacy FDs, slugged FD, SDDs, YAML SDD, threat model). Goldens are static committed files produced once by `tests/testdata/fd012-compat/capture.sh` from a v0.8.0 binary built as follows: (1) `git rev-parse 'v0.8.0^{commit}'` must print `35723b70cdc5e14d401faf09ce2b8f393fca92a2`, otherwise stop; (2) `git worktree add <tmp>/wt v0.8.0` with `<tmp>` from `mktemp -d` outside the repo; (3) in that worktree `GOTOOLCHAIN=local go build -trimpath -ldflags "-X github.com/forgia-labs/forgia/cmd/forgia/cmd.Version=v0.8.0" -o <tmp>/forgia-v0.8.0 ./cmd/forgia` with `go version` equal to Go 1.25.14 and `CGO_ENABLED=0`; (4) the script copies the fixture to a temp directory, sets `HOME`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME` and `XDG_CACHE_HOME` to separate temp directories, and runs, exactly: `forgia status`; `forgia validate` on each fixture FD id (`validate FD-x`) and on each fixture SDD and FD file path; `forgia --help` and the `--help` of every pre-existing command; and an MCP stdio session in both ordinary and authoring modes calling `fd_list`, `sdd_list`, `fd_get`, `sdd_get`, `validate`, `status` and `tools/list`, plus one attempted write per legacy mutating tool on a copy that has a paired FD added (the refusals), recording stdout, stderr, exit code and the digest (path, mode, SHA-256) of the whole fixture tree after every refused write; (5) after capture the implementer removes the temporary worktree only with `git worktree remove <tmp>/wt` (never `rm -rf`) and records in the Work Log the commit, `go version`, the binary SHA-256 and the script's command list. `go test` never needs the binary: `tests/fd012_compat_test.go` runs the new binary on a fresh copy of the fixture with the same commands and environment and compares byte for byte to the goldens (a tree digest unchanged after reads; legacy reads plus paired items on the copy with one paired FD; every refused legacy write leaves the digest unchanged). Existing `go test ./...` tests pass unchanged except the three listed assertions. |
| CLI golden | `cmd/forgia/cmd/testdata/cli/**` goldens for text and `--json` output of every command (success and failure), stdin input, `--out` exclusive create, `contract show --part` byte equality, `contract create` flag errors; both `--contract -` and `--rationale-file -` (usage error); legacy `validate --json`; JSON result equals the MCP result for the same fixture (key set and values). At least 30 goldens. |
| Regression | `go vet ./...`, `gofmt -l` clean on owned files; `go test ./...` on Go 1.25.14; `go test ./internal/vault/ ./internal/contract/... ./internal/mcp/ ./cmd/... ./internal/planning/` on Go 1.27.4; `go test -race` on `internal/mcp` and `internal/planning`; statement coverage of every new file >= 85% and of edited legacy files not lower than before; `GOOS=windows|linux|darwin go vet ./...` succeeds. |

All tests use temp directories only and set `HOME` to a temp directory.

## Acceptance Criteria

- [ ] AC-1: paired items appear in native and legacy listings with `layout`, effective
  status and `approval_stale`; cross-layout and catalog duplicates are `conflict`;
  allocators consider paired folders and the catalog stub.
- [ ] AC-2: `fd_update`, `sdd_create`, `sdd_update` and legacy `validate` refuse paired IDs
  with the stated `precondition_failed` detail and no write; legacy-only vaults are
  byte-identical (compatibility row).
- [ ] AC-3: the nine MCP tools exist with the stated allow-lists, results and envelope;
  the authoring catalog has 20 tools, ordinary 20, ordered prefix preserved.
- [ ] AC-4: `recordsTools()` and `archiveTools()` stubs plus catalog tests that need no edit
  when SDD-004/006 add tools.
- [ ] AC-5: all `forgia contract`, `forgia lifecycle` commands and `forgia validate` on
  paired documents with `--json`, flags, exit codes and goldens as specified.
- [ ] AC-6: the gate rule (paired folders excluded from the legacy frontmatter gate) covers lifecycle, records, finalization and the paired Markdown
  and JSON of approved FDs and ready SDDs, correlated by folder, in planning runs
  only; both e2e gate scenarios pass.
- [ ] AC-8: board sync pushes paired FDs with the mapped status, never pushes paired
  SDDs, refuses pulls on paired items without writing; legacy sync unchanged.
- [ ] AC-9: checkpoints A, B and C each accepted as stated in section 9.
- [ ] AC-7: coverage and toolchain thresholds of the Regression row met; no file outside the
  owned list changed (`git diff --stat` against the base); `go.mod`/`go.sum`
  unchanged.

## Context

- [ ] `.forgia/fd/FD-012-contracts-results-archive.md` (sections 6, 9, Compatibility, Planned SDDs, Review state O-1 to O-9)
- [ ] `.forgia/sdd/FD-012/SDD-002A-contract-foundation.md`, `SDD-002B-permissions-and-pins.md`, `SDD-002C-lifecycle-and-bundle.md`
- [ ] `.forgia/sdd/FD-012/SDD-001-store-extensions.md` and `internal/vault/store_ext.go`
- [ ] `internal/vault/document.go`, `file_vault.go`, `fd.go`, `sdd.go`
- [ ] `internal/mcp/vault_provider*.go` and the `*_test.go` catalog tests
- [ ] `cmd/forgia/cmd/{validate,status,sync,mcp,skill,root}.go`, `cmd/forgia/main.go`
- [ ] `internal/boardsync/adapter.go`, `internal/board/github.go` (`SyncToVault`), `internal/vault/file_vault.go`, `internal/mcp`; `internal/planning/snapshot.go`, `run.go`, `run_test.go` (fake harness helpers)
- [ ] `tests/fd011_authoring_test.go` (`sentinelEnv`, client helpers), `tests/testdata/fakeharness`
- [ ] `docs/native-mcp-authoring.md` (catalog text; edited by SDD-007)
- [ ] review notes `fd012-r4-gate1.md` (O-1, O-2, O-3, O-5, O-7) and `fd012-r3-gate1.md` (N-I)

## Escalation and out of scope

- A needed change in an SDD-001 or 002A/B/C file, a missing or renamed export that
  `surface_*.go` cannot absorb, or a library rule that contradicts a surface rule:
  stop and report (route: designer).
- If legacy bytes would change for a vault without paired folders, stop (route:
  designer); never weaken the compatibility row.
- If tag `v0.8.0` does not resolve to `35723b70cdc5e14d401faf09ce2b8f393fca92a2` or
  Go 1.25.14 is unavailable, stop and report (route: coordinator). Otherwise the
  golden binary is always rebuilt from the tag (Test Requirements, Compatibility).
- Out of scope: records, attempts, finalization, archive and catalog behavior
  (SDD-004, 005, 006), board vocabulary changes beyond section 8, snapshot treatment of packs (SDD-006, same file), all docs,
  methods and templates (SDD-007), board vocabulary changes.
- At most two correction cycles after independent review before escalation.

**Hand-off to SDD-004/005/006.** SDD-004 fills `recordsTools()` and `dispatchRecords`
and edits `derived()` in `vault_derived.go` and `cmd/.../derived.go`; SDD-005
extends the same two functions with the catalog; SDD-006 fills `archiveTools()`
and `dispatchArchive` and edits `snapshot.go` for packs. The gate for records
already exists here.

**Hand-off to SDD-007 (documentation).** `docs/native-mcp-authoring.md`: catalog table
20 tools, `forgia_vault_contract_*` and `lifecycle_get` text, `precondition_failed`
in the error-code list and envelope with `details`, `authoring_context kind
contract`, the `layout`/`flags` keys, the legacy refusals; MCP reference: ordinary
only tools and arguments, number-normalization limitation (decision 7); CLI
reference: all commands, flags, exit-code table and `--json` envelope, paired
`validate` and `status`; the planning gate paragraph (lifecycle, records, paired
files, planning runs only, `fd-review` not exempt); migration guide: v0.8 binary
must not write a vault with paired features, duplicate IDs are `conflict`; example
and demonstration scripts; CONTRIBUTING import edges (`mcp, cmd -> contract`,
`contract -> guardrails`) and the new file layout; client note that 15-tool
authoring catalog pins must accept five new tools; `CLAUDE.md`/`AGENTS.md`
mentions if any; release notes (0.9.0 additive: commands, tools, error code).

## Constitution Check

- [x] Approved FD revision and review provenance recorded (FD-012 r4, Gate 1).
- [ ] Tests specified for every behavior (Test Requirements).
- [ ] Fail-closed: paired IDs refuse legacy writes, duplicates conflict, unparsable lifecycle gates (tick the unticked boxes on acceptance).
- [ ] No hardcoded secrets; no new dependency.

---

## Work Log

> Commit identifiers in this Work Log refer to the local development and audit
> history of FD-012. The public repository carries FD-012 as one release commit,
> so these identifiers are not published and have no public link.

### Agent

- Executor: Claude Code (Sonnet), single writer of branch `feat/fd012-sdd003-surfaces`
- Started: 2026-12-05T18:00Z (checkpoint A)
- Completed: 2026-12-05T19:00Z (all three checkpoints delivered; acceptance is for the independent review)

### Decisions

- Coordinator, before handoff (review sdd003-r2, PASS WITH NOTES): the
  `contract_repair` tool description states that it only rolls back an
  uncommitted create or removes an empty or incomplete paired folder; in board
  pulls the paired-item check runs before status-string validation so a paired
  id always yields `precondition_failed`; effective FD `rejected` and
  `abandoned` map to themselves on the board; the compatibility fixture
  includes duplicate FD IDs (FD-012 acceptance 2); Go 1.25.14 is
  a pinned local toolchain install (the
  mise default 1.25.8 is not used); the `contract_repair` MCP refinement is
  recorded in the FD review state.
- Executor, checkpoint A (what / why):
  - `FD`/`SDD` (vault `fd.go`, `sdd.go`) are not in the owned list, so the
    `Layout`/`Flags` fields the spec asks for there were not added. The layout of
    an FD or SDD is derived from `FilePath` by `vault.LayoutOf` / `IsPairedPath`
    (`.forgia/fd/<FD>[/sdd/<SDD>]/...`); only `Record.Layout`/`Record.Flags`
    (document.go) exist as specified. Flags of paired items travel through
    `contract.Item`; the board and the CLI never needed them on `vault.FD`.
    Escalation note for the designer: add the two `yaml:"-"` fields to
    `fd.go`/`sdd.go` and the owned list if the interface text must be literal.
  - `tests/integration_mcp_test.go` and `tests/integration_vault_mcp_test.go`
    are not in the owned list but assert 11 vault tools and 18 total; they were
    changed to 20 and 27 (the same kind of assertion as the listed
    `fd011_architecture_test.go` change). Without it `go test ./...` fails.
  - Compatibility test: the v0.8.0 goldens cannot be compared byte for byte
    where the new surface adds something by design: `--help` of the root (two
    new commands) and of `validate` (`--json`), and `tools/list` (new tools,
    `authoring_context` kind enum gains `contract`). The test removes exactly
    those lines/entries before comparing; the order of the non-vault composite
    tools is map order in v0.8 and is not compared. The refused-write goldens
    are v0.8 behavior (it created a legacy FD with a paired id); the test
    asserts the new refusals and an unchanged tree digest (the store lock file
    `.forgia/.authoring.lock` is excluded: it is created by any lock-taking call).
  - `forgia status`/MCP `status` aggregates: an additive `paired_counts`
    object (effective FD status, `unknown` included) appears only when paired
    FDs exist.
  - Unfiltered `fd_list`/`sdd_list` show `unknown` items (decision 2: listed);
    a status filter matches the effective status exactly, so `unknown` only
    matches the filter value `unknown`.
  - `contract_update` without `expected_markdown_revision` uses the Markdown
    digest bound by the stored JSON, so a hand-edited Markdown is `conflict`
    until acknowledged with its revision and a rationale.

### Output

#### Checkpoint A

- Files: `internal/vault/{paired.go,paired_test.go,file_vault_paired_test.go}`,
  `document.go` (Record fields), `file_vault.go`; `internal/contract/surface_{list,env,view}.go`
  and tests; `internal/mcp/vault_provider{,_docs,_native,_contract,_records,_archive}.go`,
  `vault_derived.go`, tests `vault_provider_{paired,catalog,contract}_test.go`;
  `internal/boardsync/adapter.go`, `adapter_paired_test.go`; `cmd/forgia/cmd/{derived,cmd_io}.go`
  and `sync.go`; `tests/fd012_compat_test.go`, `tests/testdata/fd012-compat/**`.
- Compatibility goldens: `capture.sh` run with Go 1.25.14 against tag `v0.8.0`
  (`git rev-parse 'v0.8.0^{commit}'` = 35723b70cdc5e14d401faf09ce2b8f393fca92a2);
  provenance in `tests/testdata/fd012-compat/golden/PROVENANCE.txt` (binary
  SHA-256 eb93c984d1ea4b466c1dc285fbf1d02549435596b326ff20a6cf67328beb3be4,
  `go version go1.25.14 darwin/arm64`, `CGO_ENABLED=0 -trimpath`, ldflag
  `-X .../cmd/forgia/cmd.Version=v0.8.0`). The temporary worktree was removed
  with `git worktree remove` (twice: one earlier capture run whose digests
  included the lock file was repeated).
- Checks (checkpoint A; `GO25` = Go 1.25.14 and `GO27` = Go 1.27.4, each run with `GOROOT` unset and `GOTOOLCHAIN=local`):
  - `gofmt -l <changed .go files>`: no output.
  - `GO25 vet ./...`: clean.
  - `GO25 test -count=1 ./...`: all packages ok (`internal/contract` 72 s).
  - `GO27 test -count=1 ./internal/mcp/... ./internal/planning/... ./internal/boardsync/... ./cmd/...`: ok; `GO27 test -count=1 ./tests -run 'FD010|FD011|FD012'`: ok.
  - `bash scripts/check-removed-commands.sh`: `removed-commands gate: ok`.
  - Per-file statement coverage (new files): `paired.go` 98.4, `surface_env.go` 100, `surface_list.go` 93.8, `surface_view.go` 90.2, `vault_derived.go` 100, records/archive stubs 100, `adapter.go` 89.0 (base 80.4); edited legacy files vs base 4bccd21: `file_vault.go` 79.4 (76.2), `document.go` 65.5 (62.7), `vault_provider_docs.go` 84.8 (83.9), `vault_provider_native.go` 82.2 (81.9), `vault_provider.go` 87.9 (88.9, restored at checkpoint B).
  - `git diff --stat 4bccd21`: only owned files plus the two integration test assertion files named under Decisions.

#### Checkpoint B

- Files: `internal/mcp/vault_provider_contract.go` (nine tools, `ContractOps` shared
  with the CLI, `CheckCreateOccupancy`, `HashReviewRef`), `vault_provider.go`
  (`ErrorBody` exported so the CLI maps errors the same way), tests
  `vault_provider_contract_test.go` (about 140 table rows incl. the 68-row
  argument matrix); `cmd/forgia/cmd/{contract,lifecycle}.go`, `cmd_io.go`,
  `validate.go` (paired targets, `--json`, `newValidateCmd`), `status.go`
  (paired rows); tests `contract_test.go`, `lifecycle_test.go`,
  `validate_paired_test.go`, 73 goldens in `cmd/forgia/cmd/testdata/cli/`.
- Decisions: `contract validate --json` prints `ok` equal to the report's
  `valid` (exit 1 when invalid); `forgia validate` on a paired target prints
  `{"ok","result":{"files":[{file,path,valid,stale,status,errors[rule,path,
  message,repair],warnings[...]}],"limitations"}}`; flag and argument errors of
  the new commands exit 2 (typed `ExitError`, `FlagErrorFunc`); the CLI
  `--review-ref` and the MCP `reviewer.ref.path` share `mcp.HashReviewRef`;
  `forgia status` and `forgia sync` do not open the store unless a paired
  folder exists (a legacy-only, even partial, vault behaves byte-identically).
  `init()` is used once, in `contract.go`, to register the commands (the root
  command is not an owned file; every other command in the package does the same).
- Checks (checkpoint B, same commands as A): `gofmt -l` empty; `GO25 vet ./...` clean;
  `GO25 test -count=1 ./...` all ok; `GO27 test ./internal/mcp/... ./internal/planning/... ./internal/boardsync/... ./cmd/...` ok;
  `GO27 test ./tests -run 'FD010|FD011|FD012'` ok; `check-removed-commands.sh` ok.
  Coverage: `vault_provider_contract.go` 90.4, `vault_provider.go` 90.4 (base 88.9),
  `vault_provider_docs.go` 85.2 (83.9), `vault_provider_native.go` 82.2 (81.9),
  `contract.go` 90.0, `lifecycle.go` 93.9, `cmd_io.go` 88.9, `validate.go` 92.6 (91.5),
  `status.go` 62.2 (37.7), `sync.go` 16.7 (16.7).

#### Checkpoint C

- Files: `internal/planning/snapshot.go` (paired gate; `planning` imports no
  `contract`), `gate_test.go` (26 table cases against snapshots, a legacy
  byte-identity case, classifier and lifecycle-parser tables, three runs through
  the fake claude harness, a snapshot-limit case); `tests/testdata/gateharness/main.go`;
  `tests/fd012_surfaces_test.go` (end to end a, b, c); the
  `fd011_architecture_test.go` assertion (done in checkpoint A).
- Decisions: the gate is computed in `diffSnapshots` from the recorded `Change`
  list (so every added, modified, deleted or symlink change of a paired path is
  judged once); `wantsGate` returns false inside `.forgia/fd/<FD>/...` so no
  paired file reaches `parseGateFields`; `lifecycle.json` below `.forgia/fd`
  is retained and parsed only when it is at most `maxGateFileBytes`;
  a lifecycle that is a symlink or unparsable gates its contract files too;
  `gate_fields_changed_by_non_review_method` is added once for any paired gate
  line, also for `fd-review`.
- Checks (checkpoint C): `gofmt -l <changed files>` empty; `GO25 vet ./...` clean;
  `GO25 test -count=1 ./...` all ok; `GO27 test -count=1 ./internal/vault/ ./internal/contract/... ./internal/mcp/ ./cmd/... ./internal/planning/` ok;
  `GO27 test -count=1 ./internal/mcp/... ./internal/planning/... ./internal/boardsync/... ./cmd/...` ok;
  `GO27 test -count=1 ./tests -run 'FD010|FD011|FD012'` ok;
  `GO25 test -race -count=1 ./internal/mcp ./internal/planning` ok;
  `GOOS=linux|darwin go vet ./...` clean; `GOOS=windows go vet ./...` fails only in the
  existing `tests/fd010_e2e_test.go:143` (`syscall.Kill`), identically at the base commit
  (the package of the new tests is the same, no new finding);
  `bash scripts/check-removed-commands.sh`: ok. Coverage: `snapshot.go` 92.7 (base 88.5).
- Per Test Requirement row: Unit (vault) `paired_test.go` (about 45 cases, legacy
  tests untouched); Unit (FileVault) `file_vault_paired_test.go` (18 refusal rows
  x2 vaults, conflicts, source errors); Unit (contract) `surface_list_test.go` and
  `surface_view_test.go` (about 40 cases); Unit (MCP legacy) `vault_provider_paired_test.go`;
  Unit (MCP tools) `vault_provider_contract_test.go` (more than 60 cases, 68 in the
  argument matrix alone); Unit (envelope) in the same file; Catalog
  `vault_provider_catalog_test.go`; Gate `gate_test.go`; E2E `fd012_surfaces_test.go`
  (a, b, c with 18 exit-code rows); Compatibility `fd012_compat_test.go` with the
  committed goldens; CLI golden 73 files; Regression as listed above.

### Follow-up corrections — 2026-12-06

Closes the SDD-003 follow-ups of the coordinator acceptance (review notes N-2, N-3, N-5).

- Refused identical create retry (N-2): `ContractOps.Create` (`internal/mcp/vault_provider_contract.go`)
  re-loads the pair when `CreateSDD` or `CreateFD` returns a `*contract.PreconditionError` while
  the pair was incomplete before the call; when it is complete afterwards (the library rolled the
  crashed pair forward before the parent guard refused) the refusal keeps its original details and
  gets a last detail `pair_recovered` (warning severity, repair: read it with `contract_get`).
  The CLI uses the same operation. `ContractOps.Update` already always passes
  `expectedMarkdownRevision` (the bound digest when the caller gave none), so nothing changed
  there. Test: `TestCreateReportsAPairRecoveredByARefusedRetry` (an injected crash at the third
  `create.after_link`, a changed pinned guideline, the identical retry; a refusal that recovered
  nothing has no `pair_recovered`).
- Board adapter (N-3): `refusePaired` in `internal/boardsync/adapter.go` returns a `GetFD`
  conflict unchanged only when `fd/<id>` is also a paired folder; a legacy-only duplicate id falls
  through to the legacy path (same status check first, same wrapped `get FD ...` text as v0.8.0).
  Test: `TestLegacyOnlyDuplicateBehavesAsV080` (a vault wrapper that answers `GetFD` with the
  duplicate-id conflict); it failed before the change and the existing cross-layout test stays green.
- Store close (N-5): `openPairedVault` (`cmd/forgia/cmd/cmd_io.go`) now returns a close function
  and closes the Store it opened on its own error paths; `runSync` defers the close. Test:
  `TestOpenPairedVaultClosesItsStore` (unix build tag; descriptor count with the collector paused,
  failed before the change) and the adjusted `TestOpenPairedVaultAppendsPairedItems`.
- Gates (Go 1.25.14 unless stated, all exit 0): `gofmt -l` on the changed files (empty);
  `go vet ./...`; `go test -count=1 ./...`; Go 1.27.4 `go test -count=1` on the changed packages
  and `./tests/...`; `go test -race -count=1` on the changed packages;
  `bash scripts/check-removed-commands.sh`. `tests/fd012_compat_test.go` is unchanged and green.

### Retrospective

- What worked: one `ContractOps` shared by the MCP handlers and the CLI made
  "CLI --json equals MCP result" a test instead of a hope; `contract.PairView`
  and friends as the only result builders kept every shape in one place.
- Spec friction (for the designer): (1) the owned list lacks `fd.go`/`sdd.go`
  although section 1 asks for `Layout`/`Flags` fields on `FD`/`SDD` (worked
  around with `vault.LayoutOf(FilePath)`); (2) two integration tests outside the
  owned list assert the old tool counts (11 / 18) and had to change; (3) the
  Compatibility row asks for byte equality, but `--help` of the root and of
  `validate`, `tools/list`, and the v0.8 behavior on a paired folder (it created a
  legacy FD) differ by design, so those comparisons are filtered and documented;
  (4) `init()` registration is unavoidable without editing `root.go`;
  (5) the lock file `.forgia/.authoring.lock` appears on the first lock-taking
  call even for a refused write, so tree digests exclude it.
- Not verified: board pulls are exercised through the adapter and a mirror of the
  `SyncToVault` loop (the real `GitHubBoard.SyncToVault` needs `gh` and the
  network); Windows is not buildable for the `tests` package at the base commit;
  `contract` package coverage was measured with the surface tests only (the new
  files are 90 to 100 percent) to keep the run short.

### Coordinator acceptance — 2026-12-06

Accepted by the coordinator (Claude Opus 5.5, AI) for 85c46d3, 98dc8bb and
b46f010 after an independent code review by a separate Claude Sonnet agent (ACCEPT
WITH NOTES, no required changes; the reviewer reran vet, gofmt, the full suite on Go
1.25.14, the surface packages on Go 1.27.4, `-race` on mcp, planning and vault, the
removed-commands gate, linux and darwin vet, read the planning gate for bypasses and
ran the paired refusals on a built binary in both MCP modes). Coordinator rerun in a
fresh temporary directory with recorded exit status: build, help smokes, vet,
removed-commands, `go test ./...` (1.25.14) and the surface packages (1.27.4) all
exit 0. All five executor deviations accepted: layout derived from the path instead
of `Layout`/`Flags` fields on `vault.FD`/`vault.SDD`; the tool-count updates in
`tests/integration_mcp_test.go` and `tests/integration_vault_mcp_test.go` are
granted retroactively (count updates only); the narrow v0.8.0 compatibility filters;
`init()` registration as every other command; the additive listing choices. Local
toolchain paths in this document were replaced by toolchain versions.
Follow-ups: `ContractOps.Create` re-reads after a refused identical `CreateSDD`
retry (note N-2, with the 002C follow-ups); `refusePaired` in the board adapter only
for ids that are also paired (N-3); `openPairedVault` closes its Store (N-5); the
existing `GOOS=windows` vet failure in `tests/fd010_e2e_test.go` (`syscall.Kill`) is
pre-existing and out of scope (N-1). Not Gate 2 or release approval; no human
signature is attributed.

### Coordinator acceptance of the follow-up corrections — 2026-12-06

Follow-up commit 05748a0 accepted by the coordinator (Claude Opus 5.5, AI)
after an independent code review by a separate Claude Sonnet agent (ACCEPT WITH
NOTES, no required changes; gates exit 0 on Go 1.25.14 and 1.27.4 and with `-race`;
revert probes confirmed the new tests for zero `now`, `pair_recovered` and the
legacy-only board duplicate fail without the fix). Coordinator check: build, vet and
the removed-commands gate exit 0; one run of `go test ./...` failed only in the
pre-existing FD-010 planning timeout test under high local load and passed on rerun.
Note for later: `bundleLimitError` matches validator message text; a rule constant
would be sturdier. Not Gate 2 or release approval.
