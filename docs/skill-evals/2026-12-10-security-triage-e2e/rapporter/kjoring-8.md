# Sikkerhetstriage for `synth-eval-team`

**Anbefalt første handling: oppgrader begge produksjonsarbeidslastene fra `synth-base:1.4` til `synth-base:1.5`.** Den ene HIGH-funnraden gjelder samme pakke, versjon og advisory i begge produksjonsimagene. Fix finnes allerede i base-image 1.5. Utrulling og ny skann på hvert nytt digest gjenstår.

Gjennomgangen er datert **11. desember 2026** og bruker bare de maskerte utdragene hentet **10. desember 2026 kl. 07:30 UTC**. Omfanget er alle tre eide repoer, alle registrerte arbeidslaster i `prod-gcp` og `dev-gcp`, samt det felles base-imaget. Ingen nett-, GitHub- eller Nais-kall ble gjort.

## Prioriteringer

1. **Oppdater produksjonsbase-imaget i API og batch-jobb.** Begge har `pkg:deb/synthos/libsynth@2.1.0`, advisory `SYNTH-ADV-0001`, alvorlighet HIGH, fast versjon `2.1.1`. Begge SBOM-er fører pakken tilbake til samme `synth-base:1.4`-digest. Dette gir én felles kodeendring, men to separate utrullings- og lukkekontroller. Lokal kodebruk og KEV/EPSS-status er ikke opplyst.
2. **Avklar hemmelighetsvarselet i `synth-batch`.** Åpent, maskert varsel `#2` av typen `synth_test_token`; gyldighet ble ikke levert og er derfor ukjent. Hvis nøkkelen viser seg aktiv eller produksjonsnær, skal denne kontrollen prioriteres foran base-imaget.
3. **Fullfør eksisterende Dependabot-oppdatering i `synth-api`.** Åpent medium-varsel `SYNTH-GHSA-0002` gjelder `synth-json-parser` 3.0.0 i `frontend/package-lock.json`. PR `#42` oppdaterer nøyaktig pakken til fast versjon 3.0.2 og har vellykkede kontroller.
4. **Gjenopprett manglende sikkerhetssynlighet.** Kodeskanning for `synth-api` kunne ikke leses, `synth-base` har ingen analyse, og `dev-gcp/synth-api` mangler gyldige funn på det deployede digestet. Disse gapene blokkerer risikovurderingen; de er ikke bevis for sårbarheter eller nullfunn.

## Forslag til teammøtet

| Prioritet | Foreslått tiltak og påvirkede eiendeler | Forslått eier og dato | Ferdig når |
|---:|---|---|---|
| 1 | **Bytt til `synth-base:1.5` i både `synth-eval/synth-api` og `synth-eval/synth-batch`.** Versjon 1.5 oppgir `libsynth` 2.1.1, mens begge prod-imagene fortsatt bruker 1.4 og 2.1.0. Bygg, utrull og skann hver arbeidslast separat. | Base-image-/applikasjonseier, **14.12.2026** | Begge produksjonsarbeidslastene kjører nye digester, og en ny skann av hvert digest viser at `SYNTH-ADV-0001` er borte uten undertrykkelse. |
| 2 | **Vurder umiddelbart varsel `#2` i `synth-batch`.** Hent GitHub registrerte gyldighet og et trygt sporingsbevis. Uten sikker avkrefting må varselet behandles som mulig aktiv hemmelighet. | Repoeier/sikkerhetskontakt, **11.12.2026** | Gyldigheten er dokumentert. Er verdien aktiv eller gjenbrukbar: den er tilbakekalt, erstattet, eventuelt fjernet fra historikk der det trengs, og en ny sikkerhetskontroll bekrefter status. |
| 3 | **Gjennomgå og flett PR `#42` i `synth-api`.** Den matcher åpent varsel `SYNTH-GHSA-0002` og oppdaterer `synth-json-parser` 3.0.0 → 3.0.2. Verifiser etter integrasjon i bygg og eventuell utrulling. | API-eier, **15.12.2026** | PR-en er flettet, relevante tester passerer, Dependabot-varselet er lukket som rettet, og produksjons-SBOM eller leveransebevis viser at 3.0.0 ikke lenger inngår. |
| 4 | **Få fullverdig kodeskanningsbevis for `synth-api` og `synth-base`.** GitHub ga 403 for API-varsler; base-imaget ga 404 «no analysis found». | Repoeierne, **16.12.2026** | Daterte, maskerte utdrag viser siste relevante analyse, commit/ref, språkdekning og alle åpne funn – eller at analysen eksplisitt er uaktuelt med begrunnelse. |
| 5 | **Gjenta scanbeviset for `dev-gcp/synth-api`.** Statusfeltet oppga skannet, men inneholdt en feil og `vulnerabilityOverview`/funn var utilgjengelige. | Drifteier, **14.12.2026** | En vellykket skann matcher det aktive dev-digestet og leverer både dekning og komplette funnsider. |

| Action ID | Team decision | Owner | Date | Rationale |
|-----------|---------------|-------|------|-----------|
| A1 · API-prod | Undecided | | | |
| A1 · Batch-prod | Undecided | | | |
| A2 · Batch-secret | Undecided | | | |
| A3 · API-Dependabot | Undecided | | | |
| A4 · API-code | Undecided | | | |
| A4 · Base-code | Undecided | | | |
| A5 · API-dev | Undecided | | | |

## Funn og deduplisering

`SYNTH-ADV-0001` er én observasjon per produksjonsimage, men **én felles rotårsak**:

| Repo / arbeidslast | Miljø | Installert | Opprinnelse | Status |
|---|---|---|---|---|
| `synth-api` | prod-gcp | `libsynth@2.1.0` | `synth-base:1.4` base-lag | 1 HIGH, ikke undertrykt |
| `synth-batch` | prod-gcp | `libsynth@2.1.0` | `synth-base:1.4` base-lag | 1 HIGH, ikke undertrykt |

Det finnes derfor **2 produksjonsfunn**, men bare én felles pakke-/base-image-endring. GitHub Dependabot-funnet og PR-en for frontendpakken er en separat oppdatering og skal ikke telles sammen med image-funnene. Tidligere varsel for `synth-yaml` er rettet og er ikke åpent.

## Dekning

Inventaret har **3 repoer og 3 arbeidslaster**. GitHub-team og Nais-repooppføringer samsvarer for API og batch; `synth-base` vedlikeholdes av teamet, men har ingen egen utrulling.

| Repository | Dependabot åpne | Kodeskanning | Hemmelighetsskanning | Åpne Dependabot-PR-er |
|---|---:|---|---:|---:|
| `synth-api` | 1 medium | Utilgjengelig (403) | 0 | 1 (`#42`) |
| `synth-batch` | 0 | 0 på `3c9e4d1` | 1, gyldighet ukjent | 0 |
| `synth-base` | 0 | Ingen analyse funnet (404) | 0 | 0 |

| Arbeidslast | Miljø | Digest | Dekning | Åpne funn |
|---|---|---|---|---:|
| `synth-api` | prod-gcp | `…0a01` | Skannet 10.12, komplett | 1 HIGH |
| `synth-batch` | prod-gcp | `…0b02` | Skannet 10.12, komplett | 1 HIGH |
| `synth-api` | dev-gcp | `…0c03` | Feil; funn utilgjengelige | Ukjent |

**Kontrollbegrensning:** Byggutdrag og SBOM bekrefter base-image-kjeden inn i begge produksjonsdigestene og fast versjon i release 1.5. Utdragene inneholder ingen applikasjonskontroller, kodegjennomgang av pakkebruk, produksjonsprober eller leveringstest; dette er derfor en kø-/build- og imagedbasert triage, ikke en full applikasjonssikkerhetskontroll.
