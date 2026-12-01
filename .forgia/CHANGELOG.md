# Changelog delle feature

## [FD-009] Validazione SDD: errori espliciti nel caricamento dei guardrail — 2026-12-01

Completata SDD-001: `forgia validate` interrompe il comando se deny.toml non è
leggibile o il parser non lo accetta; conserva la causa e non dichiara valide SDD
senza policy caricata. Policy valide vuote mantengono la semantica esistente.
Il report usa il writer Cobra e segnala eventuali errori di scrittura.

Verifiche: suite Go 1.25.14, test mirati/vet/build Go 1.27.4, 18 casi CLI con
vault invariati, review indipendente. La suite MCP presenta un'incompatibilità
Go 1.27.4 già riprodotta sulla baseline e registrata separatamente; i percorsi
exec/MCP non ricevono la correzione di caricamento di questo pilota.

Retrospettiva: la review della FD ha chiarito i limiti prima del codice; Sonnet
ha consegnato codice e verifiche richieste, il coordinatore ha raccolto le prove
e distinto il problema ambientale dalla modifica. Il futuro contratto deve
identificare ambiente, revisioni delle regole, prove e autorità di accettazione.
Valutare un processo documentale proporzionato alle modifiche piccole.
