# Spike 3317: dev-ingress for fleet-control

## Spørsmål

Hvordan kan prod-my-copilot nå dev-fleet-control uten å eksponere resten av tjenesten?

## Metode

Leste Nais-dokumentasjonen og applikasjonsspesifikasjonen, og rutene i koden. Etter eierens godkjenning ble en dev-ingress deployet ([#3382](https://github.com/navikt/copilot/pull/3382)) og testet fra naisdevice.

## Resultat

- Nais har én grense som passer: ingress med sti. Egen lytter, egen port per ingress og metodefilter finnes ikke. `accessPolicy.inbound` filtrerer ikke ingress.
- Valgt løsning: én ingress med sti `/apis/fleet.nav.no/v1alpha1` i dev. Prod har ingen ingress.
- Appen må selv håndheve metode og klient-ID.

## Tall (kilde: kommentar i #3317, 3. desember 2026)

- Uten token gir `/apis/fleet.nav.no/v1alpha1/{whoami,mcpservers,mcpservercatalogentries,agentprofiles}` 401.
- `/internal`, `/admin`, `/runtime`, `/probe`, `/health`, `/ready`, `/metrics` og `/` gir 404.
- Fem omgåingsforsøk med `..`, `%2f`, `%2e%2e`, `v1alpha10` og `//` ga 404, aldri 200.
- Ingen fleet-control-ingress i prod.
- 0 feil mot fleet-control i Loki siste 30 minutter etter deploy, fra my-copilot, fleet-gateway og mcp-registry.

## Hva det betyr

Stien er en brukbar grense: bare styringsrutene kan nås utenfra, og de krever gyldig Entra-token. Ingressen alene er ikke nok. Mottakeren må validere klient og person selv.

## Åpne spørsmål

- ROS [#288](https://github.com/navikt/copilot/issues/288) og sikkerhetsgjennomgangen må dekke at alle ruter under `/apis/fleet.nav.no/v1alpha1` kan nås med gyldig token.
- Prod-kallet slås ikke på før mottakerkontrollene er på plass.
