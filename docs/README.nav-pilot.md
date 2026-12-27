# 🧭 nav-pilot

nav-pilot er et CLI-verktøy og en KI-agent for Nav-utvikling med GitHub Copilot, opencode og pi (eksperimentell).

📖 **Online docs (primær):** https://ki-utvikling.nav.no/nav-pilot  
📝 **Endringslogg:** [CLI](nav-pilot-changelog/cli.md) og [agenter og skills](nav-pilot-changelog/agenter-og-skills.md)

## Kom i gang

```bash
# Anbefalt: Homebrew (macOS), nav-pilot og påkrevd isolasjon
brew install navikt/tap/nav-pilot navikt/tap/cplt

# Anbefalt på Linux (Debian, Ubuntu): apt-arkivet
curl -fsSL -o /tmp/navikt-archive-keyring.gpg https://navikt.github.io/apt/keyring/navikt-archive-keyring.gpg \
  && test -s /tmp/navikt-archive-keyring.gpg \
  && sudo install -m 644 /tmp/navikt-archive-keyring.gpg /usr/share/keyrings/navikt-archive-keyring.gpg \
  && echo "deb [signed-by=/usr/share/keyrings/navikt-archive-keyring.gpg] https://navikt.github.io/apt stable main" \
    | sudo tee /etc/apt/sources.list.d/navikt.list >/dev/null \
  && sudo apt update && sudo apt install nav-pilot cplt \
  || echo "Klarte ikke å installere fra apt-arkivet. Sjekk at du når https://navikt.github.io/apt, eller bruk installasjonsskriptet: curl -fsSL https://raw.githubusercontent.com/navikt/copilot/main/scripts/install.sh | bash" >&2
# I CI, i en Dockerfile eller i et skript: blokken over, men med
#   sudo apt-get install -y nav-pilot cplt
# Uten terminal får apt ikke svar på om du vil fortsette, og avbryter.

# mise: samme binærer fra GitHub-releasen, med attestering verifisert
mise use -g 'github:navikt/cplt'
mise use -g 'github:navikt/copilot[exe=nav-pilot,version_prefix=nav-pilot/]@2026.09.12-225921-bb3fbb6'

# Uten arkivet: .deb-en er også et releaseartefakt
sudo apt install ./nav-pilot_2026.09.12-225921-bb3fbb6_$(dpkg --print-architecture).deb

# Linux / CI: last ned og inspiser skriptet manuelt
curl -fsSL https://raw.githubusercontent.com/navikt/copilot/main/scripts/install.sh -o install.sh
cat install.sh   # Se gjennom skriptet før kjøring
bash install.sh
```

> **Arkivet ligger inntil en time bak.** Publiseringsjobben kjører hver time og
> henter den nyeste `.deb`-en fra hver release, så en release du nettopp kuttet
> er ikke installerbar med `apt` med det samme. Det er et vanlig apt-arkiv som
> speiler releasene våre, ikke en distropakke med egen vedlikeholder. Oppgrader
> med `sudo apt update && sudo apt install --only-upgrade nav-pilot`. `nav-pilot upgrade` kjenner
> igjen en binær som Homebrew eller dpkg eier, lar den være og skriver kommandoen
> som virker.

> ⚠ **Pin versjonen med mise.** Versjonsstrengene våre er ikke gyldig semver, så
> `mise latest` plukker en eldre release enn den nyeste. Oppgi versjonen selv,
> eller bruk Homebrew.

> ⚠ **Sikkerhetsmerk:** `curl ... | bash` kjører installasjonsskriptet uten forhåndsverifikasjon.
> Binæren verifiseres med SHA256-checksum og SLSA provenance (krever `gh` CLI), men skriptet
> som laster den ned er ikke signert. Derfor Homebrew på macOS, apt-arkivet på Debian og
> Ubuntu, og manuell nedlasting og gjennomlesing ellers på Linux og i CI.

```bash
# I et repo
nav-pilot
nav-pilot install nav-pilot
```

Første gang du kjører `nav-pilot` på en ny maskin, spør den ikke om innstillinger. Den velger
opencode hvis opencode er installert, innlogget og i en testet versjon, ellers Copilot CLI.
En ny installasjon får automatisk oppdatering på når nav-pilot er lastet ned som binærfil: med installasjonsskriptet på Linux, eller på macOS uten Homebrew. Installerte du med Homebrew (det skriptet bruker på macOS når Homebrew finnes) eller apt, oppdaterer du med pakkebehandleren. Spørsmålene om `.cplt.toml` og Nais-tilgang kommer som
før. Vil du velge selv, kjør `nav-pilot config setup`.
Har du ingen av klientene, tilbyr nav-pilot å installere opencode 2: med Homebrew
(`brew install anomalyco/tap/opencode-v2`) hvis du har det, ellers med npm eller pnpm
(`npm i -g @opencode/cli@2.1.4`). Sier du nei, bruker nav-pilot Copilot CLI og sier hvordan du
bytter senere. Har du verken Homebrew eller Node.js, installerer nav-pilot ingenting, men sier
hva du må installere først og hvilken kommando du kjører etterpå. Mangler Copilot CLI også, viser
den installasjonskommandoen for begge. opencode 2 krever cplt 2026.10.22-172931 eller nyere.
opencode 1 er ikke lenger støttet: nav-pilot starter den ikke, men viser
kommandoen som oppgraderer til opencode 2.
Se [Klienter](#klienter).

En ny installasjon havner i `~/.copilot` med hele pakka. Repoet brukes bare når det har
`.nav-pilot/agentpakke.lock.json`, eller når du kjører med `--repo`. Har du brukt nav-pilot
før, spør `install` fortsatt hvor den skal installere. Se
[Hvor skal artefaktene installeres?](#hvor-skal-artefaktene-installeres) før du velger.

### Installere mindre <a id="collections"></a>

Vil du ha mindre enn hele pakka, velger du bort i den interaktive velgeren
(`nav-pilot install`, eller installer på nytt senere). I brukerscope kan du i tillegg
fjerne enkeltartefakter etterpå, for eksempel med
`nav-pilot ignore instruction nextjs-aksel --user`. Fravalgene ligger i tilstandsfila til
scopet og overlever både sync og ny installasjon.

## Hvor skal artefaktene installeres?

Tre former er i bruk i Nav, og de løser ulike problemer. `install` spør hvor den skal
installere, i repoet (`.github/`) eller i hjemmekatalogen (`~/.copilot/`). En ny installasjon
spør ikke, men velger `~/.copilot/` (eller repoet hvis det har en låsefil). Svar på forhånd
med `--repo`, `--user` eller `--target <mappe>` for å hoppe over spørsmålet.

| Form                 | Hvor                                          | Kort sagt                                                   |
| -------------------- | --------------------------------------------- | ----------------------------------------------------------- |
| Repo (`--repo`)      | `<repo>/.github/`                             | Hele teamet får det samme, og Copilot på github.com ser det |
| Personlig (`--user`) | `~/.copilot/`                                 | Følger deg på tvers av alle repoer, ingenting sjekkes inn   |
| Hub-repo             | ett repo med `.github/` pluss egne artefakter | Ett sted å vedlikeholde teamets egne skills                 |

De utelukker ikke hverandre. `nav-pilot sync` uten scope-flagg oppdaterer alle scope som har en
tilstandsfil, og de spores hver for seg.

### Hvilken form bør du velge?

| Situasjonen din                                                         | Anbefalt             | Hvorfor                                                                                        |
| ----------------------------------------------------------------------- | -------------------- | ---------------------------------------------------------------------------------------------- |
| Teamet skal ha samme oppsett, og dere vil ha det på github.com også     | Repo                 | Copilot på github.com leser bare `.github/` i repoet. Ingen annen form gir deg den synligheten |
| Du jobber i mange repoer, eller i repoer du ikke kan endre `.github/` i | `--user`             | Én installasjon å holde fersk, i stedet for én per repo                                        |
| Du vil ikke sjekke inn generert innhold                                 | `--user`             | Ingenting havner i differ eller kodegjennomgang                                                |
| Teamet har egne skills å vedlikeholde ved siden av Nav-artefaktene      | Hub-repo             | Ett sted som eier både det felles og deres eget                                                |
| Du bruker opencode                                                      | Repo, eller Hub-repo | opencode materialiserer fra kilden pluss `.github/` i repoet du står i, ikke fra `~/.copilot/` |

Er du i tvil, og bare deg det gjelder: ta `--user`. Den er reversibel uten at noen andre
merker det, og du kan legge til repo-installasjon senere uten å fjerne den.

### Repo-installasjon

Skriver til `<repo>/.github/`: `agents/`, `skills/`, `instructions/`, `prompts/` og
tilstandsfila `.github/.nav-pilot-state.json`.

Dette får du bare her:

- **Prompts.** Brukerscopet støtter `agent`, `skill`, `instruction`, `hook` og `extension`, ikke `prompt`
  (`ScopeUser()` i `cli/nav-pilot/internal/domain/domain.go`). Installerer du pakka med
  `--user`, hoppes promptene over og rapporteres som ikke støttet. Ber du om én enkelt prompt
  med `--type prompt --user`, er det en feilmelding.
- **Copilot på github.com.** Filene er sjekket inn, så det som kjører på GitHub-siden leser
  dem. Det forutsetter at du committer og pusher, og nav-pilot gjør ingen av delene.
- **Automatisk oppdatering uten at noen kjører CLI-et.** Den gjenbrukbare workflowen
  `copilot-customization-sync.yml` kjører `nav-pilot sync` i Actions og åpner PR med
  oppdateringene. Se [Synkronisere](https://ki-utvikling.nav.no/nav-pilot/guider/synkronisere).
- **Alle på teamet, også de som ikke har nav-pilot.** Filene ligger der uansett.

Hva det koster: innholdet blir liggende i repoet og dukker opp i differ og
kodegjennomgang. Hele agentpakka er 141 filer og rundt 844 KB målt på artefaktene i denne
kilden, mindre om du velger bort i velgeren. Filer teamet vil eie selv kan merkes som overrides i `.github/copilot-sync.json`,
og blir da hoppet over ved sync.

Uten terminal, i et skript eller i CI, installerer nav-pilot en hel agentpakke bare når
kommandoen sier ja: `--yes`, `--all` sammen med `--user` eller `--repo`, eller `--frozen`.
Ellers skriver den ingenting, sier hvor mange filer og hooks den ville ha skrevet, og
avslutter med kode 2. En fil som fantes fra før med samme navn som noe i pakka, tar install
aldri over. Den hoppes over med en melding og røres ikke av sync.

### Personlig installasjon (`--user`)

```bash
nav-pilot install --user --all
eval "$(nav-pilot env)"
```

Skriver til `~/.copilot/`. Ingenting sjekkes inn noe sted.

Dette får du bare her:

- **Alle repoer på maskinen på én gang**, også repoer der du ikke vil eller kan endre
  `.github/`.
- **Ett sted å synce.** Repo-scopet er alltid det repoet du står i. Med repo-installasjon i
  40 repoer må noen innom alle 40, eller sette opp sync-workflowen i alle 40. Med `--user`
  er det én installasjon å holde fersk.
- **`nav-pilot ignore <type> <name> --user`** for å slippe varsler om komponenter du ikke
  vil ha. Kommandoen avviser repo-scope.

Dette når den ikke:

- **Prompts.** Se over.
- **Instruksjoner utenfor nav-pilot.** De havner i `~/.copilot/.github/instructions/`, og
  leses bare når `COPILOT_CUSTOM_INSTRUCTIONS_DIRS` peker på den mappen. Starter du
  klienten med `nav-pilot`, settes den for deg (`copilotEnv` i
  `cli/nav-pilot/internal/provider/copilot_launch.go`). Starter du `copilot` eller `cplt`
  direkte, må du sette den selv: `eval "$(nav-pilot env)"`. Agenter og skills plukkes opp
  uansett. En staged Tier 2-pakke setter den bevisst ikke.
- **GitHub-siden.** Filene ligger på din maskin, ikke i repoet.
- **Resten av teamet.** En personlig installasjon er personlig.
- **opencode.** Nav-konteksten til opencode materialiseres fra kilden pluss `.github/` i
  repoet du står i, ikke fra `~/.copilot/` (`repoScopeDir()` i
  `cli/nav-pilot/internal/provider/opencode_launch.go`).

### Hooks kan ikke installeres inne i cplt

`nav-pilot install` skriver hooks til `~/.copilot/hooks/` (personlig) eller
`.github/hooks/` (repo). cplt nekter skriving til begge stedene, og det er med vilje: en
hook er kode som kjører senere på maskinen din, utenfor sandboxen, så cplt lar ikke en
prosess inne i sandboxen legge igjen en. Kjører du `nav-pilot install` fra en agentsesjon
i cplt, stopper installasjonen med en feil som forteller deg akkurat det.

Kjør installasjonen fra et vanlig skall i stedet. Alle andre artefakttyper — agenter,
skills, prompts, instruksjoner — installeres helt fint inne i cplt.

### Repo-hooks fyrer bare i en betrodd mappe

En hook i repo-scope må ha to ting på plass, ikke én. Fila må ligge på rett sted, og
Copilot CLI må stole på mappa. Stien er rett — `.github/hooks/copilot-hooks.json` er det
klienten leser — men tilliten er ikke gitt, og det er den som ryker stille.

Målt mot Copilot CLI 1.0.83 i [#888](https://github.com/navikt/copilot/issues/888):

| Scope                                       | `copilot` (interaktiv)          | `copilot -p`   |
| ------------------------------------------- | ------------------------------- | -------------- |
| `~/.copilot/hooks/` (`--user`)              | Fyrer                           | Fyrer          |
| `.github/hooks/` (repo), mappa ikke betrodd | Spør først, fyrer når du svarer | **Fyrer ikke** |
| `.github/hooks/` (repo), mappa betrodd      | Fyrer                           | Fyrer          |

Interaktivt spør klienten «Do you trust the files in this folder?» og laster repo-hookene
i det du svarer. `copilot -p` spør ingen, så i en mappe du ikke har stolt på lastes de
aldri: debugloggen sier `folder not trusted; skipping repo hooks`, og ellers ser alt helt
riktig ut. Fila er committet, den er synlig i differ, og den gjør ingenting.

Svarer du «Yes», gjelder tilliten bare den sesjonen. Det er «Yes, and remember this folder for
future sessions» som skriver mappa til `trustedFolders` i `~/.copilot/config.json`, og bare
den hjelper neste `-p`-kjøring. Hver på teamet må gjøre det på sin egen maskin.
`GITHUB_COPILOT_PROMPT_MODE_REPO_HOOKS=true` laster dem for én kjøring uten å stole på noe;
den står i endringsloggen til klienten og ikke i dokumentasjonen, så sjekk at den fortsatt
virker før du bygger noe på den.

`nav-pilot install` sier fra når den skriver hook-oppføringer til en mappe som ikke er
betrodd, og `nav-pilot doctor` sier om de installerte hookene faktisk kan fyre der du står.
Tåler ikke porten å være stille ute av funksjon, er `--user` det scopet som fyrer uansett.

### Portene slipper gjennom når Python svikter

Bruker en `preToolUse`-hook lengre tid enn `timeoutSec`, dreper Copilot CLI den og slipper
verktøykallet gjennom, men først når hele fristen er brukt (målt med 1.0.94). Kommandoen
nav-pilot skriver, stopper derfor skriptet to sekunder før fristen og slipper kallet gjennom
selv, så ventetiden blir kortere. Det samme skjer når `python3` mangler eller skriptet feiler.
Med standardfristen på 5 sekunder har skriptet 3 sekunder på seg, og nav-pilot setter aldri
`timeoutSec` lavere enn 3. Hooker som er installert fra før, får den nye marginen neste gang
du kjører `nav-pilot install` eller `nav-pilot sync --apply`. Til da har de den gamle marginen
på ett sekund. En port som nekter alt når Python er treg, er verre enn ingen port. Kommandoen
bruker bare `sh`, fordi macOS ikke har `timeout`.

En port i en agentpakke kan be om det motsatte med `"failClosed": true` i sidecar-fila. Da
nekter den kallet når den feiler eller ikke svarer i tide. Se
[README.agentpakke.md](README.agentpakke.md#porter-som-skal-stoppe-kallet-når-de-ikke-svarer-failclosed).

På macOS og Linux teller det et skript skriver ut, bare når det avslutter med exitkode 0.
Skriver en hook fra en annen pakke et `deny`-svar og avslutter med 2, slipper kallet altså
gjennom. Skal en port nekte, må den skrive svaret og avslutte med 0, slik nav-pilots egne
porter gjør.

Hver port har et unntak for når den tar feil:

| Port             | Unntak                                                                                             |
| ---------------- | -------------------------------------------------------------------------------------------------- |
| `gh-poll-gate`   | `POLL_OK=1` foran kommandoen                                                                       |
| `ask-first-aria` | En kommentar med `ARIA_OK` og begrunnelsen like ved hver ny rolle, etter at utvikleren har sagt ja |

Begrunnelsen `gh-poll-gate` gir modellen, nevner `POLL_OK=1`: polling er noen ganger riktig,
og det avgjør modellen selv. Begrunnelsen fra `ask-first-aria` nevner ikke `ARIA_OK`. Den sier
bare at modellen skal spørre utvikleren, fordi det er utvikleren som skal si ja til en
egendefinert rolle.

`ARIA_OK` er et spor, ikke en lås. Utvikleren, eller modellen etter at utvikleren har sagt
ja, legger merket i koden, og der blir det stående som et tegn på at rollen er godkjent.
Ingenting hindrer en modell i å skrive merket uten å spørre. Merket må være nytt i skrivingen:
et merke som bare følger med fra før, godkjenner ikke en ny rolle.

### Repo-hooks på Windows

nav-pilot skriver også en `powershell`-kommando i `.github/hooks/copilot-hooks.json`. Copilot
[bruker den på Windows](https://docs.github.com/en/copilot/reference/hooks-reference) og
`command` ellers. Den trenger `python` på `PATH`. Mangler `python`, eller feiler skriptet uten
å ha skrevet et svar, slipper kallet gjennom.

- `ask-first-aria` virker på Windows.
- `klarsprak-gate` og `gh-poll-gate` ser ikke kommandoer som kjøres i PowerShell.
- Et svar skriptet har skrevet, teller på Windows også når skriptet avslutter med en annen
  exitkode enn 0. Skriver det `deny` og avslutter med 2, blir kallet altså nektet der, men ikke
  på macOS og Linux.
- En port med `failClosed` får ingen `powershell`-kommando. På Windows nekter Copilot da hvert
  kall porten gjelder for.

Hooker som er installert fra før, får kommandoen neste gang noen kjører
`nav-pilot install --repo` eller `nav-pilot sync --repo --apply` og committer endringen.

### nav-pilots egne hooks

Hookene over er Python-skript du velger å installere. nav-pilot har i tillegg egne hooks
som er bygd inn i selve programmet. Når du starter Copilot CLI med `nav-pilot`, skriver den
dem til `~/.copilot/hooks/`. Derfra kjører de i alle Copilot CLI-sesjoner på maskinen, også
når modellen kjører i skyen og også når du starter `copilot` direkte. `nav-pilot doctor`
viser dem sammen med de andre. Første gang nav-pilot skriver dem, sier den fra på stderr
hva hver av dem gjør og hvordan du slår den av.

| Hook           | Fil                                 | Hva den gjør                                                                                                                                                                                                                                                                                                                                                                                                                                                                | Slå av                                                                          |
| -------------- | ----------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------- |
| Loop guard     | `nav-pilot-loop-guard.json`         | Samme regel som `local_loop_guard` for lokale modeller: samme kall med samme resultat 4 ganger på rad, en syklus på to eller tre kall med de samme resultatene 4 ganger på rad, eller samme kall 8 ganger uansett resultat (med standardverdien). Tidsstempler, varigheter, id-er og tall regnes ikke som endring.                                                                                                                                                          | `nav-pilot config set guards false`                                             |
| Handlingssjekk | `nav-pilot-action-check.json`       | Før en risikabel skallkommando (endringer med kubectl, nais, gcloud og helm, `terraform apply`/`destroy`, `rm -r`, `git push --force`, `git reset --hard`, `git clean -f`, `dd`, `mkfs`, `DROP` og `TRUNCATE` i SQL) spør hooken den lokale modellen om kommandoen står i forhold til formålet, om den er destruktiv, og om formålet støtter den. Svaret lagres i telemetri og i en logg i sesjonens mappe. Stopper ingenting, og modellen ser ikke svaret. Bare med lokal modell. | `nav-pilot config set hook_action_check off`                                    |
| Maskering      | `nav-pilot-redact-tool-output.json` | Maskerer hemmeligheter (GitHub-tokener, AWS-nøkkel-id-er, private nøkler, JWT-er og verdien i `password=`/`api_key=`) og fødselsnummer, D-nummer og H-nummer i verktøyresultatet før modellen leser det. Setter en merknad foran et resultat som ser ut som instrukser til modellen («ignore previous instructions», rollemarkører).                                                                                                                                        | `nav-pilot config set guards false`                                             |

En hook etter verktøykallet (`postToolUse`) kan ikke avslutte en tur. Den kan bare endre
det modellen leser. Når loop guard slår til, får modellen derfor en beskjed om at den står
fast, med resultatet under, i stedet for det samme svaret en gang til. Terskelen følger
`local_loop_guard`, og det som skjedde tidligere i sesjonen ligger i en liten fil i sesjonens egen
mappe, `~/.copilot/session-state/<sesjons-id>/nav-pilot-loop-guard.json`. Filen inneholder bare
hasher og tellere, aldri selve kallet eller resultatet.

Beskjeden til modellen nevner verken terskelen eller hvordan den endres. En modell som får
vite hvordan grensen heves, kan heve den selv. Terskelen og `nav-pilot config set
local_loop_guard <n>` står i stedet på stderr, for deg. Var resultatene like bare etter at
tall, id-er og tidsstempler er tatt bort, sier beskjeden det, og for et skallkall peker den på en
kommando som venter til noe er ferdig (`gh run watch <run-id> --exit-status`).

Handlingssjekken kjører før verktøykallet (`preToolUse`), og der avviser Copilot CLI kallet
hvis hooken bruker lengre tid enn fristen. Sjekken har derfor sin egen frist på et halvt
sekund og svarer alltid at kallet kan gå. Kjører ingen lokal server, eller kommer svaret
for sent, hopper den over. Den starter aldri en server. Svarene ligger i
`~/.copilot/session-state/<sesjons-id>/nav-pilot-action-check.jsonl`, med kommandoen maskert og
forkortet. Sjekken er der for å måle hvor godt modellen skiller risikable kommandoer fra
ufarlige, ikke for å stoppe noe.

nav-pilot noterer i `~/.nav-pilot/` hvilken server som kjører, og den mappa når ikke hooken
i sandkassen. Derfor slår nav-pilot opp serveren ved oppstart og gir hooken adressen og
modellen i miljøvariabelen `NAV_PILOT_ACTION_CHECK_SERVER`. cplt slipper gjennom variabelen
og porten til serveren, ikke mer. Starter du serveren etter nav-pilot, hopper sjekken over
til neste gang du starter nav-pilot. Mangler serveren ved oppstart, sier nav-pilot fra én gang.

I sandkassen til cplt får hookene verken lese eller skrive `~/.nav-pilot/`. Der bruker de
innstillingene nav-pilot skrev inn i hook-kommandoen ved siste oppstart. En endring med
`nav-pilot config set` gjelder derfor i sandkassen fra neste gang du starter `nav-pilot`.

Maskeringen bytter ut funnet med `[REDACTED:<type>]`, for eksempel `[REDACTED:fnr]`, og lar
resten av resultatet stå. Øverst i resultatet står en merknad til modellen om at noe er
maskert, at fila på disk er uendret, og at den ikke skal skrive plassholderne tilbake. Et fødselsnummer maskeres bare når datoen er gyldig og begge
kontrollsifrene stemmer. D-nummer (dag + 40) og H-nummer (måned + 40) regnes med. Et
tilfeldig tall på elleve sifre blir derfor stående. Merknaden om instrukser stopper
ingenting: den sier bare til modellen at teksten kommer fra verktøyet og ikke skal følges.
Mønstrene er et lite utvalg av standardreglene i gitleaks, og de er valgt for å gi få
falske treff i vanlig kode og vanlige logger. Hooken fanger ikke alle hemmeligheter.

I en lokal sesjon står vakten i nav-pilot allerede foran modellen og avslutter turen. Der gjør
hooken ingenting, så modellen ikke får to beskjeder om samme løkke. Hookene er laget for å
slippe gjennom ved feil: finnes ikke `nav-pilot` på `PATH`, eller går noe galt, blir
resultatet stående som det var. Unntaket er en `config.toml` som ikke lar seg lese. Da
kjører hookene med standardverdiene, altså med maskering og loop guard på, og skriver én
linje om det på stderr. En ødelagt fil skal ikke være det som slår av maskeringen. En nøkkel
med feil type, for eksempel `guards = "false"` med anførselstegn, blir hoppet
over, så standardverdien gjelder, og hooken sier fra om det på stderr.
`nav-pilot doctor` sier fra om fila, og `nav-pilot` starter ikke før den er rettet. Hookene kjører også i en
OpenCode-sesjon som nav-pilot starter, via hook-broen ([opencode-hooks.md](../cli/nav-pilot/docs/opencode-hooks.md)).
Der holder nav-pilot resultatet tilbake hvis maskeringen feiler. Starter du `opencode` selv, kjører de ikke.

### Hub-repo

Mekanisk er et hub-repo en vanlig repo-installasjon i et repo som ikke er en applikasjon,
pluss teamets egne agenter, skills og prompts lagt inn for hånd i det samme `.github/`. Du
kjører nav-pilot fra hub-repoet og jobber derfra.

Det virker fordi begge klientene leser scopet fra arbeidskatalogen:

- Copilot leser `.github/` i repoet direkte, uansett hvem som la fila der.
- opencode materialiserer både kildeartefaktene og det som bare finnes i scopet. Det siste
  kom med [#579](https://github.com/navikt/copilot/pull/579). Før den fikk opencode bare
  det nav-pilot selv hadde installert: et hub-repo med 25 installerte og 3 håndlagde skills
  så 25, uten varsel og uten feilmelding. Kjører teamet en eldre nav-pilot, mangler de tre
  fortsatt.

Skarpe kanter:

- **Konteksten følger arbeidskatalogen.** nav-pilot gir cplt katalogen du står i som
  `--project-dir`, og klienten arver den samme katalogen. Står du i hub-repoet, har du
  hub-repoets artefakter og hub-repoets filer. Går du til applikasjonsrepoet for å endre kode der, har
  du ikke lenger hub-repoets egne skills i scopet.
- **Kilden vinner ved navnekollisjon.** En håndlagd skill med samme navn som en installert
  taper i opencode. Se «Hva scopet ditt bidrar med» under opencode-avsnittet.
- **Instruksjoner fra `.github/` slås ikke sammen med opencodes globale `AGENTS.md`.**
  `nav-pilot export opencode` er veien når teamet trenger dem der.
- **Sync i hub-repoet oppdaterer hub-repoet.** De andre repoene har fortsatt sitt eget.

`AGENTS.md` og `.github/copilot-instructions.md` synces aldri, uansett form. De er alltid
repo-spesifikke, og er stedet for det som bare gjelder ett repo.

## Sandboxing og isolasjon er påkrevd

Når du bruker en KI-agent på Nav-utstyr, skal agenten kjøre i en sandbox eller tilsvarende
isolasjon. Kravet gjelder både Nav-relatert og personlig agentarbeid.

[`cplt`](https://github.com/navikt/cplt) er den anbefalte og enkleste måten å oppfylle
kravet på. Velger du noe annet, må du selv sette deg inn i hvordan agentklienten isolerer
agenten, og slå på funksjonen. Gir den ikke god nok beskyttelse, må du sørge for tilsvarende
isolasjon selv, for eksempel med en VM eller container. Ikke kjør agenter med ubegrenset
tilgang til Nav-utstyret.

Del [kortversjonen av kravet](https://ki-utvikling.nav.no/nyheter/sandboxing-er-pakrevd-pa-nav-utstyr)
med andre som trenger den.

### Sikkerhetsnivå, strict og logging

Står på [ki-utvikling.nav.no/nav-pilot/forklaring/sandkassen](https://ki-utvikling.nav.no/nav-pilot/forklaring/sandkassen): hva `sandbox.preset = strict` låser, hvorfor
presetet skal settes via `nav-pilot config` og ikke for hånd, når strict ikke anbefales på Linux,
og hva `proxy.log_level` faktisk logger.

`nav-pilot doctor` sier også fra når cplt selv er utdatert, og foreslår kommandoen som
hører til den cplt-en du har: `sudo apt update && sudo apt install --only-upgrade cplt` når dpkg eier binæren,
`brew upgrade navikt/tap/cplt` ellers. Det er eierskapet som avgjør, ikke hvor pakka kom fra:
en `.deb` installert for hånd får samme svar som en fra arkivet. nav-pilot laster aldri ned eller oppgraderer cplt for
deg. Svarer ikke GitHub, hopper den bare over versjonssjekken.

### Gradle og localhost

Gradle bruker tilfeldige localhost-porter, og dem stenger cplt som standard. Første gang du starter nav-pilot gjennom cplt i et Gradle-repo, spør nav-pilot én gang om localhost skal være åpent for dette repoet. Med ja kan agenten nå lokale databaser, Docker-API-et og utviklingsservere. Svaret lagres per repo med `cplt config set --local sandbox.allow_localhost_any`, og du blir ikke spurt igjen. Uten terminal (CI) spør nav-pilot ikke og endrer ingenting. Krever cplt 2026.11.20 eller nyere.

Vil teamet slippe spørsmålet, sjekker dere inn dette i `.cplt.toml` og godkjenner med `cplt trust`:

```toml
[propose]
allow_localhost_any = true
```

## Klienter

nav-pilot støtter tre klienter (`client`-feltet i konfig). Hva hver av dem kan, og hva som mangler, står på
[ki-utvikling.nav.no/nav-pilot/klienter](https://ki-utvikling.nav.no/nav-pilot/klienter).

En ny installasjon får opencode som standard. Har du brukt nav-pilot før, beholder du klienten du har:
en `config.toml` uten `client` betyr `copilot`. Copilot CLI er fortsatt fullt støttet
(`nav-pilot config set client copilot`).

| Klient                  | Binær                 | Nav-kontekst                                                  | Standard modell |
| ----------------------- | --------------------- | ------------------------------------------------------------- | --------------- |
| `copilot`               | `cplt` / `copilot`    | `.github/`, eller `~/.copilot/` med `--user`                  | GPT-6.1 Sol     |
| `opencode` (standard)   | `opencode` (+ `cplt`) | `~/.config/opencode/`, oppdateres ved hver oppstart           | GPT-6.1 Sol     |
| `pi` _(eksperimentell)_ | `cplt` + `pi`         | Materialiseres i `~/.nav-pilot/pi` og gis til pi ved oppstart | GPT-6.1 Sol     |

En modell du velger med config eller `--model`, vinner over agentpakkas standard. Den vinner
også over `model:` i agentfila til hovedagenten som sesjonen starter med. Subagenter beholder sin
egen modell. Har du ikke valgt modell, bruker sesjonen modellen til agenten eller agentpakka.

I Copilot CLI og OpenCode vinner ellers `model:` i agentfila over `--model`. For OpenCode setter
nav-pilot derfor modellen din på hovedagenten i `OPENCODE_CONFIG_CONTENT`. For Copilot CLI
starter nav-pilot en kopi av hovedagenten uten `model:`, fra en egen plugin i
`~/.copilot/nav-pilot-session`. Agenten heter da `nav-pilot-session:<agent>` i sesjonen.

Når agentpakka anbefaler en ny modell for hovedagenten og du har valgt en annen, spør nav-pilot
én gang ved oppstart: behold modellen din, bytt til den nye (`nav-pilot config set model`), eller
følg agentpakka (`nav-pilot config unset model`). Ctrl+C eller Esc beholder modellen din. Uten
terminal, for eksempel i skript eller med `--`, skriver nav-pilot én linje med de to kommandoene.
Du får ikke spørsmålet igjen før anbefalingen endrer seg på nytt. En ny modell for en subagent
utløser ikke spørsmålet.

### Modellen til en subagent (Copilot CLI)

Copilot CLI lar `~/.copilot/settings.json` velge modellen en agent bruker når en annen agent
starter den som subagent, under `subagents.agents.<navn>.model`. Nøkkelen er `name:` i agentfila,
ikke filnavnet. Et filnavn som nøkkel har ingen virkning (målt 8. oktober 2026).
Innstillingen vinner over `model:` i agentfila. Står den til `inherit`, kjører for eksempel
`@security-champion` på modellen til agenten som delegerte, og ikke på Claude Opus 5.5.
Står det en modell Copilot ikke kjenner, bruker Copilot CLI modellen til agenten som
delegerte, men viser fortsatt navnet du skrev.

`nav-pilot doctor` sier fra i begge tilfellene for agentene i `~/.copilot`, men ikke for agenter installert i repoet. Den leser fila og endrer den aldri, og kommentarer
i fila går fint. Kan den ikke lese fila, sier den det og fortsetter:

```text
[i] Subagent model overrides
    ⚠ @security-champion is pinned to Claude Opus 5.5, but ~/.copilot/settings.json overrides it to inherit for subagents; delegated runs use the parent model.
      Solution: Remove subagents.agents.security-champion-agent.model from ~/.copilot/settings.json, or set it to the agent's own model.
```

`mise run canary:subagent-pin` sjekker om Copilot CLI fortsatt bruker modellen i agentfila når agenten
kjører som subagent. Sjekken bruker en egen, midlertidig `COPILOT_HOME` og koster 0,1–0,5 AI credits.
Workflowen `subagent pin canary` kjører den samme sjekken. Den åpner eller oppdaterer en sak
med etiketten `subagent-pin-canary` når sjekken feiler.
Den ukentlige kjøringen er av til repovariabelen `SUBAGENT_PIN_CANARY` er `true`.

> **nav-pilot krever sandkassen cplt.** nav-pilot kjører klienten via
> `cplt --agent <klient>`. Agenten kan da lese og skrive prosjektfiler, men når ikke
> SSH-nøkler, tilgangsinformasjon for skytjenester eller andre hemmeligheter. Mangler
> cplt, starter nav-pilot ingen klient. `--no-sandbox` finnes ikke lenger: nav-pilot
> avslutter med en feilmelding som forklarer hvordan du installerer cplt.
> Ett unntak: For å sjekke hvilke modeller kontoen din har, kjører nav-pilot
> `copilot --model nav-pilot-model-probe -p probe` direkte, uten cplt. Copilot CLI avviser kallet før noen prompt
> kjører, og ingen agent starter.
>
> **Sandboxen gjelder katalogen du står i.** nav-pilot sender alltid `--project-dir` med
> til cplt, satt til arbeidskatalogen. Uten det utvider cplt en undermappe til roten av
> git-repoet den ligger i, så en sesjon startet fra `workspaces/noe/` kunne endre mapper ved
> siden av. Trenger du hele repoet, for eksempel for endringer på tvers av pakker i et
> monorepo, starter du fra roten av repoet eller bruker `nav-pilot --project-dir <katalog>`.
> Står du i en undermappe, får agenten lese (ikke skrive) repoets instruksjoner i roten:
> `.github/`, `.nav-pilot/`, `.opencode/`, `AGENTS.md`, `CLAUDE.md`, `GEMINI.md` og
> `opencode.json`, de som finnes. nav-pilot skriver omfanget på stderr ved hver oppstart.
> Hjemmekatalogen og `/` avviser cplt selv som for vide, og nav-pilot starter ingenting derfra.
>
> **Starter du cplt selv,** gi den samme omfang: `cplt --project-dir . -- --agent nav-pilot`.
> `copilot --agent nav-pilot` uten cplt kjører uten sandbox.

> **Auth-detalj (Copilot/cplt):** nav-pilot henter ikke ut GitHub-tokenet selv.
> `copilot_auth_mode` filtrerer miljøet nav-pilot gir til cplt, ikke hvilken
> konto eller kilde Copilot bruker. `auto` (standard) bevarer token-variablene,
> `env_only` avbryter hvis ingen av `GH_TOKEN`, `GITHUB_TOKEN` eller
> `COPILOT_GITHUB_TOKEN` har en verdi som ikke er blank, og `gh_only` fjerner
> alle tre fra miljøet før cplt starter. cplt kan nekte eller sende inn token,
> og Copilot kan bruke lagret innlogging. Ingen av valgene garanterer hvilken
> konto eller kilde Copilot bruker. Se [SECURITY.md](../SECURITY.md).

Hvis innlogging i sandkassen feiler, avslutt sesjonen og logg inn manuelt i en
terminal utenfor cplt. nav-pilot starter aldri innlogging. gh kan falle tilbake
til klartekst hvis nøkkelringen svikter:

```sh
(unset GH_TOKEN GITHUB_TOKEN COPILOT_GITHUB_TOKEN GH_HOST GH_REPO; gh auth login --hostname github.com --web)
(unset GH_TOKEN GITHUB_TOKEN COPILOT_GITHUB_TOKEN GH_HOST GH_REPO; gh auth status --hostname github.com)
```

Krev at github.com-kontoene viser `(keyring)` før du starter igjen. Hvis status
viser en konfigurasjonsfil, stopp og rett tilgangen til nøkkelringen. Status
viser lagringsmetadata, ikke en garanti om at innloggingen bare brukte sikker
lagring. Velg en konto med Copilot-tilgang; dette endrer gh-kontoen, ikke
Copilots egen innlogging. Host-status bekrefter heller ikke autentisering i
sandkassen. Copilots lagrede innlogging kan fortsatt virke når gh-status feiler.

Med `env_only` må du enten beholde modusen og sende inn et Copilot-token eller
velge lagret innlogging med `nav-pilot config set copilot_auth_mode auto` før
den tokenfrie omstarten:

```sh
(unset GH_TOKEN GITHUB_TOKEN COPILOT_GITHUB_TOKEN GH_HOST GH_REPO; nav-pilot)
```

Ved push-/PR-feil, kjør `cplt doctor` og `cplt config get gh_guard.enabled`
utenfor sandkassen. Oppgrader cplt hvis støtte for gh-vaktas token-cache mangler.

### opencode: Nav-kontekst automatisk

Med `--client opencode` (eller `client = "opencode"` i konfig) gjør nav-pilot dette ved hver
oppstart:

1. Løser opp Nav-kildeartifaktene (skills, agenter, prompts, instruksjoner). En kilde på GitHub
   leses fra kopien i `~/.nav-pilot/sources/`, så oppstarten venter ikke på nettet. nav-pilot
   henter en ny kopi mens sesjonen kjører, høyst én gang i timen, og neste oppstart bruker den.
   Bare den første oppstarten venter på nedlastingen, i opptil 30 sekunder. Mislykkes den, venter ikke de neste oppstartene:
   den neste timen starter de uten agentpakka og henter den i bakgrunnen.
2. Skriver dem til OpenCode-konfigurasjonsmappen (f.eks. `~/.config/opencode/` eller via `XDG_CONFIG_HOME`) som `AGENTS.md`, `skills/`, `commands/`, `agents/` og `instructions/`
3. Holder dem synkronisert med versjonskontroll (konflikt-deteksjon, ferskhetssjekk)

   Instruksjoner med `applyTo: "**"` står i `AGENTS.md`. De andre ligger i `instructions/`, og
   `AGENTS.md` lister dem med mønster, full sti og beskrivelse, så modellen leser en fil når
   mønsteret passer. Stien er absolutt fordi mappa leses fra alle repoer.

4. Starter opencode i cplt-sandboxen med Nav-agenten (`cplt --agent opencode -- --agent nav-pilot --model …`)

Den materialiserte `nav-pilot`-agenten er en **primær** opencode-agent, så den dukker opp i
agentvelgeren (Tab) og startes automatisk. De øvrige Nav-agentene (auth, kafka, aksel, …)
materialiseres som **subagenter** du kaller med `@navn`.

```bash
nav-pilot --client opencode           # én gangs override
nav-pilot config set client opencode  # sett permanent
```

`nav-pilot list --installed` viser opencode-artefaktene og om de er
oppdaterte.

**Egne OpenCode-plugins i repoet.** Har repoet egne OpenCode-plugins (i `.opencode/plugins/`
eller under `plugins` i repoets `opencode.json`), spør nav-pilot før OpenCode 2 laster dem.
De kjører med samme tilgang som agenten. Svarer du nei, eller trykker Enter, slår nav-pilot av
repoets eget OpenCode-oppsett for sesjonen: konfigurasjon, plugins, agenter, kommandoer, skills og
`AGENTS.md`. OpenCode leser `~/.opencode` og `~/AGENTS.md` på samme måte, så et nei slår av
dem også. Da sier nav-pilot det i én linje ved hver oppstart. Svaret huskes til pluginene
endrer seg, og gjelder også uten terminal. Uten terminal lastes de ikke før du har svart.
Svaret gjelder per repo-rot; et worktree og et flyttet repo får spørsmålet på nytt.
`nav-pilot plugins` viser pluginene og svaret ditt, og lar deg svare på nytt.

##### Hva scopet ditt bidrar med

Skills, prompts og agenter du har lagt inn for hånd i `.github/` i repoet du står i,
materialiseres sammen med Nav-artefaktene. Det er slik et hub-repo får med sine egne
skills i opencode, ikke bare de nav-pilot har installert.

OpenCode leser selv skills i `.opencode/skills/`, `.claude/skills/` og `.agents/skills/`
([OpenCode-dokumentasjonen](https://opencode.ai/docs/skills)). Har repoet en skill i `.github/skills/`
med samme navn som en skill i en av disse mappene i repo-roten, kopierer nav-pilot den ikke til den
globale OpenCode-mappa. En kopi som allerede ligger der, blir liggende. Skills fra agentpakka kopieres
alltid. Har repoet en skill med samme navn, bruker OpenCode repoets versjon, og du får beskjed én gang.

To ting følger ikke med, og det er med vilje:

- **Instruksjoner fra `.github/`** slås ikke sammen med `AGENTS.md`. Utmappa er den
  globale opencode-konfigurasjonen din, og `AGENTS.md` er alltid i kontekst, så
  instruksjonene fra ett repo ville ligget i hver eneste prompt i alle andre repoer.
  Trenger teamet dem i opencode, er `nav-pilot export opencode` veien: den skriver
  `<repo>/.opencode/`, som bare det repoet leser, og tar instruksjonene med.
- **Lokale endringer i en installert artefakt.** Redigerer du en installert skill i
  `.github/`, honorerer Copilot endringen mens opencode får kildeversjonen. Kilden
  vinner ved navnekollisjon. Vil du at opencode skal se den, kopier den til et eget
  navn: både katalognavnet og `name:` i frontmatter må endres, og opencode får da både
  originalen fra kilden og din kopi.

Artefakter fra et annet repo blir liggende i den globale konfigurasjonen til neste sync,
og er synlige ved navn og beskrivelse der. De ryddes bort ved neste oppstart, med mindre
du har endret dem selv: nav-pilot sletter bare det den selv har skrevet og som fortsatt
er uendret. En fil du har redigert blir stående, og forblir sporet, slik at neste sync i
repoet den kom fra melder konflikt framfor å overskrive den. `nav-pilot sync` uten `--apply`
skriver ingenting her. Den lister hva som ville blitt fjernet under scopet `opencode`, også i
`--json`, men ikke endret innhold. Det skriver `--apply` og neste oppstart.

#### `export opencode` vs. automatisk materialisering

Til ditt **personlige** oppsett trenger du ikke `export` i det hele tatt.

| Kommando                                 | Mål                   | Tilstandssporing              | Når                                                          |
| ---------------------------------------- | --------------------- | ----------------------------- | ------------------------------------------------------------ |
| `nav-pilot --client opencode` (oppstart) | `~/.config/opencode/` | ✅ konflikt + ferskhet        | Personlig kontekst, skjer automatisk                         |
| `nav-pilot sync --apply`                 | `~/.config/opencode/` | ✅ oppdaterer sporet tilstand | Frisk opp personlig kontekst                                 |
| `nav-pilot export opencode` (repo-scope) | `<repo>/.opencode/`   | ingen                         | Sjekk Nav-kontekst inn i et **prosjektrepo** for hele teamet |

> **Avviklet:** `nav-pilot export opencode --user` er erstattet av automatisk materialisering
> ved oppstart pluss `nav-pilot sync`, som i tillegg gir tilstandssporing og
> konflikt-deteksjon. Repo-scope `export opencode` består.

## Vanlige kommandoer

```bash
nav-pilot list --installed
nav-pilot pakke              # agentpakken her: kilde, hva som er installert, hooks og tilgangen den ber om
nav-pilot pakke access       # svar på tilgangen agentpakken ber om, også tilgang du ikke er spurt om
nav-pilot sync
nav-pilot upgrade
nav-pilot mcp list          # MCP-servere som ikke virker, og kommandoen som retter det
nav-pilot mcp enable <navn> # slå på en server fra Navs MCP-register
nav-pilot models            # modellene klienten kan bruke, og hvilken du har valgt
nav-pilot models claude     # bare modellene med «claude» i navnet
nav-pilot feedback
nav-pilot survey            # svar på en åpen brukerundersøkelse
nav-pilot news              # de nyeste sakene fra ki-utvikling.nav.no
nav-pilot -- -p "…"         # start klienten med argumentene etter --, uten spørsmål fra nav-pilot og uten sync
nav-pilot --client opencode -- run "…"   # det samme i opencode, som bruker run i stedet for -p
nav-pilot --client-arg --allow-all-paths  # send ett flagg til klienten, og start som vanlig
```

`nav-pilot models --client opencode` viser listen for en annen klient. `--json` gir
listen som JSON. `nav-pilot config set model` foreslår riktig id når du skriver feil
(`claude-sonet-5` → `claude-sonnet-5`), og peker deg til `nav-pilot alpha local use` når
du oppgir nøkkelen til en lokal modell. `nav-pilot config get model` skriver ingenting på
stdout når modellen ikke er satt, men sier fra på stderr at klienten velger.

Svarer du nei på «Upgrade now?» ved oppstart, spør nav-pilot ikke igjen det neste døgnet;
du får bare en linje på stderr. Ctrl-C ved spørsmålet avbryter kommandoen.

`nav-pilot upgrade` bytter ikke ut en binær Homebrew eller apt eier. Da ville
pakkedatabasen pekt på en versjon som ikke lenger ligger på disk, og neste `apt upgrade`
ville rullet oppdateringen tilbake i stillhet. nav-pilot skriver i stedet kommandoen som
virker: `sudo apt update && sudo apt install --only-upgrade nav-pilot` eller `brew upgrade navikt/tap/nav-pilot`. Er du
allerede på nyeste versjon, sier den det i stedet.

`nav-pilot upgrade` spør ikke, og installerer alltid nyeste versjon. `nav-pilot upgrade --dry-run`
sjekker bare: den viser gjeldende → nyeste versjon og avslutter med 1 når en oppdatering finnes,
0 når du er à jour. Vil du ha en bestemt versjon, bruk pakkebehandleren eller last den ned fra
[releasene](https://github.com/navikt/copilot/releases?q=nav-pilot).

Med `auto_update = true` oppgraderer nav-pilot seg selv før andre kommandoer, med fremdriften på
stderr, så `--json` på stdout forblir gyldig. Feiler oppgraderingen, får du en advarsel, kommandoen
kjører på versjonen du har, og neste forsøk kommer etter 24 timer. Slå det av med
`nav-pilot config set auto_update false`.

## Lokal modell (alfa, av som standard)

`nav-pilot alpha local` kjører en kodemodell på Macen din, eller bruker en server du kjører selv.
Hovedagenten i skyen sender mekaniske oppgaver dit, og `nav-pilot alpha decide` stiller den
flervalgsspørsmål fra hooks og skript. Ingenting skjer før du kjører `init` eller `setup` selv.

```bash
nav-pilot alpha local init      # Mac med Apple Silicon: laster ned modellen og starter serveren
nav-pilot alpha local setup     # egen LLM-server (Linux, Ollama, llama-server)
nav-pilot alpha help            # alle kommandoene
```

Dokumentasjonen står på ki-utvikling.nav.no:

- [Kom i gang med lokal modell på Mac](https://ki-utvikling.nav.no/nav-pilot/lokal)
- [Kom i gang med egen LLM-server](https://ki-utvikling.nav.no/nav-pilot/lokal/egen-server)
- [Din første decide-hook](https://ki-utvikling.nav.no/nav-pilot/lokal/decide)
- Guiden [Lokal modell](https://ki-utvikling.nav.no/nav-pilot/guider/lokal): delegering, bytte modell og oppskrifter for `alpha decide`
- [Når den lokale modellen henger](https://ki-utvikling.nav.no/nav-pilot/guider/feilsoking#lokal)
- [Lokale modeller](https://ki-utvikling.nav.no/nav-pilot/referanse#lokale-modeller) i referansen
- Forklaringen [Lokal modell](https://ki-utvikling.nav.no/nav-pilot/forklaring/lokal-modell): hvorfor delegeringen er begrenset, og hva modellene klarer, målt

## Agentpakker fra andre team

Et team kan distribuere sitt eget innhold som en **agentpakke**, et repo med manifest på
`.nav-pilot/agentpakke.json`. Installer det med `--source`. Scopet du installerer i, husker
kilden, så `nav-pilot sync` der bruker den. Andre kommandoer trenger `--source` igjen, med
mindre du la til `--save-source`. Da blir kilden standard for alt på maskinen.

Når du starter `nav-pilot`, sjekker den om pakka har en nyere versjon enn den du har
installert, og spør om du vil synkronisere. Svaret huskes i ett døgn, akkurat som for
navikt/copilot. Uten nett sier nav-pilot ingenting og venter høyst tre sekunder.

Mange pakker gjenbruker navikt/copilot og låser den til én bestemt commit. Ligger låsen
bak, sier `nav-pilot sync` og `nav-pilot doctor` fra. `doctor` nevner også hver agent
som navikt/copilot har gitt ny modell, mens pakka fortsatt har den gamle. Bare eierne av
pakka kan flytte låsen, med `nav-pilot pakke bump-base`. Kjør `nav-pilot sync --apply`
etterpå. Filer du har endret selv, blir lagret som `<fil>.orig`.

Sjekken i `doctor` forutsetter at pakka som gjenbrukes, har agentene sine i `agents/`,
slik navikt/copilot har. Den bruker ett kall mot GitHub per agent. Uten `GITHUB_TOKEN`
rekker du omtrent tre `doctor`-kjøringer i timen før GitHub stopper kallene. Da skriver
`doctor` at den ikke fikk sjekket.

Skal du lage en selv, står oppskrifta på [ki-utvikling.nav.no/nav-pilot/agentpakker](https://ki-utvikling.nav.no/nav-pilot/agentpakker).

```bash
nav-pilot install <pakkenavn> --source navikt/<repo>
nav-pilot install <pakkenavn> --source navikt/<repo> --save-source   # og gjør den til standard
nav-pilot config set source ""     # tilbake til navikt/copilot
nav-pilot validate --source navikt/<repo>   # sjekk en pakke mot kontrakten
```

**[Lag din egen agentpakke →](README.agentpakke.md)** med manifestreferanse,
kompatibilitetsregler og CI-validering.

## Telemetri

Release-bygg sender OTel-metrikker som standard. Utviklingsbygg sender bare hvis du setter
`NAV_PILOT_TELEMETRY_DEV=1` for feilsøking. Da bruker de samme produksjonsendepunkt som
release-bygg, `https://collector-internet.nav.cloud.nais.io/v1/metrics`, med mindre du
overstyrer det med `NAV_PILOT_TELEMETRY_ENDPOINT`.

Slå av telemetrien med `NAV_PILOT_TELEMETRY_ENABLED=0` (eller `off`) eller `DO_NOT_TRACK=1`.
Begge valgene gjelder også når telemetri er slått på for et utviklingsbygg. Første gang
nav-pilot kjører i en terminal med telemetri på, sier den fra på stderr, én gang per maskin.
Tester og benchmark-kjøringer sender ingenting til Nav.

Når telemetri er på og nav-pilot starter `cplt`/`copilot`, setter den `OTEL_EXPORTER_OTLP_ENDPOINT` for Copilot
CLI til samme collector-base (`https://collector-internet.nav.cloud.nais.io`, uten
`/v1/metrics`), slik at Copilot kan sende både metrics og traces. Overstyr med
`NAV_PILOT_COPILOT_OTEL_ENDPOINT`. Den har forrang over generell
`OTEL_EXPORTER_OTLP_ENDPOINT`. nav-pilot setter også `COPILOT_OTEL_ENABLED=true` hvis den
ikke allerede er satt, og injiserer resource-attributtene `nav.pilot.launcher`,
`nav.pilot.version` og `nav.pilot.device_id` i Copilots `OTEL_RESOURCE_ATTRIBUTES`
(append-merge, eksisterende nøkler beholdes) for å spore Copilot-traces tilbake til nav-pilot.

Støttede MVP-metrikker:

- `nav_pilot_command_duration_ms` (`_count` er også antall kommandoer)
- `nav_pilot_command_error_total`
- `nav_pilot_install_items_total`
- `nav_pilot_sync_updates_total`
- `nav_pilot_sync_conflicts_total`
- `nav_pilot_info`
- `nav_pilot_install_present`
- `nav_pilot_installed_items`
- `nav_pilot_staleness_check_total`
- `nav_pilot_up_to_date`
- `nav_pilot_version_skew_days`

Metrikkene bærer også `execution_context` for å skille organisk bruk fra CI (`organic`,
`ci_github_actions`, `ci_other`, `unknown`).

## Konfigurasjon

Du kan lagre standardvalg i `~/.nav-pilot/config.toml`, eller i filen `NAV_PILOT_CONFIG`
peker på. `$XDG_CONFIG_HOME` leses ikke.

```toml
version = 1
client = "opencode"
model = "claude-opus-4.8"
```

```bash
nav-pilot config          # interaktiv innstillingsside, alle valg med forklaring
nav-pilot config init
nav-pilot config setup
nav-pilot config show            # hver nøkkel med verdi og hvor den kommer fra (file, env, default)
nav-pilot config set mode plan
nav-pilot config unset mode      # fjern nøkkelen, så gjelder standardverdien
nav-pilot config validate
```

Mangler `version`, leses filen som versjon 1, med én linje som sier fra. `config set`,
`config unset` og innstillingssiden endrer bare den ene nøkkelen og beholder kommentarer.
Forrige versjon av filen ligger i `config.toml.bak`.

Nøklene, med flagget som overstyrer dem for én kjøring. Tabellen lages fra koden
(`configKeyDefs`); `nav-pilot config explain` viser det samme i terminalen.

<!-- prettier-ignore-start -->
<!-- config-keys:start -->
| Nøkkel | CLI-flagg | Verdier | Beskrivelse |
| --- | --- | --- | --- |
| `version` | — | 1 | Skjemaversjon. Mangler den, leses fila som versjon 1, og nav-pilot sier fra med én linje. |
| `client` | --client | copilot · opencode · pi (standard: opencode) | Klient å starte: copilot, opencode eller pi (eksperimentell). Alle kjører i cplt. Mangler nøkkelen i en eksisterende config.toml, betyr det copilot. |
| `source` | --source | owner/name eller en absolutt sti (standard: navikt/copilot) | Hvor agentpakka hentes fra: et GitHub-repo eller en lokal checkout. Settes av install --source --save-source; nav-pilot config unset source går tilbake til standarden. |
| `model` | --model | modell-id, f.eks. claude-opus-4.8 | Modell å bruke. En Copilot-id som claude-opus-4.8 virker for copilot og opencode; opencode tar også provider/model. nav-pilot config explain model lister id-ene. |
| `mode` | --mode | default · plan · autopilot (standard: default) | Modus for Copilot-agenten. plan tilsvarer opencode --agent plan; autopilot er bare Copilot. |
| `reasoning_effort` | --effort | none · low · medium · high · xhigh · max | Resonneringsinnsats. Copilot bruker --effort. I OpenCode-TUI-en velger du variant selv. Ved opencode run bruker nav-pilot --model provider/model#variant. Hvis nav-pilot ikke finner en modell, advarer den og utelater innsatsnivået. |
| `context_tier` | --context | default · long_context | Kontekstnivå. Bare Copilot, og nav-pilot advarer om feltet er satt for opencode. |
| `allow_all_tools` | --allow-all-tools / --no-allow-all-tools | true · false (standard: false) | La agenten kjøre uten å spørre også med autonomy = conservative (Copilot: --allow-all-tools, OpenCode: --auto). |
| `ask_user` | --ask-user / --no-ask-user | true · false (standard: true) | La agenten stoppe og spørre deg. Bare Copilot, og nav-pilot advarer om feltet er satt for opencode. |
| `autonomy` | — | sandbox · conservative (standard: sandbox) | Hvor mye agenten gjør uten å spørre i cplt. sandbox: kjører kommandoer selv, og vaktene i cplt setter grensene. conservative: spør før hver handling. |
| `auto_launch` | --auto-launch / --no-auto-launch | true · false (standard: true) | Start klienten etter sync eller installasjon. Med false skriver nav-pilot bare ut kommandoen. |
| `auto_update` | — | true · false (standard: false) | Oppgrader nav-pilot automatisk når en ny versjon er ute. Feiler det, kjører du videre på versjonen du har. |
| `surveys` | — | true · false (standard: true) | Spør av og til etter en sesjon om du vil svare på en kort brukerundersøkelse. false slår av spørsmålet og engangstipset om opencode; DO_NOT_TRACK og NAV_PILOT_TELEMETRY_ENABLED=false gjør det samme. |
| `news` | — | true · false (standard: true) | Vis én linje etter en sesjon når det er kommet en ny nav-pilot-sak, én gang per sak. nav-pilot news lister sakene uansett. |
| `log_level` | --log-level | none · error · warning · info · debug · all · default | Loggnivå for Copilot CLI. |
| `otel_log_level` | --otel-log-level | none · error · warning · warn · info · debug · verbose · all (standard: none) | Loggnivå for OpenTelemetry i Copilot CLI (OTEL_LOG_LEVEL). En OTEL_LOG_LEVEL i skallet vinner, og config show merker den env. |
| `local_enabled` | — | true · false (standard: false) | Send avgrensede oppgaver til en lokal modell (alfa). Settes av alpha local init, nullstilles av alpha local off. Så lenge den er false, ser nav-pilot ingen lokale modeller. |
| `local_autostart` | — | true · false (standard: false) | La en vanlig nav-pilot starte den lokale serveren når den trengs og ingen kjører. Av som standard: en prosess på 21 GB skal ikke starte uten at du har bedt om det. |
| `local_dep_upgrade` | — | true · false (standard: false) | Send avhengighetsoppgraderinger i prosjekter med låsefil og tester til den lokale modellen i opencode (alfa). Verktøyversjoner, image-tagger, GitHub Actions og nais-manifester blir i skyen. |
| `local_loop_guard` | — | et heltall (standard: 8) | Hvor mange like verktøykall på rad som avslutter en runde for den lokale modellen, uansett hva kallene returnerer. Gir kallene samme resultat hver gang, stopper runden etter halvparten så mange kall (minst 2). |
| `local_model` | — | modell-id fra manifestet | Hvilken lokal modell serveren laster (alfa). Tom betyr standardmodellen i manifestet. Sett den med nav-pilot alpha local use &lt;key&gt;. |
| `local_endpoint` | — | en http(s)-URL | Din egen OpenAI-kompatible server (Ollama, llama-server), bare localhost eller privat IP (alfa, uten støtte). Sjekk den med nav-pilot alpha local doctor. |
| `local_endpoint_model` | — | modell-id på serveren | Modell-id-en local_endpoint skal bruke, f.eks. qwen3.6:35b. Påkrevd sammen med local_endpoint. |
| `local_dispatch` | --local-dispatch | off · conservative · balanced · aggressive (standard: aggressive) | Hvor mye hovedagenten i opencode delegerer til den lokale modellen. aggressive delegerer mest, men kostet flere AI Credits og tok lengre tid i målingene. |
| `guards` | — | true · false (standard: true) | nav-pilots vakter i alle Copilot CLI-sesjoner: sier fra når modellen gjentar samme verktøykall, maskerer hemmeligheter og fødselsnumre i verktøyresultater og merker tekst som ser ut som instrukser til modellen. false skrur av alle. De gamle hook_*-nøklene virker fortsatt og vinner når de er satt. |
| `hook_action_check` | — | off · log (standard: log) | Spør den lokale decide-modellen om en risikabel skallkommando (kubectl, terraform apply, rm -r, git push --force og lignende) står i forhold til formålet. log lagrer svaret og stopper ingenting. Krever lokal modell. |
| `mcp_hosts` | — | ask · off (standard: ask) | Om nav-pilot spør før den åpner cplt for hostene MCP-serverne dine trenger. Hostene hentes fra Navs MCP-register. ask spør én gang per sett, off spør aldri. |
| `copilot_auth_mode` | — | auto · env_only · gh_only (standard: auto) | Filtrerer miljøet før cplt starter. auto endrer ingenting; env_only krever et ikke-blankt token i GH_TOKEN, GITHUB_TOKEN eller COPILOT_GITHUB_TOKEN; gh_only fjerner variablene. Ingen av dem garanterer hvilken innlogging cplt eller Copilot bruker. |
<!-- config-keys:end -->
<!-- prettier-ignore-end -->

Mangler cplt, starter nav-pilot ingen klient. Installer cplt med `brew install navikt/tap/cplt` eller
`sudo apt install cplt`.

`--project-dir <katalog>` bestemmer hvilken katalog agenten får lese og skrive i cplt-sandboxen.
Standard er katalogen du står i, ikke roten av git-repoet rundt den. Repoets instruksjoner i
roten kan agenten fortsatt lese.

`--allow-clipboard` gir agenten tilgang til utklippstavlen på macOS for denne sesjonen. cplt stenger
den som standard. `--cplt <flagg>` sender ett cplt-flagg videre for denne sesjonen, for eksempel
`--cplt --allow-port=8080`. Gjenta flagget for flere. Flagg med verdi skrives med `=`.
`--agent`, `--project-dir`, `--yes`, `--no-audit` og `--` avvises, fordi nav-pilot setter dem selv.

`--client-arg <argument>` sender ett argument til klienten (Copilot CLI, OpenCode eller pi) og
starter ellers som vanlig, med meny, spørsmål og sync. Gjenta flagget for flere argumenter, for
eksempel `--client-arg --model --client-arg gpt-5` eller `--client-arg=--model=gpt-5`. Argumentene
kommer i den rekkefølgen du gir dem, etter flaggene nav-pilot setter selv og før argumentene etter
`--`. Setter du et flagg nav-pilot også setter, som `--model`, vinner din verdi i klienter som
bruker den siste verdien. Bruker du en OpenCode-underkommando etter `--`, som `run`, kommer
klientflaggene etter underkommandoen. `nav-pilot -- <argumenter>` virker som før: klienten starter
med en gang, uten meny og uten sync.

`--resume [id]` fortsetter en tidligere sesjon, og `--continue` fortsetter den siste. nav-pilot
lagrer ingen sesjoner selv, men oversetter flagget til klientens eget. Uten id åpner lista over sesjoner i
Copilot CLI. Copilot CLI fortsetter sesjonen i katalogen den ble startet i, så kjør nav-pilot fra
samme katalog. OpenCode har ingen slik liste, så der må du oppgi id-en
(`opencode session list`) eller bruke `--continue`. OpenCode starter en ny sesjon hvis id-en ikke
finnes, så en skrivefeil gir en tom sesjon. pi støtter ikke flaggene ennå, og nav-pilot sier fra i
stedet for å starte. Du kan ikke bruke begge flaggene samtidig, og heller ikke det samme flagget både før
og etter `--`.

`--persona <navn>` velger hvilken av agentpakkens `primaryAgents` som startes. Uten
flagget startes den første. Et navn som ikke er deklarert for klienten avvises med
en liste over dem som finnes, i stedet for å sendes videre til klienten.

Flagget gjelder Tier 1. En Tier 2-payload henter personaen fra sitt eget manifest,
og en kilde uten manifest har ingen liste å velge fra; begge avviser flagget i
stedet for å overse det.

`--payload-context <id>` gjelder bare kilder som er en agentpakke med ferdigbygde payloads,
og velger hvilken kontekst som stages ved launch. Den har ingen config-nøkkel, standarden er
`defaultContext` i pakkas manifest. Den er ikke det samme som `--context`, som fortsatt er
Copilots long-context-nivå. Se [README.agentpakke.md](README.agentpakke.md).

Etter sync eller installasjon starter nav-pilot klienten automatisk. Sett
`auto_launch = false` (eller bruk `--no-auto-launch`) hvis du heller vil starte den selv.
Da skriver nav-pilot bare ut kommandoen du kan kjøre.

**Modell per klient:**

- Copilot: `auto`, `claude-opus-5`, `claude-fable-5`, `claude-sonnet-5`,
  `claude-sonnet-4.6`, `claude-haiku-4.5`, `claude-opus-4.8`, `claude-opus-4.6`,
  `gpt-5.6-sol`, `gpt-5.6-terra`, `gpt-5.6-luna`, `gpt-5.5`, `gpt-5.4`,
  `gpt-5.3-codex`, `gpt-5.4-mini`, `gpt-5-mini`, `gemini-3.6-flash`,
  `gemini-3.5-flash`, `kimi-k2.7-code`, `kimi-k3`
- opencode (startes via cplt mot GitHub Copilot-provideren): bruk en Copilot-id som
  `claude-opus-4.8`, som kjøres som `github-copilot/claude-opus-4.8`, eller en full
  `provider/model`-id, som sendes videre som den er. Uten en satt modell (eller `--model auto`
  på CLI) brukes en modell den aktive agentpakken selv har erklært, hvis den har erklært
  en; ellers sendes ingen `--model`-flagg, og opencode velger selv en modell den vet
  kontoen din har tilgang til. opencode har ingen `auto`-modell selv (det er et
  Copilot-CLI-konsept), så en ren `github-copilot/auto` avvises av opencode; nav-pilot
  normaliserer den bort til det samme oppsettet i stedet.

Veiviseren (`nav-pilot config setup`) viser en modellvelger tilpasset valgt klient, og
`nav-pilot config explain model` lister opp de kurerte id-ene.

**opencode-mapping:** `client = "opencode"` mappes til opencode-flagg. `mode = plan` gir
`--agent plan` (ellers `--agent nav-pilot`), `model` gir `--model` (prefikses med
`github-copilot/` for bare id-er), `allow_all_tools = true` eller
`autonomy = "sandbox"` (standard) gir `--auto`, og `log_level` oversettes til opencodes sett
(`DEBUG`/`INFO`/`WARN`/`ERROR`). Felt uten opencode-ekvivalent (`mode = autopilot`,
`context_tier`, `ask_user = false`) gir en ⚠-advarsel ved oppstart.

`reasoning_effort` brukes ikke i OpenCode-TUI-en. nav-pilot advarer ved oppstart;
velg variant i TUI-en i stedet. Ved `opencode run` bruker nav-pilot
`--model provider/model#variant`. Hvis nav-pilot ikke finner en modell, advarer den
og utelater innsatsnivået. Dette gjelder både med og uten en ferdigbygd
agentpakke-payload.

## Ytelse

nav-pilot skal starte klienten uten å vente på nettet. Målene gjelder også når nettet ikke
svarer:

| Hva | Mål |
| --- | --- |
| Fra du kjører `nav-pilot` til klienten starter | Under 150 ms |
| Fra sesjonen slutter til du har terminalen tilbake | Under 200 ms |
| `--version` og `--help` | Under 50 ms. De sender ikke telemetri |
| Kommandoer som ikke trenger nettet, som `config get` | Under 100 ms. De venter verken på versjonssjekken eller telemetrien |

Det som trenger nett, skjer i bakgrunnen eller leses fra en kopi på maskinen. Alle filene ligger
i `~/.nav-pilot/`:

| Hva | Fil | Hvor ofte |
| --- | --- | --- |
| Versjonssjekken | `cache.json` | Høyst én gang i døgnet, i bakgrunnen. Ingen kommando venter på den. Neste kommando sier fra hvis det finnes en ny versjon |
| Agentpakka | `sources/` | En kopi per kilde: navikt/copilot (for opencode og pi) og en agentpakke fra et annet team (`source` i konfigurasjonen). En ny kopi hentes mens sesjonen kjører, høyst én gang i timen |
| Klientversjonen | `client-versions.json` | Svaret fra `copilot --version` og `opencode --version`. Spørres på nytt når klienten er oppdatert eller installert på nytt |
| Undersøkelser og nyheter | `surveys.json`, `news.json` | Hentes mens sesjonen kjører. Nyhetslinja høyst én gang i døgnet |
| Telemetrien | `telemetry-spool/` | Skrives når en kommando avslutter, og sendes av en egen prosess rett etterpå. Det den ikke rekker, sender neste nav-pilot. Slettes når den er sendt, etter sju dager, eller når du slår av telemetrien |

Unntaket er den første nedlastingen av en agentpakke. Finnes ingen kopi i `sources/`, venter
oppstarten på nedlastingen, høyst 30 sekunder. Mislykkes den, venter ikke oppstartene den neste
timen på nettet, men prøver igjen i bakgrunnen. En kopi av en agentpakke fra et
annet team brukes i høyst ett døgn, fordi manifestet bestemmer hvordan sesjonen starter. Er kopien eldre,
venter oppstarten på en ny: høyst 15 sekunder når nav-pilot har manifestet fra før, ellers 30.

En oppstart som ikke trenger noe fra deg, skriver ingenting. Det som er nytt, sier nav-pilot
én gang. En advarsel kommer igjen først når noe har endret seg (merkene ligger i
`~/.nav-pilot/seen-*`). `nav-pilot --verbose` viser hva oppstarten gjør: sandkassemappe,
klient, agent og modell.

Testen `TestLaunchBudget` (`cli/nav-pilot/e2e/budget_test.go`) passer på målene i CI. Den
starter nav-pilot med falske klienter og et lokalt endepunkt som tar imot forbindelser uten
å svare. Ingen målinger sendes til Nav. Testen feiler når medianen av seks kjøringer er mer
enn tre ganger målet. Så mye tregere blir det bare når noe venter på nettet. Hver kjøring gjøres
tre ganger: med versjonssjekken ugjort, og med den gjort både med og uten telemetri. Verken en ugjort
versjonssjekk eller telemetrien får gjøre kjøringen mer enn 40 ms tregere.

For å måle oppstartstid før og etter en endring og sjekke at nav-pilot ikke starter ekstra
prosesser som `git` underveis (`mise run nav-pilot:bench`):

```bash
python3 cli/nav-pilot/hack/bench-startup.py --save /tmp/before.json
# gjør endringen
python3 cli/nav-pilot/hack/bench-startup.py --compare /tmp/before.json --check-spawns
```

## For bidragsytere

- Agent: `.github/agents/nav-pilot.agent.md`
- Design: `docs/nav-pilot-design.md`
- Skills: `.github/skills/<name>/`
- Instruksjoner: `.github/instructions/`

Detaljert bruk, CLI-referanse og arbeidsflyt vedlikeholdes i online docs.
