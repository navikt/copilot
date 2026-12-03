# Spike 3319: dev-først-utrulling

## Spørsmål

Kan fleet-control, fleet-gateway og my-copilot rulles ut til dev først og til prod bare etter at dev er testet?

## Metode

Leste arbeidsflytene `fleet-control.yaml`, `fleet-gateway.yaml`, `my-copilot.yaml` og den delte `mise-build-deploy-nais.yaml`. Leste digesten som kjører i dev for my-copilot og fleet-gateway.

## Resultat

- I dag ruller alle tre til dev og prod likt og samtidig. Jobben `deploy` er én matrise over klyngene uten `needs`, så prod venter ikke på dev.
- PR-utrulling (`deploy-pr-to-dev` i my-copilot) legger PR-bilder i samme dev-app. Dev-digesten kan derfor byttes etter en test.
- Dev-først er mulig med to endringer i den delte arbeidsflyten: del `deploy` i `deploy-dev` og `deploy-prod` med `needs` på dev og smoke-test, og la `deploy-prod` bruke et GitHub-miljø med beskyttelsesregler.

## Tall (kilde: kommentar i #3319)

Ingen målinger. Digesten leses med `kubectl get deploy -o jsonpath` på containerbildet.

## Hva det betyr

Før prod: sammenlign digesten som kjører i dev med bildet som skal ut, og stopp hvis de er ulike. Skjemaendringer må være bakoverkompatible, slik at dev kan rulles tilbake til forrige digest.

## Åpne spørsmål

- Ingen gren er prøvd.
- Venter `nais/deploy` på utrulling (`wait`)? Ikke bekreftet.
- Arbeidsflyten deles med andre apper. Innføres som valgfri `dev-first`-inngang, standard av.
