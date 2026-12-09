# Publiser til fleet fra GitHub

## Kort fortalt

Legg filene for fleet i `.nais/fleet/` og legg til én jobb i repoet. En PR gir en prøvekjøring. En push til `main` publiserer.

```yaml
# .github/workflows/fleet.yaml
name: fleet
on:
  pull_request:
    paths: [".nais/fleet/**"]
  push:
    branches: [main]
    paths: [".nais/fleet/**"]
jobs:
  fleet:
    if: ${{ !startsWith(github.head_ref, 'fleet/') }}
    permissions:
      id-token: write
      contents: read
    uses: navikt/copilot/.github/workflows/fleet-deploy.yaml@v1
    with:
      cluster: dev-gcp
```

- `cluster` er påkrevd. Bruk `dev-gcp`. Prod er ikke åpnet ennå.
- Bruk alltid `@v1`. Team copilot flytter `v1` når det kommer en ny versjon, så du trenger aldri å oppdatere selv.
- Bruk ikke `branches-ignore` på `pull_request`. Filteret gjelder målbranchen og stopper ikke PR-er fra agenter. Betingelsen `if` på jobben gjør det.

## Før du starter

Repoet trenger en repo-tilgang i fleet. Den gir repoet lov til å publisere til teamets namespace. Se [/fleet](https://ki-utvikling.ekstern.dev.nav.no/fleet).

Repoet erklærer repo-tilgangen i `.nais/fleet/repositorybinding.yaml` (kind `RepositoryBinding`). Workflowen sender erklæringen for seg og viser den i oppsummeringen som «Erklæring: namespace/navn». Den blir aldri publisert som et objekt.

## Filene i `.nais/fleet/`

- Workflowen leser bare filer rett i `.nais/fleet/`, ikke i undermapper.
- Bare filer som slutter på `.yaml`, leses. Andre filer (`.yml`, `.json`, `README`) blir ignorert og listet i oppsummeringen under «Ignorerte filer i `.nais/fleet/`».
- Hver fil har ett YAML-dokument. Et dokument nummer to (`---`) gir feil.
- Samme nøkkel to ganger i en fil gir feil. Det gjør også YAML-ankere, alias (`&`, `*`) og `<<`.
- Hver fil har `apiVersion: fleet.nav.no/v1alpha1`, en `kind`, `metadata.namespace` og `metadata.name`. Navn og namespace er tekst, og `metadata` har ingen andre felt.
- Øverst i filen er bare `apiVersion`, `kind`, `metadata` og `spec` lov. Andre felt (for eksempel `status` eller en skrivefeil som `sepc`) gir feil.
- En mappe som heter noe med `.yaml`, gir feil.
- Workflowen leser filene slik de er i commiten, ikke slik de ligger i arbeidskatalogen. `.gitattributes` endrer ikke det som blir sendt.
- To filer med samme kind, namespace og navn gir feil.
- Grenser: høyst 50 objektfiler (`.yaml`, uten `repositorybinding.yaml`), høyst 64 KiB per fil og høyst 256 KiB til sammen.
- Symbolske lenker er ikke lov, verken for `.nais`, `.nais/fleet` eller filene. De gir feil.

Feil i en fil stopper hele kjøringen før noe blir sendt. Ingenting blir publisert halvveis.

Eksempel:

```yaml
apiVersion: fleet.nav.no/v1alpha1
kind: MCPServer
metadata:
  namespace: team-a
  name: min-server
spec:
  # se /fleet for feltene
```

Kinds som virker i dag: `MCPServer`. Agentprofiler og app-tilganger kommer senere.

## Hva workflowen sender

Workflowen sender én forespørsel (ApplySet) til fleet. Hvert objekt har feltene fra filen og `source`, som sier hvilken fil og hvilken Git-blob det kom fra. Erklæringen fra `repositorybinding.yaml` sendes for seg, uten `spec`. Har erklæringen `spec`, står det i oppsummeringen at den ikke blir sendt.

```json
{
  "apiVersion": "fleet.nav.no/v1alpha1",
  "kind": "ApplySet",
  "spec": {
    "repositoryID": 123456789,
    "sha": "<commit>",
    "objects": [
      {
        "apiVersion": "fleet.nav.no/v1alpha1",
        "kind": "MCPServer",
        "metadata": {"namespace": "team-a", "name": "min-server"},
        "spec": {},
        "source": {"path": ".nais/fleet/min-server.yaml", "blob": "<blob-sha>"}
      }
    ],
    "declaration": {
      "apiVersion": "fleet.nav.no/v1alpha1",
      "kind": "RepositoryBinding",
      "metadata": {"namespace": "team-a", "name": "mitt-repo"},
      "source": {"path": ".nais/fleet/repositorybinding.yaml", "blob": "<blob-sha>"}
    }
  }
}
```

## PR gir prøvekjøring, `main` publiserer

- `pull_request`: prøvekjøring. Ingenting blir lagret. Oppsummeringen heter «Fleet: prøvekjøring».
- `push` og `workflow_dispatch` på standardbranchen: publisering. Oppsummeringen heter «Fleet: publisering».
- `push` eller `workflow_dispatch` på en annen branch blir avvist.

Det er fleet som avgjør hva som er prøvekjøring og publisering, ut fra hendelsen GitHub har signert.

## Godkjenning

Noen endringer må godkjennes før de blir publisert. Jobben er likevel grønn.

- Ved publisering står det «Venter på godkjenning», med lenke til /fleet.
- I en PR står det hvem som må godkjenne etter merge:
  - «Venter på godkjenning fra team copilot»: ny app eller ny klient-ID, en agentprofil som byttes til «På vegne av team», eller en MCP-server som gir mer tilgang enn før.
  - «Venter på godkjenning fra teamet som eier team-b/server»: objektet bruker en server et annet team eier. Navnet vises bare når serveren er en av filene i samme kjøring. Ellers står det «fra teamet som eier en server objektet bruker».

Team copilot kan godkjenne et utkast fra CI selv om endringen kom fra deres egen push. CI-utkast lagrer ikke hvem som pushet, så sjekken mot egen godkjenning slår ikke til. Branch protection i teamets repo er eneste kontroll (F153, se [SECURITY.md](../../SECURITY.md)).

## Slette

Fjerner du en fil, sletter ikke publiseringen noe. Fleet lagrer et sletteforslag, og oppsummeringen viser «Sletteforslag opprettet». Bekreftelse av sletteforslag kommer senere. Legger du filen tilbake før det, faller forslaget bort.

Bare objekter som er opprettet fra dette repoet, og som sist ble endret fra Git, får sletteforslag. Objekter som er laget eller endret i /fleet, får det aldri.

Etiketter (`labels`) og annotasjoner (`annotations`) styres i /fleet. Publiseringen endrer dem ikke, og en endring av dem i /fleet stopper ikke neste publisering.

Gir du en fil nytt navn fra `.yaml` til `.yml`, blir den ignorert. Da viser oppsummeringen et sletteforslag og den ignorerte filen ved siden av.

Alle objekter kan ikke slettes fra Git på én gang. En tom `.nais/fleet/` blir avvist. Bruk /fleet.

## Agentbrancher

Agenter lager branches som begynner på `fleet/`. Plattform-workflowen hopper over PR-er fra slike branches, og caller-eksemplet over gjør det samme.

Råd for teamets egne workflows (RT-01):

- Alt som deployer eller bruker secrets eller OIDC, kjører på `push` med `branches: [main]`.
- `pull_request`-workflows med slike rettigheter får samme betingelse på jobben: `if: ${{ !startsWith(github.head_ref, 'fleet/') }}`.
- Bruk ikke `branches-ignore` på `pull_request` for dette. Det filteret gjelder målbranchen.

Fjerner teamet `paths`-filteret, kjører hver push til `main` en publisering av det som ligger i `.nais/fleet/`. Det publiserer ikke noe nytt, men kjører oftere.

## PR fra fork

PR-er fra fork, og PR-er der GitHub ikke oppgir hvilket repo endringen kommer fra, kjører ikke fleet-sjekken. Oppsummeringen sier: «PR fra fork: fleet-sjekken kjører ikke. Den kjører når endringen er på en branch i repoet.»

## Kjøre på nytt

Bruk «Re-run all jobs». «Re-run failed jobs» bruker samme versjon av workflowen som første gang. Er den versjonen trukket tilbake, blir kjøringen avvist.

## Sikkerhet

Fleet stoler på det plattform-workflowen sjekker ut ved commiten i tokenet. Workflowen leser filene som data og kjører ingen kode fra repoet. Den sender aldri tokenet videre enn til fleet.

## Feilmeldinger

Jobben blir rød ved feil. Oppsummeringen viser hva som er galt og hva du gjør. Den lenker hit.

<a id="feil-cluster"></a>
### Ukjent `cluster`

«Ukjent `cluster`. Bruk `dev-gcp`.» Verdien mangler eller er feil. Sett `with: cluster: dev-gcp`.

<a id="feil-prod"></a>
### Prod er ikke åpnet

«Fleet-ci er ikke åpnet i prod ennå.» Bruk `cluster: dev-gcp` til prod åpner.

<a id="feil-id-token"></a>
### Mangler tillatelse til token

Jobben som kaller workflowen, må ha `permissions: id-token: write` og `contents: read`. Fikk jobben ikke token fra GitHub, kjør den på nytt.

<a id="feil-klient"></a>
### Klienten er ikke bygd fra workflowen

Workflowen bygger fleet-klienten fra commiten til workflowen som kjører. Viser tokenet fra GitHub en annen workflow eller commit, sender klienten ingenting. Meld fra i #ki-produktutvikling-diskusjon.

<a id="feil-filer"></a>
### En fil kan ikke brukes

Oppsummeringen sier hvilken fil og hva som er galt. Se reglene under [Filene i `.nais/fleet/`](#filene-i-naisfleet). Ingenting er sendt.

<a id="feil-uventet"></a>
### Uventet svar

«Uventet svar fra fleet. Ingenting er bekreftet.» Svaret var ikke slik workflowen venter. Sjekk /fleet, og meld fra i #ki-produktutvikling-diskusjon med forespørsels-ID-en fra oppsummeringen.

<a id="feil-ukjent"></a>
### Utfallet er ukjent

«Utfallet er ukjent. Sjekk /fleet, og kjør jobben på nytt.» Forespørselen ble sendt, men svaret kom aldri. Publiseringen kan ha gått gjennom. Workflowen prøver ikke på nytt av seg selv.

<a id="feil-400"></a>
### 400 `BadRequest`

Plattform-workflowen sendte ugyldig JSON. Meld fra i #ki-produktutvikling-diskusjon.

<a id="feil-401"></a>
### 401 `Unauthorized`

Tokenet ble ikke godtatt. Kjør jobben på nytt. Sjekk `permissions: id-token: write`.

<a id="feil-403"></a>
### 403 `Forbidden`

Hendelsen eller branchen er ikke tillatt, eller repo-tilgangen er trukket tilbake (se /fleet). Fleet kjører på `pull_request`, og på `push` og `workflow_dispatch` på standardbranchen.

<a id="feil-403-workflow"></a>
### 403 `WorkflowNotAllowed`

Workflowen eller versjonen er ikke godkjent. Bruk `navikt/copilot/.github/workflows/fleet-deploy.yaml@v1`. Kjør hele workflowen på nytt, ikke bare feilede jobber.

<a id="feil-403-erklaering"></a>
### 403 `DeclarationMissing` eller `DeclarationMismatch`

Repoet mangler `.nais/fleet/repositorybinding.yaml`, eller erklæringen peker ikke på en godkjent repo-tilgang for dette repoet. Sjekk at namespace og navn i erklæringen er de samme som i /fleet.

<a id="feil-403-branch"></a>
### 403 `BranchNotProtected`

Publisering kjører bare fra standardbranchen repo-tilgangen gjelder, og den branchen må være beskyttet med branch protection eller et ruleset. Har standardbranchen endret seg, må repo-tilgangen endres i /fleet.

<a id="feil-403-namespace"></a>
### 403 `NamespaceMismatch`

Et objekt ligger i et annet namespace enn repo-tilgangen. Alle filer i `.nais/fleet/` bruker namespace fra erklæringen.

<a id="feil-404"></a>
### 404

Fant ingen repo-tilgang for dette repoet. Se /fleet.

<a id="feil-409"></a>
### 409 `StaleRun` eller `OperationConflict`

En nyere commit er allerede publisert, eller denne commiten ble sendt før med annet innhold. Kjør workflowen fra siste commit på `main`.

<a id="feil-409-konflikt"></a>
### 409 `Conflict`

Et objekt er endret i /fleet utenfor Git, så ingenting ble publisert. Oppsummeringen sier per objekt hva du gjør:

- Endret i /fleet etter siste publisering: gjør repoet likt /fleet, eller angre endringen i /fleet.
- Finnes allerede i /fleet: slett den i /fleet, eller gi den nytt navn i repoet.
- En person har en endring som venter på godkjenning i /fleet.

<a id="feil-409-bundet"></a>
### 409 `RepositoryAlreadyBound`

Repoet er allerede koblet til en annen repo-tilgang i fleet. Ingenting er publisert. Se /fleet.

<a id="feil-409-registernavn"></a>
### 409 `RegistryNameTaken`

Registernavnet (`spec.registry.name`) brukes av en annen server. Ingenting er publisert. Velg et annet navn.

<a id="feil-409-storrelse"></a>
### 409 `OverTeamBudget` og `OverSnapshotBudget`

- `OverTeamBudget`: teamets servere blir for store til å publiseres samlet. Fjern eller krymp servere i `.nais/fleet/`.
- `OverSnapshotBudget`: fleet har ikke plass til flere ruter nå. Meld fra i #ki-produktutvikling-diskusjon.

Ingenting er publisert.

<a id="feil-409-ruter"></a>
### 409 `InvalidSnapshot`

Endringen ville gitt et ugyldig rutesett i fleet. Ingenting er publisert. Meld fra i #ki-produktutvikling-diskusjon.

<a id="feil-413"></a>
### 413

Forespørselen (ApplySet) er over 256 KiB. Del opp eller fjern objekter i `.nais/fleet/`.

<a id="feil-415"></a>
### 415

Plattform-workflowen sendte feil innholdstype. Meld fra i #ki-produktutvikling-diskusjon.

<a id="feil-422"></a>
### 422 Ugyldig innhold

Oppsummeringen viser hvilke felt som er feil og hvorfor. Felt workflowen ikke kjenner, vises som «et felt».

<a id="feil-422-registernavn"></a>
### 422 `RegistryNameNotYours`

Teamet kan ikke bruke dette registernavnet. Bruk `no.nav.<namespace>/<navn>` eller `io.github.navikt/<namespace>`.

<a id="feil-429"></a>
### 429

For mange forespørsler. Vent så mange sekunder som oppsummeringen sier, og prøv igjen.

<a id="feil-503"></a>
### 503

Fleet er utilgjengelig eller satt på pause. Workflowen prøver én gang til hvis ventetiden er 30 sekunder eller mindre. Prøv igjen senere.

## Versjoner

Team copilot gir ut nye versjoner av workflowen. Se [release.md](release.md).
