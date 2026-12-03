# Spike: Vertex AI, EU-endepunkt for Gemini 4

## Spørsmål

Hvordan kommer vi til Gemini 4 på Vertex AI fra team copilots dev-prosjekt, og holder dataene seg i EU?

## Metode

Dokumentasjon fra Google (modellsiden for Gemini 4 Neon, lokasjonssiden og datastyring), pluss kall mot Vertex i `copilot-dev-e17a`. Eier godkjente forsøket i [#3369](https://github.com/navikt/copilot/issues/3369). Koordinator verifiserte 3. desember 2026.

## Resultat

- Gemini 4 Neon virker i `copilot-dev-e17a` bare med verten `aiplatform.eu.rep.googleapis.com` og lokasjonen `eu`.
- Det globale endepunktet er blokkert av organisasjonsregelen `constraints/gcp.restrictEndpointUsage`.
- De regionale lokasjonene `europe-west4`, `europe-north1` og `europe-west1` har ikke modellen.
- `disableCache=true` er verifisert.
- OpenCode krever:
  - `opencode run --standalone`, fordi bakgrunnstjenesten ikke ser miljøvariabler og konfig
  - leverandøren `google-vertex` med EU-verten som `baseURL`
  - `GOOGLE_VERTEX_PROJECT` og `GOOGLE_VERTEX_LOCATION=eu`

## Tall (kilder: #3369, Googles modellside for Neon)

- Modellsiden lister Standard PayGo, Priority PayGo og Provisioned Throughput på `global` og multiregionene `us` og `eu`. Ingen `europe-*`-regioner.
- Google trener ikke på kundedata uten tillatelse. Hurtigbuffer er på som standard og slettes innen 24 timer.
- Vertex-priser er ikke verifisert. Prissiden ble ikke lest. Copilot-prisene står i `apps/my-copilot/src/lib/model-pricing.ts`.
- Kvoter (RPM/TPM) er ikke verifisert.

## Hva det betyr

Vertex kan prøves fra dev, men bare gjennom EU-endepunktet, og bare med syntetiske data mens ROS og personvurdering gjenstår. Det globale endepunktet gir ingen garanti for hvor data behandles, og er uansett blokkert av org-regelen. Bare Neon er sjekket mot modellsiden. Argon, Carbon og Hydrogen er ikke sjekket.

## Åpne spørsmål

- Vertex-pris per million tokener og mulig regionalt påslag.
- Kvoter per prosjekt og region.
- Dekker Navs Google Cloud-avtale generativ KI på Vertex, og gjelder klausulen om misbrukslogging?
- Hvordan Nais-arbeidslaster autentiserer mot GCP (workload identity federation). Nais-utsteder må bekreftes med Nais først.
- Budsjettvarsel på 150 USD er ikke laget. Det krever tilgang til faktureringskontoen.
- ROS og personvurdering venter hos eier. Ingen borger- eller saksdata i noen modell; i dev er bare syntetiske data tillatt.
