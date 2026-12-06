---
id: FD-pa1
title: Paired fixture feature
schema: forgia.fd/v1
---
# FD-pa1: Paired fixture feature

Static paired feature of the compatibility fixture.

<!-- forgia:generated goal -->
## Goal

Exercise paired listing next to legacy items.
<!-- forgia:end goal -->

<!-- forgia:generated scope -->
## Scope

Includes:
- paired fixture

Excludes:
- everything else
<!-- forgia:end scope -->

<!-- forgia:generated permissions -->
## Permissions

Write:
- `internal/pa1/**`

Forbidden:
- `internal/pa1/secret/**`
<!-- forgia:end permissions -->

<!-- forgia:generated guidelines -->
## Guidelines

- `.forgia/constitution.md`: applies `all`, sha256 `e830a83cb79fe34fd65a846d11e688a766ec9cf48d1efe1a9ae92f6531613b26`
<!-- forgia:end guidelines -->

<!-- forgia:generated inputs -->
## Pinned inputs

- `file:.forgia/constitution.md`: sha256 `e830a83cb79fe34fd65a846d11e688a766ec9cf48d1efe1a9ae92f6531613b26`
<!-- forgia:end inputs -->

<!-- forgia:generated interfaces -->
## Interfaces

- `pa1.Thing` (provides): A thing.
<!-- forgia:end interfaces -->

<!-- forgia:generated planned_sdds -->
## Planned SDDs

- `SDD-001`: Thing
<!-- forgia:end planned_sdds -->

<!-- forgia:generated acceptance -->
## Acceptance

- `AC-1` (test): It lists.
<!-- forgia:end acceptance -->
