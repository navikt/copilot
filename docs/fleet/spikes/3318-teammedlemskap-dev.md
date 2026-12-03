# Spike 3318: teammedlemskap i dev

## Spørsmål

Bruker dev-fleet-control Console for teammedlemskap, slik prod gjør, og gir den 503 når oppslaget feiler?

## Metode

Leste miljøvariabler (bare navn, ikke verdier), `app.yaml`, `dev-gcp.yaml` og `auth/teams.go`, og så gjennom loggen etter varsel om manglende Console-binding.

## Resultat

- Dev er allerede bundet til Console. Loggen har ikke varselet «no Console service account bound», og `app.yaml` har utgående regel til Console.
- Med token-sti ignoreres `FLEET_CONTROL_STATIC_TEAMS`. Hemmeligheten er likevel fortsatt montert.
- Hull (funnet da): uten token-sti og uten statisk liste ga dev en tom medlemsliste (404 på teamruter), ikke 503. Bare andre miljøer ga «ubundet».
- Oppslagsfeil mot Console gir 503 på `/apis`. Ingen test viser det for dev.

## Tall (kilde: kommentar i #3318)

Ingen målinger. Funnene bygger på kode og konfigurasjon.

## Hva det betyr

Dev bruker Console, som prod, men feilet mykt i ett tilfelle. Det er rettet: dev uten medlemskilde gir nå 503 ([#3379](https://github.com/navikt/copilot/pull/3379), merget og deployet). Hurtigbufferne er per tjeneste og kan avvike i ett minutt. Tillatelser slås aldri sammen.

Eierbeslutning: navnesjekken godtas som bevis på at dev bruker Console. Den viser ikke at `whoami` gir samme svar i dev og prod for eier, `copilot`-medlem og ikke-medlem. Den sammenligningen er ikke gjort, og det blir ingen test med personlige tokener.

## Åpne spørsmål

- Teammedlemskap som bare fantes i den statiske listen er ikke kartlagt.
- Å fjerne den statiske hemmeligheten i dev krever eiers godkjenning, fordi medlemskap kan forsvinne.
