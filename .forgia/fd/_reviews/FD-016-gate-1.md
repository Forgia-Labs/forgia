# Independent review of FD-016

Date 2026-12-31 Europe/Rome. Reviewer `Codex FD-016 independent reviewer`.

Decision **PASS** for Gate 1 on the exact Workbench contract and rationale below. This authorizes SDD generation for the reviewed scope.

| Item | SHA-256 |
| --- | --- |
| Contract | `e47f577c77da22e813b8cfc52d2975c60c026cb1cb1138838dcff7570a59de61` |
| Markdown | `692311ad8b1405d4c5b86b1138c3fe4e4c2cfe49042f81bf875f32b3b0fd8069` |
| Pre-approval lifecycle | `0a7ec1dad93063fd6a1fcf83a666b4ec5647a6a922e5d82c45f53c4081efba29` |

I read the paired contract through Forgia and verified its on-disk digests. The author is `Zimacorp Codex`. This reviewing session is independent of the author. `forgia contract validate FD-016 --json` returned a valid, non-stale pair with no issues. I checked the constitution, deny policy, development conventions, and the actual resolver, installer, and lifecycle interfaces in the locally verified FD-014/FD-015 baseline, whose source manifest is `7bee8792ac2a23b2ff94d0045f926ea3f27be251c310451c2ed91a7b5fb4004c`.

| Rubric | Score | Evidence |
| --- | --- | --- |
| Problem clarity | 15/15 | A fresh checkout needs a reproducible steering selection and maintainers need controlled individual upgrades. |
| Goals and non-goals | 10/10 | A project manifest, exact archive restore and review impact are in scope. Package execution, artifact storage and automatic legacy migration are excluded. |
| Integration context | 15/15 | The diagram identifies the installer, resolver, CLI and contract drift service, alongside the new selection and source pieces. |
| Data flow | 15/15 | Ordered restore, verification, locked TOML publication and impact assessment are shown. |
| Constraints | 10/10 | Exact Workbench baseline, declared write scopes, guarded storage, immutable records and network boundaries are explicit. The baseline uses Go 1.25, Cobra and the existing TOML dependency. |
| Alternatives | 10/10 | Both project TOML and relying on installed trees have explicit trade-offs. |
| Verification | 15/15 | AC-1–AC-8 cover startup, exact restore, isolated upgrade, recheck, failure preservation, legacy behavior, and network authority. |
| Open questions | 10/10 | Unprovisioned first-party catalogue behavior and deferred migration are explicit. The default becomes operational only with the public release index and an independently trusted exact digest. |

## Constraints to carry into the SDDs

- In SDD-001, preserve the current JSON validator for JSON-only vaults. The combination of active formats and a denied or malformed managed manifest must stop explicitly. An unprovisioned managed vault initializes without a guessed digest or a network request. JSON adoption is outside this increment.
- In SDD-002, verify package identity and compare the installed receipt against both pinned digests after installation or reuse. The existing installer can return a prior receipt for the same package manifest digest when its archive encoding differs. Exercise that case with different ZIP bytes and the same embedded manifest. A failed transfer or conflicting manifest revision preserves the prior selection. Correctly staged immutable contents may remain reusable.
- In SDD-002, require explicit network authority and enforce the approved exact origin, redirect host, and actual connected address boundaries. Use a transport without environmental proxy inheritance or ambient credentials. Test denied destinations through controlled fakes and avoid contacting them. First-party public release assets can be served directly or redirected, so test both permitted paths. [GitHub release asset documentation](https://docs.github.com/en/rest/releases/assets) and [Go HTTP Client documentation](https://pkg.go.dev/net/http#Client).
- In SDD-003, keep verification-only drift separate from a contract rebind. Exclude prior or immutable records from any write scope. In the absence of an eligible delivered artifact, the impact report should identify why a recheck cannot pass.
- In SDD-004, exercise the actual CLI and read-only MCP selection in isolated vaults. Cover restore, precedence and current failure states, the PCB upgrade with unaffected control packages, and the existing review boundary.

Public release catalogue publication and migration of legacy vaults remain separately gated. A dedicated threat model is advisory under the project's review method. The FD's trust-boundary and test requirements are sufficient for this architecture gate and remain implementation acceptance criteria.
