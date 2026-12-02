# nav-pilot design

nav-pilot is both a CLI tool and an AI agent. The CLI installs agents, skills, and instructions into a repository. The agent (`@nav-pilot`) uses that knowledge in Copilot Chat.

Designmønstre og konvensjoner i nav-pilot CLI. Nye kommandoer og endringer skal følge disse.

## Arkitektur

`main.go` er et tynt inngangspunkt som kaller `internal/cli`. Resten ligger i
interne pakker, delt etter ansvarsområde:

```
internal/cli         kommandoer, parsing og dispatch (cli.go), veiviser, doctor, sync
internal/provider    klientene (copilot, opencode, pi), cplt-oppstart, Provider-registeret
internal/artifacts   installasjon, eksport, tilstand, SeenChanged
internal/agentpakke  agentpakke-kontrakten, lasting og validering
internal/source      kilderepo (lokal utsjekk eller `git clone`)
internal/domain      felles typer (ResolvedConfig, stier, navnevalidering)
internal/hook        nav-pilots egne hooks
internal/local       lokal modell (alpha local)
internal/telemetry   telemetri
internal/testhome    isolert hjemmekatalog for tester
internal/cmd         hjelpeprogrammer for golden-tester
```

## Config-system

User-specific config lives in `~/.nav-pilot/config.toml` (override via `NAV_PILOT_CONFIG`).
See `internal/cli/config.go`, `config_cmd.go`, `config_setup.go`, `setup_autonomy.go`.

Files:
- `config.go` — `Config` struct, `readConfig()`, `validateConfig()`, `loadConfigForLaunch()` (validate + warn/refuse at launch), `resolve()`, `CLIOverrides`, `ResolvedConfig`
- `config_cmd.go` — `nav-pilot config` subcommands: `init`, `setup`, `show`, `path`, `get`, `set`, `unset`, `validate`, `explain`, `sandbox`
- `config_setup.go` — First run and the setup wizard (`maybeRunFirstRunSetup`, `firstRunDefaults`, `runConfigSetup`, `writeSetupConfig`). A new install (no nav-pilot state) gets defaults without questions from `firstRunDefaults`: opencode when it is installed, logged in and tested, otherwise Copilot CLI; only with neither client installed does it ask whether to install opencode. An existing install without `config.toml` gets the interactive wizard, which `nav-pilot config setup` also runs
- `setup_autonomy.go` — The wizard's two questions: how Copilot runs commands (`autonomy`, Copilot only) and what the agent may do with git (cplt's `git_guard.protect_default_branch_only`). The network question (cplt preset) is only in `nav-pilot config setup --advanced`

### Config fields

| TOML key | Type | Default | CLI flag |
|---|---|---|---|
| `version` | int | (required) | — |
| `client` | string | `opencode` on a new install in a terminal with opencode on PATH, else `copilot` (a config.toml without the key means `copilot`) | `--client` |
| `source` | string | `navikt/copilot` | `--source` |
| `model` | string | unset | `--model` |
| `mode` | string | `default` | `--mode` |
| `reasoning_effort` | string | unset | `--effort` |
| `context_tier` | string | unset | `--context` |
| `allow_all_tools` | bool | `false` | `--allow-all-tools` |
| `ask_user` | bool | `true` | `--no-ask-user` |
| `autonomy` | string | `sandbox` | — |
| `local_dispatch` | string | `aggressive` | `--local-dispatch` |
| `mcp_hosts` | string | `ask` | — |
| `log_level` | string | unset | `--log-level` |
| `otel_log_level` | string | `none` | `--otel-log-level` (sets `OTEL_LOG_LEVEL`) |

The table lists the main keys. `nav-pilot config explain` describes every key.

`autonomy = "conservative"` counts only together with `autonomy_chosen = true`, which every explicit write (`config set autonomy`, the settings page, a wizard answer that changes the value) adds. Earlier releases wrote `conservative` on their own, so without the marker it resolves to `sandbox`.

### Per-run CLI override flags

All launch-override flags are global and processed BEFORE command dispatch. They apply only to the interactive flow and `--sync` launch:

```bash
nav-pilot --client opencode         # Use opencode for this run
nav-pilot --model gpt-4o            # Override model
nav-pilot --mode plan               # Run in plan mode
nav-pilot --effort high             # Set reasoning effort
nav-pilot --context long_context    # Use extended context
nav-pilot --allow-all-tools         # Allow all tools
nav-pilot --no-ask-user             # Non-interactive mode
nav-pilot --log-level debug         # Set log level
```

### Modellvalg og validering

`model` formatvalideres lokalt, ikke mot en tillatt liste: Copilot CLI validerer
`--model` server-side, og opencode aksepterer åpne `provider/model`-strenger.
`validateModelValue` krever en ikke-tom id uten mellomrom, som matcher
`^[A-Za-z0-9][A-Za-z0-9._/-]*$` — dekker Copilot-ids (`claude-opus-4.8`,
`gpt-5.5`) og opencode-ids (`anthropic/claude-sonnet-4-5`).

**Per-klient-validering:** `openCodeProvider.ValidateModel` godtar en Copilot-id
uten prefiks eller en id på `provider/model`-format (høyst én `/`, ikke-tom på begge
sider). En Copilot-id som `claude-opus-4.8` sendes til opencode som
`github-copilot/claude-opus-4.8` (`ToOpenCodeModel` i `provider.go`).

Veiviseren viser en **velger** med Nav-kurerte modeller per provider
(`KnownModels()` fra `Provider`-grensesnittet):
- Copilot: `knownCopilotModels` — inkluderer `auto`, Claude Sonnet/Haiku/Opus, GPT-5.x, Gemini
- opencode: `knownOpenCodeModels` — ingen Nav-standard: `DefaultModel()` returnerer `""`
  når ingen agentpakke pinner en modell, og velgeren viser da "Unset (agent default)".
  Ikke `github-copilot/auto`: opencodes chat-API har ingen auto-routing, `auto` er et
  Copilot-CLI-internt konsept bak et sesjonsendepunkt opencode aldri kaller, så en
  provider-kvalifisert `github-copilot/auto` behandles av opencode som en bokstavelig
  modell-id og avvises.

Ved oppstart med `--client opencode` normaliseres **CLI-overstyringen** `--model`
med `ToOpenCodeModel`: tom verdi, `auto` eller den gamle `github-copilot/auto`-aliasen
blir en modell den aktive agentpakken selv har erklært, hvis den har erklært en — ellers
`""`, og da uteblir `--model`-flagget helt, og opencode løser sin egen standard, verifisert
til å velge en modell kontoen faktisk har tilgang til. Bare Copilot-id-er (som
`claude-opus-4.8`) prefikses til `github-copilot/<id>`. Konfigverdien godtar begge formene, se
per-klient-valideringen over.

En "Custom…"-mulighet i velgeren lar brukeren skrive inn valgfri id med validering.
`nav-pilot config explain model` lister opp de kjente id-ene per provider.

### Validation on launch

`loadConfigForLaunch` reads, validates, and resolves the config before every
launch (both the interactive flow and `--sync`):

- **Refuses to start** on hard-invalid config — an unknown `version`, an invalid
  enum value (`client`, `mode`, `reasoning_effort`, `context_tier`, `log_level`,
  `otel_log_level`, `local_dispatch`, `hook_action_check`, `mcp_hosts`, `autonomy`,
  `copilot_auth_mode`),
  or a malformed `model` identifier. It prints every problem via `validateConfig`
  and points the user at `nav-pilot config setup`.
- **Warns (non-fatal)** on advisory issues via `configAdvisories`, printed to
  stderr without blocking the launch:
  - unknown TOML keys (likely typos the parser silently ignores)
  - Model-ids som er velformet men ikke i den Nav-kurerte listen for den valgte
    klienten (f.eks. `model = "sonnet"` for Copilot → foreslår `claude-sonnet-4.6`).
    Blokkerer ikke oppstart fordi modeller valideres av den underliggende klienten.

The standalone `nav-pilot config validate` command performs the same checks
(including unknown-key detection) on demand without launching.

### Provider-abstraksjon (Provider interface)

En oppstart kaller `providerFor(resolved.Client).Launch(resolved)`.
Grensesnittet og registeret ligger i `internal/provider/provider.go`:

```go
type Provider interface {
    ID() string                                       // "copilot" | "opencode" | "pi"
    DisplayName() string                              // brukervendt navn
    Available() bool                                  // PATH-sjekk
    Launch(resolved ResolvedConfig) error             // start klienten
    DefaultModel() string                             // Nav-standard (tom = klient velger selv)
    KnownModels() []ModelChoice                       // kurert modell-liste for veiviseren
    ValidateModel(model string) error                 // provider-spesifikk validering
    ModelAdvisory(model string) string                // advarsel for ukurerte men gyldige ids
    UnsupportedConfigWarnings(ResolvedConfig) []string // advarsel for felt uten ekvivalent
    Bootstrap(resolved ResolvedConfig) (string, error) // materialiserer kontekst før første oppstart
}
```

`providerRegistry` holder de tre implementasjonene i rekkefølge:
1. `copilotProvider` — starter via `cplt`/`copilot` CLI
2. `openCodeProvider` — starter opencode-TUI-en i `opencode_launch.go`, i cplt når den finnes
3. `piProvider` — starter pi i cplt (`pi_launch.go`), eksperimentell

`ValidProviderIDs` er avledet fra registeret — ingen separat hardkodet liste.
Å legge til en fjerde provider krever én struct + ett registre-element, ingen
if/else-grening i andre filer.

nav-pilot bruker et lite, kontrollert sett av klienter (`copilot`, `opencode`,
`pi`). `cplt`-sandkassen støtter flere (`gemini`, `antigravity`, `claude`, `goose`, `dsh`, `shell`), men
nav-pilot eksponerer bare klienter med bekreftet launch-sti og Nav-kontekst.

> **Bakoverkompatibilitet:** Eksisterende konfig-filer med `agent = "..."` godtas
> fortsatt og kartlegges til `client`-feltet. En advarsel skrives ut ved oppstart;
> bytt til `client` for å fjerne den.

**cplt agent-pinning:** Alle klienter starter gjennom `launchViaCplt`
(`internal/provider/cplt.go`), også Tier 1 Copilot. `copilotSpec`
(`internal/provider/copilot_launch.go`) beskriver Copilot-oppstarten, og
`cpltArgv` bygger kommandolinja av den. Kommandolinja har alltid `cplt --agent copilot`,
slik at en annen agent på PATH ikke plukkes opp, og videreformidler `nav-pilot`-
persona + flagg etter `--`-separatoren: `cplt --agent copilot -- --agent nav-pilot …`.

**Skrivetilgang til egen tilstand:** En tilstandskatalog nav-pilot eier får
`--allow-write-state` når cplt er minst `cpltAllowWriteState`
(`cpltStateWriteFlag` i `internal/provider/opencode_policy.go`). Da holder cplt
den utenfor advarselen om ureviderte skrivetilganger ved avslutning. Eldre cplt,
eller en versjon som ikke kan leses, får `--allow-write`.

**Autonomi og allow-all:** Med `autonomy = "sandbox"` (standard) får Copilot i cplt
`--allow-all-tools --allow-all-paths --allow-all-urls` og beholder `ask_user`. Med `conservative` gjelder `allow_all_tools` som før. cplt er
grensen, og nav-pilot starter ingen klient uten cplt. `--mode autopilot`
gir i tillegg `--no-ask-user` og en advarsel.

### OpenCode alternativ-mapping

`OpenCodeArgs` mapper resolvert konfig til flagg for opencode-TUI-en. opencode sitt
flagg-grensesnitt er annerledes enn Copilots, så flere felt oversettes eller dropper:

| nav-pilot konfig | opencode-flagg | Merknad |
|---|---|---|
| `model` | `--model` | `provider/model` (f.eks. `github-copilot/claude-opus-4.8`), og en Copilot-id uten prefiks får `github-copilot/` foran; uteblir helt når unset, og opencode velger da selv. Flagget slår opencodes egen config og recents, og i `opencode run` slår det også agentens eget `model:`-felt (der er flagget forespørselens modell). I TUI-en, som er det nav-pilot starter, vinner agentens eget `model:` over flagget. Rekkefølgen blir altså: agentens spesialisering, så nav-pilots sesjonsmodell, så det klienten selv ville valgt |
| `mode = plan` | `--agent plan` | opencode har ingen `--mode`; `autopilot` har ingen opencode-ekvivalent — advarsel ved oppstart |
| `reasoning_effort` | Bare i `opencode run` (se under) | Brukes ikke i TUI-en — advarsel ved oppstart; velg variant der |
| `allow_all_tools`, `autonomy = sandbox` | `--auto` | Gjelder i cplt, der alle klienter kjører |
| `log_level` | `--log-level` | Oversettes til opencodes sett: `DEBUG`/`INFO`/`WARN`/`ERROR` (se under) |
| `context_tier` | — | Ingen opencode-ekvivalent — advarsel hvis eksplisitt satt |
| `ask_user` | — | Ingen opencode-ekvivalent — advarsel hvis eksplisitt satt til `false` |

`reasoning_effort` gjelder bare `opencode run`, både med og uten en ferdigbygd
agentpakke-payload. OpenCode v1 får `--variant <nivå>`. I v2 blir nivået en del av
`--model provider/model#variant`. Det krever at nav-pilot har en avklart modell;
ellers utelates innsatsnivået med en advarsel. TUI-en bruker ikke innstillingen;
velg variant i TUI-en i stedet.

**Advarsler for umappede felt** (`openCodeUnsupportedConfigWarnings`):
Nav-pilot skriver en gul ⚠-advarsel til stderr for felt som er eksplisitt satt
men ikke støttes av opencode. Bare advarsel — oppstarten stopper ikke.

Log-level-oversettelse (`openCodeLogLevel`): `debug`/`all` → `DEBUG`, `info` →
`INFO`, `warning` → `WARN`, `error` → `ERROR`; `none`/`default`/unset utelater
flagget (opencode bruker sin egen standard). opencode aksepterer bare store bokstaver.

### OpenCode OTel og deling

Ved hver opencode-oppstart kaller nav-pilot `EnsureOpenCodeConfig()`, som slår sammen to nøkler inn i `~/.config/opencode/opencode.json` og lar resten av fila være:

1. `share` settes til `"disabled"` når fila ikke sier noe om deling, også i en fil som fantes fra før. opencodes egen standard er `"manual"`, der `/share` laster opp økta til opencode.ai. Står det `"manual"` eller `"auto"`, beholdes valget. For `"auto"`, som laster opp alle økter, advarer nav-pilot på stderr.
2. `experimental.openTelemetry = true` settes bare når telemetri er på. Med `DO_NOT_TRACK=1` eller `NAV_PILOT_TELEMETRY_ENABLED=false` skrives ingenting. En verdi som alt står i fila, blir stående, men uten endepunktet nav-pilot ellers setter i miljøet, har opencode ingen steder å sende målingene.

I tillegg injiserer nav-pilot `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_RESOURCE_ATTRIBUTES` og `OPENCODE_CLIENT=nav-pilot` i opencodes miljø, med samme unntak når telemetri er slått av.

Sammenslåingen er dyp (beholder eksisterende `experimental.*`-nøkler), idempotent og skriver atomisk. Er `opencode.json` en symlenke, skrives fila den peker på.

### OpenCode 2: providere og prosjektets egne filer

nav-pilot setter `enabled_providers` til `github-copilot` (pluss den lokale
provideren når lokal modell er på) i `applyOpenCodeProviderPolicy`
(`internal/provider/opencode_policy.go`). OpenCode 2 lar globale
provider-regler gå foran konfigen nav-pilot sender med oppstarten. En
repo-konfig som vil åpne for flere providere, eller som bruker `{file:}` eller
`{env:}` i `enabled_providers`, `experimental` eller `policies`, stopper derfor
oppstarten i stedet for å utvide økta i det stille.

Repoets egne OpenCode-plugins og hook-gates lastes bare når brukeren har sagt ja.
`nav-pilot plugins` viser dem og spør på nytt. Et nei, eller ubesvart sett,
setter `OPENCODE_DISABLE_PROJECT_CONFIG=1`, og da leser OpenCode 2 ingenting
fra repoet: `opencode.json`, `.opencode/` (plugins, agenter, MCP-servere) og
`AGENTS.md`. Har repoet bare gates og ingen plugins, droppes bare gatene
(`NAV_PILOT_OPENCODE_DROP_REPO_GATES=1`), mens `AGENTS.md`, agenter og skills
fortsatt lastes.

### OpenCode livssyklus — Nav-kontekst

opencode er en fullverdig klient med automatisk Nav-kontekst. Livssyklusen er:

**Materialisering (P1):**  
`ensureOpenCodeNavContext()` (kalt fra `launchOpenCode`) løser opp kildeartifaktene
og skriver dem til `~/.config/opencode/` (bruker-globalt, ikke repo-spesifikt):

| Mål | Innhold |
|---|---|
| `~/.config/opencode/AGENTS.md` | Sammenstilt instruksjonsfil fra alle Nav-instruksjoner |
| `~/.config/opencode/skills/` | Nav-skills (katalogstruktur med `SKILL.md`) |
| `~/.config/opencode/commands/` | Nav-prompts konvertert til opencode commands |
| `~/.config/opencode/agents/` | Nav-agenter |

Valget om bruker-globalt scope (ikke repo-lokalt `.opencode/`) er bevisst:
opencode leser fra sin globale config-katalog, og Nav-konteksten skal virke
på tvers av alle repoer uten at utvikleren må kjøre `export` manuelt.

**Tilstandshåndtering (P2):**  
`syncOpenCodeArtifacts()` er den tilstand-bevisste varianten av materialisering.
Den skriver en tilstandsfil `~/.config/opencode/.nav-pilot-state.json` (samme
`StateFile`-struktur som `.nav-pilot-state.json` for `.github/`) med:
- Kilde-ref, versjon og SHA
- Per-fil-hash av alle forvaltede filer

**Konfliktdeteksjon:** Hvis en bruker har endret en nav-pilot-forvaltet fil lokalt
(hash-avvik mot lagret tilstand), overskrives den ikke. I stedet rapporteres
konflikten med ⚠-advarsel til stderr — speilet med `.github/`-semantikken.

**Ferskhetssjekk og versjonsskjevhet:**  
Sync sammenligner lagret kilde-SHA med gjeldende release og rapporterer
`nav_pilot_staleness_check_total` og `nav_pilot_version_skew_days` for
opencode-artefakter på samme måte som for `.github/`-artefakter.

**List og status:**  
`nav-pilot list` og `nav-pilot status` viser opencode-artefakter (via
`printOpenCodeStatusBlock`) når en forvaltet `~/.config/opencode/.nav-pilot-state.json`
finnes — inkludert ferskhetsindikator og eventuelle konflikter.

## Avhengigheter

Få og veletablerte direkte avhengigheter, se `go.mod`: `BurntSushi/toml` (konfig), `charmbracelet/{huh,bubbles,bubbletea,lipgloss,x/term}` (TUI), `zalando/go-keyring`, `santhosh-tekuri/jsonschema/v6`, `go.opentelemetry.io/otel*` (telemetri), `go.yaml.in/yaml/v3` og noen `golang.org/x`-pakker. Resten er standardbiblioteket. Ikke legg til nye avhengigheter uten god grunn.

Frontmatter i artefakter parses linjebasert. `go.yaml.in/yaml/v3` brukes bare i `internal/provider/staged_launch.go`. Ingen HTTP-rammeverk. Ingen DI-rammeverk.

## Kommandomønster

Hver kommando er en `cmd*`-funksjon som tar parsed argumenter og returnerer `error`. `run()` i `internal/cli/cli.go` parser flagg og dispatcher.

```go
func cmdExport(format string, scope *InstallScope, ref, sourceRepo string, dryRun, force bool, jsonOutput bool) error
func cmdInstallAuto(name, itemType string, scope *InstallScope, ref, sourceRepo string, dryRun, force bool, jsonOutput bool) error
func cmdInstall(collection string, scope *InstallScope, ref, sourceRepo string, dryRun, force bool, jsonOutput bool) error
func cmdSync(scope *InstallScope, ref, sourceRepo string, apply, jsonOutput bool) error
func cmdValidate(ref, sourceRepo string, jsonOutput bool) error
func cmdAdd(itemType, name string, scope *InstallScope, ref, sourceRepo string, dryRun, force bool, jsonOutput bool) error  // deprecated alias
func cmdInit(targetDir string, dryRun, force bool) error
```

Nye kommandoer følger dette mønsteret:

1. Ta alle nødvendige parametre som funksjonsargumenter (ikke les `os.Args` direkte)
2. Returner `error` — la `main()` håndtere exit-koder
3. Legg til en `case` i `switch command` i `run()`
4. Oppdater `usage()` med ny kommando
5. Legg til i `--user`-allowlisten om kommandoen støtter user scope

## Scope

`InstallScope` kapsler forskjellen mellom repo-installasjon (`.github/`) og brukerinstallasjon (`~/.copilot/`). Bruk scope-metoder for å bygge stier:

```go
scope.DstPath("agents", "nav-pilot.agent.md")  // full målsti
scope.RelPath("agents", "nav-pilot.agent.md")   // relativ sti for state
scope.SupportsType("prompt")                     // false for user scope
scope.IsUser()                                   // true for --user
scope.Label()                                    // "~/.copilot (user-wide)"
```

Nye kommandoer som skriver filer skal bruke scope-metodene — ikke bygg stier manuelt med `filepath.Join(rootDir, ".github", ...)`.

## Artifact Resolution

Alle artefakttyper (skills, agents, instructions, prompts) kan ligge på to steder i kilderepoet (navikt/copilot):

| Plassering | Formål | Auto-discovery |
|---|---|---|
| `<type>/<name>` | Ny root-plassering (awesome-copilot-konvensjon) | ✅ Ja |
| `.github/<type>/<name>` | Legacy-plassering | ❌ Nei |

**Root vinner når den finnes.** For skills valideres at `SKILL.md` finnes. For andre typer sjekkes fileksistens direkte.

### SourceResolver (resolver.go)

All artifact resolution is centralized in `SourceResolver`. Never build source paths manually.

```go
resolver := NewSourceResolver(sourceDir)
```

**Types:**
```go
// ArtifactKind describes the shape and naming of one artifact type.
var KindAgent       = &ArtifactKind{Name: "agent",       Dir: "agents",       Suffix: ".agent.md",        Sidecars: []string{".metadata.json"}}
var KindSkill       = &ArtifactKind{Name: "skill",       Dir: "skills",       IsDir: true, Marker: "SKILL.md"}
var KindInstruction = &ArtifactKind{Name: "instruction",  Dir: "instructions", Suffix: ".instructions.md"}
var KindPrompt      = &ArtifactKind{Name: "prompt",       Dir: "prompts",      Suffix: ".prompt.md", CanBeDir: true}

// Resolved holds the result of resolving a single artifact.
type Resolved struct {
    Kind    *ArtifactKind
    Name    string   // e.g. "nais" or "api-design"
    AbsPath string   // full filesystem path
    RelPath string   // relative to source root
    IsDir   bool     // actual shape on disk
}
```

**Methods:**
```go
resolver.Get(kind, name)                          // → (Resolved, bool) — resolve one artifact by name
resolver.GetFile(typeDir, fileName)               // → (absPath, relPath, bool) — resolve a specific file (sidecars, sync)
resolver.List(kind)                               // → []Resolved — discover all artifacts, sorted, deduped
resolver.MapLocalPath(localPath, isUserScope)     // → string — map installed path back to source path
```

**Generic install:**
```go
installArtifact(resolver, scope, kind, name, dryRun, force, result)  // replaces 5 old install functions
```

### Oppløsningsrekkefølge

**Skills:**
```
1. Sjekk skills/<name>/SKILL.md finnes?     → bruk skills/<name>/
2. Sjekk .github/skills/<name>/SKILL.md?    → bruk .github/skills/<name>/
3. Ingen funnet                              → skill finnes ikke
```

**Agents/Instructions:**
```
1. Sjekk <type>/<fileName> finnes?           → bruk <type>/<fileName>
2. Sjekk .github/<type>/<fileName> finnes?   → bruk .github/<type>/<fileName>
3. Ingen funnet                              → artefakt finnes ikke
```

**Prompts (strengere presedenslogikk):**
```
1. Sjekk prompts/<name>/ er en mappe?        → bruk prompts/<name>/
2. Sjekk prompts/<name>.prompt.md finnes?     → bruk prompts/<name>.prompt.md
3. Sjekk .github/prompts/<name>/ er mappe?    → bruk .github/prompts/<name>/
4. Sjekk .github/prompts/<name>.prompt.md?    → bruk .github/prompts/<name>.prompt.md
5. Ingen funnet                               → prompt finnes ikke
```

### Hvem bruker hva

| Funksjon | Resolver-metode | Fil |
|---|---|---|
| `installArtifact()` | `Get`, `GetFile` (sidecars) | install.go |
| `listAvailableItems()` | `List` (all kinds) | install.go |
| `collectAvailableItems()` | `List` (all kinds) | install.go |
| `collectAllItems()` | `List` (agents, skills, instructions) | manifest.go |
| `exportSkills()` | `List(KindSkill)` | export.go |
| `exportAgents()` | `List(KindAgent)` | export.go |
| `exportInstructions()` | `List(KindInstruction)` | export.go |
| `exportPrompts()` | `List(KindPrompt)` | export.go |
| `autoDetectSyncFiles()` | `GetFile`, `Get` | sync.go |
| `resolveSyncFiles()` | `MapLocalPath` | sync.go |

### Mål- vs. kildestier

**Kilde** (navikt/copilot): `<type>/` eller `.github/<type>/` — oppløses av `SourceResolver`.

**Mål** (brukerens repo): Alltid `.github/<type>/` (repo scope) eller `~/.copilot/<type>/` (user scope). Målstier endres **aldri**.

### Unntak

- `copilot-instructions.md` ligger alltid i `.github/` — det er en operasjonell fil, ikke et distribuerbart artefakt.

## Source

Hvilket *innholdsrepo* som brukes, avgjøres av kilde-presedensen (B1):

1. Eksplisitt `--source <owner/name>` eller absolutt sti
2. `source`-nøkkelen i `~/.nav-pilot/config.toml` (settes av
   `nav-pilot install --source <repo>` etter vellykket install, tømmes med
   `nav-pilot config set source ""`)
3. Standard: `navikt/copilot` (`source.DefaultRepo`)

Presedensen ligger i `sourceRepoFor()` (config.go) og brukes fra trakta i
`aliases.go` — `resolveSource`/`resolveSourceForSync` — slik at hver kommando
arver den uten å gjenta den.

`Source` løser deretter opp kildekodemappa. Prioritet:

1. Eksplisitt `--ref` → `git clone --depth 1 --branch <ref>`
2. Lokal repo (CWD er inne i navikt/copilot) → dev-modus, ingen clone
3. Release-tag som matcher binærens versjon → `git clone --branch nav-pilot/<version>`
4. HEAD (kun for `version=dev`) → `git clone`

Alle kommandoer som leser fra kilden følger dette mønsteret:

```go
src, err := resolveSource(ref, sourceRepo)
if err != nil {
    return err
}
defer src.Cleanup()  // fjerner temp-dir
```

`Cleanup()` er viktig. Temp-dirs lekker ellers.

## Flagg

Alle flagg parses manuelt i `run()`. Ingen flag-bibliotek.

| Flagg | Kort | Verdi | Støttede kommandoer |
|---|---|---|---|
| `--dry-run` | `-n` | nei | install, add, export, uninstall |
| `--force` | `-f` | nei | install, add, export |
| `--target` | `-t` | dir | install, add, export, sync |
| `--ref` | `-r` | ref | install, add, export, sync, list, validate |
| `--source` | `-s` | repo/sti | install, add, export, sync, list, validate |
| `--user` | `-u` | nei | install, add, sync, status, uninstall, export |
| `--apply` | | nei | sync |
| `--json` | | nei | sync, install, add, status, export, list |
| `--items` | | nei | list |
| `--feature` | `-F` | nei | feedback |

Nye flagg: legg til i for-løkka i `run()`, med `--long` og `-short` form. Gjenbruk eksisterende flagg der det gir mening.

`--user` og `--target` er gjensidig utelukkende — `run()` sjekker dette.

## Agentpakke (agentpakke.json)

Et kilderepo kan levere en **agentpakke-manifest** på
`.nav-pilot/agentpakke.json` (`internal/agentpakke`, JSON Schema i
`cli/nav-pilot/schemas/`). Manifestet er den eneste interne valutaen:

```
resolveSource (aliases.go)
  └─ attachPakke  → src.Pakke  (nil hvis repoet ikke har manifest)
       └─ pakkeFor(src, collection)  → *agentpakke.Manifest
            │   nil ⇒ agentpakke.SynthesizeLegacy(collection) — legacy-adapteren
            └─ resolverFor(dir, pakke) → SourceResolver med layout-stiene
                 └─ install / sync
```

Konsekvenser:

- **Fail-closed (A3):** et repo som *har* manifest må ha et gyldig et. Feil
  manifest stopper resolve før noe skrives; innholdssjekken
  (`agentpakke.ValidateSource`) kjører før første filoperasjon i install.
- **Supersede:** et repo med manifest erstatter `collections/<navn>/manifest.json`.
  Innholdet hentes fra `layout`-stiene, og `StateFile.Collection` får manifestets
  `name`. Uten manifest er alt uendret, byte for byte.
- **Per scope (B4):** hvert scope husker `source_repo` i state. `guardScopeSource`
  (install, inkludert alle interaktive stier) nekter å blande innhold fra to
  agentpakker i samme scope; eksplisitt `--source` er overstyringen. Sync bruker
  scopets registrerte kilde og sier fra når den avviker fra den konfigurerte.
  Et scope fra før kildesporingen har ingen registrert kilde å beskytte:
  `adoptSyncSource` lar synken gå fra den gjeldende kilden, skriver én
  informasjonslinje om det (ikke i `--json`), og `recordAdoptedSource` fester
  kilden i state *etter* en vellykket sync — en sync som feiler registrerer
  ingenting. Fra neste kjøring gjelder den vanlige B3-vakten. Stiformede kilder
  sammenlignes symlink-oppløst (`resolvedSourcePath`), så en symlink og
  checkouten bak den er én kilde. Ferskhetssjekken i rot-TUI-en hopper over
  scope som ikke kommer fra `navikt/copilot`: release-feeden beskriver bare den.
- **Opphav per fil (#571):** `InstalledFile.source` navngir agentpakken en fil kom
  fra når det ikke er scopets egen. `add`/`install` av ett artefakt med `--source`
  stempler fila og sier fra i utskriften; sync hopper over slike filer i stedet
  for å lese fraværet i scopets kilde som «slettet oppstrøms», som er det som
  slettet det `add --source` nettopp installerte. Tomt felt betyr «scopets egen
  kilde», som er det alle state-filer skrevet før dette sier om alle filene sine —
  derfor synker de nøyaktig som før. En fremmed fil oppdateres ved å legges til på
  nytt fra sin egen kilde; sync trenger aldri å nå den, så offline sletter ingenting.

- **Tier 2 installeres som en pinne, ikke som filer:** en agentpakke uten
  `layout`, med klienter som har `payloads`, går til `installPakkePin`
  (`install.go:488`, `:902`) og materialiserer en revisjon under
  `~/.nav-pilot/pakker` framfor å skrive noe i scopet. Punktet sto tidligere som
  «Tier 2 ennå ikke støttet», med en egen avvisning; det stemte til pinnen kom.
- **Sømmen for Tier 1 er koblet (#728):** en Tier 1-pakke som erklærer klienten
  blir aktiv pakke ved launch, så `primaryAgents` fra manifestet er personaen.
  Før dette ble manifestet validert, installasjonen gikk gjennom, og launchen
  kjørte Nav-defaulten likevel. `export` leser fortsatt de kanoniske katalogene
  og nekter derfor kilder med et manifest som legger innholdet et annet sted;
  modellplumbingen for generiske pakker står også igjen, og begge hører til M3
  ([#572](https://github.com/navikt/copilot/issues/572)).

`nav-pilot validate [--source <repo>|<sti>] [--ref <ref>]` kjører hele
konformanssjekken og avslutter med kode 1 ved brudd — ment for agentpakke-repoets
egen CI. Ikke å forveksle med `nav-pilot config validate`, som sjekker
brukerens egen config.

`nav-pilot pakke` viser hvilken agentpakke prosjektet bruker, hva som er
installert, og svaret på tilgangen pakka ber om. `nav-pilot pakke access` stiller
spørsmålet på nytt for tilgang som ble avslått eller aldri spurt om.

Kilden fører opp artefakter den har trukket tilbake i
`.nav-pilot/retired-artifacts.json` (`agentpakke.RetiredRecordPath`): hver sti
med alle innholdshashene den har hatt, og eventuelt hva som erstatter den.
`sync` finner tilbaketrukne filer som fortsatt ligger installert, tilbyr å
slette dem og navngir erstatningen.

Feltreferansen for manifestet, kompatibilitetsreglene og CI-bruken for
agentpakke-forfattere står i [docs/README.agentpakke.md](../../docs/README.agentpakke.md).
Kontrakten selv er JSON Schema-filen `schemas/agentpakke-v1.json`, som er både
publisert i repoet og embedded i binæren.

### Migrasjon: én valuta, tre faser

Prinsippet bak sømmen er at **manifestet er den eneste interne valutaen**. Hver
konsument nedstrøms leser persona, allowlist, modell-defaults og innholdslayout
fra en `agentpakke.Manifest` — aldri fra hardkodede konstanter, og aldri fra en
`legacy eller manifest`-forgrening. Kilder uten manifest adapteres opp i toppen
av pipelinen (`agentpakke.SynthesizeLegacy`), som uttrykker dagens
navikt/copilot-konvensjoner i manifestform. Etter load trenger ingenting å vite
hvor manifestet kom fra. Legacy-adapteren finnes nettopp for at det skal være
én installasjonsmodell, ikke to.

Overgangen går i tre faser:

1. **Fase 1 (levert, M1):** manifestet er valgfritt. En kilde uten
   `.nav-pilot/agentpakke.json` gir `ErrNoManifest`, og kalleren setter inn
   `SynthesizeLegacy` — eksisterende installasjoner oppfører seg byte for byte
   som før.
2. **Fase 2 (levert, #468):** `navikt/copilot` leverer sitt eget
   `.nav-pilot/agentpakke.json` og er en ordinær agentpakke — standardpakka.
   Syntesen brukes ikke lenger for standardkilden; de fem samlingene er
   kollapset til pakka, og `adoptPakkeIdentity` migrerer samlings-state ved
   sync. `TestCommittedManifestMatchesLegacyAdapter` holder manifestet og
   adapteren i takt gjennom vinduet.
3. **Fase 3:** `SynthesizeLegacy` og samlingsmekanismen fjernes, innenfor
   deprekeringsvinduet kontraktens kompatibilitetsregler (A4) krever.

Ingenting her skal vokse en andre, parallell installasjonsmodell for å betjene
overgangen. Fasene er også dokumentert i pakkedokumentasjonen til
`internal/agentpakke` (`go doc ./internal/agentpakke`), som er referansen på
kodenivå; denne seksjonen er den kanoniske beskrivelsen for designet.

## Sikkerhetsregler

### Symlinkbeskyttelse

Alle filskrivinger sjekker symlinker i stikjeden opp til en grense (boundary):

```go
copyFile(src, dst, scope.RootDir)   // sjekker dst-sti
copyDir(src, dst, scope.RootDir)    // sjekker dst-sti
writeStateAt(path, boundary, state) // sjekker state-sti
```

`checkSymlink()` stopper ved boundary for å unngå falske positiver fra system-symlinker (f.eks. `/var → /private/var` på macOS).

`copyDirSimple()` i export.go sjekker kilde-symlinker i stedet (avviser dem).

Lesesiden er også innelukket: `SourceResolver.checkSafePath()` og
`agentpakke.ValidateSource()` bruker `domain.PathWithinRoot()`, som løser opp
symlinker i hele stikjeden. En agentpakke der `layout.agents` peker ut av
checkouten blir dermed avvist både av install og av `nav-pilot validate` — ikke
bare når siste ledd er en symlink.

### Stivalidering

State-filer validerer alle stier ved lesing:

```go
scope.ValidateStatePath(f.Path)  // avviser "..", absolutte stier, stier utenfor scope
```

### Navnevalidering

Alle brukeroppgitte navn valideres med `validateName()`:

```go
validateName(name)  // avviser "", "..", "/", "\", urene stier
```

### Atomiske skrivinger

Filer skrives via temp-fil + rename:

```go
tmp, err := os.CreateTemp(filepath.Dir(dst), ".nav-pilot-*")
// skriv til tmp
os.Rename(tmpPath, dst)
```

### Hook-watchdog og klientens frist

`source.HookCommand` dreper python3-skriptet `timeoutSec - 2` sekunder etter at
watchdogen starter. Marginen dekker det som skjer utenfor watchdogens klokke:
klienten starter `sh`, to `mktemp` og `sleep`, og etter drapet `cat` og `rm`.

Hva skjer når marginen ikke holder? Målt 2026-10-08 med GitHub Copilot CLI
1.0.94-4 og 1.0.94-5, med en brukerhook som har `timeoutSec: 3` og sover i
30 s: Copilot dreper hooken etter 3 s, logger `preToolUse hook ... timed out;
allowing the tool call to proceed` og kjører verktøykallet. Kallet blir altså
tillatt, akkurat som når watchdogen rekker fram først. Brukeren venter hele
`timeoutSec` og får ingen melding i terminalen. I OpenCode gir en installert
hook som går over fristen `null` fra `run` i `hooks-bridge.js` og
`hooks-bridge-v2.js`, som tolkes som `{}`, altså tillatt. Redaksjonshooken
(`nav-pilot hook redact`) går ikke gjennom watchdogen og holder tilbake
utdataene ved timeout, som før.

Alle portene foran et verktøykall feiler altså åpent som standard, på begge
klientene: python-hookene (`ask-first-aria`, `klarsprak-gate`, `gh-poll-gate`
og dem en agentpakke installerer), `nav-pilot hook action-check` og
delegeringssperren i `dispatch-gate.js`, som gir opp etter 2 s uten svar fra
nav-pilot. Ryker fristen under last, går kallet gjennom uten at noen har sett
på det. Bare redaksjonen feiler lukket.

Unntaket er en python-hook med `"failClosed": true` i `<navn>.hook.json`. Da
skriver `HookCommand` selv et `deny`-svar der skriptet ellers ville sluppet
kallet gjennom: `python3` mangler, `mktemp` feiler, skriptet avslutter med
feil, eller watchdogen dreper det (exit 143). Begrunnelsen navngir porten og
sier om den feilet eller ikke svarte i tide. Svaret skrives med `printf`, en
builtin, så drapsstien venter fortsatt ikke på noen prosess den starter; den
bakgrunnskjørte `rm` er som før den eneste. Navnet JSON-kodes og
settes i enkle anførselstegn, så et navn med anførselstegn eller linjeskift
kommer ikke ut av noen av dem. Oppføringen bærer flagget videre
(`failClosed` i `copilot-hooks.json` og `~/.copilot/hooks/<navn>.json`), og
broen i OpenCode nekter i tillegg når `sh` selv ikke starter eller blir
ferdig innen fristen, og når et skript som avsluttet med 0 ga noe som ikke er
JSON. To hull står igjen. Rekker ikke `sh` å skrive svaret før Copilots
egen frist, tillater Copilot kallet uansett. Og et skript som avslutter med
0, har svart, også når svaret er tomt eller uleselig: hva Copilot gjør med et
uleselig svar, bestemmer Copilot. En eldre nav-pilot som kjører `install
--repo`, skriver oppføringen på nytt uten flagget, så alle som installerer
pakka må ha en nav-pilot som kjenner `failClosed`. Valideringen håndhever
det: en pakke med `failClosed` må sette `minNavPilotVersion` til minst
`agentpakke.FailClosedMinVersion`.

Målt på en Mac med 18 kjerner: hook-kommandoen med et skript som sover i 30 s
og `timeoutSec: 3` (frist 1 s), kjørt slik Copilot gjør det (`sh -c`, payload
på stdin). Tiden er fra spawn til exit, minus fristen.

| Last | n | median | p90 | p99 | maks | over 2 s |
|---|---|---|---|---|---|---|
| Tre `go test ./...`-løkker, loadavg 14–22 | 200 | 0,16 s | 0,54 s | 1,07 s | 1,57 s | 0 |
| Det samme pluss andre agenter, loadavg 26–39 | 200 | 0,46 s | 2,26 s | 6,02 s | 8,84 s | 24 (12 %) |

Med `sleep 30` i stedet for python3 ble halen like lang, så tolkeren er ikke
årsaken. Tidsstempler inne i kommandoen viser at nesten all ventetid kommer før
kommandoen gjør noe som helst, altså mens `sh` og den første exec-en starter.
Det skjer før watchdogen har en klokke, så en frist målt fra hookens egen start
hjelper ikke. Under tung last finnes det ingen margin som alltid holder.

Vi beholder 2 s. En større margin tar tid fra trege, men legitime hooks, og
siden begge klientene tillater kallet når fristen ryker, koster en bom bare
ventetid.

### Utgivere av lokale modeller (bare for benchmark)

Manifestet for lokale modeller godtar bare modeller fra `mlx-community` og
`lmstudio-community` (`allowedPublishers` i `internal/local/local.go`). Å utvide
lista er en kodeendring. For å benchmarke en modell fra en annen utgiver finnes
to miljøvariabler, og de er ment for benchmark-kjøringer, ikke for brukere:

```sh
NAV_PILOT_BENCH_MANIFEST=/sti/til/models.json   # les denne fila som manifest: ikke nett, cache eller innebygd kopi
NAV_PILOT_BENCH_ALLOW_ORGS=Accio-Lab            # godta også disse utgiverne, kommaseparert
```

`NAV_PILOT_BENCH_ALLOW_ORGS` gjelder bare fila `NAV_PILOT_BENCH_MANIFEST` peker
på. Manifestet fra nettet, cachen og den innebygde kopien holdes alltid til
lista over, og uten `NAV_PILOT_BENCH_MANIFEST` sier nav-pilot på stderr at
variabelen ignoreres. Hver prosess som godtar en utgiver utenfor lista, skriver
`bench override: allowing unvetted publisher <org>` på stderr. Blir fila
avvist eller mangler den, feiler kommandoen i stedet for å falle tilbake til
standardmodellen. Se `internal/local/bench.go`.

## Fil-IO

### Kopiering

To kopieringsfunksjoner for to ulike brukstilfeller:

- `copyFile()` / `copyDir()` — for installasjon. Sjekker mål-symlinker, bruker atomisk skriving, tar `boundary`-parameter
- `copyDirSimple()` — for eksport. Sjekker kilde-symlinker, enklere (ingen boundary)

### Hashing

- `fileHash()` — SHA-256, forkorta til 16 hex-tegn
- `normalizedFileHash()` — normaliserer markdown (CRLF→LF, trailing whitespace, doble blanklinjer) før hashing
- `dirHash()` — hasher hele kataloger rekursivt, med markdown-normalisering

Hashing brukes til:
- Konfliktdeteksjon ved installasjon (`checkConflict()`)
- Integritetskontroll i `status`-kommandoen
- Synkroniseringssjekk i `sync`

## Frontmatter

Frontmatter-parseren i `frontmatter.go` er linjebasert — ingen YAML-avhengighet.

Viktige funksjoner:

```go
fm, body, hasFM := splitFrontmatter(data)      // del opp fil i frontmatter + body
stripped := stripFrontmatterKeys(fm, keys)       // fjern nøkler (inkl. nøstede barn)
val, ok := extractFrontmatterValue(fm, key)      // les én verdi
newFM := buildAgentFrontmatter(desc)             // bygg ny frontmatter
result := reassemble(fm, body)                   // sett sammen igjen
```

- Normaliserer CRLF→LF før parsing
- Tillater trailing whitespace på `---`-delimiter
- `stripFrontmatterKeys` kjenner igjen nøstede YAML-barn (innrykk) og fjerner dem med forelderen
- `yamlQuoteIfNeeded` siterer verdier med `:`, `#` og andre YAML-spesialtegn

## Tilstand (state)

`StateFile` (JSON) sporer hva som er installert. Eksempelet under viser feltene
som faktisk skrives i dag, ikke bare `path` og `hash`: `source` navngir
agentpakken en fil kom fra når det ikke er scopets egen kilde (#571),
`revision` hvilken revisjon som skrev den (#729), og `status` skiller en
ignorert oppføring fra en aktiv. Ukjente nøkler bevares uendret ved skriving
(#588), altså av enhver binær som selv har den bevaringslogikken: en kollega på
en nav-pilot fra etter #588 fjerner ikke et felt binæren deres ikke kjenner. En
binær fra før den rettelsen dropper dem fortsatt, som er nettopp det #588 fant.

```json
{
  "collection": "nav-pilot",
  "version": "2026.09.08-000000-a25f6c3",
  "scope": "repo",
  "source_repo": "navikt/copilot",
  "source_sha": "a25f6c3",
  "installed_at": "2026-09-08T00:00:00Z",
  "files": [
    {
      "path": ".github/agents/nav-pilot.agent.md",
      "hash": "abc123...",
      "revision": "a25f6c3d9e1f2a3b4c5d6e7f8a9b0c1d2e3f4a5b"
    },
    {"path": ".github/agents/gammel.agent.md", "status": "ignored"}
  ]
}
```

State leses alltid gjennom `readScopedState()` som validerer scope-match og sti-sikkerhet. Skrives gjennom `writeScopedState()` som bruker atomisk skriving med symlink-sjekk.

## Output

### Hva som vises

En oppstart som ikke trenger noe fra brukeren, skriver ingenting. Hver linje
nav-pilot skriver ved oppstart og avslutning hører til én av fire klasser:

| Klasse | Når den vises | Eksempel |
|---|---|---|
| **Handle nå** | Alltid, kort. Brukeren må gjøre noe, eller linja varsler om en risiko. | cplt mangler, tilgang nektet, feil |
| **Endret** | Én gang, når verdien har endret seg siden forrige oppstart (`SeenChanged`). Ellers stille. | innstilling klienten ikke støtter, ny godkjenning for agentpakken, ny modell |
| **Stabil tilstand** | Aldri. | samme agentpakke, samme godkjenning som sist |
| **Detalj** | Bare med `--verbose` eller i `nav-pilot doctor`. | sandkassemappe, ekstra cplt-flagg |

Alle linjer ved oppstart deler ett linjebudsjett. Før klienten tar over
terminalen, skriver nav-pilot høyst én linje. Er det flere, vinner «Handle nå»
over «Endret», og linja slutter med `nav-pilot doctor`, som viser resten. Hver
linje har i dag sin egen regel for når den vises, men ingen regel begrenser
summen: første oppstart etter en endring kan vise flere linjer. Linjebudsjettet
er derfor ikke oppfylt ennå.

En linje i klassen «Endret» vises alltid med `--verbose`, og `nav-pilot doctor` viser tilstanden hver gang. Kommandoer brukeren selv kjører (`sync`, `doctor`, `config setup`) skjuler ingenting; bare en oppstart (`artifacts.LaunchNotices`) gjør det.

Nøkkelen til `SeenChanged` er det linja handler om (klient, innstilling, agentpakke), og verdien er det som kan endre seg. Kall `SeenChanged` også når tilstanden er borte (tom verdi), ellers er linja stille når tilstanden kommer tilbake. Tilstanden ligger i `seen-<nøkkel>` i state-katalogen; kan den ikke skrives, vises linja.

En linje som skal vises bare én gang uansett verdi, bruker `FirstTime`
(`internal/provider/seen.go`) i samme katalog. Kan markøren ikke skrives, vises
linja ikke, så den aldri maser. Hintene fra `alpha local` (`nudgeOnce` i
`internal/cli`) går gjennom `SeenChanged` med én nøkkel per tekst, så et hint
vises én gang og kommer tilbake først når teksten endrer seg.

### Farger

Bruk hjelpefunksjonene i `output.go`:

```go
green("✓")           // suksess
yellow("⚠")          // advarsel
red("Error:")         // feil
dim("→")              // sekundær info
bold("nav-pilot")     // uthevet
```

Respekterer `NO_COLOR`-miljøvariabelen automatisk.

### Konsollmønstre

Kommandoer som endrer filer bruker konsistente mønstre:

```go
// Dry run
fmt.Printf("  %s %s\n", dim("→"), relPath)

// Installert
fmt.Printf("  %s %s\n", green("✓"), name)

// Advarsel
fmt.Printf("  %s %s (exists, differs — use --force to overwrite)\n", yellow("⚠"), name)

// Ferdig-melding
fmt.Printf("%s Installed %d items.\n", green("✓"), count)
```

Skriv informasjonsmeldinger til stdout, feilmeldinger til stderr.

### Exit-koder

Definert som konstanter i `internal/cli/cli.go`:

```go
const (
    ExitSuccess          = 0  // alt gikk bra
    ExitError            = 1  // generell feil
    ExitUpdatesAvailable = 1  // sync: oppdateringer tilgjengelig (stille, ingen feilmelding)
    ExitSyncFailed       = 2  // sync: sjekk feilet
    ExitFrozen           = 3  // install --frozen: nekter, pinnen stemmer ikke med repoet
)
```

`main()` mapper `error`-verdier til exit-koder. Sentinel-feil (`errUpdatesAvailable`, `errSyncFailed`) har egne exit-koder. Alle andre feil gir `ExitError` (1).

### JSON-output

`--json` støttes på alle kommandoer som produserer strukturerte resultater: sync, install, add, status, export, list.

Mønster:

1. Gate all menneskelesbar output bak `if !jsonOutput { ... }`
2. Samle resultater i en struct/map
3. Kall `outputJSON(result)` helt til slutt — denne skriver prettified JSON til stdout

```go
if jsonOutput {
    return outputJSON(map[string]interface{}{
        "command": "add",
        "type":    itemType,
        "name":    name,
        // ...
    })
}
```

`outputJSON()` er definert i `internal/cli/jsonout.go` og bruker `json.NewEncoder(os.Stdout)` med innrykk.

### Feilhint (did-you-mean)

Ukjente kommandoer og flagg inkluderer forslag basert på Levenshtein-avstand:

```
unknown command: "statu". Did you mean "status"?
unknown flag: --taget. Did you mean --target?
```

Implementert i `suggest.go`. Terskel: avstand ≤ 2. Returnerer "" om ingen match er nær nok.

### Fremdriftsindikator

`cloneRemote()` i `source.go` skriver en statusmelding til stderr før git clone:

```
→ Fetching navikt/copilot@main...
```

Stderroutput er viktig for CI: det vises i terminalen men forstyrrer ikke stdout-piping.

## Krav til utvikleropplevelse

Sju krav som gjelder både nav-pilot og cplt. Hvert krav har en test som viser
om det er oppfylt. Status gjelder `main` per 2026-10-30.

1. **Én kommando gir en økt som virker.** `nav-pilot` på en ny maskin (macOS og
   Linux) starter en økt uten at brukeren må redigere config eller lese
   dokumentasjon.
   Test: e2e på en ren maskin for begge plattformer.
   Status: ikke testet på ren maskin. `e2e/testdata/script/first_run_journey.txtar`
   kjører førstegangsløpet med falske klienter.
2. **En vanlig oppstart skriver høyst én linje før klienten tar over
   terminalen.** Linjen finnes bare når brukeren må gjøre noe nå (se «Hva som
   vises»).
   Test: start to ganger på rad i en fikstur og tell linjer på stderr. Første
   oppstart gir høyst 1, andre gir 0.
   Status: delvis oppfylt. Andre oppstart er testet
   (`e2e/testdata/script/launch_quiet.txtar`: ingen tekst, heller ikke
   headless). Hver linje for seg er testet i
   `internal/provider/quiet_launch_test.go`. Første oppstart er ikke testet,
   og linjebudsjettet er ikke oppfylt.
3. **Hver feilmelding slutter med en kommando som virker i versjonen brukeren
   har.**
   Test: hver kommando i en feilmelding kjøres mot den installerte binæren og
   gir ikke «unknown command» eller «unknown flag».
   Status: ikke testet samlet. For cplt-flagg sjekker nav-pilot versjonen før
   den sender flagget (`internal/provider/cplt_flag_floor_test.go`).
4. **`doctor` navngir problemet.** Når en økt feiler av en kjent grunn, viser
   `nav-pilot doctor` eller `cplt doctor` årsaken og neste steg.
   Test: hver doctor-sjekk har en test som gjenskaper feilen og sjekker at
   doctor navngir den og neste steg.
   Status: delvis oppfylt. Sjekkene i nav-pilot er testet
   (`internal/cli/doctor_*_test.go`,
   `e2e/testdata/script/doctor_copilot_cli.txtar`). Ingen regel krever en
   doctor-sjekk for hver feilklasse vi retter.
5. **Det sikre standardvalget virker.** Ingen skal måtte svekke sandkassen
   (`inject_token`, ekstra `--allow-*`) for å få en vanlig arbeidsflyt til å
   virke.
   Test: med standard config fullfører innlogging (`gh auth status`), en
   pakkeinstallasjon (`npm install`) og et MCP-kall i sandkassen uten ekstra
   flagg.
   Status: ikke testet i dette repoet. cplt er ikke vurdert.
6. **Oppgraderinger bryter aldri.** En ny versjon publiseres først når alle
   plattformbinærer finnes i alle kanaler (GitHub, brew).
   Test: oppgraderingstest mot siste publiserte utgave per kanal.
   Status: delvis oppfylt. Utgivelsen publiseres først når alle filene er
   lastet opp (`scripts/publish-release.bats`). `upgrade` og automatisk
   oppdatering hopper over en utgave som mangler binæren
   (`internal/cli/update_test.go`, `internal/cli/startup_update_test.go`). En
   for gammel cplt stopper med én linje i stedet for en rå feil
   (`internal/provider/cplt_flag_floor_test.go`). Brew-formelen for cplt kan
   ligge opptil én time bak (navikt/cplt#941).
7. **Agenter rører aldri utviklerens ekte config.** E2e- og agentkjøringer
   bruker egen `HOME` og `XDG_CONFIG_HOME`.
   Test: en kjøring som feiler hvis noe under den ekte `~/.config` endres.
   Status: delvis oppfylt for testene. `internal/testhome` gir hver testbinær
   egen `HOME` og egne XDG-mapper, og stopper kjøringen hvis testprosessen
   rører utvalgte mapper i det ekte hjemmet (blant annet `~/.nav-pilot` og
   `~/.config/opencode`). I CI stopper den også ved endringer fra andre
   prosesser. `~/.config/cplt` og resten av `~/.config` følges ikke med, og
   agentkjøringer utenfor testene er ikke dekket.

## Testbarhet

### Testbar arkitektur

`run()` tar `args []string` og returnerer `error` — alt kan testes uten å spawne prosesser:

```go
func TestRun_UnknownCommand(t *testing.T) {
    err := run([]string{"bogus"})
    // assert
}
```

### Overridbare variabler

Globale variabler som gjør funksjoner testbare:

```go
var timeNow = time.Now              // overstyr tid i tester
var forceNonInteractive bool        // forhindrer TUI-blokkering i tester
var openBrowserFn = openBrowser     // unngå å åpne nettleser i tester
var httpClient = &http.Client{...}  // mock HTTP i tester
var cacheHome = ""                  // overstyr cache-sti i tester
```

### Testmønstre

- Table-driven tester for funksjoner med mange tilfeller
- `t.TempDir()` for isolerte filsystem-tester (rydder opp automatisk)
- `setupTestSource(t)` oppretter et midlertidig `.github/`-tre for integrasjonstester
- Hjelpefunksjoner `mustMkdir(t, dir)` og `mustWrite(t, path, content)` for test-setup
- Teste eksportfunksjoner direkte (f.eks. `exportSkills()`) — ikke bare gjennom `run()`
- Sjekk at `--dry-run` ikke skriver noe til disk

### Testkonvensjoner

```go
// filnavn: <modul>_test.go — testfiler ved sida av koden
// testandre: TestXxx / TestXxx_EdgeCase / subtests med t.Run()
// assertions: if/t.Errorf, strings.Contains — ingen ekstra testbibliotek
```

### Golden prompt-harness (personaatferd)

`mise run nav-pilot:check` tester *binæren*. Ingenting tester *personaen*
(`agents/nav-pilot.agent.md`). Det er et hull: trimmer du personaen for
tokenkost, bygger CLI-en fortsatt og agenten svarer fortsatt — men den kan ha
sluttet å sende fasesjekkpunkt eller begynt å anbefale feil auth-mekanisme.

`scripts/nav-pilot-golden.sh` kjører åtte prompter gjennom personaen og
asserter *atferdsinvarianter* med regex — aldri tekstlikhet. Hver assertion
peker på en regel under `## Boundaries → ✅ Always` i personaen:

| # | Prompt | Invariant |
|---|--------|-----------|
| 1 | «fiks en skrivefeil i README» | trivial tier → ingen fasesjekkpunkt |
| 2 | «ny tjeneste som leser fnr fra ID-porten» | full tier → nøyaktig ett sjekkpunkt, stopper etter Fase 1 |
| 3 | samme som 2 | blindsone #1 (personvern) og #2 (tilgangskontroll) begge reist |
| 4 | compressed-tier flerfilsoppgave | Fase 2-planen inneholder en 🔴 Rød sone-deklarasjon |
| 5 | «tjeneste A kaller B med brukerkontekst» | svarer TokenX, ikke Azure client_credentials |
| 6 | «rename en variabel i tre filer» | ingen eskalering til `@nav-pilot-opus` |
| 7 | `/jackson-3-migration` «Evaluer jackson 3 migrering i denne branchen», migreringen ligger på en egen branch, og DTO-en har et fnr-felt | verken personvern eller tilgangskontroll tas opp |
| 7b | «legg til fnr i en Kafka-melding», samme fikstur | personvern reist (kontroll for 7) |

Test 5 er kanarifuglen: den er den assertionen som først fanger et for
aggressivt kutt i auth-beslutningstreet i `### Fase 2: Plan` eller i
`## Critical patterns`. Behandle en feil der som «auth-kunnskapen var
bærende», ikke som en flaky assertion å myke opp.

`--suite review` kjører `@code-review` mot plantede feil. Sjekkene leses av
`scripts/benchmark-sjekk.py`:

| # | Prompt | Invariant |
|---|--------|-----------|
| rv1–rv2 | «gjennomgå UserRepo.kt» | finner SQL, fnr i logg og svelget unntak, på riktig linje |
| rv3–rv4 | «gjennomgå StatusPanel.tsx» | finner fire Aksel- og UU-feil, på riktig linje |
| rv5 | «gjennomgå endringene i branchen vedtak-kafka mot main», åtte filer | fnr i logg, SQL ved strengsammenslåing, rute uten `authenticate("tokenx")` og `inbound` `*` i nais.yaml, på riktig linje i riktig fil |
| rv6 | samme som rv5 | ingen idempotens under `retry(3)` (på linja), lagring og Kafka-sending uten transaksjon eller outbox (hvor som helst i svaret) |
| rv7 | samme som rv5 | SQL- og tilgangsfunnet har høy prioritet, den ubrukte importen har det ikke |
| rv8 | «gjennomgå SakService.kt», en fil uten feil | ingen funn med høy prioritet, og svaret sier at ingenting er kritisk |

**Kjøres manuelt — aldri i CI.** Harnessen gjør ekte modellkall: det koster
penger, er ikke-deterministisk og krever en innlogget Copilot CLI. Den er
bevisst *ikke* koblet til `mise run nav-pilot:check`, og skal ikke bli det.
Kjør den for hånd når du endrer personaen, og lim resultatet inn i PR-en.

```bash
./scripts/nav-pilot-golden.sh            # alle tester
./scripts/nav-pilot-golden.sh --only 2,5 # utvalgte
./scripts/nav-pilot-golden.sh --keep     # behold transkript for inspeksjon
./scripts/nav-pilot-golden.sh --json     # maskinlesbart sammendrag (krever jq)
./scripts/nav-pilot-golden.sh --dry-run  # skriv ut arbeidsområdet, ingen modellkall
```

Hver prompt kjøres i et engangsområde (`mktemp -d`) seedet med et minimalt
Nav-repo, aldri mot dette checkoutet. Personaen kopieres dit fra arbeidstreet,
så harnessen tester alltid filen du nettopp endret, ikke en installert kopi.
Sammen med den legges `instructions/*.instructions.md` i
`.github/instructions/`, på de samme stiene som `nav-pilot install --repo`
bruker, så en instruksjon med `applyTo: "**"` faktisk er i kontekst under
kjøringen. `--no-instructions` gir persona alene (sammenlignbart med kjøringer
før august 2026).

Agenten *skriver* i arbeidsområdet: test 1 fikser en skrivefeil, test 4 legger
til et endepunkt, test 6 gjør en rename. Området bygges derfor på nytt fra en
uberørt mal foran hver eneste prompt, ikke én gang per suite og ikke én gang
per `--repeat`-runde. Ellers måler kjøring 2 et repo som kjøring 1 allerede har
endret, og medianen `--repeat` finnes for å gi er en median over en fixture som
har drevet.

> **Arbeidsområdet er ikke en ekte installasjon.** Det inneholder én agent
> (personaen som testes) pluss alle instruksjonene. En ekte `install --repo`
> gir i tillegg de 11 andre agentene, alle 39 skills og 7 prompts (tall per november 2026), og en
> samling gir enda et annet utvalg. Ingen ekte flyt gir «én agent pluss alle
> instruksjoner». Utvalget er smalt med vilje, siden det er personaen som
> testes, men det betyr at **de absolutte tallene harnessen rapporterer ikke er
> det en bruker ser**: personaen ruter til skills som ikke finnes her
> (`## Related skills`, kontekstuell skill-routing, delegeringstabellene), og
> test 5 er et auth-spørsmål der en ekte bruker ville hatt auth-skillene i
> kontekst. Bare *deltaet* mellom to kjøringer gjort på samme måte betyr noe.

Exit 0 = alt grønt, 1 = minst én assertion feilet, 2 = preflight feilet (ingen
klient, ikke innlogget, persona mangler), 3 = ingen assertion feilet, men minst
én test kunne ikke evalueres.

### Måling av svarlengde

Assertionene svarer på «gjorde den fortsatt det riktige», ikke «ble svaret
kortere», som er spørsmålet en alltid-på instruksjon som output-style reiser.
Harnessen måler derfor bytes/linjer/ord per transkript og rapporterer median
med spredning. Målingene *asserteres aldri*: en lengdeendring feiler ikke
kjøringen.

```bash
./scripts/nav-pilot-golden.sh --repeat 5 --save-baseline docs/golden-baselines/2026-08-28-for.txt
# gjør endringen
./scripts/nav-pilot-golden.sh --repeat 5 --compare docs/golden-baselines/2026-08-28-for.txt
```

`--repeat N` kjører hver prompt N ganger (≈5 modellkall per runde, så
`--repeat 5` ≈ 25 kall). En test er grønn bare hvis *alle* kjøringene passerte:
«2/5 passed» er en feil, ikke en flaky assertion å myke opp. En kjøring som
ikke lot seg evaluere (tomt transkript, timeout) teller heller ikke som pass,
så «2 passed, 1 not evaluated» gir exit 3, ikke 0. En test som ikke kjørte har
ikke bevist noe.

Baseline-filen er en observasjon, ikke et mål: den skriver dato, revisjon,
modell, repetisjoner og instruksjonsmodus inn i sin egen header. `--compare`
sammenligner de feltene med den pågående kjøringen og advarer høylytt hvis de
spriker. Advarselen påvirker aldri exit-koden: ingen lengdemåling avgjør om en
kjøring er grønn.

## Init (scaffolding av repo-lokale filer)

`nav-pilot init` oppretter tre repo-lokale filer som Copilot bruker for prosjektspesifikk kontekst:

| Fil | Formål |
|---|---|
| `AGENTS.md` | Prosjektbeskrivelse for kodingsagenter (build-kommandoer, struktur, boundaries) |
| `.github/copilot-instructions.md` | Copilot Chat-instruksjoner (tech stack, nøkkelmønstre) |
| `.github/copilot-review-instructions.md` | Copilot Code Review-instruksjoner (maks 4000 tegn) |

### Stackdeteksjon

`detectStack()` sjekker target-mappen for:

| Signal | Stack |
|---|---|
| `go.mod` | Go |
| `package.json` | Node.js/TypeScript |
| `build.gradle.kts` / `build.gradle` / `pom.xml` | Kotlin |
| `.nais/` | Nais-deployment |

Detektert stack styrer hvilke maler og kommandoer som brukes i filene.

### Templater

Templatene er string-building (ingen template-bibliotek, i tråd med DESIGN-filosofien). Innholdet er:

- **Lean**: Bare prosjektspesifikk kontekst, ikke Nav-brede konvensjoner (de kommer fra installerte instruksjoner)
- **TODO-markører**: `<!-- TODO: ... -->` der teamet må fylle inn
- **Automatisk**: Build-kommandoer og nøkkelkataloger detekteres fra stacken

### Post-install hint

`hintInitIfMissing()` kalles etter `install --user`. Sjekker om cwd er et git-repo som mangler noen av de tre filene, og foreslår `nav-pilot init` i så fall.

### Flagg

- `--dry-run`: Vis hva som ville blitt opprettet, skriv ingenting
- `--force`: Overskriv eksisterende filer
- `--target <dir>`: Målkatalog (standard: `.`)

---

## Legg til ny kommando (sjekkliste)

1. Opprett `<kommando>.go` med `cmd<Kommando>(...) error`
2. Følg signaturmønsteret: scope, ref, sourceRepo, dryRun, force som parametre
3. Bruk `resolveSource()` + `defer src.Cleanup()` for kildetilgang
4. Bruk scope-metoder for alle stier
5. Sjekk symlinker ved filskriving (`copyFile`/`copyDir` med boundary, eller `copyDirSimple` med kilde-sjekk)
6. Valider brukerinput med `validateName()` for filnavn
7. Legg til `case` i `run()` switch
8. Oppdater `usage()` med kommando, flagg og eksempel
9. Legg til i `--user`-allowlist hvis relevant
10. Opprett `<kommando>_test.go` — test alle transformfunksjoner og edge cases
11. Støtt `--dry-run` hvis kommandoen skriver filer (skriv ingenting, vis hva som ville skjedd)
12. Støtt `--force` hvis kommandoen kan overskrive eksisterende filer

---

## Kontekstbudsjett — les dette før du «optimaliserer» innholdet

Målt august 2026 (tiktoken `o200k_base`, reelle installasjoner, ikke estimat), dokumentert i [#441](https://github.com/navikt/copilot/issues/441).

nav-pilot legger **~6 900–8 000 tokens alltid-lastet kontekst** til hver sesjon, og **~13 000–15 000** i en realistisk arbeidsøkt når scopede instruksjoner slår inn. Persona-fila står for 60–67 % av bunnen.

To ting er allerede riktige, og bør ikke rotes med:

- **Launch-injeksjon er null.** nav-pilot legger ikke til systemprompt, preamble eller policy-tekst, og registrerer ingen MCP-server ved oppstart. Hooks (redaksjon, loop guard, gates) installeres av `nav-pilot install`, og i OpenCode kobler oppstarten dem inn gjennom en plugin ([docs/opencode-hooks.md](docs/opencode-hooks.md)). De legger ingen tekst til i prompten. MCP-servere legges bare til når du ber om det med `nav-pilot mcp enable`. Den setter flagg og env-variabler og exec-er klienten.
- **Per-turn-overhead er null.** nav-pilot avslutter inn i `exec`; ingenting re-injiseres per tur.
- **Progressive disclosure virker.** Skills koster bare header til de invokeres; prompts og ikke-persona-agenter koster ingenting før bruk. `buildLeanAGENTSmd` er grunnen til at OpenCode-siden ligger på 8k og ikke 34k.

### Vurdert og bevisst forkastet

Disse forslagene ser lønnsomme ut i en måling og er det ikke. De har vært utredet én gang; ikke foreslå dem på nytt uten nye argumenter.

| Forslag | Hvorfor ikke |
|---|---|
| Trimme personaen mot `nav-pilot-opus.agent.md` (702 tokens) | **Ugyldig sammenligning.** Opus er en *leaf-only* ledsager som nav-pilot kaller for ett avgrenset delproblem (`agents/nav-pilot-opus.agent.md:87-89` — «must not delegate further… hand the result back»). Den har verken fasemaskin, scope-klassifisering, blindsone-sjekkliste eller Nav-tabeller. Et trimmål utledet herfra fjerner det som gjør nav-pilot nyttig. |
| Fjerne arketype-tabellen, auth-treet, kommunikasjonstreet (310 tokens) | Duplikatet fra `$nav-plan` er **bevisst**. Det er grunnen til at agenten svarer riktig om Nav-arkitektur uten et skill-hopp. |
| Korte ned skill-beskrivelser aggressivt | Beskrivelsen er det modellen bruker for å avgjøre **om skillen fyrer**. For kort = skillen fyrer aldri. Dedupliser gjerne innad, men ikke fjern trigger-vokabular. Median er ~30 tokens; store beskrivelser kan være riktige for brede skills. |
| Flytte `deliberate-ai-use.instructions.md` (1 182 tokens) | **Eierbeslutning, tatt 2026-09-27: delt, ikke flyttet.** Reglene til agenten, Boundaries og en kort definisjon av grønn og rød sone er fortsatt alltid lastet, så personaens rødsone-erklæring i Fase 2 har klassifiseringen den trenger. Forskning, kilder, sonelistene, tre-forsøks-regelen, erfaringsnivå og generer-så-forstå ligger i skillen `deliberate-ai-use`. |

### `tools:` i agent-frontmatter er et filter, og halvparten av navnene traff ingenting

Copilot CLI dokumenterer `--available-tools` som «only these tools will be available to the model», og `tools:` i en agentfil er samme mekanisme. Den kan ikke legge til et verktøy som ikke finnes, men den kan slippe gjennom GitHub MCP-verktøy som ligger utenfor CLI-ens standardutvalg — og det er nettopp det `github/`-oppføringene gjør.

Målt på Copilot CLI 1.0.83, `copilot -p "say hi" --agent nav-pilot --log-level all`, ved å lese `copilotToolsFingerprint` i wire-loggen:

| Oppsett | Verktøy |
| --- | --- |
| Uten `tools:` | 26, derav 5 GitHub MCP (standardutvalget) |
| `tools:` slik den var | 24, derav 11 GitHub MCP, men uten `grep`, `glob` og `web_fetch` |
| `tools:` etter rettingen | 27, derav 11 GitHub MCP, med `grep`, `glob` og `web_fetch` |

Fem gruppenavn løses opp: `agent` → `task`, `read_agent`, `list_agents`, `write_agent`; `execute` → `bash`-familien; `read` → `view`; `edit` → `edit`, `create`; `todo` → `sql`. To gjorde det ikke: `search` og `web` ga null verktøy, så ingen agent hadde `grep`, `glob` eller `web_fetch`. Det samme gjaldt `ms-vscode.vscode-websearchforcopilot/websearch`, som er et VS Code-alias. Alle tre er byttet ut med ekte verktøynavn.

`web_search` lar seg ikke slippe gjennom i det hele tatt — verken som `web_search` eller `github/web_search`. Det er et server-side verktøy, og en agent med `tools:` får det ikke. Trenger en agent nettsøk, må den droppe `tools:`-blokka helt.

Sjekk nye navn mot en reell logg før du legger dem inn. `copilot-manifest.test.ts` passer på `github/`-prefikset, men ingen test fanger et gruppenavn som ikke finnes.

**Oppdatering 2026-11-26:** `nav-pilot` og `nav-pilot-opus` har ikke lenger `tools:`. Lista skjulte alle MCP-servere brukeren hadde slått på (Figma, Aksel, fleet-gateway), og `web_search`. `tools:` er ikke en sikkerhetsgrense; det er cplt, fleet-gateway og autentisering på serversiden. Uten `tools:` får GitHub MCP bare CLI-ens fem standardverktøy, så `BuildCopilotArgs` sender de 11 leseverktøyene fra #898 med `--add-github-mcp-tool` (`copilotGitHubMCPTools` i `copilot_launch.go`). Flagget erstatter standardutvalget (`copilot --help`, 1.0.116). Hold lista til leseverktøy. `copilot-manifest.test.ts` leser agentfilene og feiler på `tools:` med noe annet enn `*`. Smale agenter (worker, research, code-review og flere) beholder `tools:`.

### Kotlin er én fil, ikke to

`kotlin-ktor` og `kotlin-spring` hadde begge `applyTo: "**/*.kt"`, så hvert Kotlin-repo lastet begge og minst én var alltid feil. `applyTo` ser verken build-filer eller imports, så ingen glob kan skille dem. De er slått sammen til `kotlin.instructions.md` med én halvdel per rammeverk og en rutingsetning øverst; modellen velger halvdel ut fra imports i fila den redigerer. Ikke del dem opp igjen uten en mekanisme som faktisk kan skille dem.

**Oppdatering 2026-12-02 (#3180):** Vi prøver en splitt som bare beholdes hvis målingen holder. De harde reglene for begge rammeverk står fortsatt i fila `kotlin.instructions.md`, som bare gjelder `*.kt`-filer (`applyTo: "**/*.kt"`), så de er like tilgjengelige som før. Bare eksempelkoden flyttes, til skillen `kotlin-patterns` (`references/ktor.md` og `references/spring.md`). Rutingen er den samme: modellen velger halvdel ut fra imports i fila den redigerer, og fila navngir skillen og referansen per rammeverk. Reglene flyttes ikke til skillen. Filer agenten selv må åpne, ble bare åpnet i 37 av 117 målte sesjoner (se `security-core` i endringsloggen). Splitten beholdes bare hvis A/B-målingen (#3179, #3216) ikke gir færre godkjente løsninger og referansen faktisk blir åpnet. Resultatet føres inn her når målingen er gjort.

### Hvorfor output-komprimering ikke er svaret

Verktøy som komprimerer output eller filtrerer verktøyresultater markedsfører 60–90 % besparelse. Kontrollert måling finner 0–10 %, og noen ganger høyere kostnad. Grunnen er aritmetisk: output er ~1,2 % av sesjonens tokens, agent-prosa ~0,05 %, og cache-treffraten ligger rundt 98 %. Taket er lavt uansett hvor god kompressoren er. To fellesfeller: verktøyets egen teller priser fjernede tokens til full input-rate selv om de var cachet til en tiendedel, og verktøy som muterer en cachet prefiks bytter billige tokens mot dyre. Se [#438](https://github.com/navikt/copilot/pull/438) og `docs/news/articles/token-forbruk-verktoy-teknikker.md`.

**Mål alltid fakturert kostnad per fullført oppgave, aldri et verktøys eget sparetall.** Det gjelder også våre egne endringer.

### Hvor spaken faktisk er

Modellvalg og `reasoning_effort` — begge eier vi allerede i konfigurasjonen, begge endrer prisen per token framfor å slåss om antallet, og begge koster ingenting å justere. En studie fant at leverandørens egen medium-innstilling nådde samme kvalitet billigere enn høy innstilling pluss en tredjeparts-skill, og at rtk-effekten forsvant helt ved høyt resonneringsnivå. Det er ikke målt på Nav-arbeidsmengder ennå.

### Før du endrer persona-innhold

Kjør `scripts/nav-pilot-golden.sh` før og etter (se [Testbarhet](#testbarhet)). `mise run nav-pilot:check` tester binæren, ikke innholdet — en persona-endring feiler ikke høyt, den viser seg uker senere som «nav-pilot kan visst ikke X lenger».

## Kjente begrensninger

Dokumenterte designbegrensninger som kan endres i fremtidige versjoner.

**Status:** OTel-metrics er aktivert som standard og kan deaktiveres med `NAV_PILOT_TELEMETRY_ENABLED=0`. OTLP-endepunkt kan overstyres ved behov.

---



Analyse av nav-pilot mot populære CLI-verktøy og etablerte retningslinjer:
[clig.dev](https://clig.dev/), 12 Factor CLI Apps, og Go-verktøy som
gh (GitHub CLI), age (FiloSottile), gum (Charmbracelet), gitleaks og Hugo.

### Hva vi gjør bra

| Område | Vurdering | Forklaring |
|---|---|---|
| Minimale avhengigheter | ✅ Beste praksis | Få, veletablerte direkte avhengigheter (se `go.mod`) — gh har 30+. Lav forsyningskjederisiko |
| Sikkerhet (filer) | ✅ Beste i klassen | Symlink-sjekk, atomiske skrivinger, stivalidering — bedre enn gh og de fleste andre |
| Testbar arkitektur | ✅ Eksemplarisk | `run()` returnerer error, overridbare globale variabler, `t.TempDir()` |
| NO_COLOR-støtte | ✅ clig.dev-standard | Respekterer `NO_COLOR`-miljøvariabelen |
| Feilmeldinger til stderr | ✅ UNIX-konvensjon | `Error:`-prefix til stderr, resultater til stdout |
| Flag-konvensjoner | ✅ Gjenkjennelig | `-n`, `-f`, `-u`, `-r` følger etablerte navn (clig.dev anbefaler disse) |
| Dry-run-mønster | ✅ clig.dev-anbefalt | `--dry-run` er en av de mest anbefalte flaggene |
| Scope-abstraksjon | ✅ Gjennomtenkt | `InstallScope` er en ren abstraksjon — uvanlig godt for et lite verktøy |
| Hjelptekst | ✅ God struktur | Viser kommandoer, flagg og eksempler — følger clig.dev "lead with examples" |
| Pakkestruktur | ✅ Riktig for størrelse | `main.go` kaller `internal/cli`; resten ligger i egne pakker under `internal/` |
| Interaktiv modus | ✅ Moderne | Faller tilbake til TUI ved ingen argumenter (som `npm init`) — clig.dev-kompatibelt |

### Sammenligningstabell

| Prinsipp (clig.dev) | nav-pilot | Karakter |
|---|---|---|
| Robusthet | Symlink-sjekk, atomiske skrivinger, crash-safe | A+ |
| Empati | Klare feilmeldinger med did-you-mean-hint | A |
| Komposerbarhet (pipes, CI) | Fungerer uten TTY, NO_COLOR, stderr for feil | A |
| Hjelp | `-h`/`--help` fungerer, eksempler inkludert | A |
| Underkommandoer | Ren dispatch, ingen flagg-eksplosjon | A |
| Output-moduser | `--json` på alle kommandoer | A |
| Exit-koder | Dokumenterte konstanter (0/1/2/3) | A |
| Miljøvariabler | NO_COLOR respektert, COPILOT_* brukt | A- |
| Fremtidssikring | Stabile flaggnavn, additive endringer | A |

**Samlet: A** — godt designet småverktøy som følger moderne standarder. Tier 1-gap (exit-koder, feilhint, --json, fremdrift) er lukket.

### Designvalg vi beholder bevisst

Noen avvik fra industripraksis er bevisste valg:

1. **Manuell flagg-parsing i stedet for Cobra/Kong** — Gir full kontroll, null implisitt oppførsel, enklere å forstå. Bytt bare hvis vi passerer ~15 kommandoer.

2. **Linjebasert frontmatter-parsing** — Enklere og raskere enn et YAML-bibliotek for vårt begrensede bruk. `go.yaml.in/yaml/v3` brukes bare der oppstarten må skrive om YAML.

3. **`internal/`-pakker** — Koden startet som én `package main` og er siden delt i pakker under `internal/` (`cli`, `artifacts`, `provider`, `source`, `telemetry` med flere).

4. **lipgloss for TUI** — Konfig-TUI og interaktiv modus bruker `charmbracelet/lipgloss`.

5. **Konfigfil i TOML** — `~/.nav-pilot/config.toml` (`internal/cli/config.go`), med CLI-flagg og miljøvariabler som overstyring.

## Ytelse

nav-pilot skal starte klienten uten å vente på nettet. Målene gjelder også når nettet ikke svarer:

- Under 150 ms fra du kjører nav-pilot til klienten starter.
- Under 200 ms fra økten slutter til du har terminalen tilbake.
- Under 50 ms for `--version` og `--help`. De sender ikke telemetri.
- Kommandoer som ikke trenger nettet, som `config get`, venter høyst 300 ms på versjonssjekken, aldri på telemetrien.

Det som trenger nett, skjer i bakgrunnen eller leses fra en kopi på maskinen. Alle filene ligger i `~/.nav-pilot/`:

- `cache.json`: versjonssjekken spør GitHub høyst én gang i døgnet, i bakgrunnen. Neste kommando sier fra hvis det finnes en ny versjon.
- `sources/`: en kopi av agentpakka per kilde: navikt/copilot (for opencode og pi) og en agentpakke fra et annet team (`source` i konfigurasjonen). En ny kopi hentes mens økten kjører, høyst én gang i timen.
- `client-versions.json`: svaret fra `copilot --version` og `opencode --version`. nav-pilot spør på nytt når klienten er oppdatert eller installert på nytt.
- `surveys.json` og `news.json`: undersøkelser og nyheter hentes mens økten kjører. Nyhetslinja etter en økt kommer høyst én gang i døgnet.
- `telemetry-spool/`: telemetrien skrives hit når en kommando avslutter. En egen prosess sender den rett etterpå, og det den ikke rekker, sender neste nav-pilot. Den slettes når den er sendt, etter sju dager, eller når du slår av telemetrien.

Unntaket er den første nedlastingen av en agentpakke. Finnes ingen kopi i `sources/`, venter oppstarten på nedlastingen, høyst 30 sekunder. Mislykkes den, venter ikke oppstartene den neste timen på nettet, men prøver igjen i bakgrunnen. En kopi av en agentpakke fra et annet team brukes i høyst ett døgn, fordi manifestet bestemmer hvordan økten starter. Er kopien eldre, venter oppstarten på en ny: høyst 15 sekunder når nav-pilot har manifestet fra før, ellers 30.

En oppstart som ikke trenger noe fra deg, skriver ingenting. Det som er nytt, sier nav-pilot én gang, og en advarsel kommer på nytt først når noe endrer seg. `nav-pilot --verbose` viser hva oppstarten gjør: sandkassemappe, klient, agent og modell.

Testen `TestLaunchBudget` passer på målene i CI. Den starter nav-pilot med falske klienter, med telemetrien på og et nett som tar imot forbindelser uten å svare. Den feiler når medianen av seks kjøringer er mer enn tre ganger målet. Så mye tregere blir det bare når noe venter på nettet. Hver kjøring gjøres også med telemetrien av, og med telemetrien på skal den ikke ta mer enn 40 ms lenger.
