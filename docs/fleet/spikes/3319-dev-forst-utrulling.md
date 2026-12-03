# Spike 3319: dev-først-utrulling

## Spørsmål

Kan fleet-control, fleet-gateway og my-copilot rulles ut til dev først og til prod bare etter at dev er testet?

## Metode

Leste arbeidsflytene `fleet-control.yaml`, `fleet-gateway.yaml`, `my-copilot.yaml` og den delte `mise-build-deploy-nais.yaml`. Leste digesten som kjører i dev for my-copilot og fleet-gateway.

## Resultat

- Slik var det da spiken ble gjort: alle tre rullet til dev og prod likt og samtidig. Jobben `deploy` var én matrise over klyngene uten `needs`, så prod ventet ikke på dev. Siden er det rettet ([#3381](https://github.com/navikt/copilot/pull/3381)): fleet-control, fleet-gateway og my-copilot bruker `deploy-prod-after-dev: true`, og `deploy-prod` har `needs` på `deploy-dev`. Dev før prod er bekreftet på første kjøring.
- PR-utrulling (`deploy-pr-to-dev` i my-copilot) legger PR-bilder i samme dev-app. Dev-digesten kan derfor byttes etter en test.
- Forslaget i #3319 var å dele `deploy` i `deploy-dev` og `deploy-prod` med `needs` på dev og en smoke-test, og la `deploy-prod` bruke et GitHub-miljø med beskyttelsesregler. Levert: `deploy-prod` venter på `deploy-dev` og bruker GitHub-miljøet `prod-gcp`, som bare tillater utrulling fra `main`. Ingen smoke-test eller manuell godkjenning kreves.

## Tall (kilde: kommentar i #3319)

Ingen målinger. Digesten leses med `kubectl get deploy -o jsonpath` på containerbildet.

## Hva det betyr

Mulig neste steg: sammenlign digesten som kjører i dev med bildet som skal ut, og stopp hvis de er ulike. Skjemaendringer må være bakoverkompatible, slik at dev kan rulles tilbake til forrige digest.

## Åpne spørsmål

- `nais/deploy` venter på utrullingen (bekreftet i #3381).
- Arbeidsflyten deles med andre apper. Inngangen er valgfri og av som standard.
