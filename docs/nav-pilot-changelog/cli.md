# nav-pilot CLI

Endringer i installasjon, synkronisering, oppstart, klienter, telemetri og integrasjonene med cplt og MCP.

## 2026-12-29

- De lokale modellene `qwen3.8-27b-optiq-4bit` og `qwen3.8-27b-8bit-mlx` er tatt ut, også av modellista som følger med nav-pilot. Har du valgt en av dem, bruker nav-pilot standardmodellen og sier fra når du kjører `nav-pilot alpha local init` eller `start`. Konfigurasjonen din endres ikke. Velg en annen modell med `nav-pilot alpha local use <key>`. Er vektene til den nye modellen ikke lastet ned, kjører du `nav-pilot alpha local init` etterpå. `nav-pilot alpha local purge` fjerner ikke vektene til de gamle modellene. Slett selv mappene som begynner med `models--mlx-community--Qwen3.8-27B` i `~/.cache/huggingface/hub`, eller i `hub` under `HF_HOME` hvis du har satt den (#3935).
- [TELEMETRY.md](../../cli/nav-pilot/TELEMETRY.md) sa at telemetrien ville bli obligatorisk eller slått av når piloten er over i Q4 2026. Det stemmer ikke lenger. Telemetrien blir fortsatt på som standard, og du kan fortsatt slå den av med `DO_NOT_TRACK=1` eller `NAV_PILOT_TELEMETRY_ENABLED=false`. Det er ikke satt noen dato for når piloten er over, og nav-pilot oppfører seg som før (#3144).

## 2026-12-28

- GitHub har faset ut Gemini 3.8 Flash, Kimi K3 og MAI-Code-1.1-Flash. Er en av dem modellen din, starter nav-pilot nå med Gemini 4 Hydrogen, Kimi K3.1 Pro eller MAI Code 2 Flash i stedet. Gemini 4 Hydrogen koster dobbelt så mye som Gemini 3.8 Flash: $1.50 inn og $7.50 ut per million tokens, mot kampanjeprisen $0.75 og $3.75. De to andre etterfølgerne koster mindre enn modellene de erstatter. Vil du bruke en annen modell, velger du den med `nav-pilot config set model <id>`. Det gjelder både `model` i konfigurasjonen, `--model` og modellen i agentfiler, i alle klienter. Har du valgt modellen selv, med `model` eller `--model`, får du beskjed i terminalen med kommandoen som oppdaterer valget. nav-pilot endrer ikke konfigurasjonen din.
- På Linux anbefaler nav-pilot nå mise i stedet for npm når OpenCode skal installeres eller oppgraderes fra versjon 1. Installert med npm hører OpenCode til én Node-versjon og kan forsvinne når Node oppdateres. Homebrew går fortsatt først, og uten mise brukes pnpm eller npm som før. Har du allerede en OpenCode som virker, trenger du ikke gjøre noe (#3861).
- Kommer OpenCode 1 fra mise, eller fra npm i en Node-versjon mise styrer, viser nav-pilot nå en kommando som fjerner den gamle først. Er mise installert med Homebrew, foreslår nav-pilot ikke lenger å avinstallere mise. Er mise ikke aktivert i skallet, sier førstegangsoppsettet hvordan du aktiverer det (#3861).
- `nav-pilot env` skriver ikke lenger to kommentarlinjer til terminalen når alt er i orden. De dukket opp i hver nye terminal for alle som har `eval "$(nav-pilot env)"` i skallprofilen (#3858).

## 2026-12-27

- Hooker i et repo virker nå også for dem som bruker Copilot på Windows. nav-pilot skriver en egen `powershell`-kommando i `.github/hooks/copilot-hooks.json`, og `install` og `sync --apply` beholder den. Kommandoen for macOS og Linux er uendret. Portene leser nå æ, ø og å riktig der. Kjør `nav-pilot sync --repo --apply` og commit endringen for å få dette i et repo som har hooker fra før (#3963).
- På Windows ser `klarsprak-gate` og `gh-poll-gate` fortsatt ikke kommandoer som kjøres i PowerShell. En hook med `failClosed` får ingen `powershell`-kommando, så der nekter Copilot fortsatt alle kall den gjelder for.
- `nav-pilot models` viser nå Claude Opus 5.6, Claude Sonnet 5.6, GPT-6.3 Astra, Gemini Helium og Kimi K3.1 Pro. Gemini 3.8 Flash, Kimi K3 og MAI-Code-1.1-Flash er borte fra listen fordi de ikke lenger finnes i Copilot. Står en av dem i konfigurasjonen din, starter nav-pilot fortsatt, men du får en advarsel, og Copilot kan avvise modellen. Velg en ny med `nav-pilot config set model <id>`.

## 2026-12-10

- **Eget Python-miljø for enkelte lokale modeller**: Noen lokale modeller trenger en annen versjon av mlx-lm enn den alle andre bruker. De får nå et eget Python-miljø. nav-pilot installerer det bare når du har valgt en slik modell og kjører `nav-pilot alpha local init`. Har du ikke valgt en slik modell, lastes ingenting ned, og ingenting endres. Miljøet ligger under `~/.nav-pilot/local/runtimes/`, og `nav-pilot alpha local purge` fjerner det. Eldre versjoner av nav-pilot viser ikke disse modellene.
- Instruksjonen nav-pilot skriver for `local-worker` sier nå at en oppgave med høyrisikoarbeid aldri sendes dit, heller ikke de delene som har lav risiko. Den stemmer dermed med agentens regel.
- Med `local_dispatch = aggressive` sender ikke lenger dispatch-porten høyrisikoarbeid til `local-worker`. Rører en økt auth, tilgang, hemmeligheter, kryptering, migreringer eller CI- og deploy-oppsett, nekter porten å sende oppgaver dit og slutter å be om at nye filer sendes dit.

## 2026-12-09

- nav-pilot kjenner igjen skills teamet har lagt i `.agents/skills/`. `nav-pilot doctor` viser hvor mange det er. nav-pilot skriver, flytter og sletter aldri noe der, og installerer fortsatt i `.github/skills/`.
- Har en skill i `.agents/skills/` samme navn som en skill nav-pilot har installert i `.github/skills/`, får du en advarsel. Store og små bokstaver regnes som like. Ved oppstart kommer advarselen én gang per endring. `install`, `add`, `sync --apply`, `list --installed` og `doctor` viser den hver gang.
- OpenCode leser `.agents/skills/`, `.claude/skills/` og `.opencode/skills/` i repoet selv. En skill du har lagt i `.github/skills/` i repoet, kopieres ikke lenger til OpenCode-mappa di når repoet har en skill med samme navn i en av disse mappene. Skills fra agentpakka kopieres fortsatt, men OpenCode bruker repoets versjon, og du får beskjed én gang per endring. nav-pilot sletter ingen kopier som ligger der fra før.

## 2026-12-08

- Når nav-pilot avsluttes i en økt uten kontrollerende terminal, ber cplt sin direkte barneprosess stoppe. Hvis prosessen ikke stopper innen to sekunder, tvangsavslutter cplt den. Dette krever cplt `2026.12.08-081233` eller nyere ([cplt#1335](https://github.com/navikt/cplt/issues/1335)).
- Med en eldre cplt starter nav-pilot som før, men uten denne beskyttelsen. Du får én advarsel som viser kommandoen som oppdaterer cplt. Oppstart i en terminal er uendret.
- Når oppstart krever cplt, men nav-pilot bare finner vanlig `copilot` på `PATH`, får du installasjonsrådet for cplt uten at nav-pilot sjekker Copilot-versjonen. En symlenke fra `copilot` til cplt får samme beskyttelse mot foreldreløse prosesser som en direkte cplt-oppstart (#3785).
- Nav-pilot starter igjen i containere der `/dev/tty` mangler eller ikke kan leses. Nav-pilot sender bare `--supervisor-fd` når åpning av `/dev/tty` gir `ENXIO`, som bekrefter at økten ikke har en kontrollerende terminal. Ved andre feil starter nav-pilot uten overvåkingsrøret og uten advarsel om cplt-versjonen.
- `nav-pilot doctor` finner cplt via symlenken `copilot` → `cplt` og kjører ikke vanlig `copilot --version`. En symlenke fra `cplt` til en fil som heter `copilot` teller ikke som en cplt-installasjon.
- Når nav-pilot ikke kan bekrefte cplt-versjonen i en økt uten kontrollerende terminal, advarer nav-pilot om at prosesser kan fortsette å kjøre etter at nav-pilot avsluttes. Bare en bekreftet eldre versjon får rådet om å oppdatere. En `cplt`-symlenke til Copilot installert med npm teller ikke som en cplt-installasjon.

## 2026-12-07

- Standardmodellen i nav-pilot-agentpakka er nå GPT-6.2 Sol (`gpt-6.2-sol`, og `github-copilot/gpt-6.2-sol` for OpenCode og pi), ikke GPT-6.1 Sol. Vi bytter fordi GPT-6.1 Sol skal fases ut. GPT-6.2 Sol besto ikke kravet vi satte på forhånd i golden-målingen: den løste 16,7 prosentpoeng færre kodeoppgaver og 15 prosentpoeng færre review-oppgaver enn Opus 5.5 low, og gjorde det dårligere enn GPT-6.1 Sol på koding. Målingen ble kjørt med en eldre klient (#3540).
- Har du valgt modell selv med `nav-pilot config set model`, beholder du den. nav-pilot spør én gang om du vil bytte til anbefalingen.
- `nav-pilot sync --apply` oppdaterer cplt-brokerspesifikasjonen for MCP-servere du allerede har slått på, når registeret endrer dem. Du får én linje om hva som endret seg, for eksempel en ny egress-vert. Verktøyene du har valgt, beholdes. Når registeret ikke svarer, serveren er borte fra registeret eller et lese-verktøy har blitt et skriveverktøy, beholder nav-pilot spesifikasjonen og gir en advarsel. sync slår aldri på nye servere.

## 2026-12-05

- OpenCode-agenter i agentpakker bruker `github-copilot/gemini-4-carbon` i stedet for `github-copilot/gemini-4-argon` når du ikke har valgt modell selv.
- For primæragenter med `{file:}` eller `{env:}` i prompten bytter nav-pilot ut Argon i en midlertidig kopi. Hvis modellfeltet ikke kan endres trygt, får du en advarsel.
- nav-pilot bruker `gemini-4-carbon` når du eller agenten har valgt `gemini-4-argon`. `nav-pilot models` viser Carbon som aktiv modell. `config set` og `config validate` anbefaler å oppdatere innstillingen med `nav-pilot config set model gemini-4-carbon`. [GitHub Copilot fjerner Argon 14. desember](https://github.blog/changelog/2026-11-13-upcoming-deprecation-of-selected-github-copilot-models-in-december/) (#2173).
- Når nav-pilot viser nyheter i terminalen, vises en lenke til tilbakemelding høyst én gang per versjon. `nav-pilot config set news false` skjuler lenken (#3412).

## 2026-12-04

- `nav-pilot sync --apply --json` skriver bare JSON til stdout. Framdriften vises på stderr (#3363).
- Nav-pilot sender argumenter fra `--client-arg` etter OpenCode-underkommandoene `api`, `mini`, `service`, `reload`, `pair` og `update` (#2025).

## 2026-12-03

### Brukstall for sju kalenderdager

- `nav-pilot usage` dekker nå sju kalenderdatoer, inkludert i dag. `--json` har også feltet `chat_mode_data_known`, som viser om rapportene har nok data til å beregne andelen per chatmodus (#3403).

### Copilot-budsjett i terminalen

- `nav-pilot budget` viser budsjett, hva du har brukt, hva du har igjen og antall påfyll igjen denne måneden. `nav-pilot budget log` viser årets påfyll uten fritekst. Du kan fortsatt åpne budsjettsiden med `--open` (#3343).

### Utviklingsbygg sender ikke telemetri som standard

- Sett `NAV_PILOT_TELEMETRY_DEV=1` for å sende telemetri fra et utviklingsbygg ved feilsøking. Release-bygg sender som standard. Valgene for å slå av telemetri gjelder fortsatt. `NAV_PILOT_BENCH_MANIFEST` slår av telemetri i både release- og utviklingsbygg, også når utviklingsbygget er satt til å sende (#3350).

### sync sletter ikke en fil du endrer underveis

- **`nav-pilot sync --apply`**: Sjekker innholdet i en fil på nytt rett før den slettes. Har du endret fila etter at sync så på den, blir den stående, og sync sier fra. Med `--json` står fila under `kept`. Gjelder det en fil som er fjernet fra kilden, lagrer neste sync kopien din som `.orig` før den fjerner fila. En pensjonert fil du har endret, blir bare stående (Closes #3331).

### OpenCode 1 er ikke lenger støttet

- **OpenCode 1 starter ikke**: Forsøker du å starte OpenCode 1 med nav-pilot, stopper oppstarten. Både nav-pilot og `nav-pilot doctor` viser kommandoen som oppgraderer til OpenCode 2. Har du installert OpenCode 1 med npm-pakken `opencode-ai`, avinstallerer kommandoen den først. Oppgraderingen kan ikke angres: OpenCode 2 skriver om databasen fra OpenCode 1, og du må logge inn på nytt. Den daglige påminnelsen om å oppgradere er fjernet (#1907).
- **Ryddet bort**: nav-pilot skriver ikke lenger hooks-pluginen og delegeringssperren for OpenCode 1. En gammel `nav-pilot-dispatch-gate.js` i `~/.config/opencode/plugins/` blir slettet neste gang du starter med lokal delegering.

### Oppstartsfeil viser årsaken

- **Telemetri**: `nav_pilot_launch_error_total` har fått etiketten `exit_group` med en grov gruppe for hvordan klienten avsluttet (`exit_1`, `exit_2`, `exit_126`, `exit_127`, `exit_other`, `start_failed`, ellers `na`). For opencode-økter er `shutdown_type` nå denne gruppen, eller `routine` og `signal`, i stedet for alltid `unset`. Ingen stier eller feilmeldinger sendes (#3230).

### Handlingssjekken sier fra når den hopper over

- **Handlingssjekken**: I prod hoppet alle kjøringer over (`skipped_no_server`) fordi ingen lokal server kjørte da nav-pilot startet, og ingen fikk beskjed. Nå sier nav-pilot fra én gang når sjekken er på og serveren mangler: start den med `nav-pilot alpha local start` før nav-pilot, eller slå sjekken av med `nav-pilot config set hook_action_check off` (#3229).

## 2026-11-28

### Eksplisitt kjøretilgang til nav-pilots egne skript i cplt

- **cplt**: Når nav-pilot starter OpenCode gjennom cplt, sender den nå `--allow-exec` for sin egen plugin-mappe (`$XDG_DATA_HOME/nav-pilot/opencode-plugin`, eller `/v2`), siden cplt ikke lenger gir automatisk kjøretilgang til skript fra mapper agenten kan skrive til (navikt/cplt#1284). Ligger mappen bak en symlenke, får den løste stien tilgangen. Ligger den inne i prosjektet eller i en skrivesti, hoppes tildelingen over, og nav-pilot advarer om at OpenCode-pluginen ikke kjører under cplt. `~/.copilot/hooks` gir cplt selv kjøretilgang til.

### `nav-pilot sync` beholder modellvalg fra klienten

- **`nav-pilot sync` og `nav-pilot doctor`**: Når en klient (som `/subagents` i Copilot CLI) setter eller fjerner `model:` i frontmatteren til en installert agentfil, og det er den eneste endringen i filen, oppdaterer `nav-pilot sync` filen fra kilden uten å melde konflikt og beholder klientens valg. Andre endringer i agentfilen håndteres som før. `nav-pilot doctor` viser når modellen er satt av klienten (#3154).

## 2026-11-25

### Ingen falsk advarsel om fleet-gateway

- **`nav-pilot mcp enable`, `nav-pilot mcp list` og oppstart**: For MCP-servere bak `fleet-gateway.intern.nav.no` sa nav-pilot at cplt blokkerer adressen og ba deg svare i en terminal. Oppstarten slipper alltid fleet-gateway gjennom, så advarselen var feil. Nå spør nav-pilot ikke om disse adressene, og sjekken regner med det oppstarten slipper gjennom (#2829).

### Ryddigere hjelp og tekster

- **`nav-pilot --help`**: Startflaggene står nå i en egen del til slutt, etter kommandoene, flaggene, exit-kodene og eksemplene.
- **Ukjent kommando**: Hintet sier nå `Run nav-pilot --help for usage`.
- **`nav-pilot mcp --help`**: Viser `--refresh`, som leser MCP-registeret på nytt for `list` og `enable`.
- **`nav-pilot list --installed` og `nav-pilot sync`**: Uten noe installert står det nå «The agentpakke is not installed», ikke «nav-pilot is not installed».
- **`nav-pilot models`**: Overskriften har ikke lenger emoji (#2907).

### Kortere `nav-pilot doctor`

- **`nav-pilot doctor`**: Overskriften for hver del viser nå den verste tilstanden i delen (`[✗]`, `[⚠]`, `[✓]` eller `[i]`), ikke alltid `[i]`. GitHub-innloggingen er én linje når alt er i orden. Delen om lokal modell vises bare når en lokal modell er satt opp. `nav-pilot doctor --verbose` viser detaljene. Alle sjekkene kjører som før (#2905).

### uv-datamappen er skrivebeskyttet i cplt

- **cplt**: Fra cplt 2026.11.24 er uvs datamappe, `~/.local/share/uv`, skrivebeskyttet i sandkassen, fordi det som installeres der, kjører utenfor sandkassen. `uv sync`, `uv run` og `uv pip install` virker som før. Kjør `uv tool install` og `uv python install` i en vanlig terminal utenfor agenten, eller start med `--allow-write ~/.local/share/uv` (#2837).

### Tydelig melding uten nett

- **`nav-pilot news` og `nav-pilot mcp list`**: Uten nett skrev kommandoene Gos rå feilmelding, for eksempel `context deadline exceeded`. Nå sier de hva nav-pilot ikke fikk kontakt med, og ber deg sjekke nettverket (og naisdevice for MCP-registeret) og prøve igjen. Den rå feilen vises med `DEBUG=1` (#2906).
- **`nav-pilot mcp enable` og `nav-pilot mcp prune`**: Uten nett sier også disse at MCP-registeret ikke svarte, at ingenting ble endret, og ber deg sjekke nettverket eller naisdevice og prøve igjen. Den rå feilen vises med `DEBUG=1` (#2940).

### Godkjente adresser i cplts managed-fil

- **cplt**: Med cplt 2026.11.24 eller nyere skriver nav-pilot nå også adressene du har godkjent for pakkens sandkasseunntak og for MCP-servere fra registeret, i en egen fil per sett med godkjente adresser under `~/.config/cplt/managed.d/`. Når nav-pilot starter agenten, får et repo aldri adresser som er godkjent for et annet. Starter du `cplt` direkte, styrer ikke nav-pilot hvilken fil cplt leser. Filer som ikke er brukt på sju dager, fjernes. Filen får de samme adressene som oppstarten sender som flagg, ikke flere, og flaggene sendes fortsatt. Ligger det en fil der som nav-pilot ikke har skrevet, lar nav-pilot den være. Du merker ingen forskjell (#2950).

### Localhost-spørsmålet bruker cplts JSON-svar

- **cplt**: Før nav-pilot spør om localhost i et Gradle-repo, sjekker den nå med `cplt config get --json sandbox.allow_localhost_any` om svaret allerede er bestemt, også når en preset har satt det. nav-pilot spør bare når `set` er `false`. Med eldre cplt, eller når svaret ikke kan leses, sjekker nav-pilot som før (#2874).

## 2026-11-24

### `nav-pilot doctor` venter ikke på GitHub hver gang

- **`nav-pilot doctor`**: Siste cplt-versjon huskes i ett døgn i `~/.nav-pilot/cplt-cache.json`. Før spurte doctor GitHub ved hver kjøring og kunne vente i opptil 5 sekunder. Uten lagret svar venter doctor nå høyst 1,5 sekunder. Svarer ikke GitHub, viser doctor «Could not check for a newer cplt release» og fortsetter (#2904).

### Gradle-repoer spør om localhost én gang

- **cplt**: Gradle virker ikke i cplts standard-sandkasse, fordi Gradle bruker tilfeldige localhost-porter. Første gang du starter nav-pilot gjennom cplt i et Gradle-repo, spør nav-pilot én gang om localhost skal åpnes for repoet, og lagrer svaret, ja eller nei, med `cplt config set --local`. Har repoet `[propose] allow_localhost_any = true` i `.cplt.toml`, gjelder det gjennom `cplt trust`, og nav-pilot spør ikke. Uten terminal spør nav-pilot ikke og endrer ingenting. Krever cplt 2026.11.20 eller nyere (#2847).

### Streng parsing av MCP-konfigurasjon

- **OpenCode**: nav-pilot leser nå MCP-oppføringer i `opencode.json` med nøyaktig samme nøkler som OpenCode. En oppføring med en nøkkel som går igjen, eller med en kjent nøkkel skrevet med andre store og små bokstaver (for eksempel `URL` i stedet for `url`), regnes ikke som oppført i MCP-registeret og slås av. Vanlige oppføringer virker som før.

### Telemetri viser om cplt er i bruk

- **Telemetri**: Oppstartsmetrikken `nav_pilot_config_info` har fått feltene `sandbox` (`cplt` eller `none`) og `cplt_version` (bare utgivelsesdatoen, for eksempel `2026.11.24`). Slik ser vi hvor mange som bruker cplt, og hvilke utgivelser. nav-pilot kjører ikke cplt ekstra for å finne versjonen. Er telemetri slått av, sendes ingenting. Se [TELEMETRY.md](../../cli/nav-pilot/TELEMETRY.md).

### Selvoppdateringen sjekker hvor binærfilen er bygget

- **`nav-pilot upgrade` og automatisk oppdatering**: Før nav-pilot bytter ut seg selv, sjekker den nå at den nye binærfilen er bygget av nav-pilots utgivelsesflyt i `navikt/copilot`, fra `main`, på en GitHub-drevet runner og fra en commit som kommer etter den du kjører. En eldre binærfil under en ny utgivelse avvises. Sjekken bruker GitHubs attestasjon og `gh attestation verify`. Før sjekket nav-pilot bare `SHA256SUMS`, som ligger i den samme utgivelsen og kan endres av den samme personen (#2786).
- **Med og uten `gh`**: Er GitHub CLI (`gh`) installert og logget inn, er sjekken påkrevd. Feiler den, oppdaterer ikke nav-pilot seg selv, og du får beskjed om å laste ned nav-pilot fra utgivelsessiden. Er `gh` installert, men ikke logget inn, oppdaterer nav-pilot seg med SHA256-sjekken som før og ber deg kjøre `gh auth login` hver gang. Mangler `gh`, kommer forslaget én gang per utgivelse.

### Fleet-gateway-tilgangen ligger i en egen cplt-fil

- **cplt**: Med cplt 2026.11.24 eller nyere skriver nav-pilot også de to fleet-gateway-adressene til `~/.config/cplt/managed.d/nav-pilot.toml` og ber cplt lese den filen. Da viser `cplt config show` at adressene kommer fra nav-pilot. nav-pilot sender fortsatt adressene ved hver oppstart, så tilgangen virker selv om cplt ikke godtar filen. Din egen cplt-konfigurasjon endres ikke, og andre filer i mappen rører nav-pilot ikke. Kan ikke nav-pilot skrive filen trygt, for eksempel fordi mappen er en symbolsk lenke eller andre kan skrive i den, lar den filen være. `nav-pilot doctor` viser om filen er i bruk, og hvorfor ikke. Med eldre cplt er alt som før (#2781).

## 2026-11-23

### OpenCode-kall utenfor sandkassen starter ikke lenger i repoet

- **OpenCode**: Når nav-pilot leser bruksdata fra OpenCode etter en økt eller sjekker versjonen, kjører OpenCode på maskinen din, utenfor cplt. Før startet disse kallene i repoet, og OpenCode lastet repoets egne utvidelser uten at du hadde godkjent dem. Nå starter kallene i en tom, midlertidig mappe og laster ikke repoets oppsett (#2789).

### Nye installasjoner spør ikke lenger om innstillinger

- **Første oppstart på en ny maskin**: nav-pilot spør ikke om klient, innstillinger eller installasjonssted. Den velger OpenCode hvis OpenCode er installert, innlogget og i en testet versjon, ellers GitHub Copilot CLI. Har du ingen av dem, spør nav-pilot om den skal installere OpenCode. Spørsmålene om `.cplt.toml` og Nais-tilgang kommer som før. Vil du velge selv, kjør `nav-pilot config setup` (#2781, #1022).
- **Automatisk oppdatering**: Nye installasjoner får automatisk oppdatering på når nav-pilot er lastet ned som binærfil: med installasjonsskriptet på Linux, eller på macOS uten Homebrew. Installerte du med Homebrew (det skriptet bruker på macOS når Homebrew finnes) eller apt, oppdaterer du med pakkebehandleren, som før. Spørsmålet om å oppgradere etter 7 dager forsvinner for nye installasjoner som oppdaterer seg selv.
- **Installasjonssted**: Agentpakka havner i `~/.copilot` uten spørsmål og uten utvalgslisten. Repoet brukes bare når det har `.nav-pilot/agentpakke.lock.json`, eller når du kjører med `--repo`.
- **Har du brukt nav-pilot før**, endres ingenting. Har du ikke valgt automatisk oppdatering og ikke sagt nei til å oppgradere, får du ett hint: `nav-pilot config set auto_update true`.

### Én nøkkel for vaktene: `guards`

- **`guards`**: Én nøkkel slår av og på alle vaktene nav-pilot legger i Copilot CLI: varselet når modellen gjentar seg, maskering av hemmeligheter og fødselsnumre, og merknaden om tekst som ser ut som instrukser. Alle er på som standard. `nav-pilot config set guards false` skrur av alle. De fire gamle `hook_*`-nøklene virker fortsatt og vinner når de er satt, så ingen oppsett endrer seg. Har du satt dem, sier nav-pilot fra én gang at du kan bruke `guards` i stedet (#2781).

### Fleet-gateway virker i cplt uten oppsett

- **cplt**: nav-pilot lar nå cplt slippe gjennom til `fleet-gateway.intern.nav.no` og `fleet-gateway.intern.dev.nav.no`, som peker til private adresser over naisdevice. Du trenger ikke endre cplt-konfigurasjonen din, og nav-pilot endrer den heller ikke. Krever cplt 2026.04.30 eller nyere. Med eldre cplt starter økten som før, uten disse to, og `nav-pilot doctor` forteller hvordan du oppdaterer.

### Status viser hvilken revisjon du har installert

- **`nav-pilot list --installed`**: Viser én linje, `Revision: <revisjon>`, for hvert omfang (repo og bruker) som har en registrert revisjon. Er ingen registrert, vises ingenting (#2749).

### Ny kommando: `nav-pilot budget`

- **`nav-pilot budget`**: Viser lenken til siden der du ser Copilot-budsjettet ditt, hva du har brukt denne måneden og påfyll du har fått, og der du ber om mer. `--open` åpner siden i nettleseren (#2699).

## 2026-11-22

### Daglig påminnelse om å oppgradere fra OpenCode 1

- **OpenCode 1**: nav-pilot utsatte sluttdatoen som først var satt til 19. november. Påminnelsen om å oppgradere til OpenCode 2 vises nå én gang om dagen og viser kommandoen du skal kjøre. Oppstarten stopper ikke. `nav-pilot doctor` viser den samme meldingen. Se [endringen 3. desember](#opencode-1-er-ikke-lenger-støttet) for når støtten opphørte (#1934).

## 2026-11-21

### Kun mønsterbasert unntak for syntetiske testidenter

- **Hook-maskering av fødselsnummer**: Kildebasert unntak per MCP-server er fjernet. Syntetiske testidenter fra Tenor (måned +80), NHNs reserverte testpersoner (+65), Dolly BOST/NPID (+60) og Dollys syntetiske D-numre (dag og måned +40) slippes gjennom overalt. Vanlige syntetiske Dolly-fnr (måned +40, vanlig dag) maskeres fortsatt, fordi ekte H-numre bruker samme forskyvning (#2514).

## 2026-11-20

### Syntetiske testidenter maskeres ikke lenger

- **Hook-maskering av fødselsnummer**: Syntetiske testidenter fra Tenor og reserverte testpersoner blir stående i verktøyresultater, så du kan bruke testdata derfra. Ekte fødselsnummer, D-nummer og H-nummer maskeres som før.
- **Dolly (OpenCode)**: Identer med måned 41–52 slippes bare gjennom når resultatet kommer fra Dolly-serveren `io.github.navikt/dolly`, kjent på serverens URL i registeret og ikke på navnet du har gitt den i konfigurasjonen, siden et ekte H-nummer har samme mønster. Fra andre kilder, og i Copilot CLI der nav-pilot ikke kjenner serveren bak et verktøykall, maskeres de som før.

## 2026-11-19

### Rettelser i MCP-oppsett og agentpakker

- **`--refresh` for MCP-registeret**: `nav-pilot mcp list --refresh` og `nav-pilot mcp enable <navn> --refresh` henter registeret på nytt i stedet for å vente ut døgnet hurtiglageret gjelder. `mcp enable` henter også på nytt én gang når navnet du ber om ikke finnes i hurtiglageret.
- **`nav-pilot mcp prune`**: Fjerner oppføringer som `nav-pilot` har skrevet (i registerets navnerom) og som ikke lenger finnes i Navs MCP-register, på tvers av Copilot CLI og OpenCode. Servere du har lagt inn selv, blir stående urørt. Filer med kommentarer eller etterfølgende komma blir ikke endret, og kommandoen sier hvilke filer det gjelder. Bruk `--dry-run` for å se hva som ville blitt fjernet, og `--yes` for å hoppe over bekreftelsen (#2469).
- **Kommandoer du skal kopiere**: Linjene «Fix:» i `nav-pilot mcp list` og `nav-pilot doctor` setter nå servernavn, nøkler og hoster i enkle anførselstegn der det trengs, så teksten fra registeret eller konfigurasjonen ikke kan tolkes som shell-syntaks. En `cplt config set`-nøkkel i registerets oppsett må bestå av `a-z`, `0-9`, `_` og `.`. Ellers viser nav-pilot ingen kommando.
- **Godkjente MCP-hoster per klient**: Godkjenningen lagres nå per klient (`mcp:registry:copilot` og `mcp:registry:opencode`), og tillatelseslisten for cplt samler hostene fra begge. Å slå på en server for OpenCode fjerner ikke lenger hostene du godkjente for Copilot. Eksisterende godkjenninger gjelder videre uten nytt spørsmål.
- **OpenCode-konfig**: Er det bare `opencode.jsonc` i `~/.config/opencode`, bruker oppstarten den filen i stedet for å lage en egen `opencode.json` som `opencode.jsonc` overstyrer.
- **`nav-pilot mcp list` og `doctor` for OpenCode**: Viser nå riktig verktøystatus for oppføringer under `mcp.servers.<navn>` og for avslag skrevet som objekt, som `"github-mcp_*": {"*": "deny"}`.
- **Protokoll og headere**: En eksplisitt eldre `protocolVersions` i registeret overstyres ikke lenger av at serveren ligger på nav.no. Headere hentes fra endpointet som er valgt, ikke alltid det første. Registerets `sandboxHosts` for lokale OpenCode-pakker med egen nøkkel kommer nå med i godkjenningen.
- **Agentpakker**: `allow_private_domains` avviser et offentlig suffiks (som `co.uk`) og en bar `nav.no`, fordi cplt også matcher underdomener. Navngi en bestemt host.

### Onboarding-serveren går via gatewayen

- **`nav-pilot mcp enable mcp-onboarding`**: Nye oppføringer for `io.github.navikt/mcp-onboarding` bruker nå gatewayen, og du logger inn med Entra ID første gang. Har du allerede serveren, beholder nav-pilot adressen du har, og den virker som før. Bytt til gatewayen slik: `nav-pilot mcp disable mcp-onboarding && nav-pilot mcp enable mcp-onboarding`.
- **Kodeverk har nytt navn**: Kodeverk-serveren heter nå `io.github.navikt/kodeverk` («Felles kodeverk») i MCP-registeret.

## 2026-11-18

### Strengere sjekk av lokale MCP-servere i OpenCode

- **OpenCode-oppstart**: En lokal MCP-server som starter en pakke med `npx`, `bunx`, `pnpm dlx` eller `yarn dlx` og `-p`/`--package`, godtas nå bare når ingen kommando følger etter pakken. Står det en kommando etter, slår nav-pilot av serveren. Skriv i stedet pakkenavnet direkte, for eksempel `npx @playwright/mcp` (#2405).

### Nav-servere i OpenCode bruker ny MCP-protokoll

- **`nav-pilot mcp enable` for OpenCode**: nav-pilot setter `protocol` på nye MCP-oppføringer ut fra feltet `protocolVersions` i MCP-registeret. En server som bare støtter 2026-07-28 (for eksempel fleet-gateway) får `"protocol": "2026-07-28"`. En server som også støtter eldre revisjoner får `"auto"`, og det samme gjør servere på nav.no når registeret ikke oppgir versjoner. Det gjelder bare OpenCode 2.x, som ellers starter med den eldre protokollen. En oppføring du har lagt til selv, og en `protocol` du har satt selv, endres aldri (#2367).
- **Eksisterende OpenCode-oppføringer får `protocol`**: `nav-pilot mcp enable` og `nav-pilot sync --apply` legger til `protocol` på en OpenCode-oppføring som mangler feltet, ut fra `protocolVersions` i registeret. Bare 2026-07-28 gir `"2026-07-28"`, 2026-07-28 sammen med eldre revisjoner gir `"auto"`, og det samme gjør servere på nav.no når registeret ikke oppgir versjoner. Ellers legges ingenting til. En `protocol` du har satt selv, endres aldri. nav-pilot skriver én linje når den legger til feltet (#2395).

## 2026-11-16

### Tydeligere beskjed når en MCP-server slås av

- **OpenCode-oppstart og `nav-pilot doctor`**: Når nav-pilot slår av en MCP-server, sier meldingen nå hva som er galt: serveren finnes ikke i Navs MCP-register, eller URL, kommando eller miljøvariabler avviker fra oppføringen (#2164).
- **KI-agentens beskjed og `nav-pilot mcp list`**: Samme forklaring gjelder nå også her. `mcp list` viser i tillegg problem og løsning for en server som står i registeret, men som nav-pilot likevel slår av fordi URL, kommando eller miljøvariabler avviker (#2195).

### Lokal modell tåler flere samtidige forespørsler

- **Lokal KI-modell**: Når flere sesjoner sender forespørsler til den lokale modellen samtidig, blir ingen av dem lenger avvist med «connection reset». De venter i køen i stedet (#2181).

### Feilrettinger

- **OpenCode 2 spør før repoets egne gates kjører**: Gates i `.github/hooks/copilot-hooks.json` er kommandoer repoet selv bestemmer. nav-pilot spør nå om dem i samme spørsmål som repoets OpenCode-plugins, også når repoet ikke har plugins. Endrer repoet en gate eller et gate-skript i `.github/hooks/`, spør nav-pilot på nytt. Har repoet gates, men ingen plugins, slår et nei bare av gatene. Repoets `AGENTS.md`, agenter og skills lastes fortsatt. Du kan få ett nytt spørsmål per repo som har slike gates (#2212).
- **OpenCode**: Når du har avslått et repos OpenCode-plugins, eller ikke har svart ennå, kjører nav-pilot heller ikke repoets egne `preToolUse`-hooks fra `.github/hooks/copilot-hooks.json` (#2207).
- **`nav-pilot mcp enable` og `disable` med OpenCode 2**: Servere under `mcp.servers` blir nå funnet og endret der de står. Tidligere svarte `disable` at serveren ikke fantes, og `enable` la til en kopi utenfor `mcp.servers` (#2207).
- **pi med lokal modell**: nav-pilot stopper nå med en forklaring når `model` er en lokal modell og klienten er pi. pi kan ikke kjøre lokale modeller ennå. Bruk `nav-pilot --client opencode` (#2207).
- **`--project-dir` med `--`**: En installasjon i repoet du peker på, teller nå med. Tidligere stoppet oppstarten med «nothing is installed» når du sto i en annen mappe (#2207).
- **Lokal statistikk**: Fullførte svar fra en ekstern lokal server blir nå telt, også når `nav-pilot alpha local init` aldri har kjørt (#2207).
- **`nav-pilot mcp enable --json`**: Tar nå ett servernavn. Med flere navn skrev kommandoen flere JSON-objekter etter hverandre, som ingen JSON-leser forstår (#2207).

## 2026-10-30

### Tydelig beskjed når cplt er for gammel

- **Copilot med IDE-kobling**: Er cplt eldre enn 2026-07-03, stopper nav-pilot før oppstart med én linje som sier hvilken kommando som oppdaterer cplt. Det samme gjelder `--allow-clipboard` på cplt eldre enn 2026-09-04. Tidligere feilet cplt med «unexpected argument '--allow-socket' found». Egne bygg av cplt uten versjonsstempel starter som før (#2069).

## 2026-10-29

### Oppgradering og installasjon hopper over ufullstendige versjoner

- **`nav-pilot upgrade` og `install.sh`**: Mangler den nyeste versjonen programfilen for maskinen din, får du den nyeste versjonen som har den, og én linje sier hvilken versjon som ble hoppet over. Før stoppet oppgraderingen med HTTP 404. Har ingen av de siste versjonene filen, sier feilmeldingen hvilken fil og plattform som mangler (#2057).

### Dev-registeret er ute av sandkassens tillatelsesliste

- **`mcp-registry.ekstern.dev.nav.no`**: Copilot sjekker nå MCP-servere mot produksjonsregisteret, `mcp-registry.nav.no`. Dev-hosten er derfor fjernet fra listen over Nav-domener sandkassen slipper gjennom, også fra lister nav-pilot har skrevet før (#896).

### Varsel når en lokal MCP-server ikke kjører

- **`nav-pilot doctor` og oppstart**: Når en MCP-server du har slått på kjører på din egen maskin (`127.0.0.1`, `localhost` eller `::1`), sjekker nav-pilot at noe svarer på porten. Svarer ingenting, får du ett varsel med navnet på serveren og porten, for eksempel «aksel-arcade: nothing listening on 127.0.0.1:3846». Start appen som har serveren. Klienten starter uansett (#1448).

### `mcp enable` spør cplt om Nais-innloggingen

- **`nav-pilot mcp enable`**: Sjekker nå om du er logget inn i Nais gjennom cplt, slik `mcp list` gjør. Før kjørte nav-pilot `nais auth print-access-token` direkte på maskinen din, utenfor sandkassen. nav-pilot sjekker selv bare når cplt ikke svarer (#2058).

### Nais MCP gjennom cplt krever nav-pilot fra 2026-10-24

- **Nais MCP-oppføringen i registeret**: Oppføringen har ikke lenger feltet `login.status`. nav-pilot sjekker innloggingen med sin egen faste kommando. Bygg fra før 2026-10-24 avviser oppføringen. Kjør `nav-pilot upgrade` (#1979).

### Riktig rekkefølge for klientargumenter i OpenCode

- **`--client-arg` med en OpenCode-underkommando**: `nav-pilot --client-arg --foo -- run "…"` sender nå `--foo` etter `run`, der OpenCode leser det. Før havnet flagget foran underkommandoen, og OpenCode tolket kommandoen feil. Du trenger ikke lenger flytte klientflaggene etter `--`.
- **`attach` i OpenCode 2**: nav-pilot avviser `attach` også når det står flagg foran, som i `nav-pilot -- --auto attach …`. Før slapp det gjennom så lenge `attach` ikke var første argument.
- **`nav-pilot doctor`**: Linja om at agenten er låst ved oppstart står nå under Copilot, ikke under cplt.

## 2026-10-28

### Send flagg til klienten uten å miste menyen

- **`--client-arg <argument>`**: Sender ett argument til Copilot CLI, OpenCode eller pi og starter ellers som vanlig, med meny, spørsmål og sync. Gjenta flagget for flere. Argumentene kommer etter nav-pilots egne flagg, så din `--model` vinner over nav-pilots. `nav-pilot -- <argumenter>` virker som før og starter klienten med en gang, uten meny og uten sync.

### Færre gjentakelser og riktigere svar

- **OpenCode-plugins**: Spørsmålet om repoets egne plugins sier nå at nei, som er standard, også slår av repoets `AGENTS.md`, agenter og skills. Uten terminal viser `nav-pilot plugins` svaret du har gitt, og avslutter uten feil. Har du ikke svart, feiler den som før.
- **`nav-pilot pakke access`**: Uten terminal viser kommandoen et nei du allerede har gitt, og avslutter uten feil. Bare et ubesvart spørsmål gir feil.
- **Tilgang uten terminal**: Når en installasjon eller synkronisering uten terminal ikke kan spørre om tilgangen agentpakken ber om, står det én linje som ender med `nav-pilot pakke access`. Linja kommer én gang per versjon av forespørselen, ikke ved hver kjøring. cplt-kommandoene vises bare med `--verbose`.
- **`nav-pilot sync` for OpenCode og pi**: Er det ingenting å gjøre, står det «scope up to date»; før pekte sjekken alltid på `--apply`. Merknaden om skills og agenter speilet fra repoets `.github/` vises bare med `--verbose`.
- **Pensjonerte artefakter**: `nav-pilot sync` viser én linje per artefakt, for eksempel «skills/aksel-spacing is retired; replaced by aksel-builder», ikke én per fil. En fil som allerede står blant filene som er slettet i kilden, vises ikke to ganger. Med `--apply` vises ikke forhåndsvisningen igjen før filene fjernes.
- **OpenCode 1**: Meldingen om å oppgradere til OpenCode 2 kommer én gang i uka fram til støtten slutter 19. november 2026. Ved start på OpenCode 1 kommer ikke lenger advarselen om at versjonen er utenfor det som er testet. `nav-pilot doctor` viser begge.
- **`nav-pilot doctor`**: Sjekker OpenCode-artefaktene i `~/.config/opencode`, der `nav-pilot sync` legger dem, også på macOS.
- **cplt-regler for repoet**: Etter `cplt init --write` i førstegangsoppsettet står det bare nav-pilots egen linje om hvordan du committer `.cplt.toml` og godkjenner reglene med `cplt trust accept`.
- **Førstegangsoppsett**: Overskriften «nav-pilot — Nav's toolkit for coding agents» vises én gang, ikke en gang til rett etter oppsettet.
- **`nav-pilot alpha local status`**: Viser hvordan du setter opp lokal kjøring, én gang, ikke to.

### Installasjon og oppgradering hopper over utkast

- **`install.sh` og `nav-pilot upgrade`**: Har tokenet ditt skrivetilgang til navikt/copilot, lister GitHub utkast til releaser først. Installasjonsskriptet og `nav-pilot upgrade` valgte da utkastet og fikk 404 på nedlastingen. Nå hopper begge over utkast og forhåndsversjoner. Det samme gjelder sjekken av nyeste nav-pilot og cplt i `nav-pilot doctor` og ved oppstart.

## 2026-10-24

### Spør før repoets egne OpenCode-plugins lastes

- **OpenCode 2**: Har repoet egne OpenCode-plugins, spør nav-pilot én gang før de lastes. De kjører med samme tilgang som agenten. Enter betyr nei. Svarer du nei, slår nav-pilot av repoets eget OpenCode-oppsett for sesjonen: konfigurasjon, plugins, agenter, kommandoer, skills og `AGENTS.md`, og sier det i én linje ved hver oppstart. Svaret huskes til pluginene endrer seg, og gjelder også uten terminal. Uten terminal lastes de ikke før du har svart.
- **`nav-pilot plugins`**: Viser repoets OpenCode-plugins og svaret ditt, og lar deg svare på nytt.

### Roligere oppstart med ny cplt

- **Anbefalt cplt fra 24. oktober 2026**: nav-pilot anbefaler nå cplt-versjonen fra 24. oktober. Den spør ikke ved oppstart når ingenting er endret. Med den versjonen gir nav-pilot også OpenCode-hookenes egen tilstandsmappe skrivetilgang med `--allow-write-state`, så mappa ikke lenger står i merknaden «NOT audited» når sesjonen avsluttes. Eldre cplt får `--allow-write` som før.
- **Anbefalt cplt oppdatert til 24. oktober 2026, kveld**: Kjører du nav-pilot uten terminal og med `--yes`, viser cplt bare oppsummeringen når profilen er uendret. Er noe endret, står det en linje «Changed since last launch» med feltene. Svarer du nei, kommer det ikke lenger en ekstra tabell, spørsmålet nevner agenten du faktisk starter, og advarslene om XDG-mapper er færre.

### Færre og tydeligere meldinger

- **Tilgang for agentpakken**: Når du sier ja til tilgangen agentpakken ber om, står det én gang hva agenten får gjøre, med de samme ordene som spørsmålet. Oppstarten etterpå gjentar det ikke. Sier du nei inne i `nav-pilot pakke access`, står det «Run this again to allow it.» i stedet for kommandoen du allerede kjører.
- **Aldri spurt**: Fikk du agentpakken med repoet uten å bli spurt om tilgangen den ber om, sier oppstarten det i én linje, én gang per versjon av forespørselen, og viser til `nav-pilot pakke access`.
- **Kopiert cplt-oppføring i OpenCode**: Har du limt cplts egen MCP-oppføring (`cplt mcp-stdio <id>`) inn i `opencode.json`, slås den fortsatt av, men verktøyene til serveren blokkeres ikke lenger. cplt legger inn sin egen oppføring i stedet.
- **Oppsett for Copilot**: Siste skjerm før lagring sier i én setning hvordan Copilot kjører kommandoer, i stedet for å vise `nav-pilot autonomy = sandbox`.
- **`nav-pilot doctor`**: Med advarsler eller feil ender rapporten med hvor mange ting du bør rette, ikke «All systems healthy». Er cplt utdatert, får du én linje med oppgraderingskommandoen, ikke to med ulike kommandoer.
- **Én skrivemåte for cplt**: Alle meldinger som viser hvordan du installerer eller oppgraderer cplt med Homebrew, bruker `navikt/tap/cplt`.
- **Modellanbefaling**: Meldingen om at agentpakken anbefaler en annen modell, viser modellnavnene slik linja «Model:» gjør, for eksempel «Claude Opus 5.5», og sier «recommends», ikke «now recommends».
- **`--verbose`**: Oppstarten skriver «Launching …» én gang, ikke to.

## 2026-10-23

### Strengere leverandørsjekk i OpenCode 2

- **Tillatte leverandører**: nav-pilot sjekker nå også `policies` i OpenCode 2-konfigurasjonen, og ser verdiene slik OpenCode ser dem etter at `{env:}` er byttet ut. Slipper en regel inn en annen leverandør enn de nav-pilot tillater, starter ikke sesjonen, og meldinga sier hvilken fil og nøkkel du må rette.

### Tydeligere svar om MCP-servere cplt kjører på maskinen

- **Når cplt ikke kan kjøre serveren på maskinen**: `nav-pilot mcp list` og `nav-pilot mcp enable` viser nå grunnen cplt selv oppgir. Kan ikke cplt bruke Bubblewrap, står det `Fix: cplt doctor --fix`. Ellers står det `Fix: cplt doctor`. Meldingen om at dette bare virker på macOS, er borte.
- **Når cplt ikke svarer**: Da skriver `nav-pilot mcp enable` ingenting og sier hva du kan gjøre: prøve igjen hvis cplt brukte for lang tid, ellers kjøre kommandoen fra repoet ditt.
- **Innloggingen**: nav-pilot sjekker innloggingen én gang per kommando. Tar sjekken for lang tid, viser LOGIN-kolonnen `nais: unknown (timed out)` i stedet for «logged out». Det samme gjelder når cplt ikke rakk å sjekke.
- **MCP-registeret**: nav-pilot krever ikke lenger at registeret oppgir en bestemt kommando for å sjekke innloggingen. nav-pilot bruker sin egen.

### Riktig innloggingsstatus for Nais MCP

- **`nav-pilot mcp list` og `nav-pilot mcp enable`**: Innloggingen sjekkes nå mot `nais login -n`, som er den Nais MCP bruker. Før sjekket nav-pilot gcloud-innloggingen, så du kunne få «logged out» selv om Nais MCP virket. Krever cplt med navikt/cplt#843 for at `mcp list` skal vise riktig status.

### Ett sted for agentpakken

- **`nav-pilot pakke`**: Viser agentpakken i prosjektet: kilden og hvilken versjon den er låst til, hvilke agenter, skills og instruksjoner som er installert, om hookene er på plass, og tilgangen pakken ber om, med svaret ditt (gitt, avslått eller ikke spurt om). Må du gjøre noe, står det på én linje til slutt (#1962).
- **`nav-pilot pakke access`**: Sa du nei til tilgangen ved første oppstart, kan du svare på nytt her. Du får det samme spørsmålet, og Enter sier fortsatt nei. Er tilgangen allerede gitt, sier kommandoen det på én linje. Uten terminal spør den ikke, men sier hva den ville spurt om.
- **Tilgangen du har gitt, gjelder nå**: Har du gitt agentpakken tilgang til Nais-logger, -metrikker og -sporing, får sandkassen den nå når du starter nav-pilot. Før gjaldt den bare når `source` var satt i konfigurasjonen, selv om `nav-pilot doctor` og `nav-pilot pakke` sa at den var gitt.
- **`nav-pilot doctor`**: Har du sagt nei til tilgangen standardpakken ber om, sier doctor det i én linje og viser til `nav-pilot pakke access`. Har du allerede gitt tilgangen selv i cplt, regnes den som gitt.

### Riktigere meldinger når du starter nav-pilot

- **Modellinja**: Linja heter nå `Model: Claude Opus 5.5 (your setting)` og ser lik ut i Copilot CLI og OpenCode. Teksten om at `github-copilot/` ble fjernet, er borte. Du ser linja én gang til fordi teksten er ny (#1962).
- **Råd om innlogging i OpenCode**: Rådet om å kjøre `opencode auth login` vises bare når OpenCode faktisk startet og avsluttet med feil. Svarer du `n` til cplt, eller feiler cplt før OpenCode starter, får du ikke rådet lenger.
- **Hooks i Copilot CLI**: Varselet om at hooks i `copilot-hooks.json` ikke kjører før du har godkjent mappa i Copilot CLI, vises bare når klienten din er Copilot.
- **Anbefalt cplt-versjon**: Har du sett anbefalingen i Copilot CLI, får du den én gang til i OpenCode, fordi grunnene er andre der. Bytter du mellom klientene, gjentas den ikke.
- **Oppgradering fra OpenCode 1**: Kommandoen bruker nå OpenCode 2.1.4, og den passer med hvordan du installerte OpenCode (Homebrew, npm eller installasjonsskriptet). Meldinga sier også at oppdateringen OpenCode 1 selv tilbyr, holder deg på OpenCode 1.
- **nav-pilot i en mappe sandkassen kanskje ikke kan kjøre fra**: Varselet sier nå i én linje hva som skjer (agenten ser ikke resultatet av verktøykall) og hva du gjør (installer nav-pilot i `~/.local/bin` eller med Homebrew).
- **Tips om cplt-innstillinger**: Linjene `Launching via cplt … managed by cplt, not nav-pilot` er fjernet. cplt sier selv hvordan du endrer innstillingene. `NAV_PILOT_CPLT_HINT` har ikke lenger noen virkning.

### Kortere første oppstart

Første gang du starter nav-pilot, skriver den færre linjer og bruker enklere ord (#1962).

- **Tilgang til logger, metrikker og sporing**: Spørsmålet heter nå «Let the agent read Nais logs, metrics and traces?», og linja under viser hvilke adresser agenten trenger. Trykker du Enter, sier du fortsatt nei. Sier du nei, får du én linje som sier hva agenten ikke kan, og at `nav-pilot pakke access` spør på nytt. Begrunnelsen fra agentpakken vises med `--verbose`.
- **Innlogging i gh**: Får ikke nav-pilot bekreftet at du er logget inn i gh, står det nå på én linje at agenten kanskje ikke får pushet eller åpnet PR-er. Linja viser videre til `nav-pilot doctor`. Oppstarten fortsetter. Detaljene om nøkkelring og tokener finner du i `nav-pilot doctor`.
- **Oppsettveiviseren**: Teksten «Your other answers go to …» på lagre-skjermen er erstattet av «Settings are saved to …», og «change anytime» står nå bare én gang, i blokken etter lagring.
- **Installasjonen**: Etter installasjonen ser du bare oppsummeringen, ikke hver fil. `nav-pilot install --verbose` viser hele lista. Feil vises alltid.
- **Når nav-pilot ikke når releasene på GitHub**: Du får én dempet linje, ikke en rå feilmelding. Den sier at nav-pilot er festet til en commit på standardbranchen, ikke til en release, og at neste synkronisering ser etter en release igjen. `--verbose` viser feilen.
- **Hooks**: Under første oppstart ber ikke nav-pilot deg kjøre `nav-pilot install` for hooks som installasjonen rett etterpå legger til.
- **Modellvalget**: Modeller kontoen din ikke har tilgang til, står nå nederst i grått. Valget øverst heter «Nav default (recommended)».
- **Etter installasjonen**: Når installasjonen skjer som del av oppstarten, står det bare «Commit .github/ and .nav-pilot/ so your team gets them.» «Next steps» med «start nav-pilot» er borte.
- **Lagre-skjermen**: Linja `cplt: no changes` er borte.
- **Telemetri**: Merknaden om telemetri kommer nå under overskriften i oppsettet, ikke før den.

### Hva hovedagenten sender til den lokale modellen

- **Egen server (`local_endpoint`)**: En modell på din egen server er ikke målt. Hovedagenten får nå beskjed om ikke å sende den noe. Før fikk den en bred tekst som ba den sende oppslag, kommentarer og endringer i flere filer (#1021).
- **Standardmodellen**: Modellista som følger med nav-pilot, sier nå at standardmodellen kan få nye filer og endringer i én fil, og ikke lenger mekaniske endringer i flere filer. Det bestemte eieren 23. oktober ut fra målingene. Med `local_dispatch = aggressive`, som er standard, stopper nav-pilot en ny fil hovedagenten vil skrive selv, til fila er sendt til `local-worker`. Den innebygde lista brukes bare når nav-pilot ikke får hentet den publiserte, og den publiserte lista sier det samme fra samme dag (#1010).

### Telemetri viser hovedversjonen av opencode

- **OpenCode**: Oppstartsmetrikken `nav_pilot_config_info` har fått feltet `client_major` med hovedversjonen av opencode (`1` eller `2`). Slik ser vi hvor mange som må oppgradere før støtten for opencode 1 slutter 19. november (#1907). Er telemetri slått av, sendes ingenting. Se [TELEMETRY.md](../../cli/nav-pilot/TELEMETRY.md).

### Lokal modell med kommentarer i opencode.json

- **OpenCode**: Med `local_dispatch` på og kommentarer i `~/.config/opencode/opencode.json` stoppet nav-pilot oppstarten med «redefines provider mlx». Blokken for den lokale leverandøren er nav-pilots egen, så nå starter sesjonen. Er blokken endret, for eksempel med en annen `baseURL`, stopper oppstarten som før.

### Spørsmålet om ny modell kommer ved samme oppstart

- **OpenCode**: Når agentpakken anbefaler en ny modell, spør nav-pilot ved den oppstarten som henter den nye agentfila, ikke ved den neste (#1931).
- **pi**: pi har ingen agentfiler, så anbefalingen for pi er agentpakkens `defaultModel`. Har du valgt en annen modell, får du det samme spørsmålet som i Copilot CLI og OpenCode.

### Færre linjer når du starter nav-pilot

- **Innstillinger klienten ikke støtter**: Varsler som `mode "autopilot" has no opencode equivalent` og `reasoning_effort ... is not applied in the OpenCode TUI` vises nå én gang per klient, innstilling og verdi. Endrer du verdien eller bytter klient, vises varselet igjen. Dette gjelder OpenCode og pi. `nav-pilot doctor` og `nav-pilot --verbose` viser dem hver gang.
- **Godkjente unntak i sandkassen**: Linjene `... approved for this scope` vises bare når en godkjenning er ny eller endret siden forrige oppstart, eller med `--verbose`. Unntakene gjelder fortsatt ved hver oppstart. Det samme gjelder linja om godkjente private adresser for MCP-servere.
- **Ny versjon av nav-pilot**: Linja om at en ny versjon er tilgjengelig, vises én gang per versjon. `nav-pilot doctor` viser den hver gang. Spørsmålet om å oppgradere og automatisk oppdatering virker som før.
- **Andre linjer som vises én gang per endring**:
  - merknaden om autopilot
  - hvilken lokal modell sesjonen kjører på
  - modellen du har valgt
  - sandkassen i en undermappe av et repo
  - MCP-servere som er slått av
  - kontekstfiler du har endret selv
  - `opencode.json` med kommentarer
- **Bare med `--verbose`**: Grensene for like verktøykall ved lokal kjøring, og fremdriftslinjene for Copilot, OpenCode og pi når du starter med `--sync`. Konflikter og feil i synkroniseringen vises fortsatt. `nav-pilot sync` viser alt som før.

### Nais MCP med cplt

- **`nav-pilot mcp enable io.github.nais/nais-mcp`** slår på Nais MCP. nav-pilot skriver en spesifikasjon til `~/.config/cplt/mcp/`, og cplt kjører serveren på maskinen din, utenfor sandkassen. Innloggingen din kommer aldri inn i sandkassen. Bare lesende verktøy er på; verktøy som skriver, må du velge med `--tools`. nav-pilot skriver ingenting i MCP-konfigurasjonen til Copilot CLI eller OpenCode. Det gjør cplt når sesjonen starter (#1930).
- **Innlogging**: Er du ikke logget inn i Nais, spør nav-pilot om den skal kjøre `nais login -n`. Uten terminal, eller med `--json`, viser den bare kommandoen.
- **`nav-pilot mcp list`**: De nye kolonnene LOGIN og PATH viser om du er logget inn, og om cplt kjører serveren. Står serveren som `cplt` i kolonnene COPILOT og OPENCODE, legger cplt den inn når sesjonen starter.
- **Uten cplt**: Nais MCP krever cplt. Uten cplt skriver nav-pilot ingenting og viser kommandoen som installerer cplt.
- **Eldre cplt**: Har du en cplt som ennå ikke kan kjøre MCP-servere på maskinen, skriver nav-pilot ingenting og viser kommandoen som oppdaterer cplt. Kjør `nav-pilot mcp enable` på nytt etterpå. Støtten kommer med [navikt/cplt#825](https://github.com/navikt/cplt/pull/825).
- **Eldre Nais CLI**: Er Nais CLI eldre enn 7.0.2, viser `mcp enable` og `mcp list` et varsel med `brew upgrade nais`. 7.0.2 sjekker alle GraphQL-operasjonene agenten sender. Serveren virker også med eldre versjoner.
- **`nav-pilot mcp disable io.github.nais/nais-mcp`** fjerner spesifikasjonen.

### Oppdater cplt for Nais MCP og GitHub MCP, og for å stenge tale i OpenCode 2

- **cplt 2026.10.23-130113 anbefales**: Med denne versjonen kjører cplt Nais MCP på maskinen din, utenfor sandkassen, og slipper bare lesende verktøy gjennom til agenten. GitHub MCP (`io.github.navikt/github-mcp`) virker i OpenCode bare med cplt 2026.10.23-053641 eller nyere ([navikt/cplt#807](https://github.com/navikt/cplt/pull/807)).
- **Nøkler for tale stenges**: Talefunksjonen i OpenCode leser `OPENAI_API_KEY`, `XAI_API_KEY`, `GOOGLE_API_KEY`, `GOOGLE_GENERATIVE_AI_API_KEY` og `GEMINI_API_KEY`. cplt slipper ikke disse nøklene inn i sandkassen som standard. Med cplt 2026.10.23-070444 eller nyere stenger nav-pilot dem også når noen slipper dem inn med `--pass-env`, `--inherit-env` eller `.cplt.toml` ([navikt/cplt#817](https://github.com/navikt/cplt/pull/817)). Nøkler du har lagret i OpenCode og tale via OpenCode Console kan fortsatt ikke stenges. Tale er fortsatt ikke tillatt.
- **Ett varsel**: Har du en eldre cplt, viser nav-pilot én linje med alt du får ved å oppdatere, og kommandoen som oppdaterer cplt. Linja vises én gang per anbefalt cplt-versjon, og hver gang i `nav-pilot doctor`. I OpenCode 2 har linja også grunnene som gjelder OpenCode, og vises én gang der selv om du har sett den i en annen klient. Du kan fortsatt starte uten å oppdatere.
- **MCP-servere fra cplt får være i fred**: Når nav-pilot slår av MCP-servere i OpenCode som ikke står i Navs MCP-register, lar den serverne cplt kjører for deg, for eksempel Nais MCP, være i fred. Det er kommandoen serveren kjører som avgjør det, ikke navnet (#1941).

### Skallkommandoer som skriver filer, teller som endringer

- **`local_dispatch`**: Når hovedagenten skriver til en fil med en omdirigering i skallet (`> fil`, `>> fil`, `tee fil` eller `cat > fil <<EOF`), teller det nå som en endring av fila. Grensene er de samme som for endrings- og skriveverktøyene. `2>&1`, `> /dev/null` og prosessubstitusjon teller ikke. Skript i python, node, ruby, perl, deno eller bun som hovedagenten kjører direkte (`-c`, `-e` eller heredoc), og som åpner en fil for skriving, blir stoppet med beskjed om å sende endringen til `local-worker`. Skript som bare leser, slipper gjennom. `local-worker` er ikke berørt (#1915).

<a id="fortsett-en-tidligere-økt"></a>

### Fortsett en tidligere sesjon

- **`nav-pilot --resume [id]` og `nav-pilot --continue`**: Fortsetter en tidligere sesjon med agentpakken, sandkassen og sjekkene som en vanlig oppstart. `--continue` fortsetter den siste sesjonen. `--resume` uten id åpner lista over sesjoner i Copilot CLI. OpenCode har ingen slik liste, så der må du oppgi id-en. Finnes ikke id-en, starter OpenCode en ny sesjon. pi støtter ikke flaggene ennå, og nav-pilot sier fra i stedet for å starte (#1919).

### Modellen du har valgt, gjelder også hovedagenten

- **Modell**: Har du valgt modell med `nav-pilot config set model` eller `--model`, kjører hovedagenten nå på den. Før vant modellen i agentfila. Med `model = gpt-6.1-sol` fikk du for eksempel `gpt-6-sol` fordi hovedagenten i nais-platform har `gpt-6-sol` i agentfila. Dette gjelder Copilot CLI, OpenCode og pi. Subagenter beholder sin egen modell. Har du ikke valgt modell, er alt som før (#1920).
- **Copilot CLI**: Når modellen din skal vinne, starter nav-pilot en kopi av hovedagenten uten modell. Agenten heter da `nav-pilot-session:<agent>` i sesjonen.
- **Ny anbefaling**: Når agentpakken anbefaler en ny modell for hovedagenten og du har valgt en annen, spør nav-pilot én gang: behold modellen din, bytt til den nye, eller følg agentpakken. Første gang du starter etter oppdateringen, kan du få dette spørsmålet hvis modellen din er en annen enn den agentpakken anbefaler. Uten terminal får du én linje med kommandoene i stedet.

## 2026-10-22

### Tale i OpenCode er ikke tillatt

- **OpenCode 2.1**: Tale (GPT-Live) er ikke tillatt med nav-pilot. Talefunksjonen kobler seg rett til OpenAI, xAI eller Google når den finner en API-nøkkel, og nav-pilots liste over tillatte leverandører stopper den ikke. Ikke lagre nøkler for openai, xai eller google i OpenCode, og ikke bruk tale. cplt skal fjerne miljøvariablene med slike nøkler ([navikt/cplt#814](https://github.com/navikt/cplt/issues/814)). Se [Kjente mangler i opencode](https://ki-utvikling.nav.no/nav-pilot/klienter#kjente-hull).

### Nye installasjoner får OpenCode 2, og støtten for OpenCode 1 slutter etter 19. november 2026

- **Ny installasjon**: Når nav-pilot foreslår eller installerer OpenCode, er det nå OpenCode 2: `brew install anomalyco/tap/opencode-v2` med Homebrew, ellers `npm i -g @opencode/cli@2.1.3`. Har du verken Homebrew eller npm, installerer nav-pilot ingenting, men sier at du må installere Homebrew eller Node.js først, og hvilken kommando du kjører etterpå. nav-pilot bruker ikke lenger OpenCodes eget installasjonsskript, fordi det bare installerer OpenCode 1. Har du OpenCode 1 fra før, lar nav-pilot den stå.
- **Varsel til deg som bruker OpenCode 1**: nav-pilot viser et kort varsel når du starter OpenCode 1, én gang per OpenCode-versjon, og i `nav-pilot doctor`. nav-pilot slutter å støtte OpenCode 1 etter 19. november 2026. Oppgraderingen kan ikke angres: OpenCode 2 skriver om databasen fra OpenCode 1. Du må logge inn på nytt, fordi innloggingen (auth.json) ikke blir med, og på Linux trenger du bubblewrap. Varselet viser kommandoen du skal kjøre.
- **OpenCode 2 krever nyere cplt**: OpenCode 2 starter bare med cplt 2026.10.22-172931 eller nyere. Da beholder OpenCode favoritter og historikk mellom sesjoner og tar øyeblikksbilder med git, og plugins og MCP-servere får tilgangen de trenger. Har du en eldre cplt, stopper nav-pilot og sier hvordan du oppdaterer, for eksempel `brew upgrade cplt` (#1907).

### Lokal modell på Linux trenger ikke lsof

- **`nav-pilot alpha local` på Linux**: Før en sesjon bruker den lokale serveren, sjekker nav-pilot at serveren er din. Sjekken brukte `/usr/sbin/lsof`, som Linux vanligvis ikke har der. Da avviste nav-pilot serveren hver gang, selv om den var din. Nå leser nav-pilot dette fra `/proc` på Linux. På macOS er alt som før (#1913).

### nav-pilot er testet med OpenCode 2.1

- **OpenCode 2**: nav-pilot er nå testet med OpenCode 2.1.2 og varsler ikke lenger om at 2.1.x er utenfor det som er testet. Hooks, delegeringssperren og oppsettet av sesjoner under cplt er kjørt mot 2.1.2.

### Delegeringssperren fanger opp endringer gjort med patch-verktøyet

- **Lokal delegering i OpenCode**: Noen modeller, blant annet GPT-modellene fra gpt-5 og nyere, endrer filer med patch-verktøyet (`patch` i OpenCode 2, `apply_patch` i OpenCode 1) i stedet for `edit` og `write`. Delegeringssperren, som sender store, mekaniske endringer og nye filer til den lokale KI-modellen, fanget ikke opp disse endringene. Nå telles filene i en patch som andre endringer, og en patch som oppretter en fil, behandles som en ny fil (#1008).

<a id="utklippstavle-og-egne-cplt-flagg-for-én-økt"></a>

### Utklippstavle og egne cplt-flagg for én sesjon

- **`nav-pilot --allow-clipboard`**: Gir agenten tilgang til utklippstavla på macOS for denne sesjonen. cplt stenger den som standard, så tekst du markerte, ble ikke kopiert. Før måtte du åpne den for alle sesjoner med `cplt config set sandbox.deny_clipboard false`. Flagget virker for Copilot CLI, OpenCode og pi.
- **`nav-pilot --cplt <flagg>`**: Sender ett cplt-flagg videre for denne sesjonen, for eksempel `nav-pilot --cplt --allow-port=8080`. Gjenta `--cplt` for flere flagg. Flagg med verdi skrives med `=`. `--agent`, `--project-dir`, `--yes`, `--no-audit` og `--` avvises, fordi nav-pilot setter dem selv.

<a id="opencode-økter-bruker-bare-github-copilot-og-lokal-modell"></a>

### OpenCode-sesjoner bruker bare GitHub Copilot og lokal modell

- **`nav-pilot --client opencode`**: En sesjon som nav-pilot starter, kan bare bruke modeller fra GitHub Copilot. Har du slått på lokal inferens (`local_enabled`), kan sesjonen også bruke den lokale modellen (`mlx`). Andre leverandører er slått av i sesjonen, også når en agentpakke peker på dem. Starter du OpenCode uten nav-pilot, er alt som før, og nav-pilot endrer ikke OpenCode-konfigurasjonen din (#1882).
- **Ingen stille bytte**: Får ikke OpenCode tilgang til en Copilot-modell, svarer den «Model unavailable» i stedet for å bytte til en annen leverandør. Avslutter OpenCode med feil, minner nav-pilot deg på å logge inn med `opencode auth login` (velg GitHub Copilot) og sjekke at Copilot-planen din har modellen. Avbryter du selv med Ctrl+C, kommer ikke påminnelsen.
- **Når nav-pilot ikke starter OpenCode**:
  - `opencode --version` svarer ikke. Sjekk at kommandoen virker, og prøv igjen.
  - Du bruker OpenCode 2, og en konfigurasjonsfil har `enabled_providers` med andre leverandører enn `github-copilot` og `mlx`, eller en `provider.use`-regel med `"effect": "allow"` for andre leverandører under `experimental.policies`. Feilmeldingen sier hvilken fil. Fjern de andre leverandørene, eller fjern hele innstillingen.
  - En konfigurasjonsfil kan ikke leses som JSON. Rett fila feilmeldingen peker på.
  - Modellen du velger med `--model`, eller som agentpakken bruker, er fra en annen leverandør enn `github-copilot` og `mlx`. Feilmeldingen sier hvilken modell eller agentpakke det gjelder. Velg en Copilot-modell, eller start en annen agentpakke.
  - En konfigurasjonsfil endrer adressen til `github-copilot`-leverandøren, for eksempel med `baseURL`, `endpoint`, `npm` eller `package`. Det gjelder både `provider` og `providers` (OpenCode 2), og også overstyringer for én modell under `models`. Fjern overstyringen fra fila feilmeldingen peker på.
  - En annen fil enn den globale OpenCode-konfigurasjonen, som nav-pilot skriver selv, endrer adressen til den lokale modellen (`mlx`). Fjern `mlx`-blokken fra prosjektets eller agentpakkens konfigurasjon.
  - En `{file:…}`- eller `{env:…}`-plassholder står i en adresseinnstilling, i `enabled_providers` eller under `experimental`. nav-pilot kan ikke se hva plassholderen blir til. Skriv verdien rett inn, eller fjern innstillingen. Plassholdere i andre verdier, som `apiKey`, går fint.

## 2026-10-12

<a id="tall-fra-copilot-øktene-nav-pilot-starter"></a>

### Tall fra Copilot-sesjonene nav-pilot starter

- **Hva som sendes**: Når en Copilot-sesjon som nav-pilot startet, avsluttes, sender nav-pilot antall skill-innlastinger, verktøykall, hook-kjøringer, runder, tokens, kostnad og premium requests, hvor lenge sesjonen varte og hvilke subagenter som ble valgt. Innholdet sendes ikke: ikke meldinger, svar, argumenter, stier eller kodeendringer. Navn på skills og agenter sendes bare når nav-pilot installerte dem; andre blir `other`. Det samme gjelder verktøy som ikke er Copilots egne.
- **Bare sesjonen nav-pilot startet**: nav-pilot gir Copilot en egen sesjons-ID med `--session-id` og teller bare den sesjonen. Gir du `--resume` eller `--session-id` med en hel sesjon-ID etter `--`, er det den sesjonen som telles. Med `--continue`, sesjonsvelgeren, et navn, et prefiks eller en underkommando telles ingen sesjon. En sesjon du starter med `/new` inne i Copilot, telles heller ikke.
- **Krever Copilot CLI 1.0.51**: `--session-id` kom i Copilot CLI 1.0.51. Med eldre Copilot starter sesjonen som før, men den telles ikke.
- **Bare det som skjer under nav-pilot**: Ved hver oppstart flytter nav-pilot startpunktet til slutten av sesjonsloggen. Det du gjør i en sesjon med `copilot --resume` uten nav-pilot, telles ikke. Krasjet en tidligere nav-pilot-kjøring før den fikk lest sesjonen, telles ikke det den kjøringen gjorde.
- **Reservasjon som før**: Med `NAV_PILOT_TELEMETRY_ENABLED=false` eller `DO_NOT_TRACK=1` leser ikke nav-pilot sesjonsloggen. Se [TELEMETRY.md](../../cli/nav-pilot/TELEMETRY.md) og [personvernsiden](https://ki-utvikling.nav.no/nav-pilot/forklaring/personvern).
- **Nye sesjoner telles nå**: En feil gjorde at nav-pilot ga opp nye Copilot-sesjoner før Copilot hadde opprettet sesjonsmappen, så ingen sesjonstall kom fram. Det er rettet.
- **Dashboard**: Grafana-dashboardet for nav-pilot har nye paneler for sesjonene, blant annet hook-kjøringer, feilrate per verktøy, subagenter og sesjonslengde.

<a id="tall-fra-opencode-øktene-nav-pilot-starter"></a>

### Tall fra opencode-sesjonene nav-pilot starter

- **Hva som sendes**: Når en opencode-sesjon som nav-pilot startet, avsluttes, sender nav-pilot det samme som for Copilot-sesjoner, så langt opencode har tallene: verktøykall og om de gikk bra, runder, varighet, og hvilke skills og agenter som ble brukt. Tokens og modell sendes som før. Navn på skills og agenter sendes bare når nav-pilot installerte dem; andre blir `other`.
- **Lest fra den rå eksporten**: Tallene kommer fra `opencode export`, som inneholder hele sesjonen. nav-pilot dekoder bare faste felt: verktøynavn, status, og navnefeltet til `skill` og `task`. Det du skrev, svarene, argumentene og verktøyresultatene leses aldri inn. Den midlertidige fila med eksporten kan bare du lese, og den fjernes før opencode skriver til den.
- **Hva som mangler**: Hooks finnes ikke i opencode. API-tid, premium requests og kostnad står ikke i eksporten.
- **Sesjonen velges etter mappe og tid**: opencode lar ikke nav-pilot sette sesjons-ID, så nav-pilot teller sesjonene i mappen den startet i, fra oppstarten og utover. En annen opencode-sesjon i samme mappe mens nav-pilot kjører, telles også.
- **Lengre sesjoner telles nå**: opencode 1.18 kutter utdata ved 128 KiB når den skriver til en pipe. Sesjoner over det ble hoppet over uten varsel, også tokentallene. nav-pilot leser nå eksporten via en fil.
- **Reservasjon som før**: Med `NAV_PILOT_TELEMETRY_ENABLED=false` eller `DO_NOT_TRACK=1` leser ikke nav-pilot eksporten. Se [TELEMETRY.md](../../cli/nav-pilot/TELEMETRY.md) og [personvernsiden](https://ki-utvikling.nav.no/nav-pilot/forklaring/personvern).

### Innstillinger per klient

- **Ny seksjon**: [/nav-pilot/klienter](https://ki-utvikling.nav.no/nav-pilot/klienter#innstillinger) viser hvilke innstillinger som virker i Copilot CLI, OpenCode og pi, blant annet `model`, `mode` og `reasoning_effort`. En test sier fra hvis tabellen mangler en innstilling klientene advarer om.

## 2026-10-11

### GitHub MCP kan bare lese

- **Nye oppføringer er skrivebeskyttet**: Når du slår på GitHub MCP, skriver nav-pilot inn at serveren bare kan lese (`X-MCP-Readonly`) og at den kjører med lockdown (`X-MCP-Lockdown`). Verktøyene som lager issues, pull requests og branches, er fjernet fra oppføringen. Velger du det fulle endpointet, fjernes headerne; bytter du tilbake, kommer de igjen.
- **Eksisterende oppsett endres ikke**: nav-pilot skriver ikke om oppsettet du har. Bruker du det fulle endpointet, sier `nav-pilot mcp doctor` fortsatt fra om det.

### Nye MCP-servere: Astro Docs og Chrome DevTools

- **Astro Docs**: Søker i Astro-dokumentasjonen. Ett verktøy, `search_astro_docs`.
- **Chrome DevTools**: Ytelse, nettverk og konsoll i en egen Chrome. Serveren kjører med en midlertidig profil som slettes når den lukkes, og sender ikke bruksstatistikk eller sporings-URL-er til Google. Verktøyene som klikker, fyller ut, navigerer eller kjører skript i nettleseren, er merket `external`, så `nav-pilot mcp enable` slår dem ikke på før du velger dem.
- **pi**: Retningslinjene sier nå at pi er tillatt under cplt via nav-pilot.
- **Ingen endring for deg som har oppsett fra før**: Serverne kommer bare med når du slår dem på.

### `mcp doctor` beskriver utfasede servere riktig

- **Riktig beskjed**: En utfaset MCP-server fortsetter å virke der den allerede er slått på; den kan bare ikke slås på i nye oppsett. Før sa `mcp doctor` at organisasjonens policy stoppet den. Nå sier den det som stemmer, og foreslår fortsatt `nav-pilot mcp disable`.

### Lokale modeller kan låses til en bestemt versjon

- **`revision` i manifestet**: En lokal modell i `models.json` kan låses til en commit på Hugging Face med `revision` (hel commit-SHA på 40 tegn, små bokstaver). nav-pilot laster ned og kjører den versjonen og laster ned på nytt hvis du har vekter fra en annen commit. Uten `revision` er alt som før. Eldre nav-pilot ser bort fra feltet og bruker `main`.

### Tydeligere personverntekst

- **Førstegangsvarselet**: Varselet nav-pilot viser første gang sier nå at bruksdataene tar med navn på navikt-repoer, og at nav-pilot slår på Copilots og opencodes egen telemetri for sesjoner den starter. Ingen endring i hva som sendes.
- **Undersøkelsen**: «Svarene er anonyme» er erstattet med hva som faktisk lagres, i CLI-en, på nettsiden og i forklaringen.

## 2026-10-10

<a id="tall-fra-opencode-økter"></a>

### Tall fra OpenCode-sesjoner

- **Tokens og verktøykall**: Når en OpenCode-sesjon avsluttes, sender nav-pilot antall tokens, modellkall og verktøykall for sesjoner i mappa du startet fra. Bare meldinger etter oppstarten telles, så en gjenopptatt sesjon telles ikke to ganger. Verken innhold, stier eller brukernavn sendes. Modeller fra leverandører nav-pilot ikke kjenner, blir `custom`. Reservasjonen er som før. Se [TELEMETRY.md](../../cli/nav-pilot/TELEMETRY.md).
- **Kjent begrensning**: To OpenCode-sesjoner i samme mappe samtidig telles av begge.

### `device_id` er pseudonym, ikke anonym

- **Rettet beskrivelse**: Dokumentasjonen sa at `device_id` ikke inneholder persondata. Den er en stabil, pseudonym ID per maskin, og sammen med for eksempel reponavn kan den knyttes til en person. TELEMETRY.md og RUNBOOKS.md sier nå det. Ingen endring i hva som sendes.

## 2026-10-09

### `cplt doctor` gir utskrift du kan lime inn

- **Trygg å dele**: cplt fra 9. oktober 2026 (`2026.10.09-111505` eller nyere) viser hjemmekatalogen som `~` og tokener bare med navn i `cplt doctor`. `--verbose` tar med fulle stier, og cplt sier fra om det.
- **Når du rapporterer et problem**: Kjør `cplt doctor` og lim inn hele utskriften sammen med kommandoen som feilet. Ikke send `--verbose`. Se [Rapporter et problem](https://ki-utvikling.nav.no/nav-pilot/guider/cplt-feilmeldinger#rapporter).

## 2026-10-08

### Porter som stopper kallet når de ikke svarer

- **`failClosed` for hooks**: En hook i en agentpakke kan sette `"failClosed": true` i `<navn>.hook.json`. Da nekter porten kallet når den bruker for lang tid, feiler eller mangler `python3`, i stedet for å slippe det gjennom, og modellen får vite hvilken port som stoppet det og hvorfor. Gjelder i Copilot CLI og OpenCode. Prisen er at en treg maskin stopper agenten, så bruk det bare for porter som må holde. Se [README.agentpakke.md](../README.agentpakke.md#porter-som-skal-stoppe-kallet-når-de-ikke-svarer-failclosed).
- **Krever ny nav-pilot**: En pakke som bruker `failClosed`, må sette `minNavPilotVersion` til minst `2026.10.08-214814-f2dcbbb`, den første utgaven med `failClosed`. Ellers kan en eldre nav-pilot installere hooken uten flagget, og da slipper porten kallet gjennom. Både `nav-pilot validate` og installasjonen sjekker dette.

### Færre feil på en travel Mac

- **cplt blir funnet også når maskinen er travel**: nav-pilot ga opp etter 2 sekunder når den spurte `copilot` om versjonen eller `cplt` om innstillingene. På en travel Mac kan selv et program som ikke gjør noe, bruke lengre tid enn det på å starte. Da trodde nav-pilot at cplt manglet, eller `config setup` foreslo feil nettverksnivå. Nå venter nav-pilot opptil 8 sekunder, like lenge som oppstartssjekken gjør.
- **OpenCode-versjonen leses med samme frist som ved oppstart**: Før kunne en treg `opencode --version` gi feilmeldingen «cplt too old».
- **Trege hooks slipper gjennom i tide**: En hook som blir stoppet fordi den bruker for lang tid, starter ikke lenger nye prosesser etterpå, så kallet slipper gjennom før Copilot gir opp. Gjelder etter neste `nav-pilot sync --apply`.

### `nav-pilot doctor` sier fra når settings.json overstyrer modellen til en subagent

- **Advarsel, ingen feil**: Har en agent `model:` i agentfila, og `~/.copilot/settings.json` setter `subagents.agents.<navn>.model` til `inherit` eller en annen modell, sier `doctor` fra. Da kjører agenten på en annen modell når en annen agent delegerer til den.
- **Ukjent modell**: `doctor` sier også fra når innstillingen peker på en modell Copilot ikke kjenner. Copilot CLI bruker da modellen til agenten som delegerte, men viser fortsatt navnet du skrev.
- **Bare lesing**: `doctor` endrer aldri fila. Kommentarer i fila går fint. Kan den ikke lese fila, sier den det og fortsetter.
- **Ny sjekk**: `mise run canary:subagent-pin` og workflowen `subagent pin canary` sjekker om Copilot CLI fortsatt bruker modellen i agentfila når agenten kjører som subagent. Den ukentlige kjøringen er av til repovariabelen `SUBAGENT_PIN_CANARY` settes til `true`.

### Tydeligere beskjed når agentpakka di er utdatert

Gjelder deg som har installert agenter fra en annen pakke enn navikt/copilot, for eksempel nais/pilot.

- **Spørsmål ved oppstart**: `nav-pilot` sjekker nå om pakka har en nyere versjon enn den du har, og spør om du vil synkronisere. Før skjedde dette bare for navikt/copilot. Svarer du nei, spør nav-pilot ikke igjen før om ett døgn. Uten nett sier nav-pilot ingenting og venter høyst tre sekunder.
- **`sync` forklarer hva det betyr for deg**: Ligger pakka bak navikt/copilot, sier `nav-pilot sync` hvor langt bak den er, at du mangler blant annet nye modellvalg, og hva du kan gjøre: be eierne av pakka kjøre `nav-pilot pakke bump-base`, og kjør så `nav-pilot sync --apply`. Beskjeden står nå nederst, etter oppsummeringen, så den ikke forsvinner i fillista.
- **`doctor` viser agenter med gammel modell**: `nav-pilot doctor` nevner hver agent der navikt/copilot har byttet modell siden pakka sist ble oppdatert, for eksempel at `@security-champion` kjører GPT-6 Sol mens navikt/copilot nå bruker Claude Opus 5.5. Agenter som pakka har gitt en egen modell, og agenter du har laget selv, nevnes ikke.
- **Ingenting endres av seg selv**: Alle tre er bare beskjeder. Ingen filer blir skrevet før du sier ja eller kjører `sync --apply`.

### OpenCode 2 under cplt på Linux

- **nav-pilot starter OpenCode 2 på Linux**: `nav-pilot opencode` starter nå OpenCode 2 også på Linux. Linux krever nyere cplt enn macOS, og bubblewrap.
- **Krever ny cplt og bubblewrap**: Kjør `cplt --version`: tallet etter `cplt` må være `2026.10.08-092800` eller høyere. Du trenger også bubblewrap (`bwrap`). Mangler det, nekter cplt å starte OpenCode 2 og sier hvordan du installerer det.
- **Eldre kjerne gir svakere isolasjon**: Er Linux-kjernen eldre enn 6.7, kan ikke cplt begrense hvilke porter sesjonen når. Da er det bare passordet til OpenCode-tjenesten som beskytter den, og cplt skriver en advarsel.
- **OpenCode 3 eller nyere**: Har du OpenCode 3 eller nyere, sier nav-pilot nå også på Linux at du skal installere OpenCode 2.

### OpenCode 2 under cplt på macOS

- **nav-pilot starter OpenCode 2**: På macOS starter `nav-pilot opencode` nå også OpenCode 2 (testet med 2.0.24), med samme hooks, samme delegeringssperre og samme innstillinger per sesjon som OpenCode 1 (#1446, #1455, #1468).
- **Krever ny cplt**: OpenCode 2 trenger cplt fra 8. oktober 2026 eller nyere. Kjør `cplt --version`: tallet etter `cplt` må være `2026.10.08-081501` eller høyere. Med en eldre cplt ville sesjonen kjørt i OpenCodes bakgrunnstjeneste på maskinen, utenfor nav-pilots hooks. nav-pilot nekter derfor å starte og sier hvordan du oppgraderer. `nav-pilot doctor` viser det samme.
- **Hent innloggingen på nytt**: Går du fra OpenCode 1 til 2, må du kjøre `opencode auth import` én gang. OpenCode 2 henter ikke innloggingen fra OpenCode 1 (`auth.json`) automatisk.
- **Plugins i repoet kjører**: OpenCode 2 laster plugins fra `.opencode/` i repoet du står i, og de kjører med dine rettigheter inne i sandkassen. Åpner du et repo du ikke stoler på, sett `OPENCODE_DISABLE_PROJECT_CONFIG=1` før du starter. nav-pilot sender variabelen videre gjennom cplt.
- **Linux**: Se egen sak over.

### Hook-porter får to sekunders margin før Copilot gir opp

- **Mindre risiko for at et verktøykall blir nektet**: Copilot CLI nekter et verktøykall når en `preToolUse`-hook bruker lengre tid enn `timeoutSec`. nav-pilot stopper skriptet før fristen, slik at kallet slipper gjennom. Før skjedde det ett sekund før fristen. Når maskinen var travel, rakk ikke `sh`, `mktemp`, `python3`-shimen fra mise og oppryddingen å bli ferdige på det sekundet, og Copilot nektet kallet likevel. Nå stopper nav-pilot skriptet to sekunder før fristen.
- **Kortere tid for skriptet**: En hook med standardfristen på 5 sekunder får skriptet 3 sekunder, ikke 4 som før.
- **Laveste frist er 3 sekunder**: Står `timeoutSec` til 1 eller 2 i en `.hook.json`, bruker nav-pilot 3. Før var den laveste fristen 2 sekunder.
- **Gjelder etter neste installasjon**: Hooker som er installert fra før, får den nye marginen neste gang du kjører `nav-pilot install` eller `nav-pilot sync --apply`. Til da har de den gamle marginen på ett sekund.

## 2026-10-06

### nav-pilot spør om personvern bare når dataflyten endres

- **Ingen spørsmål om personvern ved tekniske endringer**: Før spurte nav-pilot om personopplysninger også når du migrerte et bibliotek, for eksempel fra Jackson 2 til Jackson 3. Nå spør den bare når endringen legger til eller endrer en dataflyt, et felt, en mottaker, et loggpunkt eller en tilgangsvei.
- **Leser repoet først**: nav-pilot ser etter `accessPolicy` i `nais.yaml`, typer for fnr og PDL og Kafka-skjemaer, og sier hva den har antatt. Den spør bare når repoet ikke gir svaret.
- **Spør om tilgang bare når tilgangen endres**: nav-pilot spør hvem som kan kalle eller lese tjenesten, bare når endringen gir nye endpoints eller endrer `accessPolicy` eller auth.
- **Bibliotekmigrering er ikke en full gjennomgang**: En migrering, en versjonsoppgradering eller en omdøping, eller en vurdering av en slik endring, behandles i ett svar. Det gjelder også når formatet på dataene endres.
- **Endret format gir spørsmål om kompatibilitet**: Endrer en migrering hvordan data skrives, for eksempel datoformat, feltrekkefølge eller felt som forsvinner, sier nav-pilot konkret hva som endres, og spør om konsumentene tåler det. Den spør ikke om personvern.
- **Sjekker stille ellers**: For tekniske endringer sjekker nav-pilot selv at ingen nye logglinjer eller `toString` lekker fnr, og sier bare fra hvis den finner noe.

### nav-pilot starter aldri en klient uten cplt

- **cplt er påkrevd**: Mangler cplt, starter nav-pilot verken Copilot CLI, OpenCode eller pi. Før kunne Copilot CLI og OpenCode starte uten sandkasse etter et spørsmål i terminalen eller med `--no-sandbox`. Nå sier nav-pilot at cplt mangler og hvordan du installerer det.
- **`--no-sandbox` er fjernet**: Flagget gir en feilmelding med samme råd, og nav-pilot avslutter med en feilkode. Fjern flagget fra skript og CI-jobber, og installer cplt.
- **Ett unntak**: For å sjekke hvilke modeller kontoen din har, kjører nav-pilot `copilot --model nav-pilot-model-probe -p probe` direkte, uten cplt. Copilot CLI avviser kallet før noen prompt kjører, og ingen agent starter.

## 2026-09-30

### Varsel når en gjenbrukt agentpakke ligger bak

- **Én linje i `sync` og `doctor`**: En agentpakke som gjenbruker en annen, pinner basen i `.nav-pilot/agentpakke.lock.json`. Ligger pinnen bak basens nyeste release, eller standardbranchen når basen ikke publiserer releases, sier `sync` og `doctor` fra med én linje: hvilken pakke, hvilken base, hvor mange commits og dager bak, og at pakkeeieren bør flytte pinnen. Pinnen flyttes ikke, `doctor` feiler ikke, og uten nett sies det ingenting. Oppstarten spør ikke (#1368).
- **`nav-pilot pakke bump-base`**: Ny kommando for pakkeeiere. Den flytter pinnen og skriver ut hvilke agenter og hvilke modeller i frontmatter som har endret seg.
- **Gjenbrukbar workflow**: `.github/workflows/agentpakke-base-bump.yaml` kjører kommandoen på en tidsplan i pakkerepoet og åpner en pull request med sammendraget. Eieren ser over og merger. Med standardtokenet kjører ingen sjekker på pull requesten; send inn et eget token for å få CI. Oppsettet står i [agentpakke-guiden](../README.agentpakke.md#en-pakke-som-gjenbruker-en-annen).
- **`minNavPilotVersion` følger pinnen**: `sync --apply` og `pakke bump-base` oppdaterer nå også `minNavPilotVersion` i låsefila fra manifestet på den nye revisjonen. Før ble verdien fra første installasjon stående.

### MCP: velg verktøy, risikable verktøy er av

- **Trygge verktøy som standard**: `nav-pilot mcp enable` slår nå bare på verktøy som leser eller endrer prosjektet. Verktøy som gjør noe i et annet system (oppretter en issue, en PR eller en fil i Figma) og verktøy som kjører på maskinen din utenfor cplt-sandkassen (terminalen i IntelliJ) er av. MCP-registeret merker verktøyene med feltet `toolRisk`.
- **Velg selv**: I en terminal viser `mcp enable` alle verktøyene med risiko, og du krysser av. `--tools a,b` gir akkurat de verktøyene, `--all-tools` gir alle. Et verktøy som kjører utenfor sandkassen krever et ja, eller `--allow-host-exec` uten terminal.
- **Bare lesing mot GitHub**: GitHub-serveren får det skrivebeskyttede endpointet `https://api.githubcopilot.com/mcp/readonly`. Velger du et verktøy som skriver til GitHub, får du hele endpointet. Da kan agenten skrive til GitHub via MCP, forbi cplts kontroll av `gh`.
- **OpenCode spør fortsatt**: Har du satt `ask` i `permission` for alle verktøy, for serveren eller for ett verktøy, skriver `mcp enable` `ask` for verktøyene du velger, ikke `allow`. `mcp disable` fjerner serverens regler fra `permission`.
- **Eksisterende oppsett står**: En server du har fra før, endres ikke. Med `--tools` eller `--all-tools` endres bare verktøyene, og den gamle filen blir tatt vare på.
- **`mcp list` og `doctor` sier fra**: `mcp list` har fått kolonnen TOOLS og merker verktøy som kjører utenfor sandkassen og GitHubs fulle endpoint, med kommandoen som snevrer inn. `doctor` viser det samme. Rådet om å åpne en localhost-port advarer nå når serveren har slike verktøy på: porten gir agenten en vei ut av sandkassen.

### Strict-brukere får MCP-serverne tilbake

- **Nav-hostene fylles på**: Lista over tillatte hoster som nav-pilot skrev da du valgte cplts strict-preset, får nå hostene den mangler ved hver oppstart, blant dem Navs MCP-register. Før ble lista aldri oppdatert, og Copilot kom ikke fram til registeret. nav-pilot endrer bare sin egen liste, aldri en du har skrevet selv.
- **Figma får `api.figma.com`**: Innloggingen til Figma går via `api.figma.com`. MCP-registeret har fått feltet `sandboxHosts` for slike ekstra hoster, og nav-pilot spør om dem sammen med serverens egne.
- **`nav-pilot mcp enable` spør på nytt**: Har du avslått hostene til en MCP-server før, spør `mcp enable` igjen. Oppstarten spør ikke på nytt.
- **Tilbud om å bytte til standard**: Valgte du strict fordi nav-pilot anbefalte det, spør nav-pilot én gang om du vil bytte til standard. Strict blokkerer all push og noen MCP-servere. Har du din egen liste over tillatte hoster, spør ikke nav-pilot.

### Lokal modell: aggressive er standard

- **Ny standard for `local_dispatch`**: Uten egen verdi bruker nav-pilot nå `aggressive`, også om du brukte lokal modell fra før. `balanced` kostet 1,5–1,6 ganger så mye i AI Credits som skymodellen alene, uten at flere oppgaver besto. Tilbake til `balanced`: `nav-pilot config set local_dispatch balanced`.

## 2026-09-29

### Lokal modell: hvorfor konteksten må være så stor

- **Forklaringen står i meldingen**: Når kontekstsjekken i `nav-pilot alpha local doctor` og `setup` feiler, står det nå hvorfor. Systemprompten og verktøyene i en Copilot-sesjon er rundt 22 000 tokens, og Copilot starter ikke hvis det fyller mer enn 80 prosent av konteksten. Meldingen sier også hva du kan gjøre når det ikke får plass: et grafikkort med mer minne, en maskin med felles minne for prosessor og grafikkort, eller modellene i skyen (#1344).
- **`doctor` viser lokal modell**: `nav-pilot doctor` har fått en egen del for lokal modell. Den viser om du bruker egen server eller den innebygde MLX-serveren, eller at lokal modell ikke er satt opp.

### nav-pilot setter ikke lenger opp rtk

- **Ingen rtk-spørsmål**: nav-pilot spør ikke lenger om å installere rtk ved første oppstart, og installerer det ikke. rtk-hooken skrev om kommandoer før de kjørte, så de ga et annet svar enn agenten ventet. I en testkjøring gjentok agenten samme kommando fem til sju ganger før nav-pilot stoppet den (#1321).
- **Gamle innstillinger gir ingen feil**: `rtk_prompted_client` og `rtk_prompted_at` i en eksisterende `config.toml` blir oversett, uten feil eller varsel.
- **`doctor` sier fra om rester**: Finner `nav-pilot doctor` en gammel `~/.copilot/hooks/rtk-rewrite.json` eller opencode-pluginen `plugins/rtk.ts`, varsler den og viser kommandoen som fjerner filen. Den sletter ingenting selv. Har du installert rtk selv, kan du beholde det. Ett unntak: finnes ikke `rtk` på PATH, fjerner oppstarten fortsatt `~/.copilot/hooks/rtk-rewrite.json` og sier fra, fordi hooken da avviser alle verktøykall i Copilot.
- **Metrikken `nav_pilot_rtk_setup_total` er fjernet.**

### opencode-installasjonen spør ikke GitHub om siste versjon

- **Fast versjon**: Uten Homebrew kjører nav-pilot opencodes installasjonsskript med `--version 1.18.32`, en versjon vi har testet. Uten versjon spør skriptet GitHubs API om siste versjon, og stopper med «Failed to fetch version information» når API-et avviser spørsmålet, for eksempel fordi grensen for antall kall er nådd eller en proxy står i veien. Med versjon laster skriptet ned direkte fra GitHub (#1345).

### «Sync now?» spør bare én gang i døgnet

- **Nei holder i et døgn**: Svarer du nei på «Sync now?», spør nav-pilot ikke igjen før om 24 timer, som ved «Upgrade now?». Kommer det flere versjoner på en dag, starter nav-pilot uten spørsmål og uten varsel i mellomtiden. `nav-pilot sync --apply` synkroniserer når du vil (#1275).
- **Stille nei til rtk**: Takker du nei til rtk ved første oppstart, skriver nav-pilot ikke lenger ut de interne innstillingene den lagrer, eller meldinger om `.bak`-filer (#1275).

### Tydeligere `auth logout` og ett språk per kommando

- **Ikke logget inn**: `nav-pilot auth logout` sier nå at du ikke var logget inn når det ikke finnes noe token, i stedet for «Token removed» (#1274).
- **Når tilbaketrekkingen mislykkes**: Tokenet fjernes fortsatt fra maskinen, og meldingen sier hvor du kan trekke tilbake tilgangen selv: fjern nav-pilot under «Authorized GitHub Apps» på https://github.com/settings/apps/authorizations. Er `NAV_PILOT_GITHUB_CLIENT_ID` satt, peker meldingen til https://github.com/settings/applications, som viser både GitHub Apps og OAuth Apps.
- **Ett språk**: `auth status` er på engelsk som resten av `auth`, `usage` er på norsk hele veien, og innloggingen fra `survey` er på norsk.
- **Innlogging før spørsmålene**: `survey` sier før første spørsmål at svaret sendes etter en GitHub-innlogging. Får du ikke logget inn, lagres svaret til du har gjort det.

<a id="lange-økter-telles-én-gang-i-telemetrien"></a>

### Lange sesjoner telles én gang i telemetrien

- **Bare det som er nytt**: En sesjon sendte alt den hadde målt på nytt hvert 10. sekund, og dashboardene la sammen hver sending. En sesjon på fem minutter ble talt rundt 30 ganger. Nå sender nav-pilot bare det tellere og histogrammer har fått siden forrige sending, og ikke de som ikke har endret seg. Tallene fra eldre versjoner er fortsatt for høye for lange sesjoner.

### Telemetrien sendes rett etter at kommandoen er ferdig

- **Egen prosess etter avslutning**: Før lå den siste telemetrien i `~/.nav-pilot/telemetry-spool/` til neste gang du kjørte nav-pilot. Mimir avviser målinger som er eldre enn en halvtime til en time, så den siste kommandoen før en pause forsvant. Nå starter nav-pilot en egen prosess, `nav-pilot __telemetry-send`, som sender fila rett etter at kommandoen er ferdig. Fila sendes med sendetidspunktet som tidsstempel, så den ikke avvises. Prosessen lever i høyst 15 sekunder, og kommandoen venter ikke på den.
- **Neste gang som reserve**: Får ikke prosessen sendt, for eksempel bak en brannmur, sender neste nav-pilot fila som før, også den med sendetidspunktet som tidsstempel. Inne i cplt-sandkassen og med telemetrien slått av startes ingen egen prosess.

## 2026-09-28

### Ingen kommando venter på versjonssjekken

- **Svaret brukes neste gang**: Før ventet nav-pilot opptil 300 ms på versjonssjekken når en kommando var ferdig, og 150 ms etter en sesjon. Nå leser nav-pilot svaret fra forrige sjekk i `~/.nav-pilot/cache.json` og spør GitHub i bakgrunnen, høyst én gang i døgnet. Avslutningen venter ikke på svaret. Kommer det ikke før kommandoen er ferdig, spør en senere kommando eller sesjon igjen.
- **Samme varsel som før**: Finnes det en ny versjon, sier nav-pilot fra på hver kommando til du oppgraderer, som før. Svaret kommer når en kommando varer lenge nok til at GitHub rekker å svare, som en sesjon, `sync` eller `install`. Kjører du bare korte kommandoer som `config get`, kan det ta lenger tid før du får beskjed.

### Ingen kommando venter på telemetrien

- **Sendes neste gang, i bakgrunnen**: Før ventet nav-pilot opptil 300 ms på å sende telemetrien når en kommando var ferdig, og 150 ms etter en sesjon. Nå skrives den siste sendingen til `~/.nav-pilot/telemetry-spool/`, og neste nav-pilot sender den i bakgrunnen. Ingen kommando, oppstart eller avslutning venter på den.
- **Samme data, og bare det**: Fila inneholder det som ellers ville blitt sendt. Den slettes når den er sendt, eller etter sju dager. Med `DO_NOT_TRACK` eller `NAV_PILOT_TELEMETRY_ENABLED=false` skrives ingenting, og det som ligger der fra før, slettes.

### Kontekstsjekken venter ikke i ti minutter på en treg maskin

- **Kort prøve først**: `alpha local doctor` og `alpha local setup` sender nå en kort tekst før kontekstsjekken og måler hvor fort serveren leser den. Ser det ut til at de rundt 30 000 tokenene vil ta mer enn halvannet minutt, hopper doctor over sjekken med «too slow to test 30k tokens on this machine» og et råd om hva du kan sjekke selv, i stedet for å feile etter ti minutter. Kontekstvinduet er da ikke sjekket, og det står i meldingen (#1222).

### `alpha local doctor` sier fra når serveren har stoppet

- **Ikke lenger «start den med --jinja» når serveren er borte**: Stoppet serveren på den første forespørselen, for eksempel fordi den gikk tom for minne, sa doctor at verktøykall manglet og at llama-server måtte startes med `--jinja`. Nå sjekker doctor om serveren fortsatt svarer. Gjør den ikke det, står det at serveren sluttet å svare, med tips om `dmesg` eller cgroupens `memory.events` på Linux. Doctor hopper over de neste sjekkene i stedet for å la dem feile på `connection refused` (#1223).

### opencode uten Homebrew

- **Installasjonsskriptet tilbys**: Uten Homebrew lagret oppsettet Copilot CLI når du valgte opencode, selv om heller ikke Copilot CLI var installert. Nå tilbyr nav-pilot å kjøre opencodes eget installasjonsskript (`curl -fsSL https://opencode.ai/install | bash`), og bruker opencode i samme kjøring når du sier ja.
- **Begge klientene nevnes**: Sier du nei, og ingen av klientene er installert, viser oppsettet installasjonskommandoen for begge. Det gjør også meldingen «nothing was launched» (#1184).

### opencode og pi starter uten å vente på GitHub

- **Kopi i stedet for nedlasting ved hver oppstart**: Med opencode eller pi lastet nav-pilot ned agentpakka fra GitHub før hver sesjon, vanligvis 3,5 sekunder, opptil 10. Uten nett ventet oppstarten til git ga opp. Nå bruker nav-pilot kopien i `~/.nav-pilot/sources/` og henter en ny mens sesjonen kjører, høyst én gang i timen. Endringer i agentpakka kommer med ved neste oppstart.
- **Bare den første oppstarten venter**: Finnes ingen kopi, laster nav-pilot ned som før, men gir opp etter 30 sekunder. Mislykkes den, venter ikke de neste oppstartene: den neste timen starter de uten agentpakka og henter den i bakgrunnen.

### Agentpakka fra teamet ditt lastes ikke ned ved hver oppstart

- **Kopi i stedet for nedlasting**: Med en agentpakke fra et annet team (`source` i konfigurasjonen) lastet nav-pilot ned agentpakka før hver sesjon, 2,5 sekunder på godt nett og 16 sekunder uten svar. Nå bruker oppstarten kopien i `~/.nav-pilot/sources/`, som opencode og pi allerede gjør, og henter en ny mens sesjonen kjører, høyst én gang i timen.
- **Høyst ett døgn gammel**: Manifestet i agentpakka bestemmer hvordan sesjonen starter, så kopien brukes i høyst ett døgn. Er den eldre, venter oppstarten på en ny som før (#1235).

<a id="raskere-tilbake-til-terminalen-etter-en-økt"></a>

### Raskere tilbake til terminalen etter en sesjon

- **Undersøkelser og nyheter hentes mens sesjonen kjører**: Etter en sesjon hentet nav-pilot åpne undersøkelser og nyheter, én etter én, før du fikk terminalen tilbake. Nå hentes de i bakgrunnen mens sesjonen kjører, og spørsmålet eller nyhetslinja kommer som før når sesjonen er slutt. Er sesjonen kortere enn hentingen, kommer de ved neste sesjon i stedet.
- **Telemetrien venter høyst 150 ms etter en sesjon**: Metrikkene sendes hvert tiende sekund mens sesjonen kjører, og siste sending går over en forbindelse som allerede er åpen. Før ventet nav-pilot opptil ett sekund, og på et tregt nett ble det som regel hele sekundet.

### Hjelpetekst og hint nevner klienten din

- **Hjelpetekst og hint nevner klienten din**: `nav-pilot help`, velkomstlinja og «neste steg» etter installasjon sier ikke lenger Copilot Chat når klienten er opencode eller pi (#1194).

### Versjonssjekken venter ikke lenger på GitHub

- **Sjekken går i bakgrunnen**: Én gang i døgnet spurte nav-pilot GitHub om en nyere versjon før kommandoen kjørte, et halvt sekund på godt nett og opptil fem sekunder uten nett. Nå svarer nav-pilot fra forrige sjekk og spør GitHub i bakgrunnen. Finnes en nyere versjon, sier nav-pilot fra ved neste kommando.
- **`--version` og `--help` svarer med en gang**: De sender ikke lenger telemetri, så de venter ikke på nettet.
- **Andre korte kommandoer venter høyst 300 ms**: `nav-pilot config get`, `list` og de fleste andre kommandoene ventet opptil ett sekund på å sende telemetrien når de var ferdige. Svarte ikke nettet, tok `config get` et helt sekund, hver gang et skript eller ledeteksten kjørte den. Nå venter nav-pilot høyst 300 ms (#1234).

### Sandkasse-spørsmålet venter på cplt

- **Ikke spurt før cplt finnes**: Første gang du kjørte nav-pilot, kom spørsmålet om å løfte cplts DNS-rebinding-vern før cplt var installert. Nå spør nav-pilot først ved neste `install` eller `sync --apply` etter at cplt er på plass.
- **Et nei er et valg**: `nav-pilot doctor` viser et avslag som informasjon, med kommandoene som løfter vernet for hånd, ikke som en advarsel ved hver kjøring (#1189).

### setup kjenner igjen mlx_lm.server

- **Riktig navn**: `nav-pilot alpha local setup` kalte `mlx_lm.server` på port 8080 for llama-server. Nå kjenner den igjen serveren på `Server`-headeren.
- **Riktig modell**: `mlx_lm.server` lister alle MLX-modellene i Hugging Face-cachen og laster den en forespørsel ber om. setup foretrakk den første Qwen3.6-35B-modellen i lista, som kunne være det vanlige 4-bit-bygget. Nå kommer bygget fra nav-pilots egen modelliste først (OptiQ), og setup sier fra om at modellen kan være en annen enn den serveren ble startet med (#1102).

### opencode spørres om versjonen én gang

- **Svaret lagres**: Før hver opencode-sesjon kjørte nav-pilot `opencode --version`, som tar et kvart sekund. Nå lagres svaret i `~/.nav-pilot/client-versions.json`, og nav-pilot spør igjen først når programfila er byttet ut, for eksempel etter en oppgradering. Det samme gjelder `copilot --version`, som nav-pilot bruker for å se om copilot egentlig er cplt.

### alpha local setup: riktige hint

- **Hintene tar med flaggene dine**: Kjørte du setup med `--endpoint` eller `--model`, står de også i kommandoen setup foreslår til slutt. Uten `--endpoint` leter setup etter servere på nytt og kan finne en annen.
- **Ett råd for en tom Ollama**: Uten terminal kom rådet om å hente modellen to ganger. Nå kommer det én gang, med kommandoen som lar setup hente den (`--pull --yes`).
- **Nei er ikke Ctrl-C**: Svarer du nei på «Save anyway and turn local dispatch on?», skriver setup «Not saved.» og avslutter med 1, ikke 130.
- **Er klienten opencode**, foreslår setup bare `nav-pilot` etter lagring, ikke `nav-pilot --client opencode` (#1190).

### Synk-spørsmålet kommer ikke tilbake etter en synk

- **Riktig versjon etter synk**: Står `source = "navikt/copilot"` i konfigurasjonen, lagret synken versjonen til nav-pilot-programmet i stedet for versjonen den hentet. Var programmet eldre enn siste release, spurte nav-pilot om å synke ved hver oppstart og hentet agentpakka på nytt hver gang. Nå lagres versjonen synken hentet, og spørsmålet kommer først når det finnes en nyere.

### Den lokale serveren tar én forespørsel om gangen

- **Køen ligger i serveren**: mlx-lm henger seg opp på samtidige forespørsler av ulik lengde. Til nå var det bare en låsefil i `~/.nav-pilot` som hindret det, og en hook inne i cplt når ikke den fila. Nå tar serveren som nav-pilot starter, én forespørsel om gangen, uansett hvilken klient som spør.
- **Kø med grenser**: Opptil åtte forespørsler venter i inntil ti minutter hver. Er køen full, eller ventetiden ute, svarer serveren `503` med `Retry-After` og en melding om at den er opptatt. En klient som gir opp mens den venter, mister plassen sin, og serveren genererer ikke svar til den.
- **`nav-pilot alpha local status` venter ikke i køen**: Svarer serveren noen andre, står det `busy` i stedet for `hung`. Har den jobbet med samme forespørsel i mer enn ti minutter, står det `hung`.
- **Kjører serveren fra før oppdateringen**, får den køen først etter `nav-pilot alpha local restart` (#1169).

### En oppstart uten noe å si, sier ingenting

- **Stille oppstart**: nav-pilot skrev fem–seks linjer før hver sesjon: velkomstlinja, «Launching …» to ganger, sandkassemappa og modellen. Nå skriver en oppstart som ikke trenger noe fra deg, ingenting. `nav-pilot --verbose` viser linjene igjen.
- **Bare når noe endrer seg**: Modellen for sesjonen, advarselen om en opencode-versjon utenfor det som er testet, og lista over hooks som ikke er installert, kommer når de endrer seg, ikke ved hver oppstart.
- **Nyhetslinja høyst én gang i døgnet**: Hadde du flere uleste nyheter, kom én etter hver sesjon. Nå kommer neste nyhet tidligst dagen etter.
- **Velkomstlinja kommer bare sammen med et spørsmål**: Den står over «Sync now?», ikke før hver sesjon.

### opencode er standardklient for nye installasjoner

- **Ny installasjon, ny standard**: På en maskin uten `~/.nav-pilot/config.toml` er opencode valgt i oppsettet første gang du kjører nav-pilot. Mangler opencode, og du har Homebrew, tilbyr nav-pilot å installere den (`brew install anomalyco/tap/opencode`). Uten Homebrew, eller om du sier nei, lagrer oppsettet Copilot CLI og sier hvordan du bytter senere. Oppsettet lagrer aldri en klient som ikke kan starte.
- **Har du brukt nav-pilot før, beholder du klienten**: En `config.toml` uten `client` betyr `copilot`, uansett hva som er installert. Første sesjon i en terminal skriver linja inn (#1113).
- **CI og uten terminal**: Uten `config.toml` starter nav-pilot fortsatt Copilot CLI, siden den ikke kan se om du har brukt nav-pilot før. Bruk `--client opencode` for opencode i CI. En kommando som lager `config.toml`, skriver inn klienten maskinen bruker nå.
- **Copilot CLI er fortsatt fullt støttet**: `nav-pilot config set client copilot`. Hva hver klient kan, står på [ki-utvikling.nav.no/nav-pilot/klienter](https://ki-utvikling.nav.no/nav-pilot/klienter).

## 2026-09-27

### sync fjerner det kilden har sluttet å levere, og opencode finner instruksjonene

- **En fil kilden har fjernet, fjernes også når du har endret den**: Før ble en endret fil liggende, så en fjernet alltid-på-instruks ble lastet i hver sesjon. Nå lagres kopien din som `<fil>.orig` før fila fjernes, som ved en oppdatering. `--json` lister den under både `deletions` og `removed_local_edits`, og sync-workflowen merker den i PR-en. En hook du har endret, blir fortsatt stående og kjører videre.
- **opencode-scopet følger samme liste**: `nav-pilot sync` uten `--apply` skrev om `~/.config/opencode`. Nå endrer den ingenting der, men lister hva den ville fjerne under scopet `opencode`, også i `--json`, og avslutter med 1 når noe skal fjernes.
- **opencode finner de filavgrensede instruksjonene**: `AGENTS.md` pekte på `@.opencode/instructions/<navn>.md`, relativt til prosjektet, mens filene ligger i opencodes globale konfigurasjonsmappe. Fra et repo uten egen `.opencode/` fant modellen dem ikke. Nå står den absolutte stien der, sammen med beskrivelsen fra instruksjonen, slik Copilot CLI viser den i sin `applyTo`-tabell.

## 2026-09-26

### sync mister ikke lenger lokale endringer

- **Lokale endringer lagres som `.orig`**: `nav-pilot sync --apply` tok kildens versjon av en fil som var endret lokalt, uten kopi, også i `~/.copilot`, som ikke ligger i git. Oppdateringen går fortsatt gjennom, men din kopi lagres som `<fil>.orig` ved siden av, og sync sier fra. `--json` lister filene under `replaced_local_edits`, og sync-workflowen merker dem i PR-en.
- **Filer som fantes før install, tas ikke over**: install registrerte en eksisterende fil med samme navn som nav-pilots, og neste `sync --apply` overskrev den. Nå hopper install over fila med en melding, og sync lar den være.
- **En hook kilden fjerner, slutter å kjøre**: I repo-scope ble skriptet og oppføringa i `copilot-hooks.json` liggende, og i bruker-scope ble skriptet stående sporet. Nå fjernes skript, registrering og sporing i begge scope. En hook som er endret lokalt, beholdes, og sync advarer om at den fortsatt kjører.
- **Install uten terminal krever `--yes`**: `install nav-pilot` uten terminal skrev 152 filer, hooks inkludert. Nå nekter den og sier hva den ville ha skrevet, med exit 2, med mindre kommandoen har `--yes`, `--all` eller `--frozen`. I en terminal spør «User home» i scope-velgeren om hooks, slik `install --user` gjør.

### sync i CI sier fra når den feiler

- **Exit 2 og et JSON-dokument når sync feiler**: En sync som ikke fikk kjørt, ga exit 1, samme kode som «oppdateringer finnes», og `--json` skrev ingenting på stdout. Nå gir den exit 2, og scopet som feilet får `{"scope": ..., "error": ...}`.
- **Ett JSON-dokument for alle scope**: `sync --json` skrev to dokumenter etter hverandre uten å si hvilket scope de gjaldt. Nå skriver den `{"scopes": [...]}`, og sync-workflowen leser det.
- **`sync --apply --json` oppdaterer**: Den rapporterte hva den ville gjort, oppdaterte ingenting og ga exit 1.
- **Pinnen står når release-API-et er nede**: sync flyttet den committede pinnen til default-branchen. Nå blir den stående, og sync avslutter med 2. `--ref` flytter den.
- **`--source` huskes ikke uten `--save-source`**: `install --source X` gjorde X til standardkilde for alle repoer på maskinen.
- **Dry-run viser alle stier**, også `copilot-hooks.json`, state-fila og lock-fila. **uninstall** lister alt den fjerner, spør først i en terminal og sier hvilket scope den gjelder. uninstall og rollback har egne hjelpesider. **sync --apply** viser hvilken revisjon den flytter fra og til, og spør før den sletter filer i en terminal.

### Ryddigere utdata fra install og sync

- Framdrift og advarsler går til stderr, og en advarsel står i sin helhet på én strøm. «Beholdt»-advarsler sier hva slags artefakt det gjelder. Tallet i overskrifta til en install er det samme som i oppsummeringa, også med hooks. `sync --apply` bruker de samme tegnene som sjekken (`~` oppdatert, `-` slettet). Merknaden om cplt-forslaget skrives én gang per kjøring, og et avslag sier tydelig hva som ikke vil virke.

## 2026-09-15

### doctor sier om tenant-porten er på

- **`nav-pilot doctor` rapporterer naisdevice**: Agentpakka `nais/pilot` har en preToolUse-port som nekter cluster-kommandoer mot feil tenant, og porten virker bare hvis den ser hvilken tenant naisdevice står på. Inne i cplt gjør den som regel ikke det: sandkassen nekter agent-socketen, `nais device status` svarer «make sure naisdevice is running» enten naisdevice kjører eller ikke, og utvikleren tror hen er portet uten å være det. doctor skiller nå de fem tilstandene fra hverandre: ikke installert, installert og frakoblet, tilkoblet med aktiv tenant, tilkoblet men usynlig for sandkassen, og statusfil som mangler fordi naisdevice er eldre enn [nais/device#564](https://github.com/nais/device/issues/564). Det siste er normaltilstanden på alle maskiner i dag og rapporteres som det, ikke som en feil.
- **Sesjonsnøkkelen forlater aldri prosessen**: `nais device status --output json` har et bearer-token i `Tenants[].session.key`. Strukturen doctor dekoder til har ikke noe felt tokenet kan lande i, så `encoding/json` kaster det på grensa, og ingen verdi i prosessen kan skrive det ut. En kommando som feiler får en fast feilmelding i stedet for sin egen stderr, siden `exec.ExitError` ellers bærer utdata videre. Begge grensene er dekket av tester som er kjørt røde med lekkasjen lagt inn med vilje.
- **Tenantnavnet vises i begge former**: naisdevice melder domener (`NAV`, `dev-nais.io`, `ssb.no`), porten normaliserer dem (`nav`, `dev-nais`, `ssb`, og `atil`/`ldir` for Arbeidstilsynet og Landbruksdirektoratet). doctor viser navnet brukeren kjenner igjen og sier hva porten kaller det, slik at de to ikke leses som to forskjellige tenanter.
- **En vranglåst naisdevice-agent henger ikke lenger doctor**: Hver spawn hadde en frist, men fristen holdt ikke. `exec.CommandContext` dreper prosessen nav-pilot startet, mens `Output` venter på at lesinga av stdout skal bli ferdig, og et barnebarn som fortsatt holder røret holder lesinga åpen. Målt: 30 sekunder under en frist på 3. `WaitDelay` lukker rørene rett etter drapet, og alle doctors spawns går gjennom samme hjelper, så de arver fiksen.

## 2026-09-13

### G4-sjekken beviste at en binærfil finnes

- **`--version`-proben er ikke en readiness-test, og heter ikke det lenger**: `nav-pilot --client opencode --payload-context full -- --version` svarer før OpenCode laster config. En launch som dør under config-lasting under sandboxen gir derfor exit 0 og et versjonsnummer, som er nøyaktig hvordan [#565](https://github.com/navikt/copilot/issues/565) kunne shippe med hver TUI-launch død på ferske maskiner. En automatisk readiness-probe krever cplt, klienten, en PTY og en autentisert konto; CI-runnerne er `ubuntu-latest` og har ingen av dem. Porten er derfor navngitt som tilstedeværelses- og versjonssjekk, og den manuelle G4-prosedyren står med eksakt kommando og forventet markør (`Ask anything`, modellfritt) i [agentpakke-beslutninger.md §6.1](../agentpakke-beslutninger.md#61-g4-sjekken-beviser-tilstedeværelse-ikke-at-klienten-kan-starte) (#662).
- **Pre-seedingen godtok stier OpenCode regner som fraværende**: Sjekken var `Lstat`, så en hengende symlink eller en katalog på `~/.config/opencode/.gitignore` returnerte suksess. OpenCode resolver stien, finner ingenting, gjør write-if-absent mot den read-only monterte config-katalogen og dør med «Unexpected server error» — #565 på nytt, med pre-seedingen som meldte grønt. Den krever nå en regulær fil som lar seg resolve, og nekter launchen med stien navngitt. Dette er den ene delen av feilklassen som _er_ sjekkbar offline, deterministisk og uten binærfiler, så den kjører i CI.
- **En probe som feiler sier nå hvilken av to ting som gikk galt**: «ikke installert» og «installert, men startet ikke» kom begge tilbake som `exit status 1` bak «could not read the version». Klientens egen stderr ble samlet opp av `exec.Cmd.Output` og aldri lest, selv om #565s OpenCode skrev feilen sin nettopp der. `probeFailure` skiller tilfellene og tar med første stderr-linje.

## 2026-09-05

### cplt-logging: hva som er verdt å anbefale, og hva som ikke er det

- **`proxy.log_level` dokumentert i stedet for anbefalt**: cplt hever selv nivået til `blocked` så snart en hostliste er aktiv (`proxy_log_level` i cplt-repoet, `src/main.rs`), og posturen nav-pilot anbefaler gjør nettopp det. En egen anbefaling ville vært en config-skriving som ikke endrer noe. README beskriver nå hvor auto-hevingen gjelder og hva du selv må sette på `standard` uten hostliste, der proxyen ellers tier om alle blokkeringer og feil som ikke kommer fra hostlista (#422).
- **`audit.enabled` anbefales ikke**: Nøkkelen finnes i cplt sitt register, men `[audit]`-seksjonen er kun lest og vist. Ingenting bruker den (cplt-repoet, `src/config/registry.rs`, `BOOL_KEYS_EXEMPT`). Å anbefale den ville sendt utviklere til en bryter som ikke gir noen logg. `proxy.log_file` er den som faktisk skriver en (#422).

## 2026-09-03

### cplt-oppdateringer etter oppstrømsgjennomgang

- **`doctor` verifiserer nå håndheving, ikke bare oppsett**: Sjekken leste `cplt --version` og `cplt config show`, som svarer på om cplt er konfigurert, aldri på om sandboxen faktisk håndhever. `cplt check --json` ([navikt/cplt#145](https://github.com/navikt/cplt/pull/145)) kjører prober inne i den ekte resolverte sandboxen og eksiterer ikke-null når den ikke kan bekrefte håndheving. En eldre cplt uten subkommandoen, eller en cplt som ikke finnes, gir «vet ikke» — aldri en grønn hake og aldri en falsk feil.

## 2026-09-01

### opencode så aldri det teamet la inn for hånd

- **Scopet materialiseres nå sammen med kilden**: Opencode-artefaktene ble laget kun fra kildesjekkouten, aldri fra `.github/`. Copilot leser scopet direkte og så alt, opencode fikk bare det nav-pilot selv hadde levert. Et hub-repo med 25 installerte skills og 3 egne fikk 25, uten varsel og uten spor i tilstandsfila. Skills, prompts og agenter fra scopet blir nå med, både ved oppstart, `nav-pilot sync` og `nav-pilot export opencode` (#579).
- **Instruksjoner slås bevisst ikke sammen ved oppstart**: Utmappa er den globale opencode-konfigurasjonen og `AGENTS.md` er alltid-på kontekst, så ett repos instruksjoner ville fulgt brukeren inn i alle andre. `export opencode` skriver `<repo>/.opencode/` og tar dem med, siden den innvendingen ikke gjelder der (#579).
- **Slettelogikken sjekker nå hash**: Den fjernet alt som ikke lenger var i filsettet, uten å se på innholdet. Med scopet som input krymper settet hver gang du bytter repo, og en fil du selv hadde redigert i opencode-konfigurasjonen ville forsvunnet. Nav-pilot sletter nå bare det den selv har skrevet og som fortsatt er uendret. En fil som blir stående fordi du har redigert den, forblir sporet, slik at neste sync i repoet den kom fra melder konflikt framfor å overskrive den (#579).

## 2026-08-31

### nav-pilot: konsistent modellvalg på tvers av klienter

- **`pi` forkastet pass-through-argumenter stille**: `nav-pilot --client pi -- run "…"` startet pi uten forespørselen. Varselfunksjonen dekket to av sju innstillinger som blir droppet, så effort, konteksttier, allow-all-tools, ask-user og loggnivå forsvant uten et ord (#490).
- **Materialiserte opencode-agenter bærer nå `model:`**: `transformAgent` bygde frontmatter fra bunnen med kun `description` og `mode`, så modellinjen på 12 av 14 agenter nådde aldri klienten. Verifisert mot opencode 1.18.25: klienten honorerer `model:` i agent-frontmatter, men avviser copilots `tools:`-liste, og derfor er gjennomslippet holdt allowlist-formet (#490).
- **Tier 1 copilot fikk en default-modellerklæring**: Den stagede Tier 2-stien falt allerede tilbake på en pakke-erklært modell for begge klienter. Tier 1 copilot, som er standardoppsettet, var den eneste stien uten noen erklæring. Verdien er `inherit`, ikke en modell-id og ikke `auto`, slik at argv er byte-identisk på alle stier og valget av faktisk verdi forblir en egen beslutning (#490).
- **Brukeren får nå vite hvilken modell hen kjører på**.

## 2026-08-28

### nav-pilot: Tier 2-revisjonen pinnes, per-launch-staging pensjoneres

**Breaking change.** En agentpakke i Tier 2 kunne launches, men ikke installeres, og hver launch klonet den bevegelige default-branchen på nytt.

- **Install materialiserer og pinner**: Hver deklarert kontekst av hver payload-bærende klient skrives til `~/.nav-pilot/pakker/<owner>-<repo>/<sha>/`, publiseres med én `os.Rename`, og SHA-en lagres som pin. `sync` flytter pinnen, `uninstall` fjerner revisjonene, og maks to beholdes slik at en sesjon overlever én oppdatering (#475).
- **Tillitsgrensa flyttes bevisst**: Treet klienten leser bygges nå ved install og blir stående i ukevis, ikke mikrosekunder før launch. `VerifyPayloadExact` ved launch fanger fortsatt sha256 og eksakte rettighetsbiter per manifestert fil, umanifesterte ekstrafiler, symlenker og bytte mellom lstat og open. Begrunnelsen er skrevet ned i `docs/agentpakke-beslutninger.md` §3.1 (#475).
- **Per-launch-staging slettet**: `GCStaged`, `CleanupStaged`, `stagedRoot`, `stagedMaxAge`, navnevakta og 24-timers feiingen er borte. Begge grunnene til at modellen fantes dør med pinnen (#475).
- **Brytende detaljer**: En blandet pakke (både `layout` og `payloads`) nekter å launche Tier 2-klienten sin, framfor stille å degradere til Tier 1-innhold. En kilde med lokal sti kan ikke installeres (#475).

### nav-pilot: launch klienten i stedet for å spørre

**Breaking change.** To spørsmål sto mellom brukeren og en kjørende klient.

- **Å takke nei til synk stoppet launchen**: `interactiveSyncAndLaunch` returnerte på alt annet enn «ja», og returen lå over launchen. En installasjon med tilgjengelig oppdatering startet altså ingenting. Siden hver installasjon blir utdatert i det en release lander, gjorde én release «Nei» om til «nav-pilot gjør ingenting» for alle samtidig. Å takke nei hopper nå over synken, ikke launchen. Kun Ctrl-C stopper kjøringen (#476).
- **Sandbox-spørsmålet er blitt et varsel**: En bekreftelse der eneste fornuftige svar er «ja» er et tastetrykk, ikke en beslutning. `launchConfirmUnsandboxed` er blitt `launchWarnUnsandboxed`: samme deteksjon, samme melding, ingen prompt, deretter launch. `auto_launch = false` er uendret og er fortsatt måten å aldri launche på (#476).

## 2026-08-27

### nav-pilot: Tier 2-agentpakker, verifisering, staging og launch

- **Payloads verifiseres mot manifestet sitt**: `VerifyPayload` feiler lukket på symlenker hvor som helst i treet, filer på disk manifestet ikke lister, manifesterte filer som mangler, digest-avvik, exec-bit-avvik, ødelagte poster og manifestnøkler som rømmer payload-mappa (`..`, absolutte stier, backslash). Koblet inn i `nav-pilot validate` slik at avvik meldes der pakkeforfatteren ser dem (#454).
- **Staging i et privat tre**: `StagePayload` verifiserer kilden, kopierer inn i en fersk mappe styrt av manifestets filliste framfor å gå kilden gjennom, re-hasher hver fil under skriving, oppretter alt med `O_EXCL` og eksakt deklarert modus, og re-verifiserer kopien med eksakt modus-sammenligning. Symlenker, hardlenker og spesialfiler kan ikke oppstå ved konstruksjon. Egen mappe per launch, slik at én launch ikke sletter treet en samtidig sesjon leser (#456).
- **Launch fra staget payload**: OpenCode får `OPENCODE_CONFIG_DIR` på staget sti videreført gjennom cplt med `--pass-env` og `--allow-read`; Copilot CLI får `--plugin-dir` og den plugin-kvalifiserte personaen pakka deklarerer. Staget Copilot krever cplt uten fallback, siden payloaden er uverifisert tredjeparts konfigurasjon. En staget sesjon arver ikke brukerens egne Copilot-instruksjoner. Kontekstflagget heter `--payload-context`, siden `--context` allerede navngir Copilots konteksttier (#458).
- **Personaer leses fra det aktive manifestet**: Persona-navn og OpenCode-allowlisten lå som konstanter flere steder. Atferden er uendret for alle, siden det aktive manifestet defaulter til `Default()`-literalen med nøyaktig de samme navnene. Gullstandard-testene ble skrevet først, mot uendret kode, og mutasjonssjekket (#455).
- **Agentrosteret tilhører payloaden, ikke klienten** (**breaking change i agentpakke-kontrakten**): `primaryAgents` var deklarert per klient, men en Tier 2-klient har flere payloads med ulike rostere, så fokusert launch kunne velge en agent payloaden ikke inneholder. Tier 1 beholder rosteret på klientnivå; Tier 2 deklarerer det per payload, påkrevd, `minItems: 1`, første element er kontekstens default-persona. Ingen fallback i koden. `contractVersion` forblir `"1"` siden Tier 2-install ennå er nektet og ingen bruker har en Tier 2-kilde (#461).
- **cplt-gulv og kompatibilitetsspenn håndheves ved launch**: Gulvet er `2026.08.17-062831`, releasen grillmester v0.3.0 er testet mot, som konstant i nav-pilot framfor kontraktsfelt. Et deklarert spenn (`">=1.18.20,<2"`) sjekkes mot klientens egen versjon; opencode rapporterer sin egen, copilot probes gjennom sandboxen. Begge portene kjører kun på den stagede stien, før noe bygges eller launches. Alt usikkert er fatalt, i motsetning til regelen ellers i nav-pilot (#462).

### nav-pilot og skills: øvrig

- **cplt strict-preset anbefales, og versjonsavvik rapporteres**: `doctor` leser effektiv `sandbox.preset` og foreslår `cplt config set sandbox.preset strict` når den ikke er `strict`. Det er en anbefaling, ikke en feil. `doctor` sammenligner også installert cplt mot siste release og utvider Homebrew-linja til `brew upgrade navikt/tap/nav-pilot navikt/tap/cplt` ved etterslep. nav-pilot skriver aldri nøkkelen stille (#452).
- **Utdatert begrensning fjernet fra DESIGN.md**: «Ingen passthrough av argumenter til Copilot CLI» stemte ikke lenger; `--` fanges opp og legges på i begge launch-stiene (#444).
- **`aksel-builder` peker ikke lenger på avviklet `Alert`**: «Inline page alert» viser til `LocalAlert`, `GlobalAlert` og `InfoCard`, og `Alert` er lagt i lista over avviklede komponenter (#448).
- **AI Coding News Excerpts-workflowen pensjonert**: 38 planlagte kjøringer på rad feilet siden 8. juni, og siden 17. august feilet den stille. Alle 149 artikler under `docs/news/articles/` er urørt og rendres fortsatt (#445).
- **copilot-metrics: scope-bevisst inntak**: Tre steder antok at data alltid ligger under enterprise-scope, mens uthentingen faller tilbake til org-scope når enterprise-endpointet feiler. Det, ikke `upsertReport`, var grunnen til dupliserte dager (#446).

## 2026-08-26

### nav-pilot: interaktiv innstillingsside og scope-spørsmål ved install

- **`nav-pilot config` uten subkommando**: Skrev tidligere en usage-feil. På terminal åpner den nå en innstillingsside med hver brukerrettede nøkkel, gjeldende verdi, hvor verdien kommer fra (fil, miljø eller default) og hva nøkkelen gjør. Booleans og nøkler med faste verdier får plukker, resten prefylt input, og tom verdi fjerner nøkkelen. `config show` bygges nå fra samme nøkkeltabell, så merkingen ikke kan drive fra hverandre. Uten terminal er usage-feilen uendret (#450).
- **Install-scope spørres om**: `nav-pilot install kotlin-backend` og `nav-pilot add` skrev til repoets `.github/` uten å spørre, noe som overrasket folk som ventet en install på brukernivå. Spørsmålet hoppes over ved eksplisitt scope, `--json`, `--dry-run` og ikke-interaktive kjøringer (#450).
- **my-copilot: risting på budsjettlinja over 90 prosent**, bak `prefers-reduced-motion: no-preference` (#449).

## 2026-08-24

### nav-pilot: agentpakke-kontrakten (M1)

- **Kontrakt og skjema**: En pakke leverer `.nav-pilot/agentpakke.json`, og skjemaet `cli/nav-pilot/schemas/agentpakke-v1.json` er embeddet i binæren slik at pakkerepoer kan linte mot samme fil i sin egen CI. Tier utledes av form (`payloads` gir Tier 2, ellers Tier 1 via `layout`). Ukjente klienter, kontekster og felter ignoreres etter kontraktens additiv-regler; ødelagte kjente konstruksjoner feiler lukket (#436).
- **Én intern valuta**: `Manifest` er eneste interne representasjon. Kilder uten manifest adapteres av `SynthesizeLegacy`, så det finnes ingen legacy-vs-manifest-forgreninger nedstrøms (#436).
- **`source`-nøkkel og `nav-pilot validate`**: Presedens `--source` > config > default, lagret først etter vellykket eksplisitt install (#436).

### Dokumentasjon

- **rtk-anbefalingen trukket**: nav-pilot reklamerte for rtk med «60-90 % on token costs» og «Highly Recommended». Tallet er rtks egen selvrapport. Promoteringen er fjernet og rtk installeres ikke lenger automatisk, men er fortsatt tilgjengelig. Samtidig rettet en reell install-defekt (#438), med påfølgende språkvask av den norske teksten (#440).
- **Artikkel om Claude-tekstvannmerking**: Kolleger har reist bekymring for at vannmerket kan spore enkeltpersoner. Artikkelen argumenterer fra uavhengige kilder framfor leverandørforsikring, siden det siste ikke avgjør et personvernspørsmål for et offentlig organ (#439).

## 2026-08-23

- **`doctor` sluttet å melde en falsk feil**: Sjekken grep etter «nav-pilot» i `cplt config show` og foreslo `cplt config set copilot.agent_name nav-pilot`. Nøkkelen har aldri eksistert i cplt, så sjekken kunne aldri passere og hver `doctor`-kjøring endte i et spøkelsesvarsel. Personaen pinnes av nav-pilot selv ved hver launch, så doctor rapporterer den nå i stedet for å sjekke etter den (#432, lukker #406).
## 2026-08-20

- **IntelliJ MCP-server oppdatert til 2026.2.1** i MCP-registeret (#430).

## 2026-08-17

- **opencode defaulter til `github-copilot/auto`**: Kommandobyggerens output er normalisert til provider-prefiksede modell-id-er. Holder modellvalget fleksibelt og kostnadsbevisst framfor pinnet til én historisk modell (#421).

## 2026-08-14

- **Brukerens modellvalg respekteres igjen**: Modellpinnen i nav-pilot-agentens frontmatter overstyrte `--model` og config noen hundre millisekunder etter launch, og er fjernet. Modellstrategien i selve teksten består, og spesialistagentenes pinner er uendret. De kuraterte Copilot- og OpenCode-listene er oppfrisket fra models.dev med `claude-opus-5`, `claude-fable-5`, `gpt-5.6-sol/terra/luna`, `gemini-3.6-flash`, `kimi-k2.7-code` og `kimi-k3`, slik at GA-modeller ikke lenger utløser «not a recognized model» (#426, lukker #425).
## 2026-08-10

- **Sandboxing-krav dokumentert for nav-pilot**: cplt er anbefalt isolasjonsmekanisme for alt agentarbeid på Nav-eid utstyr. Egen delbar artikkel, lenket fra både nav-pilot- og cplt-dokumentasjonen (#417).

## 2026-07-29

- **Lenker til aksel-mcp oppdatert** (#405).

## 2026-07-05

- **`nav.repo` i OTel-ressursattributter**: Repo-slug utledes fra origin-remote ved launch og gjør spørretidsjoin mot repo-til-team-mapping mulig. Attributtet identifiserer en kodebase, aldri en person, og utelates helt utenfor navikt-organisasjonen (#347).
## 2026-06-30

### nav-pilot CLI — robusthet, proxy og credential-varsling

- **Robust ferskhetssjekk & feilcooldown**: Lagt til 1-times cooldown på mislykkede API-søk mot GitHub for å hindre rate-limiting feilsirkler under ustabile nettverk eller offline-tilstand.
- **Proxy- og tokenstøtte**: Lagt til støtte for system-proxy (`http.ProxyFromEnvironment`) og bruk av `GITHUB_TOKEN` for ferskhetssjekk- og oppdateringskall. Økt sjekktimeout fra 2s til 5s for bedriftsnettverk.
- **Installasjons-fallback (rtk_setup)**: Implementert fallback-installasjon fra Brew til `curl` dersom Homebrew feiler. Lagt til hjelpetekster til Stderr ved mislykket hook-initialisering.
- **Feilsikker bakgrunnskloning**: Lagt til `GIT_TERMINAL_PROMPT=0` under kloningskall for å unngå henger i ikke-interaktive bakgrunnsjobber, samt mer presis parsing av git-feilmeldinger for manglende SSH-nøkler eller autentiseringstokens.
- **Atomisk skriving av cache**: Forbedret `WriteCache` til å skrive atomisk via midlertidig fil og rename for å forhindre korrupt JSON ved avbrudd.
- **Sikkerhetskonfigurasjon (.gitignore)**: Git-ignorerer lokal teststatus (`.local/`) for å forhindre innsending av testdata.

## 2026-06-26

### nav-pilot CLI — UX, robusthet og auto-oppdatering

- **nav-pilot doctor**: Erstattet den gamle `status`-kommandoen med en ny, handlingsrettet `doctor`-kommando som kjører systemhelsesjekk og gir proaktive, kopierbare løsninger på manglende kontekst, feil i konfigurasjon eller cplt sandbox-tilganger (#308, #231).
- **Sandbox-konfigurasjon**: Implementert konfigurasjon for `cplt` sandbox og synlighet i den interaktive oppsettveiviseren for å enklere sette riktig prosjektmodus (#309).
- **Auto-oppdatering og varsler**: CLI-en tilbyr nå en interaktiv oppgradering for utdaterte nav-pilot-installasjoner, samt støtte for `auto_update`-konfigurasjon (7-dagers terskel).
- **UX-løft**: Lagt til animerte spinnere under nettverkskall, `did-you-mean`-forslag ved skrivefeil i kommandoer/flagg, og tydeligere exit-koder dokumentert i `--help` (#331).
- **Konflikthåndtering i sync**: `sync --dry-run` evaluerer nå konflikter for å automatisk rydde opp dem som allerede er løst manuelt.
- **Kloning fra tilpasset `--source`**: Fikset en bug der `sync --source` feilet. CLI-en fanger nå opp og formaterer `git clone` feilmeldinger (stderr) slik at nettverks- og referansefeil blir tydelige.
- **Sikkerhetskontekst (Sandbox)**: Dokumentert `cplt` sandbox-restriksjoner eksplisitt i `nav-pilot.agent.md` og globale `AGENTS.md` for å forhindre filtilgang utenfor gjeldende workspace (#326).

### Telemetri og test

- **Separasjon av bakgrunnssynk**: Telemetri skiller nå `auto_sync` fra manuelle `sync`-kall for å gi mer nøyaktig bruksstatistikk.
- **Test-robusthet (Bats)**: Bypasset macOS `noexec`-restriksjoner på `/tmp` ved å peke Bats tmp-katalog til workspace-mappen.
- Diverse opprydding etter grundige kodegjennomganger (Adversarial Review og Opus).

---

## 2026-06-09

### nav-pilot CLI — `export opencode` token-optimalisering

`export opencode` genererte tidligere én AGENTS.md med alle instruksjoner (~4 600 linjer) som ble lastet inn av OpenCode på hvert prompt.

Ny oppførsel: instruksjoner med spesifikk `applyTo`-pattern (`.go`, `.kt`, `.tsx`, osv.) eksporteres som individuelle filer til `.opencode/instructions/<name>.md` og refereres lazily fra AGENTS.md. Globale instruksjoner (uten pattern eller `applyTo: "**"`) forblir inline i AGENTS.md.

Resultat: AGENTS.md er nå ~300 linjer i stedet for ~4 600 — ca. 85 % tokenreduksjon per prompt. Språk- og rammeverk-spesifikk kontekst lastes kun når relevant.

---

## 2026-06-05

### nav-pilot og my-copilot — sync, launch og hash-anchor

### nav-pilot CLI — launch og sync

- Launch sender ikke lenger tvungne `--mode plan` / `--effort high`; agent-default og bruker-overstyring gjelder
- `sync` viser konfliktfiler tydelig i output/JSON når de blir hoppet over
- `sync --apply` rydder `conflict`-status når filer faktisk matcher source
- Forbedret auto-sync feedback per scope (repo/user)
- Egen source-resolve-strategi for sync + utvidet testdekning

## 2026-06-04

### README — slanket for web docs-først

`docs/README.nav-pilot.md` er redusert til en kort inngangsside:

- kort beskrivelse + lenke til online docs
- minimale komme-i-gang-kommandoer
- korte bidragsyter-pekere

## 2026-05-14

### `nav-pilot init` — scaffold repo-lokal Copilot-konfig

Ny kommando som genererer `AGENTS.md`, `.github/copilot-instructions.md` og `.github/copilot-review-instructions.md` tilpasset repoet ditt.

## 2026-05-07

### nav-pilot CLI forenklet til 4 kommandoer

Breaking change: CLI-en ble forenklet fra mange subcommands til `install`, `update`, `init` og `ignore`. Synk skjer nå automatisk ved install/update.

### `--sync`-flagg og default all-scopes

`nav-pilot install` synkroniserer nå alle scopes (agents, skills, instructions, prompts) som standard. Bruk `--sync=false` for å hoppe over.

---

## 2026-04-22

### `nav-pilot ignore` — undertrykk påminnelser

Ny kommando for å undertrykke «nye elementer tilgjengelig»-påminnelser for spesifikke filer eller scopes.

## 2026-04-20

### Installasjonsskript — immunisert mot releasekaperng

Skills-release `v0.1.0` kapret GitHubs «Latest»-flagg og brakk `install.sh` (404 på nav-pilot-binærer):

- **Installasjonsskript** — byttet fra `/releases/latest` API til å filtrere `/releases` etter `nav-pilot/`-tag-prefiks. Nå immun mot andre release-strømmer i monorepoet
- **Skills-workflow** — lagt til `--latest=false` på `gh release edit` slik at skills-releaser aldri stjeler Latest-flagget
- **GitHub** — manuelt gjenopprettet nav-pilot-release som Latest

## 2026-04-17

### Eksport til OpenCode (`nav-pilot export opencode`)

- Ny `export`-kommando som transformerer `.github/`-artefakter til `.opencode/`-format for [OpenCode](https://github.com/anomalyco/opencode) og [oh-my-openagent](https://github.com/code-yeongyu/oh-my-openagent)
- Skills kopieres 1:1 (OpenCode støtter `name`, `description`, `license`, `metadata` nativt)
- Prompts → commands (fjerner `name` fra frontmatter, OpenCode utleder fra filnavn)
- Agenter → agents (erstatter frontmatter med `description` + `mode: subagent`, dropper VS Code-spesifikke `tools`)
- Instruksjoner + `copilot-instructions.md` → samlet `AGENTS.md` med seksjonsoverskrifter
- Støtter `--user` for global installasjon til `~/.config/opencode/`
- Gjenbruker eksisterende flagg: `--dry-run`, `--force`, `--target`, `--ref`, `--source`
- Blokkerer skriving til eksisterende `.opencode/` med mindre `--force` brukes
- YAML-safe sitering av beskrivelser med spesialtegn (`:`, `#`, etc.)

---

## 2026-04-14

### Bruker-hjemmappe-installasjon (`--user`)

- Nytt `InstallScope`-konsept (repo vs bruker) — `--user`-flagg installerer agenter, skills og instruksjoner til `~/.copilot/`
- Bruker-scope fungerer på tvers av alle repoer uten å modifisere hvert enkelt
- Instruksjoner installeres til `~/.copilot/.github/instructions/` og krever `COPILOT_CUSTOM_INSTRUCTIONS_DIRS` (kun Copilot CLI)
- nav-pilot setter env-variabelen automatisk ved lansering av cplt i interaktiv modus
- Ny `nav-pilot env`-kommando for shell-profilintegrasjon: `eval "$(nav-pilot env)"`
- Prompts støttes kun i repo-scope
- Scope-felt i state-fil for å forhindre kryssforurensning

### TUI-oppgradering

- Erstattet nummererte tekstvalg med TUI-velgere (opp/ned + enter)
- Bruker `charmbracelet/huh` for Select-komponenter
- Interaktiv modus spør om repo- eller bruker-installasjon

### Feilrettinger

- Fikset uendelig «update available»-loop forårsaket av foreldet manifest-versjon
- `cplt`-lansering bruker `-- --agent` passthrough, `copilot` bruker `--agent` direkte
- `--user`-flagg avvises for kommandoer som ikke støtter det
- `--user --target .` oppdages korrekt som ugyldig (mutually exclusive)
- Symlink-beskyttelse i state-skriving dekker nå hele mappekjeden
- Versjon lagres i à-la-carte-installasjoner (`nav-pilot add`)
- Korrupt bruker-state viser advarsel i stedet for å ignoreres stille

### Refaktorering

- `installSingleFile`, `countFileIntegrity`, `shortSHA` ekstrahert som gjenbrukbare hjelpere
- All state-validering går gjennom `InstallScope`
- Deduplisert installasjonslogikk

---

## 2026-04-13

### Copilot CLI-integrasjon

- `nav-pilot` CLI finner nå både `cplt` og `copilot` i PATH
- Interaktiv agentvelger — velg blant installerte agenter
- Starter Copilot CLI med `--agent`-flagg

### Tre innganger til nav-pilot

Dokumentert tre måter å bruke nav-pilot på:

- **Terminal**: `copilot --agent nav-pilot`
- **VS Code / JetBrains**: `@nav-pilot` i chat
- **nav-pilot CLI**: interaktiv modus med agentvelger
