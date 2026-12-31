# FD-016 SDD-004 execution receipt

Isolated integration worktree: /srv/agents/workspaces/forgia-bouncing-integration.
Identical source files were integrated into /srv/agents/workspaces/forgia-092-contracts.
Git base c544e1e, local working files.

| Evidence | SHA-256 |
| --- | --- |
| Full Go suite manifest | `84d05671dab2b55edd7ec09ba5c1ce7be845a8df21cb2ab3c53537f7bf3a0794` |
| Final manifest after the reviewed documentation clarification | `543fe777db6e9aff212f6d147ffa7bc7cf3bbcfb27ad42996477e466e1041aae` |
| Actual-binary control and forbidden origin supplement | `0de5f1c694533743232653ec1212788250947880ceca6fbf41ab40e86c5798ef` |
| Managed PCB executable and byte-identical rebuild | `e0a11b62197a007164ddae25745bb957251a00d67769a9f7ae3d76c5c934a61f` |
| Managed PCB 38-case CLI/MCP report | `ee4fc68567a4e4c916f09f5f6ddc9c195dc264c112f3b4c9ed931256d4fe581e` |
| Impact after recheck | `b3c28a91f5c73319ea52d09feb36978c2212177a67286a91c8a3354e1728f308` |
| Managed PCB JSON-RPC transcript | `8240fc66ac16517fba5103521903048745ec43c709834d20bb98529f787a6a8f` |

The uncached Go suite passed 18 test packages on Linux amd64 with Go 1.25.14.
Vet, the removed-command guard and focused steering/CLI/MCP race checks passed.
Targeted documentation, FD-016 clean-clone and backwards compatibility tests
passed against the final documentation. Only the steering command guide differs
between the full-suite and final manifests. New help entries are checked
separately from the preserved legacy flags.

The managed PCB run used the actual init, add and upgrade commands in both
isolated flows. An eligible SDD became recheck-required on the one-guide change
and returned to current after the existing CLI or MCP recheck. Original attempt
files retained identical bytes. Impact shows old and new verify phases and
eligible artifact evidence. The report without a delivered artifact still
reports review-required. The clean-clone test independently exercises restore. The independent final-binary
trial also preserved a synthetic control package across the upgrade and blocked
a simulated custom HTTPS source before transport without explicit authorization.

Release catalogue identity is explicit and managed initialization is opt-in.
External source authorization and network behaviors were exercised with
synthetic tests. A first-party release still needs a published GitHub catalogue
and available assets before a newly initialized project can use those defaults.
All evidence is under `/tmp/forgia-fd016-sdd004.pLRdfp`. This is a local implementation and validation.
