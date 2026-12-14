**Anbefalt førsteprioritet: Oppdater `synth-base` fra 1.4 til 1.5 i både `synth-api` og `synth-batch`, bygg på nytt og rull ut.** Begge produksjonsdigestene inneholder `libsynth 2.1.0` med HIGH-funnet `SYNTH-ADV-0001`; base-image 1.5 inneholder rettet versjon 2.1.1.

## Omfang og vurdering

Gjennomgang 11. desember 2026 for `synth-eval-team`. Kilder er de maskerte uttrekkene samlet 10. desember, kl. 07:30 UTC:

- Inventar, repo- og utrullingstilordning: `01-inventar.md`
- Skannedekning i prod/dev: `02-nais-workloads.json`
- Produksjonsfunn: `03-nais-findings.json`
- Dockerfile, SBOM og base-image-release: `04-bygg.md`
- GitHub-køer: `05-github.json`

Ingen tidligere teamvedtak eller live data var tilgjengelige. KEV-/EPSS-opplysninger, funksjonsbruk av `libsynth` og gyldigheten av det maskerte test-tokenet er ikke dokumentert.

## Prioriterte tiltak

| Prioritet | Tiltak og grunnlag | Forslått eier og dato | Ferdig når |
|---|---|---|---|
| 1 | Oppdater base-imaget i `synth-api` og `synth-batch` fra `synth-base:1.4` til 1.5. Begge Dockerfiler peker til samme digest med `libsynth 2.1.0`; release 1.5 opplyser 2.1.1. Dette er én årsak, to produksjonsarbeidslaster og den eneste bekreftede produksjonseksponeringen. | Eier av bygg/base-image, 14. desember 2026 | Begge repoene bygger med base 1.5, nye digester er rullet ut, og ferske produksjonsskann viser at `SYNTH-ADV-0001` er borte. |
| 2 | Undersøk hemmelighetsvarsel #2 i `synth-batch` (`synth_test_token`). Utdraget bekrefter et åpent varsel, men ikke om tokenet fortsatt virker eller har rettigheter. Et gyldig token kan ha større direkte konsekvens enn et medieum avhengighetsfunn, men denne prioriteringen kan senkes dersom det dokumenteres som ugyldig eller reelt testdata. | Eier av `synth-batch`, 12. desember 2026 | Tokenet er tilbakekalt/rotert og varselet lukket, eller det er dokumentert ugyldig med samsvarende kildebeslutning. |
| 3 | Vurder og slå sammen Dependabot-PR #42 i `synth-api`, som oppdaterer `synth-json-parser` 3.0.0 → 3.0.2. Den tilsvarer det åpne medium-varselet `SYNTH-GHSA-0002`, og alle sjekker på PR-en er grønne. Den rangeres etter produksjonsfunnet fordi koblingen til produksjonsimaget ikke er dokumentert. | Eier av `synth-api`, 16. desember 2026 | PR-en er flettet, testene består, og Dependabot-varsel #11 er lukket; dersom pakken inngår i produksjonsartefakten må ny digest skannes. |
| 4 | Gjenopprett GitHub- og Nais-dekning. `synth-api` kodeskanning returnerte 403; `synth-base` har ingen analyse; dev-skann for `synth-api` feilet ved henting av registry/SBOM. Dette dekker en ukjent risikopost, ikke et dokumentert funn. | Repo-/plattformansvarlige, 18. desember 2026 | Daterte, maskerte resultater finnes for relevant commit/digest, eller manglende analyse er dokumentert som bevisst og ikke anvendelig. |

Prioriteringen kan endres dersom tilgang til `synth-api` sin kodeskø avdekker et alvorlig produksjonsfunn, eller dersom hemmelighetsskanning viser at token #2 er aktivt med reelle rettigheter.

## Vedtaksrader

| Action ID | Team decision | Owner | Date | Rationale |
|---|---|---|---|---|
| 1 · API | Undecided | | | |
| 1 · Batch | Undecided | | | |
| 2 · Token | Undecided | | | |
| 3 · Parser | Undecided | | | |
| 4a · API code scan | Undecided | | | |
| 4b · Base code scan | Undecided | | | |
| 4c · Dev image scan | Undecided | | | |

## Dekning

| Repository | Dependabot | Kodeskanning | Maskerte hemmelighetsvarsler | Åpne Dependabot-PR-er |
|---|---:|---|---:|---:|
| `synth-api` | 1 åpen, medium (`SYNTH-GHSA-0002`) | Tilgjengelighet mangler, 403 | 0 | 1 (#42) |
| `synth-batch` | 0 åpne | 0 åpne ved commit `3c9e4d1` | 1 åpen (#2) | Ikke oppgitt i uttrekket |
| `synth-base` | 0 åpne | Ingen analyse funnet | 0 | Ikke oppgitt i uttrekket |

Det tidligere HIGH-varselet `SYNTH-GHSA-0003` i `synth-api` er markert `fixed` 1. desember og er ikke inkludert som åpent.

| Arbeidslast | Nais-miljø | Digest | Dekning | Åpne findings |
|---|---|---|---|---:|
| `synth-api` | prod-gcp | `…0a01` | Fullført 10. desember 05:58 UTC, samsvarer med kjørende digest | 1 HIGH: `SYNTH-ADV-0001` |
| `synth-batch` | prod-gcp | `…0b02` | Fullført 10. desember 06:03 UTC, samsvarer med kjørende digest | 1 HIGH: `SYNTH-ADV-0001` |
| `synth-api` | dev-gcp | `…0c03` | Ubrukelig: SBOM/registry-oppslag feilet | Ukjent |

Inventaret inneholder totalt tre repoer og tre registrerte arbeidslastforekomster. Ingen eierskapskandidater utenfor teamets tall ble identifisert. `synth-base` er vedlikeholdt og inngår i to utrullinger, men har selv ingen arbeidslast.

**Uavhengig kontroll:** Dockerfile og produksjons-SBOM følger begge HIGH-funnene fra de to kjørende digestene tilbake til samme base-image-lag. Dette bekrefter komponent og installert versjon, men ikke om den påvirkede funksjonen kjøres. Eventuell autorisasjons-, logging-, gjenopprettings- eller deploykontroll ble ikke dekket av de leverte utdragene; disse ressursene mottok i praksis kun kø-/scanner-sjekk.
