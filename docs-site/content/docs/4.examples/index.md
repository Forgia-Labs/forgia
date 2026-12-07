---
title: "Examples"
description: "A runnable example repository with validated sample Forgia files."
navigation:
  title: "Examples"
---

# Examples

The example repository [Forgia-Labs/getting-start](https://github.com/Forgia-Labs/getting-start) shows the kind of files a Forgia planning run produces, using placeholder data only. It contains no implementation: Forgia plans, validates and hands off; it does not execute SDDs.

| Example | What it shows |
|---------|---------------|
| [01 Task list](/docs/examples/task-list) | A tiny command-line task list: brief, architecture, one context, one FD, one SDD, validation and handoff |
| [02 Paired contract](/docs/examples/paired-contract) | A notes feature taken through paired contracts, an attempt, finalization, closing, an archive and a release (Forgia v0.9.0) |

## Run the check

Requirements: Forgia v0.8.0 or later (v0.9.0 or later for the [paired contract example](/docs/examples/paired-contract)), Python 3 and bash on Linux or macOS. No network and no model are needed.

```bash
git clone https://github.com/Forgia-Labs/getting-start
cd getting-start
FORGIA_BIN=/path/to/forgia scripts/smoke-test.sh
```

If `forgia` is on your `PATH`, `FORGIA_BIN` can be omitted. Install Forgia first with [Installation](/docs/getting-started/installation). The script ends with `SMOKE TEST PASSED` and exit code 0. On an older Forgia it fails with a message that the authoring tools are missing.

## Legend

Every artifact in the example is one of three kinds.

| Kind | Meaning | Deterministic |
|------|---------|---------------|
| Rerunnable command | Commands and scripts you can run again, such as `scripts/smoke-test.sh` and `forgia validate` | Yes |
| Checked-in recorded files | Files under `examples/01-task-list/recorded/`, authored for this example (not captured from a model run) and validated by Forgia; they are the input of the smoke test | Yes: the server stores and returns them unchanged; only the `created:` date differs on replay |
| Agent-generated step | A planning method run by a model through a harness you configure (`forgia skill ...`) | No: needs a configured planning harness; output varies |

The smoke test only runs the first two kinds. Agent-generated steps are documented, never run by the test.
