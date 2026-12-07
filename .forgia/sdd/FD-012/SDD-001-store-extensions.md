---
id: "SDD-001"
fd: "FD-012"
title: "Vault store extensions for paired contracts, records and archives"
status: done
revision: 2
fd_revision: 4
agent: ""
assigned_to: ""
created: "2026-12-05"
started: ""
completed: "2026-12-05"
tags: [go, vault, storage, concurrency, fault-injection]
---

# SDD-001: Vault store extensions for paired contracts, records and archives

> Parent FD: [[FD-012]], revision 4, Gate 1 PASS WITH NOTES by an independent
> Claude Sonnet reviewer (AI). Reviewed FD content SHA-256:
> `037a804644127cb23c0e5cc78431dd9de42b6b6b3f3c21a56e6a5906dc64779d`.

## Scope

Add the storage primitives that FD-012 section 8 ("Store extensions") requires,
to `internal/vault`, with the same guarantees as the existing `Tx.Create` and
`Tx.Replace`: root binding through `os.Root`, no symlink components, the deny
policy reloaded and checked for read **and** write on every mutation (and for
read on every read), fsync of written files, read-back verification, typed
`*vault.Error` codes, and no change to existing behavior.

This SDD adds primitives only. It does not create any FD-012 file layout,
schema, contract, record, archive or command. Later SDDs call these primitives.

Owned files:

- `internal/vault/store_ext.go` (new): the primitives below.
- `internal/vault/store_fault.go` (new): the fault-injection seam.
- `internal/vault/store_named_lock.go` (new): `WithNamedLock`.
- `internal/vault/store_ext_test.go`, `internal/vault/store_named_lock_test.go`
  (with its own `TestNamedLockHelperProcess` re-exec helper; do not edit
  `store_test.go`), `internal/vault/store_platform_test.go` (new tests).
- Minimal, behavior-preserving refactors inside `internal/vault/store.go` that
  are needed to share code (for example extracting the lock-acquisition loop
  used by `WithLock` so `WithNamedLock` reuses it). Existing exported
  signatures and semantics must not change.
- This SDD's Work Log section only.

Out of scope: `internal/vault/document.go` listing changes (SDD-003),
`scaffold.go`, `artifacts.go`, `file_vault.go`, any package outside
`internal/vault`, `go.mod`/`go.sum`, CI, docs, the constitution, the deny policy
and every other FD/SDD.

## Interfaces

All new methods live on `*Tx` (inside `WithLock`) unless stated. All `rel`
arguments are project-relative, slash-separated and validated with the existing
`cleanRel`; all fail with the existing codes: `invalid_input` for bad
arguments, `policy_denied` for policy, `conflict` for symlink components,
non-regular targets, digest or existence mismatches, `io_error` otherwise.
Messages never contain denied content.

### Directories

```go
// Mkdir creates rel and any missing parents with mode 0o700, refusing symlink
// components and non-directory components. An existing directory is success.
// Policy: write and read checks on rel.
func (tx *Tx) Mkdir(ctx context.Context, rel string) error

// RemoveEmptyDir removes rel when it is an empty directory (not a symlink).
// A missing directory is success (idempotent). A non-empty directory is
// conflict. Policy: write check on rel.
func (tx *Tx) RemoveEmptyDir(ctx context.Context, rel string) error
```

Mode 0o700 matches what `ensureParents` and `scaffold.go` already use (v0.8
creates and verifies vault directories 0700); existing directories keep their
mode (closes note O-9; cite this in the Work Log). `Mkdir` returns conflict when
`rel` or a parent exists as a non-directory. `RemoveEmptyDir` refuses `.forgia`
itself and the project root (invalid_input); a directory containing only
`.tmp-*` files is not empty (callers run `RemoveTemps` first).

### Streaming create and reading

```go
// CreateStream publishes a new regular file (mode 0o644, like Create) without
// replacing any existing entry. It calls write with an io.Writer that streams
// into an exclusive ".tmp-<16 hex>" file next to rel, counting bytes (more
// than max payload bytes -> invalid_input, nothing published) and hashing;
// then fsyncs, compares the SHA-256 with wantSHA256 when it is non-empty
// (conflict on mismatch, nothing published), publishes with RenameNoReplace
// semantics (conflict "document already exists" when rel exists) and verifies
// by re-hashing the published file in a streaming read. On any failure before
// publication the temp file is removed (except at fault points, see below).
// Parents are created as Create does. StreamResult.Path is project-relative.
func (tx *Tx) CreateStream(ctx context.Context, rel string, max int64, wantSHA256 string, write func(io.Writer) error) (StreamResult, error)

type StreamResult struct {
	Path   string // project-relative
	Size   int64
	SHA256 string
}

// OpenRead opens a regular file for random access: read policy checked at
// open, no symlink components, the same FIFO/device protections as readRaw,
// and size <= max (larger -> invalid_input). ReadAt follows io.ReaderAt
// (io.EOF at end) and is safe for concurrent use; Size is fixed at open and
// later mutation is not detected. Usable outside WithLock. Caller closes.
func (s *Store) OpenRead(ctx context.Context, rel string, max int64) (*ReadHandle, error)

type ReadHandle struct { /* unexported fields */ }
func (h *ReadHandle) ReadAt(p []byte, off int64) (int, error)
func (h *ReadHandle) Size() int64
func (h *ReadHandle) Close() error

// HashFile returns size and SHA-256 of a regular file through the same checks
// as OpenRead (streaming, size <= max).
func (s *Store) HashFile(ctx context.Context, rel string, max int64) (StreamResult, error)
```

**Unlocked streaming for archive builds.**

```go
// CreateStreamUnlocked is CreateStream without the vault lock, allowed only
// for rel strictly below ".forgia/archive/tmp/" (after cleanRel; at least one
// component after "tmp/"), and only while the caller holds the archive named
// lock: it must be called with the context passed to fn by
// WithNamedLock(".forgia/archive/.archive.lock") on this Store or on a Store
// derived from it with WithFaultHook (same root binding); otherwise invalid_input. It performs itself every check
// WithLock and Tx do: State (vault present, valid policy), verifyRoot, the
// unsupported-platform check, read and write policy checks before writing and
// again immediately before publication, noSymlinks, ensureParents.
func (s *Store) CreateStreamUnlocked(ctx context.Context, rel string, max int64, wantSHA256 string, write func(io.Writer) error) (StreamResult, error)
```

The "held named lock" condition is enforced with an unexported marker in the
context passed to `fn` by `WithNamedLock` (callers pass that context through).

### Removal and renames

```go
// Remove hashes the regular file rel (streaming, size <= max) and removes it
// by name only when the digest equals wantSHA256 (conflict otherwise, file
// intact). A swap between hash and unlink by a process bypassing the lock is
// an accepted limitation, as for Replace. A missing file is success only when
// allowMissing is true (otherwise invalid_input "document not found"); a
// symlink or non-directory parent is conflict even with allowMissing.
// Refuses directories and the protected names: the vault lock file, the
// archive lock file and .forgia/guardrails/deny.toml (invalid_input).
// Recovery of a partial pack in archive/tmp uses HashFile then Remove with
// the returned digest. Policy: write and read checks.
func (tx *Tx) Remove(ctx context.Context, rel, wantSHA256 string, max int64, allowMissing bool) error

// RemoveTemps removes only regular files named ".tmp-<16 lowercase hex>"
// directly inside dirRel (Forgia's own temporary files left by a crash) and
// returns their names. Anything else is untouched. Policy: write and read
// checks per file; a denied file is skipped and its name returned in
// RemoveTempsResult.Skipped.
func (tx *Tx) RemoveTemps(ctx context.Context, dirRel string) (RemoveTempsResult, error)

type RemoveTempsResult struct{ Removed, Skipped []string }

// RenameNoReplace atomically renames the regular file from to the absent path
// to, using the existing renameNoReplace helper (renameat2 RENAME_NOREPLACE on
// linux, renamex_np RENAME_EXCL on darwin) relative to the store's root
// directory handle, after cleanRel and noSymlinks on both paths and
// ensureParents for to. EEXIST -> conflict, both names unchanged. Lstat of to
// afterwards must show a regular file. from == to, or from not a regular file
// -> invalid_input. The protected names (see Remove) are refused as source or
// target. Other platforms: io_error (unsupported), no fallback.
// Policy: write and read checks on both paths.
func (tx *Tx) RenameNoReplace(ctx context.Context, from, to string) error

// RenameReplace atomically replaces the existing regular file to with the
// regular file from (rename(2)) only when the current SHA-256 of to (size <=
// max) equals wantToSHA256; on mismatch nothing changes (conflict naming the
// current digest, like Replace). Before the rename, from is chmod-ed to to's
// mode so the result keeps to's mode. Afterwards to must hash to the former
// digest of from. from == to, either not a regular file, or a protected name
// (see Remove) as source or target -> invalid_input.
// Accepted limitation: a process bypassing the lock can change to between the
// check and the rename (as for Replace). Policy: write and read checks on both.
func (tx *Tx) RenameReplace(ctx context.Context, from, to, wantToSHA256 string, max int64) error
```

### Named lock

```go
// WithNamedLock runs fn while holding an advisory flock on rel, which must be
// a name registered in this file (initially only ".forgia/archive/.archive.lock").
// It calls State (vault present, valid policy) and verifyRoot like WithLock,
// requires the parent directory to exist (invalid_input otherwise; callers
// create it with Mkdir under WithLock first), and shares the lock-file
// open/validate code of WithLock (openLock parameterized by path: exclusive
// creation 0600, regular, non-symlink, owner-only), the 10 ms polling and the
// lockWait timeout. Contention message: "<rel> is locked by another process"
// (conflict). The existing WithLock message is unchanged. fn receives a
// context carrying the held-lock marker. Lock order: named lock, then vault
// lock, never the reverse.
func (s *Store) WithNamedLock(ctx context.Context, rel string, fn func(ctx context.Context) error) error
```

`lockWait` becomes a package `var` (same 15 s value) so tests can lower it; the
cross-process test's helper child lowers it from an environment variable read
only in the test helper.

### Fault injection

```go
// FaultHook is called at named points; a non-nil error aborts the operation
// at that point and is returned to the caller. Effects already on disk remain
// (temp files, renamed or linked files, created directories), no further
// cleanup or verification runs. Deferred lock releases and file closes still
// run, which equals a crash for flock (the kernel releases it on process exit)
// and leaves the lock file in place.
type FaultHook func(point string) error

// WithFaultHook returns a derived Store sharing the same root binding and
// handles. Close on a derived Store is a no-op; only the original closes the
// handles. The default Store has no hook. No global state, no environment.
func (s *Store) WithFaultHook(hook FaultHook) *Store
```

| Fault point | State left on disk when the hook returns an error |
|---|---|
| `create.after_link` | target published, temp file still present, read-back not run |
| `replace.after_rename` | target has new bytes; read-back not run |
| `create_stream.after_temp_write` | complete fsynced `.tmp-*` file next to rel; rel absent |
| `create_stream.after_publish` | rel published; read-back hash not run |
| `remove.before_unlink` | file intact |
| `rename_no_replace.before_rename` | both unchanged |
| `rename_no_replace.after_rename` | `from` gone, `to` present; post-check not run |
| `rename_replace.before_rename` | both unchanged (mode of `from` may already be changed) |
| `rename_replace.after_rename` | `to` has new bytes, `from` gone; post-check not run |
| `mkdir.after_component` | components created so far remain |
| `named_lock.after_acquire` | lock released by defer; lock file remains; fn not run |

For `create.after_link`, the existing `Create` links first and removes the temp
file afterwards: the hook runs between link and temp removal, so the temp file
remains (recoverable with `RemoveTemps`).

### Platform

Mutations remain unix-only. On platforms where `tryLockFile` returns
`errUnsupportedPlatform`, every new mutation returns `io_error` wrapping it, as
`WithLock` does today. `OpenRead` and `HashFile` work on every platform.

## Constraints

- Go 1.25 language level; only stdlib and the existing `golang.org/x/sys`. No
  new module dependency.
- Respect CONTRIBUTING import rules: `vault` imports only `guardrails` among
  internal packages. No `init()`.
- Reuse existing helpers (`cleanRel`, `noSymlinks`, `checkMutation`,
  `ensureParents`, `writeTemp` patterns, `verifyRoot`, error constructors).
  Keep the existing temp-name prefix `.tmp-` so SDD listing keeps skipping them.
- Streaming code must never hold more than a 64 KiB buffer regardless of file
  size.
- No behavior change for existing callers: the full existing suite must pass
  unchanged.

## Best Practices

- Context as first parameter; honor cancellation between chunks in streaming
  loops.
- Wrap errors with `%w` inside `*vault.Error`; never include file contents.
- Every exported item has a doc comment stating policy checks, idempotency and
  crash behavior.

## Test Requirements

| Level | Required behavior |
|---|---|
| Unit | Each primitive: success path; policy deny (read and write separately) with no change on disk; modes asserted with `fi.Mode().Perm()` after setting `syscall.Umask(0o022)` in the test (restored afterwards, tests in this file not parallel); symlink component and symlinked target refused; non-regular target refused; bad `rel` refused. |
| Unit | `CreateStream`: exact size limit (max ok, max+1 refused and nothing published); wrong digest refused, nothing published; empty `wantSHA256` accepted and digest returned; existing target conflict; read-back verified; mode 0644; memory bound: call `runtime.GC()` and read `HeapAlloc` as baseline, write 256 MiB through the callback in 32 KiB chunks sampling `HeapAlloc` every 8 MiB inside the callback; the peak minus baseline stays below 8 MiB. |
| Unit | `CreateStreamUnlocked`: refused outside `.forgia/archive/tmp/<x>`, refused without the held-lock context, all policy/State checks applied. |
| Unit | `RemoveTemps` removes only `.tmp-<16 hex>` regular files. |
| Unit | `Remove`: digest mismatch keeps the file; `allowMissing` semantics. |
| Unit | `RenameNoReplace`: target exists → conflict, both intact; cross-directory move; `from == to`; non-regular source. |
| Unit | `RenameReplace`: digest mismatch → conflict and both files unchanged; success swaps content and keeps `to`'s mode; `from == to`. |
| Unit | `Remove`: refused targets (directory, lock files, deny.toml); `allowMissing` with symlinked parent → conflict. |
| Unit | `Mkdir`/`RemoveEmptyDir`: idempotency, non-empty refusal, modes. |
| Unit | `WithNamedLock`: unknown name refused; missing parent refused; contention between two goroutines and two processes (own `TestNamedLockHelperProcess`) yields exactly one holder at a time and `conflict` after a lowered `lockWait`; named lock then vault lock nest without deadlock; `WithLock` message unchanged. |
| Unit | Fault hook: derived Store `Close` is a no-op; the original still works after the derived one is closed. |
| Unit | Fault hook: for every listed point, the on-disk state after the injected error matches the documented crash state, and a subsequent normal call behaves correctly (for example `CreateStream` retried after `after_link` reports conflict and the existing file has the expected digest). |
| Unit | `store_platform_test.go`: on the host (unix) every new mutation succeeds on a valid vault, and the unsupported error constant is returned by the stub functions when called directly through a build-tagged `!unix` test file compiled by the cross-vet. |
| Build | `GOOS=windows go vet ./internal/vault/`, `GOOS=linux go vet ./internal/vault/` and `GOOS=darwin go vet ./internal/vault/` succeed (run as commands, not from inside `go test`); the stub returns unsupported for every new mutation by construction (reviewed in code). |
| Regression | `go test ./...` passes unchanged on Go 1.25.14; `go test ./internal/vault/` passes on Go 1.27.4; `go vet ./...` clean. |

Run all tests with temp directories only; never write into the repository.

## Acceptance Criteria

- [ ] AC-1: every primitive in Interfaces exists with the documented signature,
  policy checks, error codes and doc comments.
- [ ] AC-2: all Test Requirements rows pass; `go test -coverprofile=c.out
  ./internal/vault/ && go tool cover -func=c.out` shows at least 85% for
  `store_ext.go` and `store_named_lock.go`.
- [ ] AC-3: no exported signature or behavior of existing `internal/vault` API
  changed; full suite green on Go 1.25.14; vault package green on 1.27.4.
- [ ] AC-4: no file outside the owned list changed (`git diff --stat` against
  the base); `go.mod` and `go.sum` unchanged.
- [ ] AC-6: the three `GOOS` vet commands succeed. Toolchains: Go 1.25.14 from
  mise, Go 1.27.4 as installed by the coordinator (`/opt/homebrew/bin/go`).
- [ ] AC-5: fault points and crash states are documented and tested one by one.

## Context

- [ ] `internal/vault/store.go` (existing Store, Tx, lock, temp, read-back)
- [ ] `internal/vault/store_errors.go`
- [ ] `internal/vault/store_lock_unix.go`
- [ ] `internal/vault/store_lock_other.go`
- [ ] `internal/vault/store_test.go` (helpers, `TestHelperProcess`)
- [ ] `internal/vault/store_review_test.go`
- [ ] `.forgia/fd/FD-012-contracts-results-archive.md` (section 8, "Store extensions")
- [ ] `CONTRIBUTING.md` (package rules, conventions)

## Escalation and out of scope

- If a primitive cannot be implemented with the stated guarantees on darwin and
  linux using stdlib and `golang.org/x/sys`, stop and report to the coordinator
  (route: designer) instead of weakening a guarantee.
- If an existing test must change, stop and report (route: designer).
- Limits: at most two correction cycles after independent review before
  escalation to the coordinator.

## Constitution Check

- [x] Approved FD revision and review provenance recorded (FD-012 r4, Gate 1).
- [ ] Tests specified for every behavior (Test Requirements).
- [ ] Fail-closed: policy and digest mismatches change nothing.
- [ ] No hardcoded secrets; no new dependency.

---

## Work Log

> Commit identifiers in this Work Log refer to the local development and audit
> history of FD-012. The public repository carries FD-012 as one release commit,
> so these identifiers are not published and have no public link.

### Agent

- Executor: Claude Code (Sonnet 5.5), implementer role
- Started: 2026-12-05, approximately 14:50Z (SDD SHA-256 verified as 79202ea6...dc9b before starting)
- Completed: 2026-12-05T15:20Z (delivery, not acceptance)

### Decisions

- Coordinator (before handoff): `HashFile`, `RemoveTemps` and `CreateStreamUnlocked` refine FD-012 section 8's primitive list without changing its guarantees (review sdd001-r2 note); lowered `lockWait` tests must not run in parallel with other lock tests (race detector).
- O-9 evidence (mode 0o700): `ensureParents` in `store.go` creates parents with `root.Mkdir(prefix, 0o700)`, and `scaffold.go` creates and verifies vault directories 0700 (`TestInitCreatesPrivateVaultAndRepeatIsByteStable` asserts `.forgia` is 0700). `Mkdir` uses the same mode, never chmods existing directories (`TestMkdir` asserts an existing 0755 directory keeps its mode), and `CreateStream` parents inherit `ensureParents`.
- `lockWait` is now a package `var` (15 s). The lock polling loop was extracted from `WithLock` into `acquireLock(ctx, rel, busy, what)`, and `openLock` takes the path. `WithLock` messages are unchanged ("vault is locked by another writer", "acquire vault lock", "release vault lock", "close lock"); `TestWithLockMessageUnchanged` pins the conflict message. `Store` gained `hook` and `derived` fields; `Close` returns nil on a derived store. `Create` and `Replace` gained the `create.after_link` and `replace.after_rename` fault calls (no hook means no behavior change). `gofmt -w` also removed one pre-existing blank line in the `const` block of `store.go`.
- Held-lock marker: `WithNamedLock` passes `context.WithValue(ctx, heldLockKey{}, heldLock{root: s.root, rel})` to fn. `CreateStreamUnlocked` accepts it only when `root` is the same `*os.Root` pointer, which derived stores share and another Store never does, and `rel` is the archive lock.
- `platformCheck()` (in `store_ext.go`) returns io_error wrapping `errUnsupportedPlatform` unless `runtime.GOOS` is darwin or linux. Every new mutation calls it (on unix hosts other than darwin and linux `renameNoReplace` is a stub, so the primitives that publish refuse consistently). The `!unix` test file calls the stubs `tryLockFile`, `unlockFile`, `renameNoReplace` and `platformCheck` directly. Non-mutating `OpenRead`/`HashFile` work everywhere.
- `CreateStream` publishes with `renameNoReplace(s.dir.Fd(), tmp, rel)` (atomic, EEXIST maps to conflict "document already exists") instead of link plus unlink, so no temp remains after publication. Read-back is a streaming `HashFile` (policy-checked, 64 KiB buffer). The writer counts bytes and refuses before writing past `max`; an `exceeded` flag also catches callbacks that swallow the write error. Memory test: 256 MiB through 32 KiB chunks stays far below the 8 MiB heap growth bound.
- `Remove` order: cleanRel, protected names, digest syntax (64 lowercase hex, else invalid_input), platform, checkMutation, noSymlinks, Lstat (missing is success only with allowMissing; directory is invalid_input), streaming hash, digest compare (conflict), policy recheck, `remove.before_unlink`, unlink. Directories and protected names use invalid_input as the SDD states; other non-regular entries (symlink targets, FIFOs) are conflict via `noSymlinks`/`openRegular`.
- `RenameReplace` chmods `from` through an open file descriptor (`f.Chmod`) rather than `Root.Chmod`, which the Go docs note is vulnerable to a symlink swap. It hashes `to` (must equal `wantToSHA256`), hashes `from`, rechecks the policy, chmods, runs the fault point, renames, and finally re-hashes `to` against `from`'s digest.
- `RemoveTemps` returns an empty result for a missing directory and matches `^\.tmp-[0-9a-f]{16}$` on regular files only (symlinks and directories with that name are untouched). Policy is checked per file with `checkMutation`; a policy-denied file is skipped and listed, other errors abort.
- The test helpers `withUmask` and `mkfifo` live in `store_platform_test.go` (unix) with no-op counterparts in `store_platform_other_test.go` (`!unix`), so the shared `store_ext_test.go` and `store_named_lock_test.go` also vet on windows. `store_review_test.go` has a unix-only `within`, so the new tests use their own `bounded` helper. `TestNamedLockHelperProcess` reads `FORGIA_NLOCK_WAIT` only inside the test helper.
- Note on filesystems: macOS is case-insensitive, so the `RemoveTemps` test uses an uppercase name that differs in letters (`.tmp-ABCDEF0123456789`), not in case only.

### Output

- Commit: see the final commit on branch `feat/fd012-sdd001-store` (message `feat(FD-012): SDD-001 vault store extensions`).
- Files changed: `internal/vault/store.go` (refactor plus two fault calls), new `store_ext.go`, `store_fault.go`, `store_named_lock.go`, `store_ext_test.go`, `store_named_lock_test.go`, `store_platform_test.go` (`//go:build unix`), `store_platform_other_test.go` (`//go:build !unix`), and this Work Log. `go.mod`/`go.sum` unchanged.
- `gofmt -l` on the changed files: empty. (`gofmt -l internal/vault` also lists `architecture.go`, `fd.go`, `sdd.go`, which were unformatted at the base commit and are untouched.)
- `go vet ./...` (Go 1.25.14): clean.
- `go test -count=1 ./...` (Go 1.25.14): all 14 packages with tests pass; `internal/vault` had 101 top-level tests passing, 0 failing.
- `go test ./internal/vault/` (Go 1.27.4, /opt/homebrew/bin/go): ok.
- `go test -race ./internal/vault/` (Go 1.25.14): ok.
- `go test -count=5 -run 'NamedLock|Fault|Stream|Remove|Rename|Mkdir' ./internal/vault/`: ok (no flakes).
- Coverage (`go test -coverprofile=c.out ./internal/vault/`, statement-weighted per file from the profile): `store_ext.go` 86.0%, `store_named_lock.go` 89.7%, `store_fault.go` 100%; package total 79.3%. Uncovered code is defensive I/O error branches, the non-darwin/linux branch of `platformCheck`, and close/unlock error paths.
- `GOOS=windows|linux|darwin go vet ./internal/vault/`: all succeed (the windows run compiles the `!unix` test file).
- `git diff --stat ab0c0d2`: only owned files (store.go plus new files and the SDD).

### Retrospective

- The contract was implementable as written. The only judgment calls were the platform check (`runtime.GOOS`, because no new non-test file may hold build-tagged code) and where the no-op umask/fifo test helpers live.
- The macOS case-insensitive filesystem and BSD `sed` caught two test mistakes early; the umask helper must be build-tagged because `syscall.Umask` does not exist on windows.
- Unverified: behavior on Linux at runtime (only cross-vet was run), and close/unlock error branches (not injectable).

### Correction round 1 (independent review)

Changes (review `sdd001-impl-r1-review.md`):

- R1: `hashStream` refuses `max <= 0` (invalid_input), clamps the `+1` probe when `max == math.MaxInt64`; `openRegular` refuses `max <= 0`; `countWriter` compares `len(p) > max-n` (no overflow); the post-publication readback uses a floor limit of 1 so empty streams (CreateStream `max == 0`) still verify. CreateStream keeps accepting `max == 0` for an empty stream.
- N1: the held-lock marker carries an `atomic.Bool` cleared (deferred, runs before unlock) when `WithNamedLock` returns; `holdsNamedLock` requires it set.
- N3: `RenameReplace` Lstat + open + `SameFile` check on `from` before the chmod through the fd.
- N2: `protectedRel` compares with `strings.EqualFold`.
- Tests: MaxInt64 hash/Remove-wrong-digest/CreateStream, max 0/negative, case-insensitive protected names, retained ctx after WithNamedLock, symlink `from` refused with target mode unchanged. A true swap race is not constructible reliably; the symlink-present case is tested.

Checks: gofmt -l on changed files empty; `go vet ./...` clean; `go test -count=1 ./...` (1.25.14) ok; `go test -race -count=1 ./internal/vault/` (1.25.14) ok; `go test -count=1 ./internal/vault/` (1.27.4) ok; `GOOS=windows|linux|darwin go vet ./internal/vault/` ok; coverage store_ext.go 85.5%, store_named_lock.go 90.5% (statement-weighted); `git diff --stat ab0c0d2` limited to owned files.

### Coordinator acceptance — 2026-12-05

Accepted by the coordinator (Claude Opus 5.5, AI) for delivery 8eca081
plus correction 47f6c45, after an independent code review by a separate Claude
Sonnet agent (ACCEPT WITH NOTES, conditional on R1; R1 and notes N1-N3 fixed in
47f6c45 and verified by the coordinator in the diff). Coordinator rerun on
47f6c45: `go vet ./...` clean; `go test -count=1 ./...` all packages ok
(Go 1.25.14); `go test -race -count=1 ./internal/vault/` ok; `go test
./internal/vault/` ok on Go 1.27.4; `GOOS=windows|linux|darwin go vet
./internal/vault/` ok; only owned files changed; `go.mod`/`go.sum` unchanged.
Limitation: Linux runtime behavior (renameat2) is not yet executed; it is
verified by the Linux CI of the release pull request before merge. Not Gate 2
or release approval. No human signature is attributed.

