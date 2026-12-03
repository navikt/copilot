# Spike 3318: teammedlemskap i dev

## Spørsmål

Bruker dev-fleet-control Console for teammedlemskap, slik prod gjør, og gir den 503 når oppslaget feiler?

## Metode

Leste miljøvariabler (bare navn, ikke verdier), `app.yaml`, `dev-gcp.yaml` og `auth/teams.go`, og så gjennom loggen etter varsel om manglende Console-binding.

## Resultat

- Dev er allerede bundet til Console. Loggen har ikke varselet «no Console service account bound», og `app.yaml` har utgående regel til Console.
- Med token-sti ignoreres `FLEET_CONTROL_STATIC_TEAMS`. Hemmeligheten er likevel fortsatt montert.
- Hull: uten token-sti og uten statisk liste gir dev en tom medlemsliste (404 på teamruter), ikke 503. Bare andre miljøer gir «ubundet».
- Oppslagsfeil mot Console gir 503 på `/apis`. Ingen test viser det for dev.

## Tall (kilde: kommentar i #3318)

Ingen målinger. Funnene bygger på kode og konfigurasjon.

## Hva det betyr

Dev har paritet med prod i praksis, men feiler mykt i ett tilfelle. Hurtigbufferne er per tjeneste og kan avvike i ett minutt. Tillatelser slås aldri sammen.

Eierbeslutning: navnesjekken godtas som bevis på Console-bruk. Ingen test med personlige tokener.

## Åpne spørsmål

- Å rette den tomme listen følges opp i [#3377](https://github.com/navikt/copilot/issues/3377).
- Å fjerne den statiske hemmeligheten i dev krever eiers godkjenning, fordi medlemskap kan forsvinne.
