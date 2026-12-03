# 0001: Ett grensesnitt, to kontrollplan

## Status

Vedtatt 3. desember 2026 av eier. Følges opp i [#3315](https://github.com/navikt/copilot/issues/3315) og [#3308](https://github.com/navikt/copilot/issues/3308).

## Kontekst

Dev og prod har hver sin fleet-control med egen database og eget livsløp. Brukere må i dag bytte mellom to grensesnitt for å se samme MCP-server i begge miljøer. Vi vil styre begge fra `ki-utvikling.nav.no/fleet`, uten å slå sammen databasene og uten å la dev få makt over prod.

## Beslutning

Alternativ B: ett grensesnitt, ett API og to kontrollplan.

- `/api/fleet/v1` ligger i prod-my-copilot. Hvert kall har et eksplisitt felt `environment` (`dev-gcp` eller `prod-gcp`).
- Prod kaller dev. Dev kaller aldri prod. Vi migrerer ikke data mellom databasene.
- Hvert plan eier sin policy, sine skrivinger, sin revisjon og sine øyeblikksbilder. Gatewayer og registre henter øyeblikksbilder fra eget plan.
- Serversiden viser Dev og Prod stablet, med egne handlinger og egne godkjenningsregler. Ingen faner.
- En skriving går bare til det valgte miljøet. Ved tapt svar er resultatet ukjent (`write_outcome_unknown`). Ingen automatisk nytt forsøk og ingen reserveløsning mot det andre planet.
- Brukerinndata velger miljø, aldri mål-URL eller token-mål. Hver mottaker validerer audience, utsteder, utløp og godkjent klient selv.
- Dev-fleet-control får én ingress, bare for `/apis/fleet.nav.no/v1alpha1` (se [spike 3317](../spikes/3317-dev-ingress.md)).

## Konsekvenser

- Dev-brukere er avhengige av prod-my-copilot. Et utfall der stopper sentral styring av begge plan.
- Kontrakten må være uavhengig av Next.js og av private `v1alpha1`-typer, og kan flyttes bak en annen backend senere.
- Lesing returnerer delvis svar (`complete: false`) når ett plan feiler. Hull fylles aldri fra det andre planet.
- Prod-my-copilot må tåle at dev og prod kjører ulike versjoner.
- Ingress på dev-fleet-control krever ROS [#288](https://github.com/navikt/copilot/issues/288) og en ny sikkerhetsgjennomgang før prod-kallet slås på.
- Senere flytting til én database kan skje uten å endre API-et: bytt de to målene bak API-et med én backend som velger miljø per kall.
- Utrulling må gå dev først ([spike 3319](../spikes/3319-dev-forst-utrulling.md)). Teammedlemskap i dev må komme fra Console ([spike 3318](../spikes/3318-teammedlemskap-dev.md)).

## Alternativer

**A: ett kontrollplan med ett miljø per server.** Slå sammen til én fleet-control og én database. Enklere grensesnitt, men krever datamigrering og gir dev og prod felles feilflate og felles autoritet. Forkastet nå. Beholdes som mulig senere steg.

**Miljø i nøkkelen.** Legg miljøet inn i ressursnavnet (`navn-dev`, `navn-prod`) og behold ett plan. Gir uklar identitet og lekker miljø inn i lenker, grants og revisjon. Forkastet. I valgt løsning er identiteten `(kind, environment, team, name)`.
