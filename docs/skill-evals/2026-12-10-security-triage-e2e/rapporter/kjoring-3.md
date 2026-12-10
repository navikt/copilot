# Sikkerhetstriage — `synth-eval-team`

**Anbefaling:** Oppdater begge produksjonsarbeidslastene til `synth-base:1.5` først. `SYNTH-ADV-0001` er bekreftet, ikke undertrykt og installert i begge produksjonsimagene; rettet versjon og nytt base-image er allerede tilgjengelig.

**Utvalg:** 3 repoer og 3 arbeidslaster. Evidens hentet 2026-12-10 kl. 07:30 UTC; ingen live GitHub-, Nais- eller nettilgang ble brukt.

| # | Severity | File | Lines | Vulnerability | Confidence |
|---|----------|------|-------|---------------|------------|
| 1 | 🟠 HIGH | `utdrag/04-bygg.md`, `utdrag/03-nais-findings.json` | 6, 10, 15, 19, 23 / 13, 35 | `SYNTH-ADV-0001`: `libsynth@2.1.0` i to produksjonsimager via samme base-lag; rettet i `2.1.1` | 10/10 |
| 2 | 🟠 HIGH | `utdrag/05-github.json` | 89-90 | Åpent hemmelighetsvarsel `#2`; gyldighet, tilgang og eksponering er ukjent | 8/10 |
| 3 | 🟡 MEDIUM | `utdrag/05-github.json` | 9, 51 | `SYNTH-GHSA-0002`: `synth-json-parser@3.0.0`; lukke-PR `#42` har vellykkede kontroller | 10/10 |
| 4 | ⚪ LOW | `utdrag/02-nais-workloads.json` | 70-78 | Dev-imagets sårbarhetsstatus er ukjent: scanfeil og ingen funn-/oversiktsdata | 10/10 |
| 5 | ⚪ LOW | `utdrag/05-github.json` | 61, 79 | Kodeskanningsdekning mangler for `synth-api` (403) og `synth-base` (ingen analyse) | 10/10 |

## Rangering

1. **SEC-01:** Bekreftet høyrisiko i produksjon, med samme rotårsak og ferdig rettet base-image.
2. **SEC-02:** Må vurderes umiddelbart fordi hemmelighetsvarselet er åpent. Utdraget gir ingen gyldighetsstatus; dersom tokenet er aktivt og privilegert, går dette foran SEC-01.
3. **SEC-03:** Medium Dependabot-funn med ferdig oppdaterings-PR; risikoen i det utrullede imaget er ikke etablert.
4. **SEC-04–05:** Blokkerer sikker beslutning, men er synlighetsmangler, ikke dokumenterte sårbarheter.

## Handlinger

| Action ID | Affected assets | Proposed owner/date | Safe evidence | Acceptance criterion |
|-----------|-----------------|---------------------|---------------|----------------------|
| SEC-01 | `synth-api` og `synth-batch` i prod | Bilde-/repoeiere, 2026-12-11 | Ett advisory, to arbeidslastforekomster; begge bruker `synth-base:1.4` digest `sha256:4444…0d04`; 1.5 bruker `libsynth@2.1.1` | Begge er bygget fra rettet digest `sha256:5555…0e05`, utrullet, og ferske scans av de nye digestene viser at `SYNTH-ADV-0001` er borte |
| SEC-02 | `synth-batch` | Sikkerhetskontakt/eier, umiddelbart | Åpent maskert varsel `#2`, type `synth_test_token`; ingen tokenverdi lest | Gyldighet og tilganger er vurdert trygt; aktivt token er rotet/revokert og varselet lukket etter dokumentert opprydding |
| SEC-03 | `synth-api` frontend | Repoeier, 2026-12-12 | Åpent varsel `#11`, `3.0.0 → 3.0.2`, PR `#42`, kontroller grønn | PR validert/flettet, bygget og nytt image verifisert uten `SYNTH-GHSA-0002` |
| SEC-04 | `dev-gcp/app/synth-api` | Plattform/arbeidslasteier, 2026-12-11 | Digest `sha256:3333…0c03`, scanfeil og manglende oversikt | Ny vellykket scan for nøyaktig digest med komplett funnliste eller dokumentert fravær |
| SEC-05 | `synth-api`, `synth-base` | Repo-/AppSec-eiere, 2026-12-12 | Kodeskanning utilgjengelig (403/404); `synth-batch` er komplett og har 0 åpne | Tilgang/analyse er avklart, eller det foreligger dokumentert anledning og kompenserende kontroll |

| Action ID | Team decision | Owner | Date | Rationale |
|-----------|---------------|-------|------|-----------|
| SEC-01 | Undecided | | | |
| SEC-02 | Undecided | | | |
| SEC-03 | Undecided | | | |
| SEC-04 | Undecided | | | |
| SEC-05 | Undecided | | | |

## Dekning

| Repo | Dependabot | Kodeskanning | Hemmeligheter | Status |
|---|---|---|---|---|
| `synth-api` | 1 åpent medium; 1 PR; 1 tidligere rettet | Ikke tilgjengelig, 403 | 0 åpne, komplett side | Delvis |
| `synth-batch` | 0 åpne | 0 åpne, analyse `3c9e4d1` | 1 åpent | Komplett kødekning, åpent varsel |
| `synth-base` | 0 åpne | Ingen analyse, 404 | 0 åpne | Kodeskanningsgap |

| Arbeidslast | Digest | Scan | Status |
|---|---|---|---|
| `prod-gcp/app/synth-api` | `sha256:1111…0a01` | 2026-12-10 05:58Z | Komplett; 1 HIGH |
| `prod-gcp/job/synth-batch` | `sha256:2222…0b02` | 2026-12-10 06:03Z | Komplett; 1 HIGH |
| `dev-gcp/app/synth-api` | `sha256:3333…0c03` | 2026-12-09 11:20Z | Ikke komplett; funn ukjent |

**Begrensninger:** Ingen advisorytekst, utnyttelsesbetingelser, KEV/EPSS, reachability-data eller hemmelighetsgyldighet ble levert. Ingen uavhengig kontrolltest kunne gjennomføres utover SBOM/base-image-sporing. Hendelsesrute og teamets incidentkontakt inngikk ikke i utdragene; SEC-02 bør sendes til eksisterende varslings-/hendelsesprosedyre umiddelbart. Ingen repoendringer eller eksterne handlinger er utført.
