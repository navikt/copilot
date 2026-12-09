# Release av fleet-deploy-workflowen

For release-admins i team copilot. Teamene bruker `@v1` og gjør ingenting selv.

## Release-admins

Bare disse flytter taggen `v1`. Ruleset 29127036 «fleet-deploy release tag v1» beskytter `refs/tags/v1` (update, deletion, non_fast_forward). Å flytte `v1` krever admin-bypass.

- (fylles inn ved første release)

## Slik gir du ut commit C

Workflowen bygger klienten fra kildekoden i `apps/fleet-ci/cmd/fleet-deploy-action` på sin egen commit (`job.workflow_sha`). Det finnes ikke noe image eller digest. Å gi ut en ny versjon er å flytte den tillatte workflow-SHA-en.

1. **Merge.** Endringen i workflowen eller i `apps/fleet-ci/cmd/fleet-deploy-action` merges til `main` etter review. Merge-commiten er C.
2. **Tillat C.** En PR legger C til `FLEET_CI_WORKFLOW_SHAS` i fleet-controls dev-konfigurasjon. Merge og deploy.
3. **Sjekk før tagging.**
   - C er en forgjenger til `origin/main`: `git merge-base --is-ancestor C origin/main`.
   - Hver klare fleet-control-pod i hvert åpent cluster har både C og P (nåværende `v1`, målet for tilbakerulling) i `FLEET_CI_WORKFLOW_SHAS`, uten utløpt dato: `kubectl --context dev-gcp -n copilot get pods -l app=fleet-control -o jsonpath='{range .items[*]}{.metadata.name} {.spec.containers[0].env[?(@.name=="FLEET_CI_WORKFLOW_SHAS")].value}{"\n"}{end}'`. Legg til `--context prod-gcp` når prod åpner.
   - Noter gammel `v1`: `git ls-remote origin refs/tags/v1`.
4. **Flytt taggen** med compare-and-swap: `git push --force-with-lease=refs/tags/v1:<gammel> origin C:refs/tags/v1`.
5. **Logg** `gammel → ny, fleet-control-revisjon, hvem, når` nederst i denne filen.
6. **e2e.** Kjør navikt/fleet-e2e-dev. Den må være grønn. Første gang: sjekk at `job_workflow_ref` er `navikt/copilot/.github/workflows/fleet-deploy.yaml@refs/tags/v1` og `job_workflow_sha` er C. Jobboppsummeringen viser hvor lang tid byggingen av klienten tok.

Når en SHA blir erstattet, får den utløpsdato 30 dager fram: `FLEET_CI_WORKFLOW_SHAS=<gammel>@ÅÅÅÅ-MM-DD,<ny>`. En fjernet SHA legges aldri inn igjen.

## Tilbakerulling ved feil

1. Sjekk at P står på hver pod i hvert åpent cluster (som steg 3).
2. Flytt `v1` tilbake til P med compare-and-swap.
3. Fjern C fra listen.

## Tilbakerulling ved sikkerhetsfeil

1. Flytt `v1` tilbake til P med en gang.
2. Slå på «Pause deploy fra Git» på `/fleet/pause` (scope `ci`, #3601). Da svarer fleet-control 503 på alle `applysets`-kall fra fleet-ci, også forhåndsvisningen i pull requests. Jobbene går som vanlig.
3. Fjern C fra listen og deploy. Sjekk at hver pod avviser C.
4. Slå av pausen for deploy fra Git.
5. Gå gjennom det som ble skrevet av kjøringer på C.

En flyttet tagg stopper ikke jobber som kjører, og angrer ikke det som er skrevet.

## Ikke laget ennå

`release-check` som skript og en egen release-workflow med `concurrency`-gruppe og miljø med godkjennere. Til de finnes, følger release-admin stegene over for hånd, én release om gangen.

## Logg

| Gammel | Ny | fleet-control-revisjon | Hvem | Når |
|---|---|---|---|---|
