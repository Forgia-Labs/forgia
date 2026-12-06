---
id: "SDD-002A"
fd: "FD-012"
title: "Contract foundation: schemas, canonical JSON, pairs and write protocol"
status: done
revision: 2
fd_revision: 4
agent: ""
assigned_to: ""
created: "2026-12-05"
started: ""
completed: "2026-12-05"
tags: [go, contracts, json-schema, jcs, pairs, crash-recovery]
---

# SDD-002A: Contract foundation

> Parent FD: [[FD-012]], revision 4, Gate 1 PASS WITH NOTES by an independent
> Claude Sonnet reviewer (AI). Reviewed FD content SHA-256:
> `037a804644127cb23c0e5cc78431dd9de42b6b6b3f3c21a56e6a5906dc64779d`.
> Replaces the first half of the rejected SDD-002 draft (review
> `sdd002-r1-review.md`). Depends on SDD-001 (store primitives, revision 2)
> being accepted and integrated. Followed by SDD-002B and SDD-002C.

## Scope

Foundation of `internal/contract`: the v1 schemas, the offline schema validator,
canonical JSON, Go types, the pair loader, Markdown rendering and extraction,
pair checks, the write protocol (`Commit`) and `Repair`, the precondition error
type and the vault error code. No permissions, pins, lifecycle rules, bundle,
MCP, CLI, listing, record or archive code.

Owned files (disjoint from SDD-001, 002B, 002C and SDD-003):

- `schemas/v1/{common,fd,sdd,lifecycle,bundle}.schema.json` (new).
- `embedded.go`, `embedded_test.go` (root package `forgia`).
- `go.mod`, `go.sum`.
- `internal/vault/store_errors.go`: add only `CodePreconditionFailed`.
- `internal/contract/{doc,errors,paths,jcs,schema,types,semantic,load,render,pair,write,repair}.go`,
  their `_test.go` files, `internal/contract/fixtures_test.go` (shared test
  helpers; 002B and 002C read it and add their own helper files) and
  `internal/contract/testdata/{schema,jcs,render,pair,write}/**`.
- This SDD's Work Log only.

**Internal checkpoints** (file ownership is unchanged; the split is only the
order of work and review):

- **A1 (foundation):** `schemas/v1/*`, `embedded.go`/`embedded_test.go`,
  `go.mod`/`go.sum`, `store_errors.go` code, `doc.go`, `errors.go`, `paths.go`,
  `jcs.go`, `schema.go`, `types.go`, and the start of `fixtures_test.go`.
  Acceptance A1: Test Requirements rows tagged A1 pass; statement coverage of
  the A1 files >= 85%; `go mod tidy`/`verify` clean; the library check of the
  Dependency section is recorded in the Work Log; the Work Log has a line
  "A1 green" with the commit-independent file digests of the A1 files.
- **A2 (pairs and writes):** `semantic.go`, `load.go`, `render.go`, `pair.go`,
  `write.go`, `repair.go` and their tests/testdata. A2 starts only after A1 is
  green and recorded. Acceptance A2: rows tagged A2 pass; coverage of the A2
  files >= 85%; the crash matrix covers every reported fault hit.

The independent review may be requested once for A1 and once for A2 or once for
both; escalation counts are per checkpoint.

Ownership of related rules (for the other SDDs): permission grammar, coverage,
pins, staleness, dependency cycles and `Revalidate` are SDD-002B; lifecycle
rules, `Derived`, bundle bytes, `CreateFD/CreateSDD/Update` and
`ValidateFD/SDD` are SDD-002C; global ID uniqueness (allocator, legacy
duplicates, catalog) is SDD-003 and SDD-005. This SDD only refuses a folder or a
legacy `fd/<ID>*.md` file that already exists.

### Decisions for review (FD ambiguous or silent; fail-closed choice)

1. Guideline and pin file paths must be under `.forgia/` (the FD says "any vault
   file"); anything else is `guideline_path`.
2. The constitution pin lives in `inputs` of FD and SDD. Guideline digests live
   only in `guidelines[].sha256` (no duplicate pin). `inputs` has a fixed shape
   (FD: 1 entry; SDD: 3 entries, fixed order).
3. Strings are limited to 8192 **bytes** (the FD wording); the schema's
   `maxLength: 8192` counts code points and is therefore the weaker bound, the
   byte limit is a Go rule (`string_too_long`).
4. `extensions` is allowed at the top level of a document only.
5. A hand-edited Markdown makes `rationale` mandatory on update (the caller must
   decide what replaces the edit).
6. **Lifecycle-first create** (coordinator decision): pair creation writes
   `lifecycle.json` itself, first, with the creating actor as recorded author;
   the JSON is the commit marker of the pair. `Repair` never creates
   `lifecycle.json` and never invents an author; a committed pair without it is
   `lifecycle_missing` (blocked; repair text: restore the file from version
   control). This is a stricter, fail-closed refinement of the FD text "created
   by the next lifecycle write" (recorded in 002C Decisions).
7. Non-canonical but valid JSON on disk is a warning (`json_not_canonical`).
8. Frontmatter of a paired Markdown contains exactly the identity keys; extra
   keys are `pair_identity`.
9. `ParseStrict` applies everywhere, including `extensions`: NUL, lone
   surrogates and every non-integer number there are rejected (extension
   authors, see SDD-007 docs; FD: integers only).
10. A create whose pair is already committed with an identical canonical input
   (same document and same rationale, so same bytes) is idempotent and returns
   the existing pair; any other input is `conflict`.

## Interfaces

### Paths and identifiers (`paths.go`)

```go
const (SchemaFD = "forgia.fd/v1"; SchemaSDD = "forgia.sdd/v1"
	SchemaLifecycle = "forgia.lifecycle/v1"; SchemaBundle = "forgia.bundle/v1")
const (MaxContractBytes = 256 << 10; MaxMarkdownBytes = 1 << 20; MaxStringBytes = 8192
	MaxItems = 500; MaxIssues = 50; MaxDepth = 32)
type PairPaths struct{ Dir, Markdown, JSON, Lifecycle, Pending string }
func FDFiles(fd string) PairPaths          // .forgia/fd/<FD>/{<FD>.md,<FD>.json,lifecycle.json,.<FD>.md.pending}
func SDDFiles(fd, sdd string) PairPaths    // .forgia/fd/<FD>/sdd/<SDD>/...
```

IDs are checked with `vault.ValidateID` (`FD-` or `SDD-` plus 1-10 alphanumerics).

### Schemas (normative shapes; `schemas/v1/`)

Draft 2020-12, `$id` `https://forgia-labs.github.io/forgia/schemas/v1/<name>.schema.json`,
`additionalProperties: false` on every object except `extensions` (top level
only; keys `^[a-z0-9-]+\.[a-z0-9.-]+$`, any JSON value), `schema` is a `const`.
`common.schema.json` holds `$defs` (sha256 `^[0-9a-f]{64}$`, ids, Actor, pin,
scope, permissions, guideline, interface, acceptance) referenced from the other
four by `$ref`. No `format` keyword is used (format assertion stays off).
Every `type: integer` has `minimum`/`maximum` inside +-(2^53-1); `type: number`
is forbidden (meta-test). Arrays: `maxItems: 500`. Strings: `maxLength: 8192`
unless narrower (title 200, name/id fields per the patterns below).

Stored FD (`forgia.fd/v1`), the only form the schema validates:

```json
{"schema":"forgia.fd/v1","id":"FD-3fa2","title":"Task list",
 "markdown":{"path":"FD-3fa2.md","sha256":"<64 hex>"},
 "goal":"One sentence outcome.",
 "scope":{"includes":["..."],"excludes":["..."]},
 "permissions":{"write":["internal/tasks/**"],"forbidden":["internal/tasks/testdata/golden/**"]},
 "guidelines":[{"path":".forgia/architecture/constraints.yaml","sha256":"<64 hex>","applies":"all"}],
 "interfaces":[{"name":"tasks.Store","kind":"provides","description":"..."}],
 "planned_sdds":[{"id":"SDD-001","title":"Storage"}],
 "acceptance":[{"id":"AC-1","text":"...","verification":"test"}],
 "inputs":[{"ref":"file:.forgia/constitution.md","sha256":"<64 hex>"}],
 "extensions":{}}
```

Stored SDD (`forgia.sdd/v1`): the FD fields `id`, `title`, `markdown`, `goal`,
`scope`, `permissions`, `guidelines`, `interfaces` (plus optional `ref`
`SDD-xxx`), `acceptance`, and `fd` (`FD-xxx`), `dependencies`, `inputs`,
`verification`, `escalation`, `limits`, with `planned_sdds` absent:

```json
{"fd":"FD-3fa2","dependencies":[{"sdd":"SDD-000","requires":"finalized"}],
 "inputs":[{"ref":"fd:/permissions/forbidden","sha256":"<64 hex>"},
           {"ref":"fd:/permissions/write#covering","sha256":"<64 hex>"},
           {"ref":"file:.forgia/constitution.md","sha256":"<64 hex>"}],
 "verification":{"environment":{"os":["linux","darwin"],"toolchains":[{"name":"go","version":"1.25.14"}],"notes":""},
   "commands":[{"id":"unit","run":"go test ./internal/tasks/...","expect":"exit 0"}],
   "required_tests":[{"id":"T-1","level":"unit","what":"..."}]},
 "escalation":[{"when":"a file outside permissions.write must change","route":"designer","action":"stop and report"}],
 "limits":{"max_attempts":3}}
```

Field limits: ids `^FD-[A-Za-z0-9]{1,10}$` / `^SDD-[A-Za-z0-9]{1,10}$`; AC, command and
test ids `^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`; `title` 1-200 code points, single
line, no control characters; `markdown.path` is exactly `<ID>.md`; paths <= 512
bytes; permission patterns <= 256 bytes (grammar in 002B); `verification` enum
`test|review|inspection|demo`; `kind` `provides|consumes`; `route`
`executor|designer|human`; `requires` `finalized`; `max_attempts` 1-20;
`os` items `^[a-z0-9_.-]{1,32}$`; `inputs` is a `prefixItems` tuple with `const`
refs, FD: [constitution]; SDD: [forbidden, covering, constitution] (this is the
sorted order), `items: false`.

Stored lifecycle (`forgia.lifecycle/v1`; semantics in 002C): `kind` `fd|sdd`,
`fd`, `sdd` (required iff `kind` is `sdd`), `status` (FD: `planned|approved|rejected|abandoned|closed`;
SDD: `planned|ready|cancelled`), `contract_revision` (required iff status is
`approved` or `ready`, forbidden otherwise), `history` (1-500 entries). An entry:
`at` (UTC `YYYY-MM-DDTHH:MM:SSZ`), `from` (null or a status), `to`, `actor`,
`contract_revision` (revision current at the entry), `reason` (<= 2048; required
when `to` is `rejected|abandoned|cancelled`), `reviewer` (`{actor, ref?:{path,sha256}}`).

```json
{"schema":"forgia.lifecycle/v1","kind":"fd","fd":"FD-3fa2","status":"planned",
 "history":[{"at":"2026-12-05T10:00:00Z","from":null,"to":"planned","actor":{"kind":"agent","name":"planner"},"contract_revision":"<64 hex>"}]}
{"...":"approved, bound","status":"approved","contract_revision":"<64 hex>","history":[ "<entry above>",
 {"at":"2026-12-05T11:00:00Z","from":"planned","to":"approved","actor":{"kind":"human","name":"coordinator"},
  "contract_revision":"<64 hex>","reviewer":{"actor":{"kind":"agent","name":"gate1"},"ref":{"path":".forgia/reviews/r1.md","sha256":"<64 hex>"}}}]}
{"...":"rejected","status":"rejected","history":[ "<entries>",
 {"at":"2026-12-05T12:00:00Z","from":"planned","to":"rejected","actor":{"kind":"human","name":"coordinator"},"contract_revision":"<64 hex>","reason":"superseded"}]}
```

Bundle (`forgia.bundle/v1`, computed by 002C): `schema`, `fd`, `sdd`,
`contract_revision`, `markdown_sha256`, `fd_contract_revision`, `contract` (the
stored SDD, validated through `$ref` to `sdd.schema.json`),
`effective_permissions` `{write[], forbidden[], deny_write[]}` (string arrays;
`deny_write` keeps the policy's `!` exceptions), `guidelines[]` (as stored),
`pins[]` (as stored `inputs`), `dependencies[]` `{sdd, requires, state, source,
item_revision?}` with `state` `finalized|cancelled|not-finalized|missing` and
`source` `active|archive|none`.

Bundle limits (review NB1): the bundle schema allows the embedded `contract` at
its own limits (256 KiB serialized, depth 32) and the bundle as a whole up to
512 KiB serialized and depth 40; `effective_permissions` arrays at most 1,000
items each (SDD write/forbidden plus inherited FD forbidden plus deny patterns).
Validation and canonicalization of bundles use these limits, not the generic
contract caps. A test builds a maximal valid SDD (every array and string at its
limit) with a maximal FD and policy and asserts that `Bundle` succeeds and the
result validates.

Bundle example (normative shape; `contract` is the complete stored SDD document,
elided here as `{...}`; digests shortened to `<64 hex>`):

```json
{"schema":"forgia.bundle/v1","fd":"FD-3fa2","sdd":"SDD-001",
 "contract_revision":"<64 hex>","markdown_sha256":"<64 hex>","fd_contract_revision":"<64 hex>",
 "contract":{...},
 "effective_permissions":{"write":["internal/tasks/**"],"forbidden":["internal/tasks/testdata/golden/**"],"deny_write":["!docs/*.md","*.pem"]},
 "guidelines":[{"path":".forgia/architecture/constraints.yaml","sha256":"<64 hex>","applies":"all"}],
 "pins":[{"ref":"fd:/permissions/forbidden","sha256":"<64 hex>"},
         {"ref":"fd:/permissions/write#covering","sha256":"<64 hex>"},
         {"ref":"file:.forgia/constitution.md","sha256":"<64 hex>"}],
 "dependencies":[{"sdd":"SDD-000","requires":"finalized","state":"finalized","source":"archive","item_revision":"<64 hex>"},
                 {"sdd":"SDD-002","requires":"finalized","state":"not-finalized","source":"active"}]}
```

`dependencies[]` items have exactly `sdd`, `requires`, `state`, `source`, and
`item_revision` (64 hex) which is present if and only if `source` is `archive`;
`state` `missing` requires `source` `none`; all other states require `active` or
`archive`.

Actor (common): `{kind: human|agent|service, name (1-128 code points, no control
characters, no leading or trailing whitespace),
model?, harness?, session?}`.

### Input forms and the write pipeline (`semantic.go`, `write.go`)

The client supplies a JSON object in **input form** and, separately, a
`rationale` string. The input form is the stored form without the computed
fields: `markdown`, `inputs` and `guidelines[].sha256` may be omitted; when
supplied they are compared with the computed value and never silently
overwritten.

`Prepare` runs exactly these stages, in order. A stage that produces an issue
of severity `error` ends the run after reporting **all** issues of that stage
(warnings never stop it). The stage owns the listed rule IDs.

| # | Stage | Rule IDs |
|---|---|---|
| 1 | Size (<= `MaxContractBytes`), then `ParseStrict` | `document_too_large`, `json_invalid` |
| 2 | Shape-tolerant extraction: remove the supplied `markdown`, `inputs` and `guidelines[].sha256` into a side record (kept only if they have the exact stored shape: `markdown` `{path,sha256}`, `inputs` array of `{ref,sha256}`, digests 64 hex); then insert well-formed **placeholders** (`markdown` = `{path: "<ID>.md", sha256: 64 x "0"}`, `inputs` = the fixed tuple of refs with zero digests, missing guideline digests = 64 x "0"). A supplied value of the wrong shape is a `schema` issue at its pointer | `schema` |
| 3 | Validate the placeholder-filled document against the single stored-form schema; `string_too_long`, `marker_injection` and the `schema` value check run here | `schema`, `unsupported_format`, `string_too_long`, `marker_injection` |
| 4 | Go semantic rules needing only the document (table below) | `pair_identity`, `duplicate_id`, `dependency_invalid`, `guideline_path` |
| 5 | `Checks.Check` on the Candidate built from the placeholder document (it must not read pins): pattern syntax, narrowing, deny warnings, cycles (002B rule IDs) | 002B IDs |
| 6 | Computed inputs: `Checks.Inputs` (constitution, forbidden, covering pins) and `HashFile` of every guideline; patterns are already valid (stage 5) | `input_unreadable` (constitution missing, denied or too large), `guideline_unreadable` |
| 7 | Fill the computed `inputs` and `guidelines[].sha256`, render the Markdown (needs a valid document), self-check it parses back with the expected blocks and is <= 1 MiB, compute `markdown.sha256`, set `markdown` | `marker_injection`, `document_too_large` |
| 8 | Compare the side record of stage 2 with the computed values: a supplied value that differs is `input_mismatch` naming the field and the computed value | `input_mismatch` |
| 9 | Final validation of the finished document against the stored-form schema (no placeholders remain), then `Canonical(doc) + "\n"` | `schema` |

Stages 1-9 produce the `Plan` bytes. Any error issue yields `*PreconditionError`;
warnings are returned. Invalid arguments (bad ID or revision form, `ValidateBody`
failure of the rationale) are `vault` `invalid_input` and are checked before
stage 1.

**Recovery order.** Every mutating operation (create, update, revalidate,
transition) first calls `LoadForWrite(ctx, tx, v, ref) (*Pair, RepairReport, error)`
under the vault lock: it runs `recoverPending` and then `Load`. `cur`, the
expected revisions and every pin comparison are computed from that post-recovery
pair. `Commit` calls `recoverPending` once more as a defensive check and, if it
had to act (roll forward or back), returns `conflict` instead of writing, so a
plan computed before recovery can never be applied.

`rationale`: required and `vault.ValidateBody`-valid on create. On update a
nil pointer keeps the current rationale (extracted from the current Markdown)
and is refused (`rationale_required`) when the pair is `pair_unbound`; a
non-nil value is validated and replaces it.

**Create when the pair exists.** After `LoadForWrite`, a committed pair whose
bytes (JSON and Markdown) equal the plan bytes yields `Plan.Noop = true`
(`Commit` returns the existing pair, writes nothing, leaves `lifecycle.json`
untouched, including its author and `at`); a committed pair with different
bytes is `conflict` (repair: `contract_update`); an incomplete folder that
`recoverPending` could not resolve is `conflict` (repair: `forgia contract
repair`).

Semantic rules (rule ID; phase: W = every write, V = also on validate):

| Rule | Check | Phase |
|---|---|---|
| `pair_identity` | JSON `id` equals folder and file base names; `markdown.path == <ID>.md`; SDD `fd` equals the parent folder; Markdown frontmatter has exactly `id`, `title`, `schema` (and `fd` for SDD), equal to the JSON | W, V |
| `duplicate_id` | unique AC ids, command ids, required-test ids, `planned_sdds` ids, guideline paths, dependency targets; folder or legacy `fd/<ID>.md` / `fd/<ID>-*.md` already exists on create (conflict) | W (V for lists) |
| `dependency_invalid` | target not an SDD id, or equals the SDD itself (`dependency_self`) | W, V |
| `guideline_path` | path under `.forgia/`, `path.Clean` equal, no `..`, `\`, NUL; `Store.CheckRead` passes | W, V |
| `guideline_unreadable` | `HashFile` fails (missing, denied, too large): precise message, no content | W |
| `string_too_long` | any string > 8192 bytes (document-wide walk) | W, V |
| `marker_injection` | any string value or the rationale has a line (after left-trim) starting `<!-- forgia:` | W, V |
| `input_mismatch` | see pipeline stage 8 | W |
| `input_unreadable` | the constitution file is missing, read-denied or too large at write time (precise message, no content) | W |
| `lifecycle_missing` | committed pair without `lifecycle.json` (external deletion) | V |
| `json_not_canonical` (warning) | bytes differ from `Canonical + "\n"` | V |
| `pair_*`, `schema`, `unsupported_format`, `json_invalid` | below | V (and W for the pending state) |

### Canonical JSON (`jcs.go`)

```go
func ParseStrict(doc []byte) (*Value, error)   // ordered tree; error is a *ParseError{Code, Offset}
func Canonical(doc []byte) ([]byte, error)     // RFC 8785 restricted to integers
func CanonicalOf(v any) ([]byte, error)        // json.Marshal then Canonical
func Digest(doc []byte) (string, error)        // hex SHA-256 of Canonical (no newline)
```

`ParseStrict` is Forgia's own recursive-descent parser (no reliance on
`encoding/json` token behaviour): top level must be an object; reject BOM (`bom`),
invalid UTF-8, NUL (`\u0000` or raw), unpaired surrogate escapes (`\ud800`-`\udfff`
without a valid pair), depth > 32, trailing data, duplicate member names (after
unescaping, token level), and every number that is not `-?(0|[1-9][0-9]*)` with
`-0` excluded and |n| <= 2^53-1 (`1.0`, `1e2`, `1E2`, `01` and 2^53 are
`number_not_integer` / `number_out_of_range`) **everywhere**, including
`extensions` and the bundle `contract`. Validation and canonicalization share this
single parser, so they cannot disagree. Output: keys sorted by UTF-16 code units
(not code points), JCS string escaping (`\b\t\n\f\r\"\\`, other < 0x20 as
lowercase `\u00xx`, nothing else escaped), no whitespace. Forgia writes
`Canonical(doc) + "\n"`.

### Validator (`schema.go`)

```go
type Issue struct{ Rule, Severity, Path, Pointer, Message, Repair string }
type Validator struct{ /* compiled */ }
func NewValidator(schemas fs.FS) (*Validator, error)
func (v *Validator) Validate(schema string, doc []byte) []Issue
```

Library: `github.com/santhosh-tekuri/jsonschema/v6` v6.0.3. **First action of
the executor, before any other work:** confirm that the tag exists
(`go list -m -versions github.com/santhosh-tekuri/jsonschema/v6`; the proxy lists
v6.0.3) and read the module source to confirm the API this SDD names
(`Compiler.UseLoader`, `AddResource`, `ValidationError{InstanceLocation,
ErrorKind, Causes}`, `ErrorKind.LocalizedString`; `maxLength` counts runes;
default draft 2020-12; format assertion off unless `AssertFormat` is called,
which we never do). If a name or behavior differs, the executor records the
difference in the Work Log, uses the real API and keeps every requirement of
this section (offline loader, leaf mapping, determinism, no format assertion);
a requirement that the real API cannot meet is an escalation, never a weakened
requirement.

`NewValidator` reads every `*.schema.json` in the FS (each parsed with
`ParseStrict`, `$id` required, under the prefix above, last segment equal to the
file name), registers each with `AddResource(id, doc)`, installs a loader whose
`Load` always returns an error (so any reference not in the FS fails at compile
time and no network or disk access is possible), sets
`DefaultDraft(Draft2020)`, compiles the four schemas, and builds one
`message.NewPrinter(language.English)`. `golang.org/x/text` becomes a direct
requirement.

`Validate`: size cap, `ParseStrict` (failures -> `json_invalid` issue with the
code), check `schema` equals the requested value else a single
`unsupported_format` issue, validate the decoded tree (numbers as `json.Number`
produced from the validated tokens), then map: walk `Causes` depth-first, take
every **leaf**, `Pointer` = RFC 6901 encoding of `InstanceLocation` (`~` ->
`~0`, `/` -> `~1`; empty location is `""`), `Message` =
`ErrorKind.LocalizedString(printer)`, `Rule` = `schema`; drop duplicates on
(Pointer, Message); sort by Pointer then Message (byte order); keep the first
`MaxIssues - 1` and append `{Rule: "schema_truncated", Message: "N further issues omitted"}`
when more exist. The byte-length rule (`string_too_long`) runs after. Message
text depends on v6.0.3; the goldens in `testdata/schema/` pin it and are
regenerated only with `-update` when the library version changes.

### Embedded schemas (`embedded.go`)

`//go:embed schemas/v1` and `func SchemasFS() fs.FS` (rooted at `schemas/v1`,
panic on error like the existing accessors). Tests: `internal/contract` tests use
`os.DirFS("../../schemas/v1")`. `embedded_test.go` is `package forgia_test`: it
asserts that the embedded file list and bytes equal the disk files and that
`contract.NewValidator(forgia.SchemasFS())` compiles; `contract` never imports
the root package.

### Types and loader (`types.go`, `load.go`)

```go
type Ref struct{ Kind vault.DocKind; FD, SDD string }       // SDD empty for an FD
type Actor struct{ Kind, Name, Model, Harness, Session string }
type Status struct{ Value string; Flags []string }          // Value constants; Flags e.g. "approval_stale"
type Pin struct{ Ref, SHA256 string }
type Permissions struct{ Write, Forbidden []string }       // stored shape of `permissions`
type Input []byte                                           // client JSON object, input form
type FD struct{ /* mirrors forgia.fd/v1 */ }; type SDD struct{ /* forgia.sdd/v1 */ }
type Lifecycle struct{ /* forgia.lifecycle/v1 */ }; type HistoryEntry struct{ /* ... */ }
type Pair struct {
	Ref Ref; Paths PairPaths; JSON, Markdown []byte        // exact bytes read
	ContractRevision, MarkdownRevision string                // vault.Revision of each file
	FD *FD; SDD *SDD                                          // set when JSON parsed and schema-valid
	Pending bool; Issues []Issue                              // every finding of this SDD's rules
}
func Load(ctx context.Context, s *vault.Store, v *Validator, ref Ref) (*Pair, error)
func LoadLifecycle(ctx context.Context, s *vault.Store, v *Validator, ref Ref) (lc *Lifecycle, rev string, issues []Issue, err error) // lc nil, rev "" when absent
type SDDSlot struct{ ID string; Planned, OnDisk bool }
func EnumerateSDDs(ctx context.Context, s *vault.Store, fd *Pair) ([]SDDSlot, []Issue, error)
```

`Load` is read-only. It returns an error only for policy, I/O or platform
failures; content findings are `Pair.Issues`: `pair_missing` (JSON or Markdown
absent), `pair_pending` (pending file present), `json_invalid`, `unsupported_format`,
`schema`, `pair_identity`, `pair_unbound`, `pair_block_*`, `json_not_canonical`.
Files over their limit are `document_too_large` issues. A BOM or CRLF in the
Markdown is not normalized: the digest is over exact bytes. `LoadLifecycle`
validates `forgia.lifecycle/v1`; absence is `lc == nil`, no error.
`EnumerateSDDs` is the single SDD enumeration rule: the sorted union of the FD's
`planned_sdds` ids and the directories under `.forgia/fd/<FD>/sdd/` whose names
are valid SDD ids; other entries (files, symlinks, invalid names) are
`unexpected_entry` warnings. Archived SDDs are resolved by 002C through `Derived`.

### Markdown (`render.go`, `pair.go`)

Frontmatter (via `vault.BuildDocument`), key order FD `id,title,schema`, SDD
`id,fd,title,schema`; then `# <ID>: <title>\n\n`, the rationale, then the blocks.
`Rationale(R) = strings.Trim(R, "\r\n")`; the file is
`heading + "\n\n" + Rationale(R) + "\n\n" + blocks`, blocks separated by one
blank line, file ends with `<!-- forgia:end NAME -->\n`. `ExtractRationale(md)`
returns the text between the heading line plus blank line and the first
`<!-- forgia:generated ` line minus its blank line, so
`ExtractRationale(Render(R)) == Rationale(R)` and `Render(Extract(m)) == m` for
rendered m. Tests include leading/trailing newline variants, CRLF, `---` lines,
code fences and a rationale resembling a heading.

Block = `<!-- forgia:generated NAME -->\n## <Heading>\n\n<content>\n<!-- forgia:end NAME -->\n`.
Order and headings: FD `goal`(Goal) `scope`(Scope) `permissions`(Permissions)
`guidelines`(Guidelines) `inputs`(Pinned inputs) `interfaces`(Interfaces)
`planned_sdds`(Planned SDDs) `acceptance`(Acceptance); SDD `goal scope permissions
interfaces dependencies guidelines inputs acceptance verification escalation
limits`. Content: scalar text verbatim; lists are `- ` items, one per entry, with
code spans for names, paths, refs and digests, continuation lines indented two
spaces; an empty list renders `None.`; scope renders `Includes:`/`Excludes:` and
permissions `Write:`/`Forbidden:` sub-lists. Normative block examples (the goldens must match them byte for byte):

```
<!-- forgia:generated permissions -->
## Permissions

Write:
- `internal/tasks/**`

Forbidden:
- `internal/tasks/testdata/golden/**`
<!-- forgia:end permissions -->
```

```
<!-- forgia:generated guidelines -->
## Guidelines

- `.forgia/architecture/constraints.yaml`: applies `all`, sha256 `<64 hex>`
<!-- forgia:end guidelines -->
```

```
<!-- forgia:generated inputs -->
## Pinned inputs

- `file:.forgia/constitution.md`: sha256 `<64 hex>`
<!-- forgia:end inputs -->
```

An empty sub-list (for example no forbidden patterns) renders its label line
followed by `None.`. Exact bytes are pinned by goldens
(`-update` flag) for one FD and one SDD fixture with every field populated and
one with every list empty.

`CheckPair(md, js []byte, p *Pair) []Issue` rules, each with a repair text:
`pair_missing`, `pair_pending` (repair: `forgia contract repair`),
`pair_identity` (scope in the table), `pair_unbound` (SHA-256 of the Markdown
differs from `markdown.sha256`; repair: restore, or `contract_update` with
`expected_markdown_revision`), `pair_block_missing` (an expected block absent),
`pair_block_drift` (block text differs from its rendering), `pair_block_unknown`
(unknown name, duplicate, out of order, unterminated or mismatched end marker,
or any text between or after blocks). Blocks are only compared when the JSON
loaded. Every `Report` (002C) and `contract validate` result carries the
limitation: prose outside generated blocks is not semantically compared.

### Write protocol (`write.go`) and Repair (`repair.go`)

```go
type Checks interface { // implemented by 002B, supplied by 002C
	Inputs(ctx context.Context, s *vault.Store, c Candidate) ([]Pin, []Issue, error)
	Check(ctx context.Context, s *vault.Store, c Candidate) ([]Issue, error)
}
type Candidate struct{ Ref Ref; FD *FD; SDD *SDD; Parent *Pair }   // Parent: the FD pair for an SDD
type Plan struct{ Ref Ref; Create, Noop bool; Markdown, JSON, Lifecycle []byte
	ExpectedJSON, ExpectedMarkdown string }                       // Lifecycle only on create
func Prepare(ctx context.Context, tx *vault.Tx, v *Validator, c Checks, ref Ref, in Input,
	rationale *string, cur *Pair, actor Actor, now time.Time) (Plan, []Issue, error)
func Commit(ctx context.Context, tx *vault.Tx, p Plan) (*Pair, error)
func Repair(ctx context.Context, tx *vault.Tx, v *Validator, ref Ref) (RepairReport, error)
type RepairReport struct{ Ref Ref; Before, Outcome string; Actions []RepairAction; Blockers []Issue; ReplacedMarkdownSHA256 string }
```

All steps run under one vault lock; the caller holds it. `Commit` and every
caller follow the recovery order of the pipeline section (`LoadForWrite` first).
`Checks` has no implementation in this SDD: tests of `Prepare` and the fault
matrix use a test double `fakeChecks` kept in `fixtures_test.go` (002B supplies
the real one).

```go
// LoadForWrite runs recoverPending, then Load, under the caller's lock.
func LoadForWrite(ctx context.Context, tx *vault.Tx, v *Validator, ref Ref) (*Pair, RepairReport, error)
```

**Create** (D = folder, L lifecycle, P pending Markdown, J JSON, M Markdown).
Pre: ID syntax; `LoadForWrite`; legacy `fd/<ID>.md` / `fd/<ID>-*.md` absent;
pair absent, or `Plan.Noop` (see "Create when the pair exists"). Steps in this
order, with SDD-001 hook points (every point listed is reported by the
recording hook, ordinals per run):

- C1 `Mkdir(D)`: `mkdir.after_component` per created path component (for an SDD
  also the `sdd/` parent when absent; a created empty parent is kept on rollback).
- C2 `Create(L)`: `create.after_link`. `L` is `Canonical(doc)+"\n"`, validated
  against `forgia.lifecycle/v1` before the write: status `planned`, history
  `[null -> planned]` by `actor` (the recorded author) at `now`,
  `contract_revision` = `vault.Revision` of the planned JSON bytes.
- C3 `Create(P)`: `create.after_link`; P holds the rendered Markdown.
- C4 `Create(J)`: `create.after_link`; J carries `markdown.sha256` = digest(P).
  **J is the commit marker of the pair.**
- C5 `RenameNoReplace(P, M)`: `rename_no_replace.before_rename`,
  `rename_no_replace.after_rename` (atomic; no state with both names).

**Update**: pre: `LoadForWrite`; `ExpectedJSON` equals the current JSON revision
(else `conflict`); pair bound, or `ExpectedMarkdown` equals the current Markdown
revision (acknowledging the hand edit). Steps: U1 `Create(P)`
(`create.after_link`); U2 `Replace(J, ExpectedJSON, new)` (`replace.after_rename`);
U3 `RenameReplace(P, M, currentMarkdownDigest, max)` (`rename_replace.before_rename`,
`.after_rename`). The previous Markdown is never removed before J commits.
`lifecycle.json` is not touched by update.

**Repair state table** (files present -> action -> end state; `T` = stray
`.tmp-<16hex>` files, always removed first with `RemoveTemps(D)`; digest(X) =
SHA-256 of the file; bind(J) = `markdown.sha256`; every `Remove` passes the
file's own digest as `wantSHA256`; "own L" = schema-valid lifecycle, status
`planned`, exactly one history entry `null -> planned`; anything else is not
Forgia's own uncommitted file and is never removed):

| # | State | Action | End |
|---|---|---|---|
| 1 | D empty (maybe T) | `RemoveEmptyDir(D)` | absent (rolled_back) |
| 2 | L only (own L) | `Remove(L)`, `RemoveEmptyDir(D)` | absent (rolled_back) |
| 3 | L, P, no J, no M (own L) | `Remove(P)`, `Remove(L)`, `RemoveEmptyDir(D)` | absent (rolled_back) |
| 4 | L, P, J valid, no M, digest(P) = bind(J) | `RenameNoReplace(P, M)` | complete (rolled_forward) |
| 5 | P, J, no M, digest(P) != bind(J) | none | blocked `pair_pending_unbound` |
| 6 | J without M and without P, or M without J, or L with J/M missing otherwise | none | blocked `pair_missing` |
| 7 | M, J bound, L present, P absent | none | complete |
| 8 | M, J bound, L present, P present, digest(P) = digest(M) | `Remove(P)` | complete (defensive) |
| 9 | pair exists (update), P present, bind(J) != digest(P) | `Remove(P)` | previous state kept (rolled_back), also when M was hand-edited |
| 10 | pair exists, P present, bind(J) = digest(P), M != P | `RenameReplace(P, M, digest(current M))`; displaced digest in `ReplacedMarkdownSHA256` | complete (rolled_forward) |
| 11 | committed pair (M, J bound; after rows 8-10 applied) and L absent | none | blocked `lifecycle_missing` (external deletion; repair text: restore `lifecycle.json` from version control; Repair never invents an author) |
| 12 | J invalid or schema-invalid in rows 4 or 10 | none | blocked (`json_invalid`/`schema`) |
| 13 | L, no J, no M, but L not own, or P with digest mismatch to an unexpected file | none | blocked `lifecycle_unexpected` |

Rule: a folder with `lifecycle.json` but no committed JSON is an incomplete
create; it is rolled back (rows 1-3) unless pending file and JSON allow
roll-forward (row 4). M/J "bound" means digest(M) = bind(J). Unbound M with P
absent and L present is a hand edit reported by `Load` (`pair_unbound`), never
repaired. A leftover empty `sdd/` parent after an SDD rollback is kept. Repair is
idempotent. `RepairReport` rows use the names above in `Outcome`.

```go
func Repair(ctx context.Context, tx *vault.Tx, v *Validator, ref Ref) (RepairReport, error)
```

**Crash outcomes of a create, per hit** (the test asserts every row; "retry" =
the same create with identical input and rationale, any `now`/actor):

| Crash after | State left | Repair row | Retry outcome | Tree equals never-interrupted run? |
|---|---|---|---|---|
| mkdir of a non-D component | empty `sdd/` parent | none (D absent) | creates | yes (parent kept in both) |
| `mkdir` of D | D empty | 1 | creates | yes |
| tmp file of C2, before link | D + T | 1 (T removed first) | creates | yes |
| C2 link (L) | L | 2 | creates | yes except history[0].`at` (rewritten) |
| C3 link (P) | L, P | 3 | creates | yes except history[0].`at` |
| C4 link (J) | L, P, J | 4 (roll forward) | idempotent: returns existing pair | yes; `at` and author are the first attempt's |
| C5 before rename | L, P, J | 4 | idempotent | as above |
| C5 after rename | L, M, J | 7 | idempotent | as above |

"Yes except `at`" means: every file byte-identical to a never-interrupted run
with the same input except the `at` of the single history entry, and only when
it was rewritten. A retry with a different actor after a roll-forward keeps the
first actor as author (input equality does not include the actor). For a create
whose retry input differs from the committed pair the outcome is `conflict`.

**Crash-test mechanics.** Tests wrap the store with `WithFaultHook`. A recording
hook runs create and update to success and lists every hit `(point, ordinal)`;
then for each hit i a fresh fixture runs the operation with a hook failing at the
i-th hit, asserts the hook error is returned, opens a **new** Store, calls
`Repair`, asserts the end state equals the row of the tables above for the
observed pre-state, that a second `Repair` changes nothing, and that the retry
produces the outcome stated in the crash-outcome table (create) or succeeds
(rolled back update) / reports the committed state (rolled-forward update), then
compares the tree with the never-interrupted run as stated per row (bytes,
except `ReplacedMarkdownSHA256`, and except `history[0].at` where the table says
so). There is no hook between primitives: every completed-step state is reached
through the after-point of that step and differs from the normal post-step state
only by a `.tmp-*` file, which the test compares after `RemoveTemps`; "tmp file
only" states (crash before link) are planted directly. The update matrix runs
three times: bound pair, hand-edited Markdown with acknowledgment, and update by
a different actor. Rows 5, 6, 11, 12 and 13 are planted by direct file writes,
and row 11 additionally asserts the repair text and that `lifecycle.json` is
never created. Update after a crash: the matrix also runs `LoadForWrite` +
`Prepare` + `Commit` with the revision the user saw before the crash (outcome:
`conflict` when recovery rolled forward, success when it rolled back).

### Errors (`errors.go`) and vault code

`store_errors.go` gains `CodePreconditionFailed ErrorCode = "precondition_failed"`.

```go
type PreconditionError struct{ Details []Issue }
func (e *PreconditionError) Error() string        // first message and "(+N more)"
func (e *PreconditionError) Unwrap() error        // *vault.Error{Code: CodePreconditionFailed}
func (i Issue) Location() string                  // Path, or Path+"#"+Pointer
```

`vault.Error` has no details field: SDD-003 maps FD `details[] {rule, path,
message, repair}` with `errors.As(err, &*contract.PreconditionError)` (rule =
`Rule`, path = `Location()`); consumers of the new code: SDD-003 (mapping
tables), SDD-004, SDD-006.

### Dependency (`go.mod`, `go.sum`)

Add `github.com/santhosh-tekuri/jsonschema/v6 v6.0.3` (Apache-2.0) and the
`golang.org/x/text` version `go mod tidy` selects (expected v0.14.0, BSD-3-Clause)
as direct requirements. Run `go mod tidy` and `go mod verify`; no vendoring. The
checkout has a `LICENSE` file and no NOTICE or third-party notices file:
Apache-2.0 asks for the license text with binary distribution, so this SDD
records module, version, licenses and copyright holders in its Work Log and hands
the notices file to SDD-007 (not created here). Consumers of changes in this revision: SDD-003 exposes `rationale` on
`contract_update` (required after a hand edit, decision 5) and the
`RepairReport` outcomes (including `lifecycle_missing`) on `contract_repair`;
SDD-007 documents the extension-value restrictions (decision 9). SDD-007 also records the new
import edge `contract -> vault` in CONTRIBUTING (and `contract -> guardrails` from
002B).

## Constraints

- Go 1.25 language level; build and test on Go 1.25.14 and 1.27.4. Imports:
  stdlib, `internal/vault`, the schema library, `golang.org/x/text`. No `init()`.
  `vault` and the root package never import `contract`.
- All writes use `*vault.Tx` primitives; no `os` file writes. Reads use
  `Store` methods (policy-checked). Never log or return file contents in
  messages.
- Deterministic output: sorted issues, canonical JSON, golden Markdown.
- The schemas are the only structural rules; Go code adds only rules a schema
  cannot express (table above) and never repeats a schema keyword.

## Best Practices

- Table-driven tests; goldens in `internal/contract/testdata/` updated only
  with an explicit `-update` flag. Small pure functions at the core, storage at
  the edges. Every exported item has a doc comment stating policy checks and
  crash behavior.

## Test Requirements

| Level | Required behavior |
|---|---|
| Unit (A1) | Schemas: a valid fixture per schema passes; for every `required` property of every object schema (found by walking the schema) deleting it yields a `schema` issue at that pointer; every `additionalProperties`, enum, pattern, const, `maxItems` 500 (501 fails, 500 passes) and wrong `schema` value; 256 KiB document cap (exact limit passes, +1 refused); 8192-byte string passes, 8193 bytes fails with `string_too_long`; code-point case: 8192 code points of 4 bytes fails on bytes only. At least 60 negative cases. |
| Unit (A1) | Meta-test over `schemas/v1`: no `format`, no `type: number`, every integer has min/max within +-(2^53-1), all `$id`s unique and match file names. |
| Unit (A1) | Offline: a schema FS with a `$ref` to an `https://` URL fails `NewValidator` without any network (test sets no network and a loader counter); cross-file `$ref` (`fd` -> `common`, `bundle` -> `sdd`) works. |
| Unit (A1) | Issue mapping: goldens for 12 documents (nested object, array item, `anyOf`/`oneOf` cause trees, additional property, pointer escaping of keys containing `/` and `~`); a document with > 60 errors yields exactly 50 issues, the last `schema_truncated`; two runs are byte-identical. |
| Unit (A1) | JCS: all RFC 8785 vectors that use integers and strings (section 3.2.3 sorting sample included); non-BMP ordering: `"😀"` sorts before `"דּ"` and after `"€"` (UTF-16 order, not code point); rejection tables for `1.0`, `1e2`, `-0`, `01`, 2^53, `\ud800` alone, `\udc00\ud800`, BOM, NUL, duplicate keys (also `"a"` vs `"a"`), invalid UTF-8, depth 33, trailing data; every rejection is also rejected by `Validate` with the same code. `FuzzCanonical` (seed corpus runs in `go test`): `Canonical` is idempotent and parse-equal to the input. |
| Unit (A2) | Pipeline, one case per stage of the stage table: stage order and stop-at-first-failing-stage (a document failing stages 3 and 5 reports only stage 3; failing 5 and 6 only 5); placeholders never reach disk; omitted `markdown`/`inputs`/guideline digests are computed; supplied equal values accepted; supplied different value is `input_mismatch` (stage 8, after render); wrong-shaped supplied value is a `schema` issue at stage 2; unknown key refused by the schema; guideline missing and read-denied (policy) at write time fail with `guideline_unreadable`; constitution missing or denied fails with `input_unreadable`; rationale rules (create empty, update nil, update nil on unbound pair, replace); two runs of `Prepare` on the same input are byte-identical. |
| Unit (A2) | Rendering (the three normative examples are goldens): goldens (FD, SDD, all fields, all empty); round trips as specified; marker injection in rationale and in every string field (including inside a code fence) refused. |
| Unit (A2) | Pair checks: one test per rule ID with the exact repair text, including hand-edited block, deleted block, extra block, text after the last block, frontmatter extra key, `markdown.path` mismatch, SDD `fd` mismatch, folder/file mismatch. |
| Unit (A2) | Write protocol and Repair: the programmatic fault matrix over create and update (bound, acknowledged hand edit, different actor) with every hit; every row of the Repair state table (1-13) reached by a crash or planted; the crash-outcome table asserted row by row for create (state left, repair row, retry outcome, tree equality modulo `history[0].at`); idempotent second Repair; previous Markdown present until J commits (asserted at every hit); lifecycle is written first in create (asserted by the recording hook order: L before P before J) and holds the creating actor; create with a committed identical pair returns it (`Noop`, no byte changes including mtimes); create with different input is `conflict`; update after a crash with the pre-crash revision as stated; `Commit` after a plan computed before recovery returns `conflict`; Repair never creates `lifecycle.json` (`lifecycle_missing`, repair text asserted). |
| Unit (A2) | Concurrency: two stores updating the same pair with the same expected revision yield exactly one winner and one `conflict`; state valid afterwards. |
| Unit (A1) | `PreconditionError`: `errors.As` to `*vault.Error` gives the code, details keep order and fields. |
| Build/Regression (A1: embedded, tidy, A1 packages; A2: full) | `embedded_test.go` disk-vs-embed test; `go mod tidy` and `go mod verify` leave no diff and no error; `go test ./...` on Go 1.25.14; `./internal/contract/...` and the root package on Go 1.27.4; `go vet ./...` clean. |

## Acceptance Criteria

- [ ] AC-A1: checkpoint A1 acceptance (Scope) holds: schemas embedded and the only
  structural rules, JCS, validator, types, errors, library check recorded.
- [ ] AC-A2: checkpoint A2 acceptance (Scope) holds: load, render, pair checks,
  pipeline, lifecycle-first create, repair table and crash-outcome table pass.
- [ ] AC-1: the five schema files exist, are embedded by `SchemasFS()`, are the
  only structural rules (no Go duplication of schema keywords), and the shapes
  in Interfaces (including the bundle example) validate and round-trip.
- [ ] AC-2: every exported item in Interfaces exists with doc comments and the
  stated semantics; every rule ID in this SDD is produced by a test.
- [ ] AC-3: all Test Requirements rows pass; statement coverage of the files this
  SDD owns is at least 85%; the fault matrix covers every fault point reported
  by the hook for create and update.
- [ ] AC-4: no file outside the owned list changed; dependency licenses recorded
  in the Work Log; notices hand-off to SDD-007 stated.
- [ ] AC-5: outputs are byte-identical on Go 1.25.14 and 1.27.4 (goldens).

## Context

- [ ] `.forgia/fd/FD-012-contracts-results-archive.md` (sections 1-4, 8 "Store extensions")
- [ ] `.forgia/sdd/FD-012/SDD-001-store-extensions.md` (primitives and fault table)
- [ ] `internal/vault/store.go`, `store_errors.go`, `document.go` (`BuildDocument`, `FrontmatterOf`, `ValidateBody`, `ValidateID`, `Revision`)
- [ ] `embedded.go`, `go.mod`, `CONTRIBUTING.md`
- [ ] Module source of `github.com/santhosh-tekuri/jsonschema/v6` v6.0.3 (read-only)

## Escalation and out of scope

- If jsonschema v6.0.3 does not exist or its API differs: record it, use the
  real API (Dependency section); escalate only if a requirement cannot be met.
- If the library cannot be made offline or its leaf errors cannot be ordered
  deterministically, stop and report (route: designer); do not hand-write
  structural validation.
- If a repair state needs a primitive SDD-001 does not provide, stop and report
  (route: designer). Any need to change a file owned elsewhere: stop and report.
- Out of scope: permissions, pins, lifecycle, bundle (002B, 002C), MCP and CLI
  (SDD-003), docs and notices file (SDD-007). At most two correction cycles after
  independent review before escalation.

## Constitution Check

- [x] Approved FD revision and review provenance recorded (FD-012 r4, Gate 1).
- [ ] Tests specified for every behavior (Test Requirements).
- [ ] Fail-closed on invalid, unbound, pending or unreadable inputs.
- [ ] No hardcoded secrets; new dependency licenses recorded.

---

## Work Log

> Commit identifiers in this Work Log refer to the local development and audit
> history of FD-012. The public repository carries FD-012 as one release commit,
> so these identifiers are not published and have no public link.

### Agent

- Executor: Claude Code (Sonnet), model claude-sonnet-5-5
- Started: 2026-12-05T15:05:00Z (A1)
- Completed: 2026-12-05T16:15:00Z (A1 and A2 delivered; acceptance is the reviewer's)

### Decisions

- Coordinator, before handoff (review sdd002abc-r2): `Bundle` on an exempt
  (finalized, archived or terminal) SDD is refused with `precondition_failed`
  rule `not_dispatchable` instead of listing stale/widening blockers (N-R8);
  `Update`, `CreateSDD` and `Revalidate` refuse `lifecycle_missing` like
  `Transition` (N-R12); recovery-order tests assert by outcome, not hook order
  (N-R12); retry after roll-forward keeps the first author and actor (N-R4);
  remaining r2 notes N-R1..N-R14 are to be handled in implementation and listed
  in this Work Log with their resolution.
- A1 library check (first action, 2026-12-05T15:10Z): `go list -m -versions
  github.com/santhosh-tekuri/jsonschema/v6` lists v6.0.3 (also v6.0.0-v6.0.2).
  `go get ...@v6.0.3` added it and `golang.org/x/text v0.14.0`. Module source read
  in the module cache: `NewCompiler`, `Compiler.UseLoader(URLLoader)`,
  `Compiler.AddResource(url string, doc any) error`, `Compiler.DefaultDraft`,
  `Compiler.Compile(loc)`, `Schema.Validate(v any) error` (concrete type
  `*ValidationError{SchemaURL, InstanceLocation []string, ErrorKind, Causes}`),
  `ErrorKind.LocalizedString(*message.Printer)`; `maxLength` counts runes
  (`strLen`); default draft is settable, 2020-12 is `jsonschema.Draft2020`;
  format assertion is off unless `AssertFormat()` (never called). The names in
  this SDD match the real API; the only difference to note is that `Validate`
  returns `error` (a `*ValidationError`), mapped with `errors.As`. No requirement
  is weakened.
- A1: the library's `kind.Pattern` message echoes the offending value
  ("'<value>' does not match pattern ..."), which would put document content in
  a message (Constraints: never return file contents in messages). Forgia renders
  that kind as "value does not match pattern '<pattern>'" and bounds every
  message to 512 bytes (rune-safe, "..." suffix). All other kinds use
  `LocalizedString` unchanged. Goldens pin the result.
- A1: added `CanonicalLimit(doc, maxDepth)`, `CanonicalOfLimit`, `Value.Serialize`,
  `Validator.ValidateTree`, `StringLengthIssues`, `HasErrors`, `Ref` helper
  methods and `MaxBundleBytes`/`MaxBundleDepth` constants (additive; 002C needs
  bundle canonicalization at depth 40, review NB1). `Validate` applies 256 KiB /
  depth 32 to the contract schemas and 512 KiB / depth 40 to the bundle, plus two
  Go checks on the bundle's embedded `contract` (<= 256 KiB canonical,
  depth <= 32 relative to the contract, pointer `/contract`).
- A1: `embedded_test.go` already exists in the checkout as `package forgia`
  (internal test with other tests). It cannot also be `package forgia_test`;
  the new tests are appended to the existing file in `package forgia` and import
  `internal/contract` (no cycle: `contract` never imports the root package).
  Behavior equals the SDD text (disk-vs-embed comparison, validator compiles).
- A1 schema decisions where the SDD is silent: `guidelines[].applies`, interface
  `description`, scope entries, goal, AC text, command `run`/`expect`, escalation
  `when`/`action`, required-test `what` are non-empty strings (<= 8192);
  `verification.environment.{os,toolchains,notes}` are all required;
  required-test `level` uses the item-id pattern; `dependencies[].sdd` is only
  length-bounded in the schema (SDD-id syntax is the Go rule `dependency_invalid`);
  permission patterns are `maxLength` 256 code points (the 256-byte rule belongs
  to 002B's grammar); bundle `deny_write` items are text (<= 8192) because
  deny patterns are not bound by the 256 limit; `title` forbids C0, DEL, C1 and
  U+2028/2029; actor `name` forbids control characters and leading/trailing
  whitespace (regexp `\s`, ASCII whitespace).
- A2 `Prepare` entry semantics (the signature is fixed by this SDD): `cur == nil`
  means create (Prepare loads the pair at `ref` read-only after the caller's
  `LoadForWrite`, to return a Noop plan for an identical committed pair, or
  `conflict` for different bytes, an unresolved folder or a legacy
  `fd/<ID>.md`/`fd/<ID>-*.md`); `cur != nil` means update of that post-recovery
  pair, with `ExpectedJSON`/`ExpectedMarkdown` taken from `cur`. `Plan` carries
  an unexported `*Validator` set by Prepare so `Commit` can run its defensive
  `recoverPending` without a new parameter. An invalid actor on create is vault
  `invalid_input` (checked before stage 1 by building the lifecycle with a
  placeholder revision).
- A2 `guideline_path` vs `guideline_unreadable`: the read-policy check
  (`Store.CheckRead`) is part of `guideline_path` in validation (Load) only. In
  the write pipeline stage 4 checks syntax only and a policy-denied guideline is
  `guideline_unreadable` at stage 6, because the test row requires that rule for
  "read-denied (policy) at write time". Both rules are produced by tests.
- A2 stage 3 always reports `marker_injection` next to schema issues (instead of
  only when the schema passed), so a marker in a pattern-bound field is still
  named. The rationale marker check runs before stage 1 (N-R13) as a
  `PreconditionError` with rule `marker_injection` on the Markdown path.
- A2 update `Noop` (N-R5): an update whose plan bytes equal the current bytes has
  `Plan.Noop = true`; `Commit` returns the existing pair writing nothing, but still
  compares `ExpectedJSON`/`ExpectedMarkdown` with the current revisions and
  returns `conflict` when they differ, so a stale retry after a rolled-forward
  interrupted update is a conflict (the crash-mechanics text), not a silent
  success. Create Noop needs no revisions. `LoadForWrite` blocks on every blocked
  Repair row including `lifecycle_missing`, so create, update and every later
  mutating operation refuse a committed pair without `lifecycle.json`; Prepare
  also reports `lifecycle_missing` for an existing committed pair on create.
- A2 `recoverPending` (N-R3): `recoverPending(ctx, tx, v, ref) (RepairReport, error)`
  is Repair itself (`Repair` is the exported wrapper). A blocked state is a
  report with `Outcome: "blocked"` and `Blockers`; `LoadForWrite` turns it into
  a `*PreconditionError` (nil pair) and `Commit` does the same. `Commit` returns
  `conflict` when its defensive recovery took any action (including removing a
  stray `.tmp-*`). `RepairReport` gained `Row int` (the state table row, 0 when
  none) for assertions; outcomes are `absent`, `complete`, `rolled_back`,
  `rolled_forward`, `blocked`. When a roll forward (row 4) or row 8/9/10 ends
  with `lifecycle.json` absent the report keeps the actions and ends `blocked`
  with row 11 (N-R6). Row 6 also covers "M without J"; a pending file without
  lifecycle and JSON, a stray file blocking the empty-folder removal, or an
  oversized file are `blocked` (row 13, or row 0 with `document_too_large`) and
  never touched.
- A2 Markdown rendering formats not given as normative examples (N-R2), pinned by
  the goldens in `testdata/render/`: interfaces `- `name` (kind[, ref `SDD-x`]): description`;
  planned SDDs `- `SDD-1`: title`; acceptance `- `AC-1` (verification): text`;
  dependencies `- `SDD-0`: requires finalized`; verification has the labelled
  sub-lists `Environment:` (items `os: ...`, `toolchains: ...`, `notes: ...`),
  `Commands:` (`- `id`: run `cmd`, expect `text``) and `Required tests:`
  (`- `id` (level): what`); escalation entries use continuation lines indented
  two spaces (`- When: ...` / `  Route: `route`` / `  Action: ...`); limits
  `- max_attempts: `3``. Empty lists render `None.`; scope renders
  `Includes:`/`Excludes:`. A code span lengthens its fence beyond backtick runs
  and pads a leading or trailing backtick.
- A2 blocks parsing: the generated-block region starts at the first line equal
  to `<!-- forgia:generated NAME -->` (name `[a-z_]+`); every block must be
  followed by a blank line and the next block or by end of file, otherwise
  `pair_block_unknown` (text between or after blocks, unterminated block,
  mismatched end marker). Unknown names, duplicates and out-of-order blocks are
  `pair_block_unknown`; a block whose text differs from its rendering is
  `pair_block_drift`; an absent expected block is `pair_block_missing`. `Load`
  also reports `document_too_large` for an oversized JSON or Markdown (the file
  is not loaded and not reported missing). `lifecycle_missing` is produced by
  `Repair`/`LoadForWrite`/Prepare, not by `Load` (Load's issue list in this SDD
  does not include it); `LoadLifecycle` is the read-only probe for 002C.
- A2 consequence of the schema design: stage 9 (final validation) cannot fail
  for size because the placeholder document of stage 3 already has the final
  size, so its error branch is defensive and not reachable by a test.
- Resolution of the r2 notes owned here: N-R2 (formats above, pinned by goldens);
  N-R3 (recoverPending signature and blocked handling above); N-R4 (crash table:
  tests assert "except history[0].at and actor" for rolled-back creates and
  exact bytes, including the first author and time, for idempotent retries;
  planted `L+T` and `L+P+T` states are in the matrix as the `stray=true`
  variants, which add a `.tmp-*` file to the states of rows 1-3); N-R5 (update
  Noop and conflict above; the lifecycle_missing refusal); N-R6 (row 11 after
  rows 4, 8-10); N-R12 (tests assert by outcome, never by Load order); N-R13
  (rationale marker check before stage 1); N-R14 (Noop is decided inside
  `Prepare` before any `sdd_not_planned` check, which belongs to 002C's
  CreateSDD, so an identical retry of an SDD removed from `planned_sdds` is
  refused there, not here). N-R1, N-R7, N-R8, N-R9, N-R10 and N-R11 belong to
  002B/002C/the FD and need no change in this SDD; N-R9/N-R10 interact with
  `EnumerateSDDs`, which implements the union as written.
- A2 additive changes to files first written in A1 (all still owned): `Value.Set`
  in `jcs.go`; `Pair.Absent` and two unexported size flags in `types.go`;
  helpers and the test double in `fixtures_test.go`; the maximal-bundle test in
  `schema_mapping_test.go`. The A1 digests above are therefore only valid for
  the A1 commit.

### Output

- A1 green (2026-12-05T15:52Z). Commit-independent SHA-256 of the A1 files at
  that point:

```
2930874e4af12f059db9a281d0ed3bf30ebdad62ac7f30d3e4d555099bfb595a  schemas/v1/bundle.schema.json
8d4c72507f64628a4950a9057b99dda88e1c9d6089a35a6f470e06a53a86b124  schemas/v1/common.schema.json
749bbcc22fb0c7a06799c3d48722012dcd2b6b34a8107c8988ab7ae50fc9102a  schemas/v1/fd.schema.json
199896e364535cac14ad5a5c1debc418ec4a995b4da54e70bc3834c3ed27475d  schemas/v1/lifecycle.schema.json
37425fda76ad8f2a912199f79760eddcf522348842711e6c3c5a816b744dc170  schemas/v1/sdd.schema.json
fbcc1c6d8cbfef20b453a8cf05629087c0855ba3976fee3455624611b8d97d63  embedded.go
25af15a116c2662eff3299a11128a8e63d33e36c21b403d50fadad584ac678ec  embedded_test.go
5c1d3d1c880a7698de6b48a7c961a219a9ccbfb0ea97739b7c2fc2aa6fa39c82  go.mod
4cf5f14af9515a568ced601769f642d97a92a89ab49ff873232b27e47e0454b9  go.sum
00d84f764da9ca1144e113eecd68f8e1b2cbeb9f4c9ac350fd69823b856447ee  internal/vault/store_errors.go
1a74bf99ab2e162b51e78aa12fc948f520aae5237dbc9ada2c9bb50c0a5a6320  internal/contract/doc.go
80a17d1d0d65c5b09a5992341616d1e51a76f94146bf8769e2e4ec7df2ee4514  internal/contract/errors.go
0517ebc24d113dd5e1450ed81e3d9262dc801d53f08eeeea4dc3bb395912e4c9  internal/contract/paths.go
802d45eeb005f8cd43cacbd8d95a6d1b0863a721fbe0ecd3073c3c23e7e98c54  internal/contract/jcs.go
4c30a2e9cd27da4db6389e8baf9f2629fcc4cb5dafbb09b0a3b49fd649cb6fc9  internal/contract/schema.go
16dd78500294b303135c3cd0af7ae71c91013949a06f20fd8d08bf6fbaee0d62  internal/contract/types.go
38163cbebffa60e073fed1f2a01529b875056a2d8afe44c893ff65a20ae7dd9b  internal/contract/fixtures_test.go
```

- A1 checks (Go 1.25.14 via `env -u GOROOT GOTOOLCHAIN=local .../go1.25.14/bin/go`;
  Go 1.27.4 via `/opt/homebrew/bin/go`): `go test ./...` ok (1.25.14);
  `go test . ./internal/contract/...` ok (1.27.4); `go vet ./...` clean (1.25.14),
  `go vet . ./internal/contract/...` clean (1.27.4); `go test -race
  ./internal/contract/` ok; `go mod tidy` leaves go.mod/go.sum unchanged;
  `go mod verify`: all modules verified. Statement coverage of A1 files:
  errors.go 100.0%, paths.go 100.0%, types.go 100.0%, jcs.go 98.7%, schema.go
  96.1% (package total 98.1%).
- Dependency licenses (AC-4): `github.com/santhosh-tekuri/jsonschema/v6` v6.0.3,
  Apache-2.0, copyright holder: the library authors (the module's LICENSE is the
  unmodified Apache License 2.0 text without a copyright line; author
  Santhosh Kumar Tekuri); `golang.org/x/text` v0.14.0, BSD-3-Clause,
  "Copyright (c) 2009 The Go Authors. All rights reserved." (`github.com/dlclark/regexp2`
  v1.11.0 appears only as a go.sum entry required by the library's own tests; it
  is not in go.mod and not linked, license MIT, not verified here.) No notices file is
  created here; the notices hand-off (Apache-2.0 license text with binary
  distribution) goes to SDD-007.
- A2 delivered 2026-12-05T16:10Z. Commit-independent SHA-256 of the A2 files:

```
4c5dcb46316d54d52992bbd0e97fd59df4598509a59e346a2b30ed3b64947487  internal/contract/semantic.go
0cb341380d2a2c50664ab4c6f35b0f6990168a6456145eff560e269a7832b48a  internal/contract/load.go
3e9f70366f6abffe50b82604d9c3e36abd69143cd5f451c56dd81c79a35417b5  internal/contract/render.go
9089f5d5e1213af7f0c0ca9b6098a0642838a8ebaaa158fef3e8aea3fda8d127  internal/contract/pair.go
6920d68d818ebd4b96f181e74a6ab5a9404456d0699a0897bd4aa748120b2a9d  internal/contract/write.go
a889c843d4efae3315e84ad8e461e5ffa0a18dcd1891efbae16ad51a146b21ad  internal/contract/repair.go
```

- A2 checks (same toolchain invocations as A1): `go test -count=1 ./...` ok on
  Go 1.25.14; `go test -count=1 . ./internal/contract/...` ok on Go 1.27.4 (the
  goldens are byte-identical on both); `go test -race -count=1 ./internal/contract/`
  ok; `go test -count=3 ./internal/contract/` ok; `go vet ./...` clean (1.25.14)
  and `go vet . ./internal/contract/...` clean (1.27.4); `gofmt -l` clean on the
  owned files; `go mod tidy` leaves go.mod and go.sum byte-identical;
  `go mod verify` all modules verified; `FuzzCanonical` 10 s of fuzzing
  (~300k executions) found nothing. Statement coverage (`go test
  ./internal/contract/ -coverprofile`): errors.go 100.0%, paths.go 100.0%,
  types.go 100.0%, render.go 100.0%, semantic.go 98.9%, jcs.go 98.7%,
  schema.go 96.1%, pair.go 94.0%, load.go 93.3%, write.go 89.5%, repair.go 87.4%;
  package total 94.2%. The crash matrices run 51 subtests (create FD and SDD,
  with and without a planted stray temporary file; update FD and SDD in three
  variants); each asserts that the recording hook reported exactly the hits of
  the table, the Repair row and outcome, the tree against the uninterrupted run,
  an idempotent second Repair and the retry outcome. `git diff --stat 5d457f2`
  lists only owned files.
- Known gaps: stage 9 error branch (see Decisions), a few defensive `io_error`
  branches for values the validator already vetted, and non-darwin/linux
  platforms (the primitives refuse them) are not covered. The deny-policy
  parsing of the vault is exercised through `setReadDeny` only.

### Retrospective

- What went well: the SDD-001 primitives and the hook points were enough; no
  primitive was missing for any of the 13 repair rows. The Create/Replace hooks
  fire after the link/rename, so every "after" state is reached by a hook and
  only the states before a link had to be planted (as stray temporary files).
- Friction: `embedded_test.go` already existed as an internal test, so the
  `package forgia_test` instruction could not be followed literally; the
  Prepare signature does not say create vs update (resolved by `cur == nil`);
  the SDD wording for denied guidelines differed between the rule table and the
  test row (resolved in Decisions); the update Noop and the crash-retry text
  needed the revision check inside the Noop branch.
- Follow-up for the designer: SDD-002C should call `LoadForWrite` and pass its
  pair as `cur`; 002B's `Checks` must accept placeholder digests in the
  Candidate; the Markdown formats listed in Decisions become part of the
  hash-bound contract format and should be copied into the FD/docs (SDD-007).

### Correction round 1 (independent review)

Review: `operations/forgia/contracts-results-archive/reviews/sdd002a-impl-r1-review.md`
(ACCEPT WITH NOTES). Earlier text above is unchanged; this section corrects it.

- N3 fixed: `rollBackCreate` now reads the folder first (`tx.ReadDir`). Only
  `lifecycle.json` and the pending Markdown, both regular files, are Forgia's
  own uncommitted entries; any other entry (foreign file, directory, `sdd/`
  content) reports row 13 `lifecycle_unexpected` and nothing is removed. Only
  then are pending and lifecycle removed through digest-checked `Remove`. The
  `RemoveEmptyDir` conflict branch stays as a defence against a file that
  appears after the listing. Test `TestRepairBlockedKeepsLifecycle` (foreign
  file with L, foreign file with L+P, `sdd/` content): blocked, row 13, no
  actions, folder byte-identical, `lifecycle.json` kept.
- N2 fixed: the claim in Decisions and Output that the stage 9 size branch is
  unreachable is wrong. A body just under 256 KiB that omits the computed fields
  passes stage 3 and exceeds the limit once they are filled; stage 9 then
  reports `document_too_large` at the JSON path. `TestStage9DocumentTooLarge`
  builds such an input (extensions padding, within 60 bytes of the limit) and
  asserts the issue. The "Known gaps" entry for this branch no longer applies.
- N4 fixed: `buildLifecycle` refuses an actor name with a leading or trailing
  `unicode.IsSpace` rune (invalid_input), because the RE2 schema `\s` is ASCII
  only. `TestActorNameUnicodeWhitespace` covers trailing and leading NBSP,
  U+2028, U+3000, U+0085 and accepts inner NBSP. The schema pattern itself is
  unchanged (it is shared with non-Go consumers); SDD-007 documents the rule.
- N1, N5, N6, N7, N8, N9, N10: no code change. Targets: N1 (test-only import of
  the root package) and N4 text, N7 (transient `pair_unbound` for lock-free
  readers) and N10 (key names in messages) go to SDD-007 documentation; N5
  (`Canonical`/`ParseStrict` have no cap, callers must cap first) is a rule for
  SDD-002B/002C code; N9 (002C calls `LoadLifecycle` for `Report`) goes to
  SDD-002C; N6 and N8 accepted as is.
- Results (go 1.25.14 unless noted): `gofmt -l internal/contract` empty; `go
  vet ./...` clean; `go test -count=1 ./...` all ok; `go test -count=1 .
  ./internal/contract/... ./internal/vault/` ok on 1.27.4; `go test -race
  -count=1 ./internal/contract/` ok. Statement coverage: errors 100.0, paths
  100.0, types 100.0, render 100.0, semantic 98.9, jcs 98.7, schema 96.1, pair
  94.0, load 93.3, write 90.1, repair 85.7 (the new `ReadDir` error branch and
  the now defensive `RemoveEmptyDir` conflict branch are uncovered); package
  94.1. `git diff --stat` for the round lists only `internal/contract/{repair,
  write}.go`, `crash_test.go`, `write_test.go` and this SDD (Work Log).

### Coordinator acceptance — 2026-12-05

Accepted by the coordinator (Claude Opus 5.5, AI) for commits e0db138,
e2d4b3f, f4f3e48 and correction 26521e9, after an independent code review by a
separate Claude Sonnet agent (ACCEPT WITH NOTES, no required changes; notes N2,
N3, N4 fixed in 26521e9, diff checked by the coordinator: the create rollback
now classifies the folder before removing anything). Coordinator rerun at
ba292aa (which also contains SDD-002B, not yet accepted): `go vet ./...` clean;
`go test -count=1 ./...` all ok on Go 1.25.14; root, contract and vault ok on Go
1.27.4; `go test -race ./internal/contract/` ok
(`operations/forgia/contracts-results-archive/evidence/sdd002a-coordinator-check.log`
in the coordination workspace). Deferred notes are tracked to SDD-002C and SDD-007. Linux
runtime is verified by the release pull request CI. Not Gate 2 or release
approval; no human signature is attributed.

