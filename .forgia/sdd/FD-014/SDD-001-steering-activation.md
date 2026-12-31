---
id: "SDD-001"
fd: "FD-014"
title: "Steering activation: verified install, pins, resolver and CLI"
status: done
revision: 1
fd_revision: 2
agent: "Claude Fable 5.2 (packages-stream)"
assigned_to: "forgia-092-packages"
created: "2026-12-30"
started: "2026-12-30"
completed: "2026-12-30"
tags: [go, steering, vault, cli]
---

<!-- Legacy layout, like the SDDs of FD-012 and FD-015. SDD review: PASS by codex-coordinator, independent of the author.
Reviewed SHA-256 ed239b8599541bc1b8f071247e09449775c60fe9c4ae942c3ac8d40ba95ef0ed.
The execution notes in Constraints resolve the observed boundary cases. -->

# SDD-001: Steering activation: verified install, pins, resolver and CLI

> Parent FD: [[FD-014]], revision 2, Gate 1 pass with five conditions by
> codex-coordinator, independent of the FD author. Approved FD file SHA-256:
> `844c378680939926d0a59015ddccb841dc4b764aa8079646ea0cbf8f92990763`. Review
> record: `.forgia/fd/drafts/FD-014/activation-review/FD-014-activation-review.md`
> (SHA-256 `9bbf431e95437b3afb88db01d5a2e6867ce13dd116d3e10f9dc5b5d5fa8424de`).
> Base commit `c544e1e`.

## Scope

Implement, in new files only (one stated exception):

| Path | Content |
|------|---------|
| `internal/steering/` | manifest, ZIP reading, install, pins, resolve, view |
| `cmd/forgia/cmd/steering.go` | the whole `forgia steering` command group, registered by its own `init()` |
| `cmd/forgia/cmd/steering_test.go`, `internal/steering/*_test.go` | tests |
| `tests/fd014_steering_test.go`, `tests/testdata/fd014-steering/` | binary end-to-end test, PCB ZIP, goldens |
| `docs-site/content/docs/2.cli/14.steering.md` | the page of the four commands |
| `tests/testdata/fd012-docs/coverage.json` | **the one existing file edited:** five added keys (`steering`, `steering install`, `steering activate`, `steering upgrade`, `steering resolve`) |

No other existing file changes. `root.go`, `cmd_io.go`, `internal/contract`,
`internal/vault`, `internal/archive`, `internal/mcp`, `schemas/v1`, CI and all
other documentation are out of scope.

Pinned inputs, present in the worktree and never edited by this SDD:

| Path | SHA-256 | Role |
|------|---------|------|
| `internal/contract/steering.go` | `dad910fb275d4c2a93c0a70090664f41c0dae58a4bcd27188403965746e9274c` | the accepted FD-015 consumer types; a build dependency only. It is not an output of this SDD and is excluded from FD-014 when the streams are integrated |
| `activation-input/pcb-steering-0.1.0.zip` | `343df38c8513ae6c708ecea36d27fa0329acf2f15c5dcdb472e3ea89dbd8c01b` | the PCB package; copied byte-identical to `tests/testdata/fd014-steering/` |

### Gate 1 conditions

| # | Condition | Where it is met |
|---|-----------|-----------------|
| 1 | `FD-014`; `install --sha256` required; archive digest apart from manifest and guide digests | Package reading, Install, Pins; T1, T3, T13 |
| 2 | every member verified and destinations and policy preflighted before any change; receipt last; identical install resumes | Install steps 1 to 6; T4, T5, T6 |
| 3 | vault lock and expected-revision writes; no partial list; `Installed` checks receipt, manifest and bytes; no rewrite of a historical guide | Pins, Resolve and view; T7, T8, T10, T12 |
| 4 | producer returns the FD-015 types; the contract file is a pinned input; five coverage keys | Pinned inputs, Resolve and view, Scope; T11, A4 |
| 5 | PCB asset and a controlled verify-only upgrade; no rollback, removal or remote catalog in the gate; full suite uncached | T14, A3, I1 |

## Interfaces

### Vault layout

```
.forgia/steering/
  pins.json                   active set
  <id>/<version>.json         receipt, written last
  <id>/<version>/steering.json
  <id>/<version>/<path>       documents and examples
```

### Limits (`internal/steering/limits.go`)

| Constant | Value |
|----------|-------|
| `MaxArchiveBytes` | 16 MiB |
| `MaxMembers` | 500 |
| `MaxMemberBytes` | `vault.MaxStoredDocumentBytes` (2 MiB) |
| `MaxTotalBytes` | 32 MiB, declared and actually read |
| `MaxRatio` | 1,000 for a deflated member |
| `MaxManifestBytes` | `contract.MaxContractBytes` (256 KiB) |
| `MaxPins` | 64 |

### Manifest (`manifest.go`)

```go
type Manifest struct {
    Schema, ID, Version, Title, Description, License string
    Scopes    []Scope    // {ID, Title}
    Documents []Document // {ID, Title, Path, Phases, Scopes, SHA256, Size}
    Examples  []File     // {Path, SHA256, Size}
}
func ParseManifest(raw []byte) (Manifest, []contract.Issue)
func ValidPackagePath(p string) bool
```

`ParseManifest` accepts only bytes that equal `contract.Canonical(raw)` plus one
newline, parsed with `contract.ParseStrict` (no duplicate key, no unknown
member). Rules: `schema` is `forgia.steering-package/v1`; `id` matches
`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`, at most 64 bytes; `version` is
`MAJOR.MINOR.PATCH` without leading zeros, at most 32 bytes; 1 to 500 documents;
document and scope IDs follow the ID pattern and are unique; document paths end
in `.md`; all paths are unique, also after `strings.ToLower`, and none is
`steering.json`; `phases` satisfies `contract.ParsePhases`; a document scope is
declared by the package; `sha256` is 64 lowercase hex; `size` is 0 to
`MaxMemberBytes`. `extensions` is accepted and ignored.

`ValidPackagePath`: at most 200 bytes and 8 segments, `fs.ValidPath`, each
segment `^[A-Za-z0-9][A-Za-z0-9._-]*$`, no trailing dot, no Windows device name.

### Package reading (`zipread.go`)

```go
type Package struct {
    Manifest      Manifest
    PackageDigest string // SHA-256 of the raw steering.json member
    ArchiveSHA256 string // SHA-256 of the ZIP bytes
    ArchiveSize   int64
    // unexported: manifest bytes and verified member bytes
}
func ReadPackage(zip []byte, wantArchiveSHA256 string) (*Package, error)
```

Pure: no vault, no file system. Order of checks, first failure wins:

| Rule ID | Refuses |
|---------|---------|
| `steering_archive_size` | more than `MaxArchiveBytes` |
| `steering_archive_digest` | `wantArchiveSHA256` empty, malformed or different |
| `zip_invalid`, `zip_comment`, `zip_too_many` | not a ZIP; a comment; more than `MaxMembers` |
| `zip_name` | a name that fails `ValidPackagePath` |
| `zip_duplicate` | two names equal after `strings.ToLower` |
| `zip_non_regular`, `zip_encrypted`, `zip_method` | directory, symlink, device; encryption; a method other than store or deflate |
| `zip_size_mismatch`, `zip_member_size`, `zip_ratio`, `zip_total_size` | as in `internal/archive/zipread.go` |
| `steering_manifest_missing`, `steering_manifest_invalid` | no root `steering.json`; `ParseManifest` issues |
| `steering_undeclared_member`, `steering_member_missing`, `steering_member_mismatch` | entry not listed; listed file absent; size or SHA-256 differs |

Failures are `*contract.PreconditionError` with one `contract.Issue` per finding
(`Rule`, `Path` as the member name, `Message` without file content).

### Install (`install.go`)

```go
type Receipt struct {
    Schema, ID, Version, PackageDigest, ArchiveSHA256 string
    ArchiveSize int64
}
func Install(ctx context.Context, s *vault.Store, pkg *Package) (rec Receipt, installed bool, err error)
```

`pkg` comes from `ReadPackage`, so every member is already verified against the
manifest. Everything below runs inside one `Store.WithLock`. Steps 2 to 4 are
the preflight: they only read, and any refusal in them leaves the vault
byte-identical.

1. `Store.WithLock`.
2. Policy: the read and write check of the project deny policy
   (`Store.Policy`) for the receipt, the manifest and every member path. A
   refusal is `policy_denied`.
3. Receipt exists: an equal `package_digest` means already installed; verify
   the manifest and every member by `Store.HashFile` (a difference is
   `steering_modified`), return `installed == false` and write nothing. A
   different digest is `conflict` (`steering_version_conflict`).
4. For every target path: absent, or present with the declared size and
   SHA-256 (a file that an interrupted identical install wrote), is accepted.
   Present with other content, or not a regular file, is `conflict`
   (`steering_target_exists`).
5. `Tx.RemoveTemps` in each target directory that exists (the store's own
   `.tmp-<hex>` files only). Then `Tx.Create` the manifest if absent and
   `Tx.CreateStream(rel, MaxMemberBytes, sha256, …)` each absent member in
   manifest order.
6. `Tx.Create` the receipt (canonical JSON plus newline, schema
   `forgia.steering-receipt/v1`). The receipt is the last write.

`Install` calls no `Replace`, `RenameReplace` or `Remove`. The receipt has no
time and no source name, so the same package gives the same receipt bytes. When
the same content arrives in a different ZIP, step 3 applies and the receipt
keeps the archive digest of the first install.

### Pins (`pins.go`)

```go
type Pin struct {
    ID, Version, PackageDigest, ArchiveSHA256 string
    Scopes []string // sorted; never nil
}
type PinRequest struct {
    ID, Version      string
    Scopes           []string
    AllScopes        bool
    ExpectedRevision string // "" means: bind to the revision read
}
type PinResult struct {
    Pin          Pin
    PinsRevision string
    Changed      bool
    FromVersion  string // upgrade only
}
func Activate(ctx context.Context, s *vault.Store, req PinRequest) (PinResult, error)
func Upgrade(ctx context.Context, s *vault.Store, req PinRequest) (PinResult, error)
```

`pins.json` is canonical JSON plus newline:
`{"packages":[{"archive_sha256","id","package_digest","scopes","version"}],"schema":"forgia.steering-pins/v1"}`,
sorted by `id`, one entry per ID, at most `MaxPins`. A file that is not exactly
that is `steering_pins_invalid`.

Both functions run under `Store.WithLock` and, before writing, verify the target
version in full: receipt present, manifest bytes hash to the receipt's
`package_digest`, every document and example has the manifest's size and
SHA-256. Then one write: `Tx.Create` when the file is absent, else `Tx.Replace`
with the revision read. `ExpectedRevision` that differs is `conflict`.

- `Activate`: the ID must not be active, except with an identical pin
  (`Changed == false`, no write). `AllScopes` stores the explicit sorted list of
  the manifest's scopes. Neither flag selects no scope.
- `Upgrade`: the ID must be active and the target version higher by numeric
  comparison of the three parts (`steering_not_higher`). Without scope flags the
  current scopes are kept; one that the target does not declare is
  `steering_scope_unknown`.

Neither function creates, replaces or removes any file other than `pins.json`.

### Resolve and view (`resolve.go`, `view.go`)

```go
func Resolve(ctx context.Context, s *vault.Store, phase string) (contract.SteeringResolved, error)

type View struct{}
func (View) Resolved(ctx context.Context, s *vault.Store) (contract.SteeringResolved, error)
func (View) Installed(ctx context.Context, s *vault.Store, path string) (contract.SteeringDocument, bool, error)
var _ contract.SteeringView = View{}
```

`Resolve` reads `pins.json` once; its SHA-256 is `PinsRevision`. No file gives
the empty list (`PinsRevision == ""`, empty non-nil slices, `Filter.Phase` nil).
`phase` is `""` or one of `contract.CanonicalPhases()`. Order and selection are
those of FD-014 revision 1, section 5: packages by ID, documents in manifest
order, a document listed when it is unscoped or shares a scope with the pin.
`Ref` is `steering:<id>@<version>#<document>`; `Path` is
`contract.SteeringPrefix + id + "/" + version + "/" + path`. Every slice is
non-nil so that JSON never holds `null` for a list.

Checks per pin, all findings collected, any finding fails the call with
`*contract.PreconditionError`:

| Rule ID | Finding |
|---------|---------|
| `steering_not_installed` | no receipt for the pinned version |
| `steering_pin_mismatch` | receipt ID, version, `package_digest` or `archive_sha256` differs from the pin; a pin scope the manifest does not declare |
| `steering_modified` | manifest bytes do not hash to `package_digest`, the manifest fails `ParseManifest` or names another ID or version, or a listed document is missing or differs in size or SHA-256 |

`View.Resolved` is `Resolve(ctx, s, "")`.

`View.Installed(path)`: the path must be
`contract.SteeringPrefix + <id>/<version>/<rel>` with a valid ID, version and
package path. Returns `ok == false` and no error when the shape is wrong, the
version has no receipt, or `rel` is not a `documents[].path` of that manifest.
Returns a `precondition_failed` error (`steering_modified`) when the receipt
exists but the manifest does not hash to the receipt's `package_digest`, or the
document's bytes differ from the manifest. Otherwise it returns the document as
that version's manifest describes it: the exact path asked for, with the
package, version, document ID, phases, scopes, size, SHA-256 and
`package_digest` of that version. It does not read `pins.json`.

### CLI (`cmd/forgia/cmd/steering.go`)

| Command | Result object with `--json` |
|---------|-----------------------------|
| `forgia steering install <zip> --sha256 <hex>` | `id`, `version`, `package_digest`, `archive_sha256`, `archive_size`, `files`, `installed` |
| `forgia steering activate <id>@<version> [--scope S]... [--all-scopes] [--expected-revision R]` | `id`, `version`, `package_digest`, `archive_sha256`, `scopes`, `pins_revision`, `changed` |
| `forgia steering upgrade <id> --to <version> [--scope S]... [--all-scopes] [--expected-revision R]` | the same, plus `from_version` |
| `forgia steering resolve [--phase P]` | the resolved list |

All use `openSurface`, `jsonFlag`, `emitResult` and `emitError` unchanged, so
output is `{"ok":true,"result":…}` on one canonical line and exit codes are the
existing ones: 1 for `precondition_failed`, 2 for usage (missing `--sha256`,
both scope flags, bad `id@version`), 3 for `conflict`, 4 for policy and I/O.
`install` reads the ZIP with `os.Open` on a regular file and stops at
`MaxArchiveBytes + 1`. Text output is a short summary per command.

### Wiring, for the integration owner (not this SDD)

```go
// cmd/forgia/cmd/derived.go, after contract.NewEnv(...)
env.Steering = steering.View{}
// internal/mcp/vault_derived.go, after contract.NewEnv(...)
p.envVal.Steering = steering.View{}
```

Also theirs: `./internal/steering/...` and `FD014` in the Go 1.27.4 CI subset,
the import-graph line in `CONTRIBUTING.md`, schema publication, release notes.

## Constraints

- Import only `contract`, `guardrails`, `vault` and the standard library. No
  `net/http`, no `os/exec`, no new module dependency.
- All vault I/O goes through `vault.Store` and `vault.Tx`. No direct `os` call
  on a vault path.
- Nothing is returned or written from a package that failed a rule. No fallback
  to an unverified file, a default version or a partial list.
- Error messages and issues never contain file content or absolute paths.
- No clock, host name or random value in any stored file or result.
- English text. No mention of removed commands.

- An install retry may remove only the vault store’s own reserved temp files
  in the exact incomplete target directories, under the same vault lock. It
  must preserve every other existing file. If an injected failure is after
  the receipt has been linked, the version can be complete and valid. Test
  the state by verifying the receipt and bytes, and then retry without writes.
- `Installed` validates the receipt and manifest identities against the
  package and version components of the requested path. Its document lookup
  must preserve that exact identity and path.
- Refuse a non-regular local ZIP input before reading it and bound all reads.
- Go 1.25.14 is the Workbench acceptance toolchain. The Go 1.27.4 check is
  additional CI coverage when available. Run targeted development tests in
  this worktree and one full uncached suite on the joined candidate.

## Best Practices

- Follow `internal/archive/zipread.go` for the order of ZIP checks and the
  wording of rule messages; do not import it.
- One file per concern, as listed under Interfaces; table tests with one case
  per rule ID.
- Build test ZIPs with `archive/zip` in store mode; add one deflate case built
  by the running toolchain. Commit no deflate bytes.
- Compare vault states in tests by a digest of the whole tree, as
  `treeDigestOf` in `tests/fd012_compat_test.go` does.

## Test Requirements

Tests build their ZIPs in test code. The only binary fixture is the PCB ZIP,
copied byte-identical and checked against its digest.

| # | Test | Shows | Tied to |
|---|------|-------|---------|
| T1 | `TestReadPackageRejects` (table, one case per rule ID above) | each refusal and its rule ID | `TestHostilePacksRejectedWithRuleIDs`, `TestMemberNameRules`, `TestCaseCollisions` in `internal/archive` |
| T2 | `TestParseManifestRules` | strictness: unknown member, duplicate key, non-canonical bytes, each field rule | `contract.ParseStrict`, `contract.Canonical` |
| T3 | `TestInstallWritesReceiptLast` | tree equals the package; receipt bytes are deterministic | `Tx.Create`, `Tx.CreateStream` |
| T4 | `TestInstallInterruptedThenCompleted` (each of `create.after_link`, `create_stream.after_temp_write`, `create_stream.after_publish`, `mkdir.after_component`) | no receipt after the fault; second run completes; temp files gone | store fault points; `TestFailedExtractionLeavesNothing` |
| T5 | `TestInstallNeverOverwrites` | a different file at a target path: `conflict`, vault byte-identical; same `id@version` with other content: `conflict` | `Tx.Create` no-replace |
| T6 | `TestInstallPolicyDeniedBeforeWrite` | a deny rule on one member path: `policy_denied`, nothing created | `TestExtractPolicyDeniedBeforeAnythingIsCreated` |
| T7 | `TestActivateAndUpgradeAtomic` | a fault at `create.after_link` (first pin) and at `replace.after_rename` (later pins) leaves a complete old or new file, never a mix; stale `ExpectedRevision` is `conflict`; identical activate writes nothing; a target that fails verification changes nothing | `Tx.Replace` |
| T8 | `TestUpgradeKeepsPriorVersion` | after activate and upgrade every file of every installed version is byte-identical; scopes kept; unknown scope and non-higher version refused | probe P3 of the checkpoint |
| T9 | `TestResolveGoldens` | unfiltered, `implement` and empty lists equal goldens; two calls are byte-equal; no `null` list; a read creates nothing | revision 1 fixtures |
| T10 | `TestResolveFailsClosed` (table per rule ID) | missing receipt, pin against receipt in each digest, edited manifest, edited, missing or oversized guide: error, no list | `Store.HashFile` |
| T11 | `TestViewAgainstContract` | `contract.ValidateSteeringResolved(View.Resolved)` has no issue; `contract.SteeringDrift` with `View{}` gives same, verify-changed and rebind on real trees, and unknown after an edit | `internal/contract/steering.go` |
| T12 | `TestViewInstalledHistorical` | a guide of a version that is installed but no longer pinned is described from its own manifest; examples, `steering.json`, unknown versions give `ok == false`; an edited historical guide is an error | `contract.SteeringView` |
| T13 | `TestSteeringCLI` (in-process) | JSON shape and exit code 0, 1, 2, 3, 4 per command | `exitCodeFor`, `emitError` |
| T14 | `TestFD014PCBEndToEnd` (built binary) | the PCB asset has its pinned digest; install with it, activate `--all-scopes`, resolve 16 documents, `package_digest` `650c66c8344fdd1665453402dcf0687958754256e42d1e1649bb146bdd615dbe`; a test-built 0.1.1 that changes only the verify-only guide `bench-bring-up` installs and upgrades; the resolved list then differs in that one document and the package entry; the 0.1.0 tree is byte-identical; a contract created before the upgrade validates as not stale | `buildForgia`, `runForgia` |
| T15 | `TestFD014NoSteeringUnchanged` | `status` and `validate` output on the `fd012-compat` fixtures is byte-equal before and after the feature exists | `TestFD012Compatibility` |

## Acceptance Criteria

Gates, in order. Each names who passes it.

| Gate | Condition | Owner |
|------|-----------|-------|
| G1 | FD-014 revision 2 approved by a reviewer independent of its author. **Passed**, see the parent note | codex-coordinator |
| G2 | `forgia validate FD-014` exits 0 and an independent review of this exact file is recorded before any product code | coordinator and reviewer |
| B1 | The two pinned inputs have their SHA-256. **Met** when this SDD was written | integration owner |
| A1 | T1 to T15 pass with `go test -count=1 ./internal/steering/... ./cmd/... ./tests -run 'FD014\|FD012'` on Go 1.25.14 | Packages stream |
| A2 | `go test -count=1 ./internal/steering/...` and `./tests -run FD014` pass on Go 1.27.4 | Packages stream |
| A3 | `go vet ./...`, `scripts/check-removed-commands.sh` and the full suite `go test -count=1 ./...` pass; the cache is never used for this gate | Packages stream |
| A4 | The change against the base consists only of the paths of Scope; `internal/contract/steering.go` still has its pinned SHA-256 | independent code reviewer |
| I1 | With both streams joined: wiring set, shared files updated, and the PCB asset plus the controlled verify-only upgrade pass against the joined binary, including the FD-015 recheck case | integration owner |

No gate depends on rollback, removal or a remote catalog.

## Context

- The pinned Contracts file builds on `c544e1e` with no other change (checked
  on a scratch export, and in this worktree after it was placed).
  `contract.Env.Steering` is not in this worktree and is needed only for I1.
- The PCB ZIP was checked with a script against the rules above: 41 stored
  members, sorted after the manifest, no comment, canonical manifest with
  trailing newline, all 40 other members declared with matching size and
  SHA-256, all names valid. No Forgia code has read it yet.
- Store primitives used exist at `c544e1e`: `WithLock`, `Create`,
  `CreateStream`, `Replace`, `RemoveTemps`, `HashFile`, `ReadFile`, `CheckRead`,
  `Policy`.

## Escalation and out of scope

Stop and report to the coordinator, without working around it, when:

- an existing gate requires an edit to a shared file other than the five
  `coverage.json` keys;
- a store primitive is missing or needs a change in `internal/vault`;
- a pinned input no longer has its SHA-256, or the code would need a change
  in `internal/contract/steering.go`;
- the PCB ZIP fails a rule (the rule is not relaxed to fit the file).

Out of scope: everything listed under Boundaries of the FD.

## Constitution Check

- Spec first: no code before G2.
- Fail closed, no silent fallback: every refusal has a rule ID and leaves the
  vault unchanged; resolution never returns a partial list.
- Deny policy is absolute: checked before the first write and again by every
  store call.
- Tests for every change: T1 to T15.

---

## Work Log

> Mandatory. Filled during and after execution.

### Agent

Claude Fable 5.2 as `packages-stream`, sole writer in the worktree
`/srv/agents/workspaces/forgia-092-packages` (branch
`work/forgia-092-packages`, base `c544e1e`), on 2026-12-30. Executed from this
SDD at SHA-256
`bf955803a0ce1e1828ccb6cd8f55f25ac3efd0acfde77287a51dec40f9020759` (the reviewed
file before this Work Log was filled). Nothing was committed, pushed or
released. Not accepted: the code review and the gates below are open.

### Decisions

1. **Errors reuse existing types.** A refused package or a failed check is a
   `*contract.PreconditionError` with one `contract.Issue` per finding, so the
   CLI prints `details[].rule` through the unchanged `emitError`. Conflicts and
   policy refusals are `*vault.Error` with the rule ID at the start of the
   message (`steering_target_exists`, `steering_version_conflict`,
   `steering_pins_changed`, `steering_policy_denied`).
2. **Rule IDs beyond the tables above:** `steering_not_active`,
   `steering_already_active` (repair `forgia steering upgrade`),
   `steering_too_many`, `steering_pins_changed`. All manifest findings carry the
   one rule `steering_manifest_invalid` with a JSON pointer.
3. **File and ancestor conflict (coordinator review note).** `ParseManifest`
   refuses a manifest in which one listed path lies below another listed path
   or below `steering.json`, compared without regard to case. `ReadPackage`
   therefore refuses the package, and no install can start and then fail at a
   directory that cannot be created. Regression test:
   `TestFileAncestorConflictRefused` (five pairs, including
   `examples/node` with `examples/node/data.md` and a case-folded pair).
4. **Install order.** Under the lock: policy, receipt, target conflicts (all
   read-only), then `Tx.Mkdir` of the version directory, `Tx.RemoveTemps` only
   in the directories of this version's own files, manifest, members, receipt.
   The receipt directory `<id>/` is shared by versions and is not cleaned.
5. **Fault after the receipt was linked** (Constraints note): the version is
   then complete. The retry verifies receipt and bytes, returns
   `installed == false` and writes nothing; a store temp file can remain beside
   the receipt.
6. **Resolution checks what it returns.** A file of a pinned version that is
   not listed (an example, or a guide of a scope the pin does not select) does
   not block `resolve`. `activate` and `upgrade` verify every file, so such an
   edit blocks a new pin of that version.
7. **`Installed`** returns `ok == false` for a path that is not a document of
   an installed version, and a `steering_modified` error when a receipt exists
   but names another identity, the manifest does not hash to the receipt, or
   the guide bytes differ.
8. **Local ZIP input.** `os.Stat` must report a regular file before the file
   is opened; the opened file must be the same regular file; the read stops at
   `MaxArchiveBytes + 1`. A symlink to a regular file is accepted.
9. **Same content in another ZIP** is "already installed"; the receipt keeps
   the archive digest of the first install.
10. **No JSON Schema file was added.** Manifest, receipt and pins are checked
    by strict Go code over `contract.ParseStrict` plus the canonical-form rule.

### Scope notes

- **Open escalation, not worked around.** The existing gate
  `TestFD012CompatibilityCLIReadsMatchGoldens/help-root` fails in this
  worktree: the root help now lists `steering`, and the test drops only the
  new commands it names (`contract`, `lifecycle`, `attempt`, `sdd`,
  `archive`). The fix is one line in `tests/fd012_compat_test.go` (add
  `|| f[0] == "steering"` to that list, line 253). That file is outside the
  Scope of this SDD, so it was not edited. In a scratch copy of the worktree
  with exactly that line changed, the run
  `go test -count=1 ./tests -run 'FD014|TestFD012Docs|TestFD012Compatibility|TestFD012ExitCodeTable'`
  passes.
- Files changed are exactly the paths of Scope. `internal/contract/steering.go`
  and `activation-input/pcb-steering-0.1.0.zip` still have their pinned SHA-256.
- T15 checks that reads on the `fd012-compat` fixtures change nothing and that
  `status` prints the same before and after a `steering resolve`. Byte equality
  with the v0.8.0 goldens is the existing `TestFD012Compatibility*`, which
  passes apart from the `help-root` case above.

### Output

Product file manifest, frozen for handoff (25 files; SHA-256 of the
list in `sha256sum` format, sorted by path:
`b5efb1811684c6c16f791f64c0febfcf30d74e9628a84274955c65be02e56f1e`):

| Path | SHA-256 |
|------|---------|
| `cmd/forgia/cmd/steering.go` | `d4d2e0e845d6f4d0384c483a0c72b939b69b07d7a88754e6fc6f948888932148` |
| `cmd/forgia/cmd/steering_test.go` | `68bbf49eeb8f298972a3b6dec45a4c917e789445ca66dba1461634078a2e6fa1` |
| `docs-site/content/docs/2.cli/14.steering.md` | `123d754470bd75bb2885390010ce74fedb43585ee85a89957129de69884625b8` |
| `internal/steering/fixtures_test.go` | `cf9d7a5218c3209f13c0aa7de07cd194c86e3789a22cc1a05b303f6abeef707c` |
| `internal/steering/install.go` | `bceb933f0f28aa4b32876ca470472dd0dc1bdcf30abe05ebe8efde4c8d341723` |
| `internal/steering/install_test.go` | `d2a2c5ec9e26525201e6827ecb9e1406064fb09c077654bd4255548f3734bb31` |
| `internal/steering/limits.go` | `6b4fd707be32448e76472d2da59fad6a81f93261627f53aa81650cec55ff9206` |
| `internal/steering/manifest.go` | `5cb6d806074311e25a3f838f4dddeae8bb4a22de636c966b192bc808f5b43897` |
| `internal/steering/package_test.go` | `133a0637c22eaee48df5bfc31f4bd48b15cd12978904e52c51a66c3cc01427e2` |
| `internal/steering/pins.go` | `8c9e43d7f7ec96f3774b19a70759d595a257091cdec230c773b55d9e016b5eaf` |
| `internal/steering/resolve.go` | `609ed397e2f25fb7e4b347f03df73607820f2ede83183a911a0b93ed748edff1` |
| `internal/steering/resolve_test.go` | `b0ba367233a36a7ce378c3f56a70cc9a7abe8275a5d04f619872a221dc186937` |
| `internal/steering/testdata/pcb-example-1.0.0/examples/sdd-excerpt.md` | `23c6265c80bdf653099c435c39d43e4310dce7cb11c5e86a71edf188063833b9` |
| `internal/steering/testdata/pcb-example-1.0.0/guides/cad/layout-rules.md` | `75d43d5d536d24521823b1925120eb3becc55385e89b885a9deadedd43fb494e` |
| `internal/steering/testdata/pcb-example-1.0.0/guides/cad/review-checklist.md` | `eb14d6a07110deb21312d8c5eb13cd27233c820eac9768a894c8ac66c95247c6` |
| `internal/steering/testdata/pcb-example-1.0.0/guides/fabrication/panel-notes.md` | `c66a36481df7ccc87f3a835bbb426e89d0651b0e05ed637d4cc37293bc9bdf5d` |
| `internal/steering/testdata/pcb-example-1.0.0/guides/firmware/pin-map.md` | `5a2395452dcbe354a16598b101fceacf55903801919054610473470a036d27bc` |
| `internal/steering/testdata/resolved.empty.json` | `5aa69fa63603b9fa3b2d55cb5ade2b0bc431bfccc247e5c3b9db2d72c93ca2cb` |
| `internal/steering/testdata/resolved.implement.json` | `dfdf4d4c1b30699e96e82dda660e399f7fd3f9d41541779cb099fe7e7ec6d35b` |
| `internal/steering/testdata/resolved.json` | `bd59c0f33e099a3c342bac36ed05c5283c6d0cb88498a018932559b84b4195fb` |
| `internal/steering/view.go` | `d15dfb1f9f0e1c2903f72d35f71c6184ab6691b553f81d6632de68e9a520344c` |
| `internal/steering/zipread.go` | `325c6adcef1c8cf19ad2b47232b20d1b213babfc80332ac13f215ba7b324bfdd` |
| `tests/fd014_steering_test.go` | `ffd45ed46255ddca02903afb1e3293f602ef0506afc7a7d67d3a8c28b9b82c91` |
| `tests/testdata/fd012-docs/coverage.json` | `84193f823c621304cf3606177212d97f0ad2de93452e06e619d94efd7a48b5cb` |
| `tests/testdata/fd014-steering/pcb-steering-0.1.0.zip` | `343df38c8513ae6c708ecea36d27fa0329acf2f15c5dcdb472e3ea89dbd8c01b` |

`tests/testdata/fd012-docs/coverage.json` is the one existing file edited
(15 lines added: five keys). Every other path is new.
`tests/testdata/fd014-steering/pcb-steering-0.1.0.zip` is the byte-identical
copy of the pinned PCB input.

### Evidence

Go 1.25.14 linux/amd64, all runs with `-count=1`, on the frozen files.

| Command | Result |
|---------|--------|
| `go test -count=1 ./internal/steering/...` | `ok github.com/forgia-labs/forgia/internal/steering 5.275s` (119 passing tests and subtests) |
| `go test -count=1 ./cmd/...` | `ok github.com/forgia-labs/forgia/cmd/forgia 0.099s`, `ok github.com/forgia-labs/forgia/cmd/forgia/cmd 47.438s` |
| `go test -count=1 ./tests -run 'FD014\|TestFD012Docs\|TestFD012ExitCodeTable'` | `ok github.com/forgia-labs/forgia/tests 7.699s` |
| `go test -count=1 ./tests -run 'TestFD012Compatibility'` | **FAIL**: only `TestFD012CompatibilityCLIReadsMatchGoldens/help-root` (see Scope notes) |
| `go test -count=30 ./tests -run TestFD014NoSteeringUnchanged`, `go test -count=3 ./tests -run TestFD014PCBEndToEnd` | `ok` both |
| `go vet ./...` | exit 0 |
| `bash scripts/check-removed-commands.sh` | `removed-commands gate: ok` |
| `gofmt -l` on the new Go files | no output |

Not run here, by the coordinator's instruction or for lack of the toolchain:
the full suite `go test -count=1 ./...` (A3; one run on the joined candidate),
the other `FD012` tests of A1, and Go 1.27.4 (A2; not installed on Workbench).

Real PCB input, built binary (also `TestFD014PCBEndToEnd`): install of
`pcb-steering-0.1.0.zip` with `--sha256 343df38c…c01b` gives 41 files and
package digest `650c66c8…5dbe`; `activate --all-scopes` selects 9 scopes;
`resolve` lists 16 documents and is byte-equal on a second call. A 0.1.1 that
changes only the verify-only guide `bench-bring-up` installs and upgrades; the
resolved list then differs in that one document; the 0.1.0 tree and receipt are
byte-identical; an FD contract that pinned the 0.1.0 guide before the upgrade
validates with `stale: false`, `valid: true` and the same contract revision.
A 0.1.1 ZIP built with a different tool (Python `zipfile`) was accepted the
same way.

The resolved-list goldens (`internal/steering/testdata/resolved*.json`) equal
the revision 1 fixtures under `.forgia/fd/drafts/FD-014/fixtures/` in every
member except `pins_revision`, which differs because a pin now also records
`archive_sha256`.

### Test map

| # | Test |
|---|------|
| T1 | `TestReadPackageRejects` (37 refusals, each with its rule ID, plus one accepted deflated package), `TestFileAncestorConflictRefused` |
| T2 | `TestParseManifestRules` (37 refused forms, 3 accepted), `TestValidPackagePathAndVersions` |
| T3 | `TestInstallWritesReceiptLast` |
| T4 | `TestInstallInterruptedThenCompleted` (every fault position, from an empty vault and with a user file in the target directory; all four fault points reached) |
| T5 | `TestInstallNeverOverwrites` (7 cases) |
| T6 | `TestInstallPolicyDeniedBeforeWrite` (read and write deny) |
| T7 | `TestActivateAndUpgradeAtomic` |
| T8 | `TestUpgradeKeepsPriorVersion` |
| T9 | `TestResolveGoldens` |
| T10 | `TestResolveFailsClosed` (14 breakages, plus two behavior cases) |
| T11 | `TestViewAgainstContract` (`same`, `verify-changed`, `rebind`, unknown with the real view) |
| T12 | `TestViewInstalledHistorical` |
| T13 | `TestSteeringCLI` (exit codes 0, 1, 2, 3, 4) |
| T14 | `TestFD014PCBEndToEnd` |
| T15 | `TestFD014NoSteeringUnchanged` |

### Limits

- Mutations need the platforms the vault store supports for them (the store
  refuses elsewhere); reads work everywhere.
- A receipt detects later edits of an installed version. It does not prove who
  published the package; the expected archive digest comes from the user.
- No command removes, repairs or rolls back; an incomplete version is
  completed by running the same install again.
- `contract.Env.Steering` is not set anywhere in this worktree: the view is
  implemented and tested against `contract.SteeringDrift`, and the wiring is
  the integration owner's step (gate I1).

### Retrospective

The store primitives were sufficient; no change to `internal/vault` or
`internal/contract` was needed. The one surprise was the frozen root-help
golden, which names new commands in test code rather than in data; it should
have been listed in Scope next to `coverage.json`.

### Joined integration acceptance

2026-12-30. Accepted locally by the Zimacorp coordinator after independent
technical review and verification of the full Go suite and real PCB run.

The joined checkout passed A1 to A4 and I1. The root help compatibility gate ignores only the newly added steering command line. The selected guide digests and preserved installed bytes were verified with the actual PCB archive and its one-guide upgrade.

Final product source manifest `7bee8792ac2a23b2ff94d0045f926ea3f27be251c310451c2ed91a7b5fb4004c`. Full receipts and the
known receipt-only status limitation are recorded in
`.forgia/fd/_proposals/activation/PCB-JOIN-ACCEPTANCE.md`. The previous
Work Log remains the historical record of the individual handoff.
