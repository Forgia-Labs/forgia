# Feature changelog

## [FD-009] SDD validation: explicit errors when loading guardrails — 2026-12-01

SDD-001 completed: `forgia validate` stops the command if deny.toml cannot be read
or the parser rejects it; it preserves the cause and does not declare SDDs valid
without a loaded policy. Valid empty policies retain the existing semantics.
The report uses the Cobra writer and reports any write errors.

Verification: Go 1.25.14 suite, targeted tests/vet/build on Go 1.27.4, 18 CLI cases
with unchanged vaults, and independent review. The MCP suite has a Go 1.27.4
incompatibility already reproduced on the baseline and recorded separately;
the exec/MCP paths do not receive this pilot's loading fix.

Retrospective: the FD review clarified the limits before coding; Sonnet delivered
code and a list of requested checks, while the coordinator gathered evidence and
distinguished the environmental issue from the change. The future contract must
identify the environment, rule revisions, evidence, and acceptance authority.
Consider a documentation process proportionate to small changes.
