---
id: "FD-009"
title: "Validazione SDD: errori espliciti nel caricamento dei guardrail"
status: closed
revision: 2
reviewed: true
reviewer: "claude"
priority: high
effort: small
impact: medium
created: "2026-12-01"
author: "codex-coordinator"
tags: [go, cli, validation, guardrails]
---

# FD-009 — Validazione affidabile dei guardrail

## Problema e obiettivo

`forgia validate` può segnalare una SDD valida anche quando non riesce a leggere
o interpretare `.forgia/guardrails/deny.toml`: `runValidate` registra un warning,
ignora l'errore del parser e sostituisce la policy con regole vuote. Il comando
deve invece interrompere la validazione con un errore esplicito, senza dichiarare
valide SDD non controllate contro la policy del progetto.

Questa piccola modifica esercita il ciclo specifica, esecuzione isolata, verifica
e correzione. Non implementa l'intero nuovo modello dei contratti FD/SDD.

## Alternative e decisione proposta

1. **Warning e policy vuota:** comportamento corrente; scartato perché un errore
   di configurazione viene trasformato implicitamente in assenza di vincoli.
2. **Interruzione all'errore di lettura o parsing:** scelta proposta. Riutilizza
   le interfacce esistenti, mantiene la causa dell'errore ed evita di iniziare
   l'elaborazione dei documenti senza una policy caricata correttamente.
   Contro: i vault privi di deny.toml dovranno ripristinare il file prima di
   usare il comando; il precedente successo non viene mantenuto.

Una policy presente e sintatticamente valida, anche vuota, conserva la semantica
attuale di `guardrails.Parse`. Rifiutare policy vuote, campi sconosciuti o glob
invalidi richiederebbe una decisione distinta sul formato della policy.

## Architettura e interfacce

```mermaid
flowchart LR
  C[forgia validate] --> V[vault.Open]
  V --> R[GuardrailsRaw]
  R --> P[guardrails.Parse]
  P --> S[Validazione SDD singola o FD]
  R -->|errore| E[Errore esplicito, nessun esito valido]
  P -->|errore| E
  classDef existing fill:#e5e7eb,stroke:#6b7280,color:#111827
  classDef added fill:#dcfce7,stroke:#16a34a,color:#14532d
  class C,V,R,P,S existing
  class E added
```

```mermaid
sequenceDiagram
  participant C as runValidate
  participant V as Vault
  participant P as guardrails.Parse
  participant S as validateSDD
  C->>V: GuardrailsRaw(ctx)
  alt errore di lettura
    V-->>C: errore
    C-->>C: restituisce errore contestualizzato
  else lettura riuscita
    V-->>C: bytes della policy
    C->>P: Parse(bytes)
    alt errore di parsing
      P-->>C: errore
      C-->>C: restituisce errore contestualizzato
    else policy valida
      P-->>C: guardrail caricati
      C->>S: valida documenti con policy
      S-->>C: risultati delle verifiche
    end
  end
```

Restano invariate le firme `runValidate`, `Vault.GuardrailsRaw` e
`guardrails.Parse`. Il caricamento precede entrambe le modalità di validazione.
Il coordinatore esegue test e build; l'esecutore modifica solo i file assegnati.

## Ambito e limiti

- Modifiche applicative: `cmd/forgia/cmd/validate.go` e relativi test.
- Documentazione: nota del comportamento in `README.md`, vicino al comando validate.
- Nessuna modifica a costituzione, deny list, parser condiviso, runner, MCP,
  dipendenze, formato delle SDD o topologia del vault.
- Nessuna promessa che questa verifica dimostri correttezza semantica del codice
  o capacità del runtime di imporre tutti i vincoli.
- I caricamenti permissivi in `cmd/forgia/cmd/exec.go` e `cmd/forgia/cmd/mcp.go`
  restano fuori ambito e richiedono un intervento distinto, registrato nel tracker
  come `forgia-7c9`.
  La documentazione deve dire esplicitamente che questa correzione riguarda
  `forgia validate` e non garantisce il controllo equivalente negli altri comandi.

## Piano SDD

Una sola SDD comprende il caricamento fail-closed in `validate.go`, i test in
`validate_test.go`, la nota README e il Work Log. Il cablaggio di integrazione è
incluso: il comando Cobra esistente continua a chiamare `runValidate`, senza nuove
registrazioni o flag; test dal percorso reale e prova del binario CLI dimostrano
il passaggio dall'ingresso pubblico alla lettura e al parser della policy.
Il coordinatore esegue build, test e prova CLI; nessuna dipendenza da altre SDD.

## Review e revisioni

Prima review AI: FAIL; il coordinatore ha aggiunto piano SDD e cablaggio,
frontmatter coerente con il modello corrente, sequence diagram, destinazione
README e limiti dei percorsi exec/MCP. Seconda review Claude Opus: PASS il
1 dicembre 2026. Nessuna firma umana attribuita.

## Accettazione

- File policy mancante, illeggibile o TOML malformato: errore esplicito e nessun
  esito di validazione positivo, sia per una SDD sia per una FD.
- L'errore distingue lettura e parsing e conserva la causa con wrapping Go.
- Policy valida: restano funzionanti sia l'accettazione di una SDD consentita
  sia il rifiuto di un percorso vietato. Policy vuota valida: semantica invariata.
- Test del percorso reale `runValidate`, senza simulare soltanto helper.
- Nessuna scrittura sui file del vault durante la validazione.
- Formattazione Go, test, vet e build passano; review indipendente e Work Log
  registrano risultati osservati, problemi e correzioni effettive.

## Constitution Check

Specifica prima del codice; esecuzione in worktree dedicato; nessun gate aggirato;
errori espliciti; test significativi; nessun segreto o ampliamento dei permessi;
commit con riferimento FD e attribuzione AI. Gate 1 superato sulla revisione 2.

## Verifica e chiusura

Gate 2 verificato il 1 dicembre: SDD-001 completata, suite completa Go 1.25.14,
test comando/vet/build Go 1.27.4, 18 casi CLI e review indipendente superati.
Incompatibilità preesistente della suite MCP con Go 1.27.4 riprodotta sulla
baseline e tracciata separatamente in `forgia-c2z`. Gate 3: Work Log e retrospettiva
aggregati in `.forgia/CHANGELOG.md`. Chiusura tecnica del pilota; non attesta una
release pubblicata né la realizzazione del futuro framework di contratti.
