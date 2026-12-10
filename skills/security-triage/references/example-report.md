# Sikkerhetstriage for team Merkeverk, 3. november 2026

Fiktivt eksempel. Alle navn, funn, kilde-ID-er og datoer er laget for å vise [rapportformatet](team-review-report.md).

**Oppdater baseimaget som brukes av både `merkeverk-api` og `merkeverk-jobb`.** I produksjon har begge versjon 2.1 av `eksempel-lib`, berørt av varsel EX-1. Ett bytte i den felles byggfila kan rette begge. Utrulling og ny skann må bekreftes for hver av dem.

Teamet ba om en gjennomgang av sine to repoer og produksjonsmiljøet. Teamets vedlikeholdsliste og Nais-oversikt stemte overens om repoene og de to arbeidslastene. Alle kildene nedenfor ble lest 3. november. Dette er første gjennomgang.

## Forslag til teammøtet

| Prioritet | Foreslått tiltak og grunnlag | Foreslått ansvar og frist | Ferdig når |
|---|---|---|---|
| 1 | Bytt baseimage i `merkeverk-tjenester`. Byggattestene for begge prod-imagene peker på samme base fra byggfila ved R1. Pakkelistene viser 2.1 i basen og i begge ferdige imager. Den nye basen har rettet versjon 2.2. | Byggansvarlig, 6. november | Begge kjører nye digester, og en fersk skann av hver viser at EX-1 er borte. |
| 2 | Vurder eksisterende PR #8 i `merkeverk-format`. Den oppdaterer testverktøyet som utløste EX-2. Låsefila og pakkelista for utgivelsen viser at verktøyet bare brukes i test. | Bibliotekansvarlig, 10. november | Testene består med rettet versjon, og en ny kontroll viser at avhengighetsvarselet er lukket. |
| 3 | Hent status for kodeskanning i `merkeverk-format`. GitHub ga tilgangsfeil. | Repoansvarlig, 5. november | Teamet har et datert, maskert utdrag med analysert revisjon, dekning og åpne funn. Vurder rekkefølgen på nytt hvis utdraget avdekker et mer alvorlig problem. |

Første tiltak har to bekreftede treff i produksjon. Om den berørte funksjonen kalles der, er uavklart. Testjobben for EX-2 har kun lesetilgang til repoet og ingen publiseringsnøkkel i arbeidsflyten ved R2. PR #8 og EX-2 gjelder samme oppdatering.

| Tiltak | Teamets beslutning | Ansvarlig | Dato | Begrunnelse |
|---|---|---|---|---|
| 1 · API | Uavklart | | | |
| 1 · Jobb | Uavklart | | | |
| 2 · Testverktøy | Uavklart | | | |
| 3 · Kodeskanning | Uavklart | | | |

## Dekning

GitHub-utdrag G1 omfatter alle sider med åpne varsler i de tilgjengelige køene. Et tidligere rettet avhengighetsvarsel i `merkeverk-format` er utelatt fra opptellingen. Avhengighetsgrafen og skanningen etter hemmeligheter var oppdatert for begge repoene. Siste kodeanalyse av `merkeverk-tjenester` fullførte ved R1 og omfattet begge arbeidslastene. PR-kolonnen teller åpne Dependabot-PR-er.

| Repo | Avhengighetsvarsler | Kodeskanning | Maskerte hemmelighetsvarsler | PR-er |
|---|---:|---|---:|---:|
| `merkeverk-tjenester` | 0 | 0 | 0 | 0 |
| `merkeverk-format` | 1 (EX-2) | Mangler lesetilgang | 0 | 1 (#8) |

Nais-utdrag N1 viser fullførte skann av de to digestene som kjørte i prod. Digestene har korte navn i eksemplet.

| Repo | Arbeidslast | Digest | Åpne funn |
|---|---|---|---|
| `merkeverk-tjenester` | `merkeverk-api` | IMG-A | 1 (EX-1) |
| `merkeverk-tjenester` | `merkeverk-jobb` | IMG-B | 1 (EX-1) |
| `merkeverk-format` | Bibliotek uten egen utrulling | – | Ikke relevant |

**Uavhengig kontroll.** I API-et ved R1 sjekker leseoperasjonen eierskap. Testen for den revisjonen viser avslag for en annen eier. For jobben omfattet gjennomgangen bygg og skann. Jobbkoden og bibliotekets øvrige kode venter på gjennomgang.

**Eierskap å avklare.** Teamet har GitHub-tilgang til `merkeverk-lab`. Repoet står utenfor tallene over. Vedlikeholderen kan avklare hvem som har ansvaret.
