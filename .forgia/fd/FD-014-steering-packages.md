---
id: "FD-014"
title: "Install, activate and resolve a steering package"
status: approved
revision: 2
priority: high
effort: medium
impact: high
author: "packages-stream"
assignee: ""
created: "2026-12-30"
reviewed: true
reviewer: "codex-coordinator (independent Gate 1)"
tags: [steering, packages, cli, vault]
---

<!-- Gate 1 passed for the scoped offline resolver. See the approval record in drafts/FD-014/activation-review. -->

# FD-014: Install, activate and resolve a steering package

## Problem and outcome

A project has no way to bring a set of guides into its vault as one verified
unit, to say which version is in force, or to hand the contract layer a list of
those guides that is safe to pin. FD-015 already defines the port
(`contract.SteeringView`) and reads it as nil.

After this FD a user installs a package from a local ZIP, activates one version,
upgrades to a later one, and gets a deterministic resolved list. The contract
layer reads the same list through the port, and can still check a guide of an
older installed version that an existing contract pinned.

## Approach

- **Package.** A ZIP that holds `steering.json` and exactly the files it lists.
  The manifest (`forgia.steering-package/v1`) is strict: stable package and
  document IDs, an exact `MAJOR.MINOR.PATCH` version, and per document a path,
  phases, scopes, size and SHA-256. It is canonical JSON followed by one
  newline. It declares nothing executable.
- **Two digests, kept apart.** `package_digest` is the SHA-256 of the raw
  `steering.json` bytes and identifies the content. `archive_sha256` is the
  SHA-256 of the ZIP file and identifies the transfer. Receipt and pin record
  both; the resolved list carries only `package_digest`.
- **Install.** `forgia steering install <zip> --sha256 <hex>` reads the whole
  file (bounded), checks the archive digest, the ZIP structure, the manifest and
  every member's size and SHA-256, and refuses any member the manifest does not
  list. Only then does it write, under the vault lock, to
  `.forgia/steering/<id>/<version>/`: manifest first, members by exclusive
  create with a digest check, receipt (`<id>/<version>.json`) last. A version
  without a receipt is incomplete and is never activated or resolved. Install
  never replaces or deletes a file and never changes the active set. Running the
  same install again completes an interrupted one.
- **Pins.** `.forgia/steering/pins.json` names, per active package, the exact
  version, both digests and the selected scopes. `activate` and `upgrade` verify
  the whole target version against its manifest, then write the file once
  (create, or replace bound to the revision that was read). A crash leaves the
  old set or the new one. Nothing else can change what a pin means.
- **Prior versions stay.** An upgrade changes `pins.json` only. The files of the
  earlier version are not touched, so a contract that pinned one of them still
  finds the same bytes at the same path.
- **Resolve.** `forgia steering resolve` and `steering.Resolve` return the flat
  list of revision 1 (`forgia.steering-resolved/v1`), unchanged in shape, as a
  `contract.SteeringResolved` value. Before returning, the resolver checks the
  receipt against the pin, the manifest bytes against `package_digest`, and each
  listed document's size and SHA-256 against the manifest. Any failure fails the
  whole call; a partial list is never returned.
- **Port.** `steering.View` implements `contract.SteeringView`. `Resolved` is
  the unfiltered list. `Installed(path)` describes one document of any installed
  version, current or historical, from that version's own manifest, after the
  same receipt, manifest and byte checks. `internal/steering` imports
  `contract`, `guardrails` and `vault`; `contract` never imports it.
- **Existing rules reused.** Path, size, count, ratio and duplicate rules follow
  `internal/archive/zipread.go` and its rule IDs. Every vault read and write
  goes through `vault.Store`, so the project deny policy, symlink refusal and
  the 2 MiB document limit apply unchanged.

## Boundaries

- Not in this FD: catalog files, any network request, `pack`, `inspect`, `list`,
  `show`, `verify`, `repair`, `rollback`, `deactivate`, `remove`, MCP tools,
  `status` or `doctor` lines, the planning gate, published JSON Schema files,
  and anything that executes a guide. Revision 1 keeps those proposals.
- No edit to FD-013, FD-015 or their SDDs. No change to how a contract pins,
  validates or exports guidelines.
- A vault without `.forgia/steering/` behaves exactly as today; a read never
  creates the directory.
- The trust anchor of a version that is not pinned is its receipt. The receipt
  detects later edits of that version's files; it does not authenticate the
  publisher. The expected archive digest comes from the user.
- One difference to the revision 1 fixtures: a pin entry gains
  `archive_sha256`. The resolved-list shape does not change; the example
  `pins_revision` value does, and consumers treat it as opaque.

## Ownership

| Area | Owner |
|------|-------|
| `internal/steering/**`, `cmd/forgia/cmd/steering.go`, their tests, the CLI page `2.cli/14.steering.md` and its five `coverage.json` keys | Packages stream, this worktree |
| `internal/contract/steering.go` and `contract.Env.Steering` | Contracts stream (FD-015 SDD-001); must be in the base before SDD-001 of this FD starts |
| Setting `Env.Steering = steering.View{}` in `cmd` and `mcp`, and every other shared file (schema pages and copies, docs digests and tool counts, index pages, release notes, the import-graph text in `CONTRIBUTING.md`, CI) | One integration owner: the coordinator, in its integration tree |
| The PCB package content and its ZIP | PCB stream; consumed here byte-identical, by digest |

## Acceptance criteria

1. The PCB ZIP of the PCB stream (`pcb-steering-0.1.0.zip`, SHA-256
   `343df38c8513ae6c708ecea36d27fa0329acf2f15c5dcdb472e3ea89dbd8c01b`) installs
   with the built binary, activates, and resolves to a list that
   `contract.ValidateSteeringResolved` accepts and that is byte-equal on a
   second call. Its 16 documents resolve with all scopes selected.
2. Tests show a rule ID for each refusal: wrong archive digest, oversize file,
   member or total, ratio, traversal and unsafe names, duplicate and
   case-colliding names, non-regular or encrypted entries, an undeclared or
   missing member, a size or digest mismatch, and a manifest that is not strict.
   In every case the vault is byte-identical afterwards.
3. Install never overwrites: a different file at a target path is a conflict
   and stays unchanged; the same `id@version` with other content is a conflict.
   An install interrupted at each store fault point leaves no receipt, and a
   second run completes it.
4. `activate` and `upgrade` are all-or-nothing under fault injection and under a
   stale expected revision. After an upgrade the earlier version's tree is
   byte-identical, and a contract that pinned one of its guides is not stale.
5. Resolution and `Installed` fail closed on a missing or incomplete version, a
   receipt or manifest that differs from the pin, and a changed or missing
   guide; `contract.SteeringDrift` with the real view then reports unknown.
   `Installed` describes a guide of a historical version correctly.
6. A vault without steering gives the empty list and unchanged `status` and
   `validate` output; the existing compatibility and documentation gates pass.

## Planned SDDs

One SDD: `SDD-001-steering-activation` (draft beside this file). Wiring and the
end-to-end run with the FD-015 recheck belong to the integration owner.

## Gate 1 questions

1. Is FD-014 the final number? It is still provisional.
2. Should `--sha256` stay required for `install`? Proposed: yes, because there
   is no catalog yet and no other statement of what the file should be.
3. May this worktree add the five additive `coverage.json` keys, which the
   command-coverage gate requires as soon as the command exists? The
   alternative is that the integration owner registers the command.
