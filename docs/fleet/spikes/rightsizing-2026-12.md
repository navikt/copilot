# Spike: rightsizing i desember 2026

## Spørsmål

Kan vi sette lavere requests og fjerne ubrukte databaser i fleet- og MCP-appene uten å bryte noe? Hva fulgte med?

## Metode

Leste PR-ene [#3417](https://github.com/navikt/copilot/pull/3417), [#3419](https://github.com/navikt/copilot/pull/3419), [#3420](https://github.com/navikt/copilot/pull/3420) og [#3414](https://github.com/navikt/copilot/pull/3414), og kommentarene i [#3372](https://github.com/navikt/copilot/issues/3372). Bruksmålingene er syv dagers CPU og minne per app, slik de står i PR-beskrivelsene. Denne spiken gjorde ingen egne målinger.

## Resultat

Databaser som ble fjernet:

- **mcp-dolly, dev og prod** (#3417): Postgres er fjernet. Appen bruker minnelager (standard i koden) og kjører med én replika.
- **fleet-gateway, dev** (#3419): Postgres er fjernet. `session_store: memory` og én replika. Prod er uendret.
- **mcp-registry, dev og prod** (#3414): Postgres er fjernet etter at skrive-API-et var borte. Begge miljøene hadde 0 rader i `registry_entry_versions` og `registry_audit` (kommentar i #3372). Sikkerhetskopiene er tatt og beholdes i 90 dager. Instansene ble slettet 4. desember 2026.

Apper som fikk lavere requests (#3420). Bare requests endres. Limits, `GOMEMLIMIT` og replikatall er uendret, så HA-oppsettene med to replikaer beholdes.

| App | Miljø | CPU-request | Minne-request | Målt p95 CPU / maks minne |
| --- | --- | --- | --- | --- |
| mcp-registry | prod | 100m til 20m | 64Mi til 32Mi | 1,1m / 21,0Mi |
| fleet-control | dev | 50m til 10m | 64Mi til 32Mi | 0,8m / 23,9Mi |
| fleet-control | prod | 50m til 15m | 64Mi til 32Mi | 0,9m / 22,5Mi |
| fleet-echo | dev | 20m til 10m | 32Mi (uendret) | 0,3m / 9,3Mi |
| mcp-kodeverk | dev | 10m (uendret) | 64Mi til 32Mi | 0,3m / 8,9Mi |
| mcp-kodeverk | prod | 20m til 10m | 64Mi til 32Mi | 0,3m / 10,2Mi |
| mcp-team-catalog | dev | 10m (uendret) | 64Mi til 32Mi | 0,3m / 8,8Mi |
| mcp-team-catalog | prod | 20m til 10m | 64Mi til 32Mi | 0,3m / 7,7Mi |
| mcp-onboarding | prod | 20m til 10m | 128Mi til 64Mi | 0,6m / 23,6Mi |

Strategi på mcp-dolly: `strategy: Recreate` med én replika, så to pods aldri svarer samtidig. Prisen er noen sekunders nedetid per deploy.

## Tall

| Mål | Verdi | Kilde |
| --- | --- | --- |
| mcp-dolly CPU p95 / maks minne | 0,4m / 13Mi | #3417, 7 dager |
| mcp-dolly requests | 10m CPU / 32Mi, limit 128Mi | #3417 |
| fleet-gateway dev CPU p95 / maks minne | 0,8m / 24,5Mi | #3419, 7 dager |
| fleet-gateway dev requests | 10m CPU / 48Mi, limit 384Mi | #3419 |
| mcp-registry prod CPU p95 / maks minne | 1,1m / 21,0Mi | #3420, 7 dager |
| Radtall mcp-registry, dev og prod | 0 i begge tabellene | #3372, kommentarer 4. desember |
| Sikkerhetskopi mcp-registry | 6,2 MiB per miljø, utløper etter 90 dager | #3372, kommentarer 4. desember |
| Cloud SQL-utnyttelse | Ikke målt | - |

## Hva det betyr

- Målt bruk er lav. Alle p95-verdier for CPU er under 1,2m, og maks minne er under 25Mi. Requests kan settes lavt uten at appene går tom for minne i den målte perioden.
- Minnelagre mister tilstand ved restart. Det gjelder dev-innlogginger, bekreftelsestokener og kvoter i mcp-dolly. Eieren har akseptert dette.
- Radtallene var 0, så ingen data gikk tapt. Sikkerhetskopiene er tatt for sporbarhet.
- Vi vet ikke hvor mye de slettede instansene kostet. Cloud SQL-utnyttelse er ikke målt i denne spiken. Det krever data fra fakturering eller Cloud SQL-metrikker.
- Fremgangsmåten for sletting er beskrevet i [runbooken for å slette en ubrukt database](../runbook-slette-database.md). Tell radene før sletting, og bruk gjenoppretting bare der databasen har data.

## Åpne spørsmål

- Hva sparer vi i kroner? Cloud SQL-utnyttelse må måles før vi kan si noe om det.
- Den midlertidige instansen `mcp-registry-verify` i dev kunne ikke slettes 4. desember. Gjenopprettingen hang fra 3. desember og er meldt til Nais.
- Skal `allowAllUsers: true` i `mcp-registry` fjernes? Spørsmålet står åpent etter at #3372 ble lukket.
