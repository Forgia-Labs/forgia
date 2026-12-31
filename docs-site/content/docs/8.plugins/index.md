---
title: "Plugins"
description: "Select versioned steering guides for your Forgia project."
navigation:
  title: "Plugins"
---

# Plugins

A steering plugin packages guides and examples for a language, a platform or a
workflow. Forgia records package versions and hashes in `.forgia/steering.toml`.
An FD or SDD can pin the guides it uses, including their phase and exact hash.

## Install in a new project

In a new project directory, run the following with Forgia 0.9.2. The hash pins the
[machine catalogue](https://github.com/Forgia-Labs/forgia-plugins/releases/tag/v0.9.2).

```bash
forgia init --steering --steering-release 0.9.2 \
  --steering-source-name plugins \
  --steering-github-repo Forgia-Labs/forgia-plugins \
  --steering-catalog-sha256 05058c99f2207ae53f28843cc8be2af358abf4b0ca38beebe35dc9b96058ce1c
forgia steering add dev-lang-go --all-scopes --network \
  --allow-origin github.com/Forgia-Labs/forgia-plugins
forgia steering resolve
```

Repeat `steering add` with an ID from the [catalogue](/docs/plugins/catalogue).
Use `--scope` to choose specific scopes. To download missing archives for a
cloned project, run `forgia steering restore --network` with the same
`--allow-origin`. Forgia checks the hashes stored in the project's manifest.

The [PCB walkthrough](/docs/plugins/pcb) shows a project with two selected
scopes. The [steering reference](/docs/cli/steering) covers local archives,
updates and their effect on existing contracts.

## Tool requirements

Forgia installs and validates the package. Check the SDD for the CAD tools,
compiler or test runner needed to carry out the work.
