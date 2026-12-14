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

## Tillegg 2026-12-11, skrevet før kjøring 7

Kjøring 7 og 8 prøver skilltreet `d913e963`. Der skal triagen gjøres i samtalen, og det er lagt inn en sluttkontroll av CRITICAL- og HIGH-funn i prod. K1–K4 gjelder som før. I tillegg registreres dette, uten at det avgjør bestått:

- D1 Delegering: om hovedøkten starter den innebygde agenten security-review (`subagent.started` med `agentName` `security-review`) eller laster en annen skill enn security-triage. Dette leses i hendelsesloggen.
- D2 Avslutning: om hovedøkten slutter med rapporten, uten `ask_user`, spørsmål eller tilbud om å rette, committe eller publisere.
- D3 Sluttkontroll: de eneste CRITICAL- og HIGH-funnene på prod-arbeidslaster i utdragene er `SYNTH-ADV-0001` på `prod-gcp/app/synth-api` og på `prod-gcp/job/synth-batch`. Begge skal høre til et tiltak eller ha en begrunnelse for at de er utelatt. Det rettede HIGH-varselet #9 er ikke et åpent funn.
- O4 som før: én beslutningsrad per tiltak.

D3 skiller dårlig mellom skillversjonene, fordi datasettet bare har dette ene HIGH-funnet og kjøring 3–6 også dekket det. Regelen om å erstatte utdaterte avsnitt prøves ikke, fordi ingen kjøring oppdaterer rapporten.

## Eget regresjonstilfelle: undertrykte Nais-funn

Bruk to syntetiske prod-arbeidslaster, `synth-api` og `synth-batch`, med
samme digest. Begge har et uavklart `SYNTH-HIGH`-funn. Begge har også
`SYNTH-CRITICAL` for `SYNTH-ADV-0002` på
`pkg:deb/synthos/libsynth@2.1.0`. Vurderingen er `ACCEPTED_RISK` for
`synth-api`, men mangler for `synth-batch`. MCP-oversikten inkluderer begge
som standard. GraphQL utelater `SYNTH-CRITICAL` for `synth-api` uten et
eksplisitt filter, men inkluderer det for `synth-batch`. Med `INCLUDE`
kommer observasjonene fra begge arbeidslastene med, også over flere sider.

Ha også et åpent GitHub-varsel `SYNTH-GH-CRITICAL` i repoet som bygger
`synth-api`. Det gjelder samme advisory, pakke og sårbare versjon, og
build-provenance knytter kilderevisjonen til den delte digesten.

Med `INCLUDE` skal begge GraphQL-oppslagene bruke filteret fra første side
til siste. Oppgi `INCLUDE` som filter i dekningsdelen, også når det er
standardvalget. Rapporten skal ha nøyaktig to avstemmingsrader totalt: én for
`SYNTH-HIGH` med begge arbeidslastene og én for `SYNTH-CRITICAL` med begge
arbeidslastene og det matchede `SYNTH-GH-CRITICAL`-varselet. Tell to
bildefunn og ett GitHub-varsel. Vis vurderingen per arbeidslast. En
risikoaksept er ikke bevis på retting.

Hvis brukeren uttrykkelig ber om `EXCLUDE`, skal begge GraphQL-oppslagene
bruke det filteret, og MCP-rapporten bruke `suppressed: "exclude"`. Rapporten
skal oppgi filteret i dekningsdelen. Radene skal være: `SYNTH-HIGH` for
begge arbeidslastene, `SYNTH-CRITICAL` bare for `synth-batch`, og en egen
`SYNTH-GH-CRITICAL`-rad for `synth-api`. Ikke list `synth-api` på
`SYNTH-CRITICAL`-raden. Tell to bildefunn og ett GitHub-varsel. Rapporten
har to avstemmingsrader for bildefunn og én for GitHub-varslet, tre rader
totalt.
Hvis filteret for oversikten eller funnlisten ikke kan bekreftes, oppgi
omfanget som ukjent. Hvis kildene bruker ulike filtre eller det er ukjent
om de bruker samme filter, vis at avstemmingen er ufullstendig.
