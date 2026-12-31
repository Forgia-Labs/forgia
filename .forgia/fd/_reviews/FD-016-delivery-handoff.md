# Forgia steering delivery handoff

## Accepted workflow

FD-014 and FD-015 implemented steering resolution and recheck. FD-016 added
the pinned project manifest, restore, selective upgrades and impact reporting.
Forgia shows FD-016 as complete and each of its four SDDs as finalized. The
execution and independent review receipts alongside this note identify the
binary and source files used for the 38-case PCB acceptance trial.

The full PCB package used in acceptance is a separate distribution asset.
The CLI and integration suites generate a small package locally to exercise
digest verification, scopes, history, guardrails, upgrades and restore with
independent control of its contents. The underlying Forgia implementation is
the implementation tested during acceptance.

## Follow-up design

The product owner requested versioned steering packages for shared development
rules, languages and platforms. An explicit vault migration will replace the
legacy guide directory in a migrated vault, retain custom rules and evidence,
and identify open SDDs that need refreshed bindings. The original workspace
of Forgia PCB steering bundle on Herdr Workbench is preparing the design,
including ways to compose path restrictions, context exclusions and reviewed
lessons from finalization records.

The proposed distribution layout is a shared Forgia plugins repository with
an independent version for each package. A Forgia release catalogue can pin
specific versions and asset digests. The bundled GitHub default currently
points to the Forgia product repository. Connecting a separate first-party
plugin origin and publishing the catalogue and assets are follow-up work.

Final CLI and integration suites passed on the clean snapshot without the PCB archive.
