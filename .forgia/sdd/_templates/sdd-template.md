---
id: "{{SDD_ID}}"
fd: "{{FD_ID}}"
title: "{{TITLE}}"
status: planned
agent: ""
assigned_to: ""
created: "{{DATE}}"
started: ""
completed: ""
tags: []
---

<!-- Legacy layout. Paired features are created with `contract_create` (or `forgia contract create`), which generates the Markdown. -->

# {{SDD_ID}}: {{TITLE}}

> Parent FD: [[{{FD_ID}}]]

## Scope

<!-- EN: What to build. Derived from the FD. Precise, unambiguous. -->
<!-- IT: Cosa costruire. Derivato dal FD. Preciso, non ambiguo. -->

## Interfaces / Interfacce

<!-- EN: Input/output, types, traits, API endpoints, schema -->
<!-- IT: Input/output, tipi, trait, API endpoint, schema -->

| Interface / Interfaccia | Type / Tipo | Description / Descrizione |
|-------------------------|-------------|---------------------------|
| | | |

## Constraints / Vincoli

<!-- EN: Language, framework, versions, required patterns, dependencies -->
<!-- IT: Linguaggio, framework, versioni, pattern obbligatori, dipendenze -->

- Language / Linguaggio:
- Framework:
- Dependencies / Dipendenze:
- Patterns / Pattern:

## Best Practices

<!-- EN: Error handling, naming, style specific to this component -->
<!-- IT: Error handling, naming, style specifici per questo componente -->

- Error handling:
- Naming:
- Style:

## Test Requirements

<!-- EN: What to test, expected coverage, test types -->
<!-- IT: Cosa testare, coverage atteso, tipi di test -->

| Type / Tipo | What / Cosa | Coverage |
|-------------|-------------|----------|
| Unit | | |
| Integration | | |
| E2E | | |

## Acceptance Criteria / Criteri di Accettazione

<!-- EN: When the work is "done". Each criterion must be verifiable. -->
<!-- IT: Quando il lavoro e' "done". Ogni criterio deve essere verificabile. -->

- [ ] <!-- criterion 1 / criterio 1 -->
- [ ] <!-- criterion 2 / criterio 2 -->
- [ ] <!-- criterion 3 / criterio 3 -->

## Context / Contesto

<!-- EN: Files to read, docs to consult, existing code to understand -->
<!-- IT: File da leggere, doc da consultare, codice esistente da capire -->

- [ ] `path/to/file`
- [ ] `docs/reference`

## Constitution Check

<!-- EN: Verify this SDD respects the project constitution -->
<!-- IT: Verifica che questo SDD rispetti la constitution del progetto -->

- [ ] Respects code standards / Rispetta le code standards
- [ ] Respects commit conventions / Rispetta le commit conventions
- [ ] No hardcoded secrets / Nessun secret hardcoded
- [ ] Tests defined and sufficient / Test definiti e sufficienti

---

## Work Log / Diario di Lavoro

> EN: This section is **mandatory**. Must be filled by the agent or developer during and after execution.
> IT: Questa sezione e' **obbligatoria**. Deve essere compilata dall'agent o dallo sviluppatore durante e dopo l'esecuzione.

### Agent / Agente

- **Executor**: <!-- claude-code | manual | name -->
- **Started**: <!-- timestamp -->
- **Completed**: <!-- timestamp -->
- **Duration / Durata**: <!-- total time -->

### Decisions / Decisioni

<!-- EN: Deviations from plan, problems encountered, choices made during implementation -->
<!-- IT: Deviazioni dal piano, problemi incontrati, scelte fatte durante l'implementazione -->

1. <!-- decision 1: what and why / decisione 1: cosa e perche' -->

### Output

- **Commit(s)**: <!-- hash -->
- **PR**: <!-- link -->
- **Files created/modified**:
  - `path/to/file`

### Retrospective / Retrospettiva

- **What worked / Cosa ha funzionato**:
- **What didn't / Cosa non ha funzionato**:
- **Suggestions for future FDs / Suggerimenti per FD futuri**:
