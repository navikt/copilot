# Runbook: slette en ubrukt Nais-database

Bruk denne når en app ikke bruker Postgres lenger og databasen skal slettes. Saken er #3372.

Sletting er uopprettelig. Eieren må gi direkte klarsignal før du kjører `nais postgres delete`. En sikkerhetskopi som er tatt via CLI, beholdes etter sletting.

## Steg

1. **Fjern referansene i koden.** Kodeendringen (PR) fjerner all bruk av databasen. Deploy den og kontroller at deployet har 0 referanser til postgres. Søk etter `postgres` i `.nais/` og i miljøvariablene til den kjørende podden.

2. **Tell radene først.** Gjør dette før alt annet. Bare tall, ingen innhold:

   ```sh
   nais postgres psql <db> -e <env> -t <team> --access-level read --reason "..."
   ```

   Kjør `select count(*) from <tabell>;` for hver tabell. Tabellene finner du med `\dt` i samme sesjon.

3. **Tom database: sikkerhetskopi, deretter sletting.** Ikke gjenopprett en tom database for å teste. Gjenopprettingen henger i pgrator når det ikke finnes WAL.

   ```sh
   nais postgres backup create <db> -e <env> -t <team> --retention-days 90 --yes
   ```

4. **Database med lite trafikk, men med data:**
   1. Kjør `select pg_switch_wal();` før sikkerhetskopien, slik at WAL er med.
   2. Ta sikkerhetskopien.
   3. Gjenopprett den til en midlertidig instans og sammenlign radtallene med steg 2.
   4. Slett den midlertidige instansen.

   Hvis gjenopprettingen henger, meld det til Nais. Ikke slett originalen før sammenligningen er gjort.

5. **Slett.**

   ```sh
   nais postgres delete <db> -e <env> -t <team> --yes
   ```

   Før du kjører kommandoen:
   - Kontroller at appen er klar (`1/1` ready).
   - Kontroller at sikkerhetskopien finnes.
   - Bekreft at eieren har gitt klarsignal for akkurat denne databasen og miljøet.

   Bekreftelsesteksten i CLI-et sier «All data and backups». Frittstående sikkerhetskopier overlever likevel sletting. Det så vi i prod 4. desember 2026.

## Etterpå

- Sjekk at appen fortsatt er klar og at `/ready` svarer.
- Hvis den midlertidige instansen ikke kan slettes, står den i Nais-konsollen til Nais har ryddet opp. Meld det i saken.
- Før du lukker saken, skriv resultatet for hvert steg i kommentarer.
