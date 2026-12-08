# Release av fleet-deploy-workflowen

For release-admins i team copilot. Teamene bruker `@v1` og gjør ingenting selv.

## Release-admins

Bare disse kan flytte taggen `v1` (bypass på tag-regelsettet for `refs/tags/v*`):

- (fylles inn ved første release)

## Slik gir du ut commit C

1. **Image.** En endring i `apps/fleet-ci/cmd/fleet-deploy-action` merges til `main`. Workflowen `fleet-deploy-image` bygger og pusher imaget og skriver digesten i jobboppsummeringen. Sjekk at imaget kan hentes uten innlogging (`docker pull` fra en maskin uten GCP-tilgang).
2. **Digest-PR.** En PR bytter `@sha256:...` i `.github/workflows/fleet-deploy.yaml` til den nye digesten. Merge etter review. Merge-commiten er C. Endrer du bare YAML-en, hopper du over steg 1.
3. **Tillat C.** En PR legger C til `FLEET_CI_WORKFLOW_SHAS` i fleet-controls dev-konfigurasjon. Merge og deploy.
4. **Sjekk før tagging.**
   - C er en forgjenger til `origin/main`: `git merge-base --is-ancestor C origin/main`.
   - Hver klare fleet-control-pod i hvert åpent cluster har både C og P (nåværende `v1`, målet for tilbakerulling) i `FLEET_CI_WORKFLOW_SHAS`, uten utløpt dato: `kubectl --context dev-gcp -n copilot get pods -l app=fleet-control -o jsonpath='{range .items[*]}{.metadata.name} {.spec.containers[0].env[?(@.name=="FLEET_CI_WORKFLOW_SHAS")].value}{"\n"}{end}'`. Legg til `--context prod-gcp` når prod åpner.
   - Noter gammel `v1`: `git ls-remote origin refs/tags/v1`.
5. **Flytt taggen** med compare-and-swap: `git push --force-with-lease=refs/tags/v1:<gammel> origin C:refs/tags/v1`.
6. **Logg** `gammel → ny, fleet-control-revisjon, hvem, når` nederst i denne filen.
7. **e2e.** Kjør navikt/fleet-e2e-dev. Den må være grønn. Første gang: sjekk at `job_workflow_ref` er `navikt/copilot/.github/workflows/fleet-deploy.yaml@refs/tags/v1` og `job_workflow_sha` er C.

Når en SHA blir erstattet, får den utløpsdato 30 dager fram: `FLEET_CI_WORKFLOW_SHAS=<gammel>@ÅÅÅÅ-MM-DD,<ny>`. En fjernet SHA legges aldri inn igjen.

## Tilbakerulling ved feil

1. Sjekk at P står på hver pod i hvert åpent cluster (som steg 4).
2. Flytt `v1` tilbake til P med compare-and-swap.
3. Fjern C fra listen.

## Tilbakerulling ved sikkerhetsfeil

1. Flytt `v1` tilbake til P med en gang.
2. Slå på Pause for `ci` (#3601). Da svarer fleet 503 på alle kall fra CI.
3. Fjern C fra listen og deploy. Sjekk at hver pod avviser C.
4. Slå av Pause.
5. Gå gjennom det som ble skrevet av kjøringer på C.

En flyttet tagg stopper ikke jobber som kjører, og angrer ikke det som er skrevet.

## Ikke laget ennå

`release-check` som skript og en egen release-workflow med `concurrency`-gruppe og miljø med godkjennere. Til de finnes, følger release-admin stegene over for hånd, én release om gangen.

## Logg

| Gammel | Ny | fleet-control-revisjon | Hvem | Når |
|---|---|---|---|---|
