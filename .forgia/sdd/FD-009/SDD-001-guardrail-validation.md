---
id: "SDD-001"
fd: "FD-009"
title: "Interrompere validate quando la policy non è caricabile"
status: done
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

- [x] Errori lettura/parsing bloccanti con cause preservate e nessun esito valido.
- [x] Entrambe le modalità coperte dal percorso reale, senza output perso nei test.
- [x] Policy valida applicata; file vuoti validi conservano la semantica corrente.
- [x] Nessuna scrittura sul vault durante la validazione.
- [x] README preciso sul perimetro, diff dentro i file autorizzati.
- [x] Test, vet, build e prova CLI verificati dal coordinatore (limite Go 1.27 nel log).
- [x] Review indipendente e Work Log completati prima dell'accettazione.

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

### Esecutore (Sonnet) — 2026-12-01

**Modifiche**
- `cmd/forgia/cmd/validate.go`: `GuardrailsRaw` e `guardrails.Parse` ora
  restituiscono errore, prima della selezione dei file, con wrapping `%w`:
  `validate: cannot read guardrails policy: %w` / `validate: cannot parse
  guardrails policy: %w`. Rimossi warning, `_` sull'errore e sostituzione con
  policy vuota; rimosso l'import `log/slog` (non più usato). Il report passa da
  `fmt.Printf` a `cmd.OutOrStdout()`.
- `cmd/forgia/cmd/validate_test.go`: nuovi test che invocano il vero
  `runValidate` in entrambe le modalità (SDD singola, FD) con vault temporaneo
  (`t.Chdir`, senza `t.Parallel`), comando Cobra locale con `t.Context()` e
  buffer di output. Casi: policy mancante (`fs.ErrNotExist`), directory chiamata
  `deny.toml`, TOML malformato e tipo errato (`errors.As` su
  `*toml.DecodeError`), policy valida con percorso vietato/consentito, file
  vuoto/soli commenti/lista vuota con prova che la policy è usata (la stessa SDD
  fallisce dopo la sostituzione con una regola di deny). Ogni invocazione
  confronta uno snapshot di `.forgia` prima/dopo.
- `README.md`: nota sotto la tabella CLI sul perimetro di `forgia validate`.

**Scelte**
- Il report è accumulato in uno `strings.Builder` e scritto una sola volta su
  `cmd.OutOrStdout()` con controllo dell'errore di scrittura (evita di ignorare
  errori di `Fprintf`, come richiesto dalla guida Go). Output invariato.
- `go-toml/v2` è già dipendenza del modulo: nessuna nuova dipendenza.
- Nella nota README exec/MCP sono citati senza ID di tracker.

**Problemi / deviazioni**
- Nessuna escalation. Nessun file fuori perimetro toccato.
- Questa sessione non ha shell: **nessun test, `gofmt`, vet o build è stato
  eseguito dall'esecutore**.

**Verifiche richieste al coordinatore**
- `gofmt -l cmd/`, `go vet ./...`, `go build ./...`, `go test ./cmd/forgia/...`,
  `go test ./...` e prova del binario sugli otto casi (4 classi × 2 modalità).
- Da confermare in esecuzione: che per il tipo errato (`patterns = "..."`)
  go-toml v2 restituisca `*toml.DecodeError` (atteso, non verificato), e che
  `ReadFile` su una directory non produca `fs.ErrNotExist`.
- Il test `TestRunValidate_EmptyPolicyKeepsSemantics` assume che
  `certs/server.pem` con policy vuota non produca violazioni (atteso).

### Coordinatore — verifica del 2026-12-01

- Formattazione applicata ai due file Go; `gofmt -l` e `git diff --check` puliti.
- Go 1.27.4: test del comando, `go vet ./...`, `go build ./...` e build CLI PASS.
- Prova CLI: 18 casi PASS (nove classi nelle due modalità); tutti i vault
  sintetici invariati. Baseline: otto falsi successi per policy non caricabili.
- Go 1.25.14, versione della linea dichiarata da go.mod: `go test ./...` PASS.
- Go 1.27.4: la suite generale incontra un panic nei test MCP che costruiscono
  un decoder con reader nil. Lo stesso fallimento è stato riprodotto sul checkout
  precedente senza le modifiche FD-009. Tracciato a parte in `forgia-c2z`;
  non dichiarata compatibilità completa con Go 1.27 e nessun test escluso.
- Review statica indipendente Codex: nessun rilievo bloccante. Il controllo
  positivo di `*fs.PathError` nel caso directory resta una rifinitura facoltativa;
  la causa è già preservata tramite `%w`.
- Gate 2 del pilota superato sul toolchain Go 1.25.14; nessuna firma umana.

### Retrospective

Le regole pertinenti e i limiti espliciti hanno consentito all'esecutore di
consegnare una modifica circoscritta. Il primo ciclo di correzione ha riguardato
la FD, prima del codice. Il fallimento della suite generale ha richiesto una
verifica della baseline e del toolchain, non un ampliamento automatico della SDD.
Il futuro contratto dovrebbe rendere espliciti ambiente di verifica, provenienza
delle regole, responsabilità delle prove e stato di accettazione distinto dalla
consegna. Per task piccoli va valutata una riduzione proporzionata della cerimonia
documentale, mantenendo i controlli sostanziali. Questo pilota non implementa
ancora gli schemi JSON, il nuovo layout del vault o la rotazione degli archivi.
