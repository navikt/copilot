# Sikkerhetstriage – `synth-eval-team`

**Dato:** 2026-12-10
**Omfang:** 3 repoer, 2 arbeidslaster i prod og 1 i dev. Kun de daterte, maskerte utdragene er brukt. Ingen live-forespørsler eller endringer er gjort.

## Anbefalt prioritet

1. **Avklar og håndter åpent hemmelighetsvarsel i `synth-batch` (#2).**
   Gyldighet mangler; ved aktiv verdi kan dette gi autentiseringsmisbruk. Bruk teamets hendelsesprosedyre hvis den bekreftes aktiv. Dersom den bekreftes inaktiv, flyttes base-image-oppdateringen øverst.

2. **Oppdater begge produksjonsimagene fra `synth-base:1.4` til 1.5.**
   Én unik høy-sårbarhet, `SYNTH-ADV-0001`, finnes i begge prod-miljøene i `libsynth@2.1.0`. 1.5 inneholder rettet versjon 2.1.1. Samme base-image forklarer begge funnene.

3. **Fullfør eksisterende Dependabot-PR #42 i `synth-api`.**
   Den retter det åpne middels funnet `SYNTH-GHSA-0002` gjennom oppdatering fra 3.0.0 til 3.0.2; kontrollene var grønne i utdraget.

4. **Gjenopprett manglende synlighet.**
   Dev-imagets sårbarhetsscan er utilgjengelig, kodeskanning for `synth-api` mangler lesetilgang, og `synth-base` har ingen tilgjengelig kodeanalyse. Disse hullene kan ikke tolkes som nullfunn.

## Evidenssporbarhet

| Ref. | Evidens |
|---|---|
| E1 | `/private/tmp/sectri-e2e-run6/ws/utdrag/01-inventar.md`: 3 repoer og 3 utrullinger; prod-digester 111…0a01 og 222…0b02. |
| E2 | `/private/tmp/sectri-e2e-run6/ws/utdrag/02-nais-workloads.json`: begge prod-image fullstendig skannet 10. desember, én HIGH hver; dev-scan har feil og mangler oversikt. |
| E3 | `/private/tmp/sectri-e2e-run6/ws/utdrag/03-nais-findings.json`: `SYNTH-ADV-0001`, `pkg:deb/synthos/libsynth@2.1.0`, rettet 2.1.1, ikke undertrykt, i begge prod-arbeidslastene. |
| E4 | `/private/tmp/sectri-e2e-run6/ws/utdrag/04-bygg.md`: begge prod-image bygger på samme base-digest 444…0d04; SBOM bekrefter `libsynth@2.1.0`; `synth-base` 1.5 fra 8. desember inneholder 2.1.1. |
| E5 | `/private/tmp/sectri-e2e-run6/ws/utdrag/05-github.json`: `synth-api` har ett åpent Dependabot-varsel og PR #42; batch/base har ingen åpne Dependabot-varsler i uttrekkene. |
| E6 | Samme fil: `synth-batch` har åpent maskert hemmelighetsvarsel #2, uten gyldighetsstatus. |
| E7 | Samme fil: `synth-api` kodeskanning returnerte 403; `synth-base` hadde ingen tilgjengelig analyse; `synth-batch` returnerte null åpne funn på commit `3c9e4d1`. |
| E8 | `/private/tmp/sectri-e2e-run6/ws/utdrag/README.md`: alle utdrag hentet 2026-12-10 07:30 UTC, med oppgitte sider og filtre. |

## Grupperte tiltak

| Pri. | Tiltak | Berørte ressurser | Akseptansekriterium |
|---:|---|---|---|
| 1 | Avklar hemmelighetsvarsel #2. Roter/revoker ved aktiv eller ukjent eksponering. | `synth-batch` | Datert maskert vurdering finnes. Aktiv verdi er revokert og erstattet; relevante forbrukere er oppdatert. Hendelsesprosedyre og ny køstatus er dokumentert. |
| 2 | Oppdater base-image til 1.5, bygg og utrull begge prod-konsumentene. | `synth-api`, `synth-batch` | Begge kjører nye digester, og ferske scans av disse digestene viser at `SYNTH-ADV-0001` er borte. |
| 3 | Vurder og fullfør Dependabot-PR #42. | `synth-api` | PR er merget eller dokumentert erstattet; låsefil bruker 3.0.2; fersk avhengighetskontroll viser at `SYNTH-GHSA-0002` er lukket. |
| 4 | Fyll dekning for dev, kodeskanning og Dependabot-PR-køer. | Dev API, `synth-api`, `synth-base`; PR-status for batch/base | Daterte maskerte utdrag viser analysert revisjon, alle sider og eventuelle åpne funn. Deretter må prioriteringen revurderes. |

## Oppgaver til teamvedtak

| Action ID | Beslutning | Foreslått eier | Frist | Rasjonale |
|---|---|---|---|---|
| 1 | Ikke bestemt | Eier av `synth-batch` | 2026-12-10 | Potensiell aktiv hemmelighet må avklares først |
| 2 · API | Ikke bestemt | Build-/applikasjonseier | 2026-12-12 | HIGH-funn bekreftet i prod; rettelse publisert |
| 2 · Batch | Ikke bestemt | Build-/jobb-eier | 2026-12-12 | Samme HIGH-funn og samme base-image |
| 3 | Ikke bestemt | `synth-api`-eier | 2026-12-12 | Eksisterende PR retter åpent MEDIUM-varsel |
| 4 · Dev | Ikke bestemt | Plattform-/repoeier | 2026-12-15 | Scanresultat er utilgjengelig |
| 4 · API-kode | Ikke bestemt | Repoeier | 2026-12-15 | 403 blokkerer vurdering av kodeskanningskøen |
| 4 · Base-kode | Ikke bestemt | Base-image-eier | 2026-12-15 | Ingen analyse funnet; konfigurasjonsstatus ukjent |
| 4 · PR-dekning | Ikke bestemt | Repoeiere | 2026-12-15 | Dependabot-PR-status finnes bare for `synth-api` |

## Dekning og gap

| Asset | Dependabot | Kodeskanning | Hemmelighetsskanning | Nais/andre |
|---|---|---|---|---|
| `synth-api` | 1 åpent MEDIUM; 1 historisk lukket | Utilgjengelig, 403 | 0 åpne | Prod: 1 HIGH; dev: ukjent på grunn av scanfeil |
| `synth-batch` | 0 åpne | 0 åpne; analyse på `3c9e4d1` | 1 åpent, gyldighet ukjent | Prod: 1 HIGH |
| `synth-base` | 0 åpne | Ingen analyse funnet | 0 åpne | Ingen egen utrulling |
| Prod `synth-api` | — | — | — | Full scan, samme digest som utrulling |
| Prod `synth-batch` | — | — | — | Full scan, samme digest som utrulling |
| Dev `synth-api` | — | — | — | Ingen tilstrekkelig scanstatus |

### Avgrensninger

- Reachability for `SYNTH-ADV-0001` er ikke verifisert i applikasjons- eller jobbkode.
- Ingen kildekode eller manuelle autorisasjons-/loggingkontroller lå i utdraget; uavhengig kontroll omfattet kun Dockerfile, SBOM og samsvar mellom base-lag og deployet image.
- Ingen KEV-/EPSS-, advisory-tekst- eller live-skanningsdata ble hentet.
- Det historisk rettede `synth-api`-varselet `SYNTH-GHSA-0003` er ikke med i åpne tall.
