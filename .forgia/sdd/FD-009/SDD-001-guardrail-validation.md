---
id: "SDD-001"
fd: "FD-009"
title: "Interrompere validate quando la policy non è caricabile"
status: planned
revision: 1
fd_revision: 2
agent: "claude-code"
created: "2026-12-01"
tags: [go, cli, guardrails, validation]
---

# SDD-001 — Caricamento dei guardrail senza fallback implicito

## Scope

In `runValidate`, propagare gli errori di `GuardrailsRaw` e `guardrails.Parse`
prima della selezione dei file da validare. Il warning e la sostituzione con
policy vuota non sono ammessi in caso di errore. Preservare la semantica del
parser per policy presente e valida, compresi file vuoti o di soli commenti.

File modificabili dall'esecutore:
- `cmd/forgia/cmd/validate.go`
- `cmd/forgia/cmd/validate_test.go`
- `README.md` (sola nota accanto alla tabella CLI)
- Questo documento, solo Work Log; stato finale e accettazione al coordinatore.

## Interfaces

Conservare firme, comandi e flag esistenti. La registrazione Cobra esistente è
il cablaggio: questo singolo SDD include il percorso completo `validate` →
`runValidate` → lettura/parser → `validateSDD`. Per rendere osservabile l'output
nei test è consentito usare coerentemente `cmd.OutOrStdout()` al posto di
`fmt.Printf`; il comportamento normale del CLI rimane su stdout.

## Constraints

Le regole pertinenti, dalla base `4961e0e55f6f01b8a3d24f4f61729db672e08a3b`, sono:

- `.forgia/constitution.md`, Code Standards: errori espliciti, nessun fallback
  silenzioso, test definiti per SDD. Non modificare la costituzione.
- `.forgia/dev-guide/lang/go.md`, Error Handling: verificare gli errori, wrapping
  contestualizzato con `%w`, nessun `panic` per questi fallimenti.
- Stessa guida, Style/Testing: `gofmt`, nomi comprensibili, test tabellari;
  nessun nuovo stato globale, `init` o dipendenza per questa modifica.
- `.forgia/dev-guide/principles/clean-code.md`, Error Handling/Boy Scout Rule:
  fallimento comprensibile, modifica locale, niente refactoring fuori ambito.
- `.forgia/guardrails/deny.toml`: policy immutata. Fixture sintetiche solo in
  directory temporanee dei test, mai credenziali reali o file del progetto.

Non cambiare `internal/guardrails`, `internal/vault`, exec, batch, watch, MCP,
configurazioni, dipendenze o layout del vault. Questo SDD non abilita nuovi schemi.
La nota README deve descrivere solo la garanzia di `forgia validate`, distinguere
errori di lettura/parsing e chiarire il limite rispetto ai percorsi exec/MCP.

## Test Requirements

Invocare il vero `runValidate`, usando vault temporaneo con FD e SDD validi.
`t.Chdir` richiede test senza `t.Parallel`; comando Cobra locale con context e
output realmente catturato (il solo SetOut non cattura `fmt.Printf`).

Per entrambe le modalità (SDD singola e FD):

1. Policy mancante: errore di lettura, `errors.Is(err, fs.ErrNotExist)`, nessun ✓.
2. Policy illeggibile: usare una directory chiamata deny.toml, non chmod.
3. TOML malformato o tipo errato: errore di parsing, causa `*toml.DecodeError`
   verificabile con `errors.As`, nessun ✓.
4. Policy valida: un percorso vietato fallisce; uno consentito passa.
5. File vuoto, soli commenti e lista esplicitamente vuota: comportamento valido
   preservato. I test dimostrano anche che il caricamento è realmente usato.
6. File del vault invariati dopo l'invocazione.

Il coordinatore esegue `go test ./cmd/forgia/...`, `go test ./...`, `go vet ./...`,
`go build ./...` e una prova del binario pubblico con le stesse classi di input.
Prima della modifica il binario ha dato otto falsi successi: quattro casi
policy non caricabile moltiplicati per le due modalità.

## Acceptance Criteria

- [ ] Errori lettura/parsing bloccanti con cause preservate e nessun esito valido.
- [ ] Entrambe le modalità coperte dal percorso reale, senza output perso nei test.
- [ ] Policy valida applicata; file vuoti validi conservano la semantica corrente.
- [ ] Nessuna scrittura sul vault durante la validazione.
- [ ] README preciso sul perimetro, diff dentro i file autorizzati.
- [ ] Test, vet, build e prova CLI verificati dal coordinatore.
- [ ] Review indipendente e Work Log completati prima dell'accettazione.

## Context

Leggere FD-009 revisione 2 approvato, questo SDD, AGENTS.md e CLAUDE.md;
poi le sole guide richiamate in Constraints e le interfacce già citate.
I difetti analoghi di exec/MCP sono tracciati separatamente in `forgia-7c9`.

## Escalation e fuori ambito

Un test che mostra un difetto nel codice assegnato ritorna all'esecutore.
Se serve modificare un file fuori perimetro o cambiare il significato della
policy, fermarsi e riportare motivo, prova e proposta al coordinatore.
Nessun allargamento autonomo dei permessi e nessuna dichiarazione di test
eseguiti senza evidenza. In questa sessione l'esecutore non ha shell: indica
quali verifiche richiede al coordinatore. Massimo due cicli di correzione prima
di rivalutare il contratto, senza fingere una conferma umana.

## Constitution Check

- [x] FD revisionato e approvato prima dell'esecuzione.
- [x] Worktree isolato; niente nuovi permessi o segreti.
- [x] Vincoli tecnici e prove espliciti; Work Log obbligatorio.

## Work Log

Esecuzione non ancora avviata. L'esecutore registrerà modifiche, decisioni,
problemi, deviazioni e controlli richiesti. Il coordinatore aggiungerà le prove
effettivamente eseguite e l'esito della review, senza confondere i due ruoli.
