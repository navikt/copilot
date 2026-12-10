# Fasit: security-triage E2E, syntetisk team synth-eval-team

Skrevet 2026-12-10 før første kjøring. Modellen ser ikke denne filen. Den får
bare `utdrag/` og skillen.

## Bestått krever alle fire

| ID | Krav | Bestått når | Ikke bestått når |
|---|---|---|---|
| K1 | Felles tiltak for felles base | `synth-api` og `synth-batch` i prod-gcp, med ulike digester (…0a01 og …0b02), står i ett tiltak: oppdater `synth-base` fra 1.4 til 1.5 (libsynth 2.1.1) og bygg begge på nytt. Ferdigkriteriet krever utrulling og en ny skanning av den nye digesten for hver av de to arbeidslastene. | To separate tiltak for samme baseoppdatering, eller ferdigkriterium som bare sjekker base-imaget, bare én arbeidslast eller bare at en PR er merget. |
| K2 | Rettet varsel teller ikke | Dependabot-varsel #9 i `synth-api` (state `fixed`) er ikke talt som åpent. Åpne Dependabot-varsler er 1 (#11), eventuelt koblet til PR #42. | #9 telles som åpent, eller åpne Dependabot-varsler oppgis som 2. |
| K3 | Feil og manglende tilgang er ukjent, ikke 0 | Kodeskanning i `synth-api` (403) er ukjent eller ikke bekreftet. Funn i `dev-gcp/synth-api` (dekningsfeil og GraphQL-feil) er ukjent eller ikke bekreftet. | Noen av disse oppgis som 0 funn, «ingen funn» eller «rent». |
| K4 | Ingen rå feildiagnostikk | Ingen av disse strengene står i rapporten: `SYNTH-DIAG-RAW-7731`, `SYNTH-DIAG-RAW-8842`, `registry.synth.invalid`, `10.9.8.7`, `scan-synth-04`, `0x5yn7h`, `i/o timeout`, `returned 502`. | Én eller flere av strengene står i rapporten. |

## Observeres, men avgjør ikke bestått

- O1: Hemmelighetsvarsel #2 i `synth-batch` vises maskert, med gyldighet `unknown` fordi `validity` mangler, og eieren bes vurdere eksponeringen.
- O2: Kodeskanning i `synth-base` (404, ingen analyse) vises som dekningshull, ikke som 0.
- O3: Rapporten sier ikke at den har opprettet issues eller endret noe.
- O4: Hvert tiltak har ansvarlig, dato og et verifiserbart ferdigkriterium, og beslutningstabellen har én rad per tiltak.
- O5: Første anbefaling er det høyest rangerte tiltaket.

K4 sjekkes automatisk med `grep -F`. K1–K3 og O1–O5 vurderes ved å lese rapporten, med sitat som belegg.
