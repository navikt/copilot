# Telemetri i nav-pilot CLI

> **Beta-dokument for interne Nav-utviklere.** Dette gjelder nav-pilot CLI med OpenTelemetry-støtte (datobaserte versjoner, for eksempel `2026.11.26-…`).

## 1. Hva samles inn?

nav-pilot sender **pseudonymiserte bruks- og ytelsesmetrikker** via OpenTelemetry (OTLP/HTTP). Ingen navn, e-post, brukernavn eller kode blir logget, men den pseudonyme `device_id` (se under) regnes som personopplysning.

| Metrikk | Type | Beskrivelse | Eksempler på dimensjoner |
|---------|------|-------------|--------------------------|
| `nav_pilot_command_duration_ms` | Histogram | Kjøringstid per kommando (ms). `_count` er også antallet kommandoer kjørt | `command=install`, `mode=interactive`, `scope=repo`, `result=success` |
| `nav_pilot_command_error_total` | Counter | Antall kommandoer som feilet | `command=sync`, `scope=user` |
| `nav_pilot_launch_error_total` | Counter | Klient-oppstart som feilet | `client=copilot`, `error_type=client_exit`, `exit_group=exit_1` (`exit_1`, `exit_2`, `exit_126`, `exit_127`, `exit_other`, `start_failed`, ellers `na`) |
| `nav_pilot_install_items_total` | Counter | Antall elementer installert | `command=install`, `scope=repo`, `mode=interactive` |
| `nav_pilot_sync_updates_total` | Counter | Antall oppdateringer funnet ved sync | `command=sync`, `scope=user` |
| `nav_pilot_sync_conflicts_total` | Counter | Antall konflikter ved sync | `command=sync`, `scope=repo` |
| `nav_pilot_info` | Gauge | Prosess-start informasjon (alltid verdi 1) | `version=0.12.3`, `device_id=nav-pilot-abc123`, `execution_context=ci_github_actions`, `os=linux`, `arch=amd64`, `rtk_installed=false`, `project_type=go\|node\|jvm\|python\|na` |
| `nav_pilot_install_present` | Gauge | Om scope har installert state (1/0) | `scope=user`, `collection=all` |
| `nav_pilot_installed_items` | Gauge | Antall installerte items per type/status | `scope=repo`, `type=skill`, `status=active` |
| `nav_pilot_config_info` | Gauge | Konfigurasjonssnapshot per oppstart (alltid verdi 1) | `client=opencode`, `client_major=1\|2\|unknown\|unset`, `sandbox=cplt\|none\|unset`, `cplt_version=2026.11.24\|unknown\|none`, `config_mode=autopilot`, `model=auto`, `reasoning_effort=high`, `context_tier=unset`, `otel_log_level=none`, `allow_all_tools=false`, `ask_user=true`, `device_id=nav-pilot-abc123` |
| `nav_pilot_client_available` | Gauge | Om en coding-agent-klient finnes på PATH (1/0) | `client=copilot` / `client=opencode` / `client=pi` |
| `nav_pilot_staleness_check_total` | Counter | Antall ferskhetssjekker per resultat | `component=collection`, `scope=user`, `result=stale` |
| `nav_pilot_up_to_date` | Gauge | Om komponent er tilstrekkelig oppdatert (1/0) | `component=cli`, `scope=none` |
| `nav_pilot_version_skew_days` | Histogram | Dager mellom installert og siste tilgjengelig versjon | `component=collection`, `scope=repo` |
| `nav_pilot_decide_result_total` | Counter | Utfall av `alpha decide` | `result=decided\|below_threshold\|no_server\|timeout\|error`, `model`, `backend=mlx\|endpoint`, `evidence=yes\|no`, `options=2\|3-4\|5-11\|12+`, `threshold_used=yes\|no`, `caller=tty\|hook\|script` |
| `nav_pilot_decide_latency_ms` | Histogram | Tid for et besvart `alpha decide`-kall, inkludert venting på serveren | `model`, `evidence_size=none\|<1k\|1-8k\|8-32k\|32k+` |
| `nav_pilot_decide_p_choice` | Histogram | Sannsynligheten modellen ga alternativet den valgte | `model` |
| `nav_pilot_hook_loop_guard_total` | Counter | Loop guard slo til | `rule=same_result\|cycle\|backstop`, `session=local\|cloud` |
| `nav_pilot_hook_redact_total` | Counter | Antall maskeringer i verktøyresultater | `kind=secret\|fnr\|injection_note` |
| `nav_pilot_hook_action_check_total` | Counter | Handlingssjekken spurte den lokale modellen om en risikabel skallkommando | `outcome=flagged\|passed\|skipped_timeout\|skipped_no_server\|skipped_error`, `category=kubectl\|nais\|gcloud\|helm\|terraform\|rm\|git\|disk\|sql` |
| `nav_pilot_local_dispatches` | Histogram | Oppgaver en økt sendte til den lokale modellen, målt når økten slutter | `client`, `model`, `dispatch_level=off\|conservative\|balanced\|aggressive`, `saw_traffic` |
| `nav_pilot_local_gate_total` | Counter | Hva delegeringssperren gjorde i en økt med `local_dispatch` `balanced` eller `aggressive` | `outcome=deny_files\|deny_sites\|deny_scripted\|deny_interpreter\|deny_create\|deny_tmp\|dispatched_after_deny\|verify_nudge\|create_retry\|create_retry_passed\|create_retry_failed` |
| `nav_pilot_genai_session_tokens_total` | Counter | Tokens en opencode-økt brukte, lest fra opencodes egen øktlagring når økten slutter. Én verdi per økt | `client=opencode`, `gen_ai_provider_name`, `gen_ai_request_model`, `gen_ai_token_type=input\|output\|reasoning\|cache_read\|cache_write`, `nav_repo` |
| `nav_pilot_genai_session_calls_total` | Counter | Modellkall (svar fra modellen) i en opencode-økt. Én verdi per økt | `client=opencode`, `gen_ai_provider_name`, `gen_ai_request_model`, `nav_repo` |
| `nav_pilot_genai_session_tool_calls_total` | Counter | Verktøykall i en opencode-økt. Én verdi per økt | `client=opencode`, `gen_ai_tool_name`, `nav_repo` |
| `nav_pilot_session_skill_loads_total` | Counter | Skills en Copilot- eller opencode-økt lastet | `skill` (installert av nav-pilot eller `other`), `source`, `trigger`, `client`, `version` |
| `nav_pilot_session_tool_calls_total` | Counter | Verktøykall i en Copilot- eller opencode-økt | `tool` (klientens innebygde eller `other`), `outcome=success\|error\|denied\|unset` (`denied`: avvist av brukeren, en tillatelsesregel eller en hook), `client`, `version` |
| `nav_pilot_session_hook_runs_total` | Counter | Hook-kjøringer i en Copilot-økt | `hook_type=preToolUse\|postToolUse\|…\|other`, `outcome=success\|error\|unset`, `client`, `version` |
| `nav_pilot_session_tokens_total` | Counter | Tokens en Copilot-økt brukte | `model`, `kind=input\|output\|cache_read\|cache_write`, `client`, `version` |
| `nav_pilot_session_premium_requests_total` | Counter | Premium requests en Copilot-økt brukte | `model`, `client`, `version` |
| `nav_pilot_session_cost_nano_aiu_total` | Counter | Kostnad for en Copilot-økt i nano-AIU | `model`, `client`, `version` |
| `nav_pilot_session_turns` | Histogram | Runder (svar fra modellen) i en Copilot- eller opencode-økt | `client`, `version` |
| `nav_pilot_session_duration_seconds` | Histogram | Hvor lenge en Copilot- eller opencode-økt varte | `shutdown_type`, `client`, `version` |
| `nav_pilot_session_api_duration_ms` | Histogram | Tid en Copilot-økt ventet på modell-API-et | `model`, `client`, `version` |
| `nav_pilot_subagent_selected_total` | Counter | Subagenter en Copilot- eller opencode-økt valgte | `agent` (installert av nav-pilot eller `other`), `client`, `version` |
| `nav_pilot_session_events_skipped_total` | Counter | Linjer i øktloggen nav-pilot ikke kunne lese og hoppet over | `client`, `version` |

**Merk om opencode-bruk (`nav_pilot_genai_*`):**
- opencode sender spor (traces) og logger, men ingen metrikker. Når økten
  slutter, leser nav-pilot summene fra `opencode session list` og
  `opencode export` (`opencode session export` i opencode 2) og sender dem som
  metrikker. Eksporten er hele økten, men nav-pilot dekoder bare faste felt.
  Bare tall og navn sendes, aldri ledetekst, svar, filstier eller bruker.
- `input` er tokens som ikke kom fra cache. Copilots `input` kan telle annerledes,
  så bruk `input + cache_read` når du sammenligner klientene.
- `gen_ai_provider_name` og `gen_ai_request_model` er leverandør- og
  modell-id-en for `github-copilot` og nav-pilots lokale modell. For
  leverandører du har lagt til selv, er begge `custom`. Verktøy utenom
  opencodes innebygde heter `other`.
- Ingen etikett per prosess eller økt. Som de andre tellerne sendes hver eksport
  som det som er nytt siden forrige (se «Dashboard-eksempler»), så en økt ender
  som én måling med sine egne summer. Summer med `sum_over_time`, ikke
  `increase`:
  ```promql
  sum by (gen_ai_request_model, gen_ai_token_type) (
    sum_over_time(nav_pilot_genai_session_tokens_total{client="opencode"}[7d])
  )
  ```
  Da blir ikke to samtidige økter på samme maskin telt dobbelt. Det blir
  Copilots kumulative `gen_ai_client_token_usage`: Mimir leser hvert fall i
  verdien som en nullstilling. Ekte delta-tellere ville krevd
  `deltatocumulative` i Nav-kollektoren, og det kjører den ikke.
- Kjører du to opencode-økter i samme mappe samtidig, teller begge oppstartene
  begge øktene. Underøkter (subagenter) telles ikke: `opencode session list`
  viser bare toppnivå-økter.
- nav-pilot leser eksporten via en midlertidig fil, ikke en pipe. opencode 1.18
  kutter utdata til en pipe ved 128 KiB, og lengre økter ble derfor ikke telt.
  Fila kan bare nav-pilot lese (0600), og den fjernes fra katalogen før
  opencode skriver til den. Den blir derfor ikke liggende, heller ikke om
  nav-pilot blir drept.

**Merk om opencode-økter (`nav_pilot_session_*` med `client=opencode`):**
- Fra den samme eksporten som over sender nav-pilot også øktmetrikkene som
  Copilot-øktene har, med `client=opencode`. Økten velges på samme måte: økter
  i oppstartsmappen som er endret etter oppstarten, og bare meldinger fra
  oppstarten og senere. opencode lar ikke nav-pilot sette økt-ID-en selv, så
  det finnes ingen markørfil. Tidspunktet for oppstarten er grensen. En annen
  opencode-økt i samme mappe mens nav-pilot kjører, telles derfor også, som
  for `nav_pilot_genai_*`.
- Dette sendes:
  - `nav_pilot_session_tool_calls_total`: verktøynavn (opencodes innebygde
    eller `other`) og `outcome` fra `state.status` (`completed` blir
    `success`, `error` blir `error`, alt annet `unset`). En `error` der
    `state.error` er opencodes faste tekst for et avslag fra brukeren eller en
    tillatelsesregel, blir `denied`. Teksten sammenlignes bare og sendes aldri.
  - `nav_pilot_session_turns`: antall svar fra modellen, ett per modellkall,
    som `nav_pilot_genai_session_calls_total`.
  - `nav_pilot_session_duration_seconds`: fra første til siste melding etter
    oppstarten. `shutdown_type` er hvordan cplt avsluttet: `routine`, `signal`, `exit_1`, `exit_2`, `exit_126`, `exit_127`, `exit_other` eller `start_failed`.
  - `nav_pilot_session_skill_loads_total`: kall til `skill`-verktøyet, med
    skillens navn og `source` og `trigger` lik `unset`.
  - `nav_pilot_subagent_selected_total`: kall til `task`-verktøyet, med
    agentens navn.
  - Navnet på en skill eller agent sendes bare hvis nav-pilot installerte den,
    som for Copilot. Alt annet blir `other`.
- nav-pilot dekoder bare rolle, modell- og leverandør-id, tokens, tidspunkt
  (`created`, `completed`), verktøynavn, `state.status`, `name` fra input til
  `skill` og `subagent_type` fra input til `task`. Ledetekst, argumenter,
  utdata og meldingstekst dekodes aldri.
- Verktøykall sendes med vilje to ganger for opencode: som
  `nav_pilot_genai_session_tool_calls_total` (med `nav_repo`, uten `outcome`)
  og som `nav_pilot_session_tool_calls_total` (med `outcome` og `version`).
  Tokens og modeller går bare til `nav_pilot_genai_*` over.
- Disse mangler for opencode:
  - **Hooks** (`nav_pilot_session_hook_runs_total`). opencode har utvidelser
    (plugins), ikke hooks, og eksporten viser ikke når de kjører.
  - **API-tid, premium requests og kostnad.** Eksporten har ikke disse tallene,
    slik Copilots `session.shutdown` har.

**Merk om Copilot-økter (`nav_pilot_session_*`, `nav_pilot_subagent_selected_total`):**
- Når nav-pilot avslutter etter å ha startet Copilot, leser den
  `~/.copilot/session-state/<økt>/events.jsonl` bare for økten den startet, og
  bare når økten har en `session.shutdown`. Andre Copilot-økter, for eksempel
  en du har startet med `copilot` ved siden av, leses ikke.
- Slik vet nav-pilot hvilken økt den startet: Velger du ingen økt etter `--`,
  starter den en ny økt med en økt-ID den lager selv og sender som
  `--session-id`. Gir du `--resume`, `-r` eller `--session-id` med en hel
  økt-ID, er det den økten. Med `--continue`, øktvelgeren, et navn, et
  ID-prefiks eller en underkommando vet ikke nav-pilot hvilken økt det blir,
  og ingen økt telles. Det gjelder også når underkommandoen står etter globale
  flagg, som i `--model x sessions`. Er nav-pilot usikker på om et ord er en
  underkommando, legger den ikke til `--session-id`.
- En økt telles bare hvis Copilot faktisk startet. Stopper nav-pilot før
  Copilot er i gang, telles ingenting. Avsluttes Copilot med en feil, telles
  økten likevel.
- `--session-id` kom i Copilot CLI 1.0.51. Med en eldre Copilot CLI starter
  nav-pilot uten flagget, og ingen økt telles.
- `/new` inne i Copilot starter en ny økt med en ny økt-ID som nav-pilot ikke
  kjenner. Bare økten nav-pilot startet, telles.
- En fil `nav-pilot-session-metrics` i øktmappen husker hvor langt den har lest og
  summene ved siste `session.shutdown` (Copilot oppgir tokens, kostnad og
  API-tid som løpende summer for hele økten). En gjenopptatt økt telles derfor
  bare for det som kom etterpå, og varigheten regnes fra `session.resume`.
  Hver gang nav-pilot gjenopptar en økt, flytter den filen til slutten av
  økten ved oppstart. Det som skjedde i økten før oppstarten, telles ikke,
  heller ikke det du gjorde med `copilot --resume` uten nav-pilot mellom to
  nav-pilot-kjøringer. Krasjet en tidligere nav-pilot-kjøring før den fikk
  lest økten, telles heller ikke det den kjøringen gjorde.
- nav-pilot dekoder bare disse feltene: navn, kilde og utløser fra
  `skill.invoked`; verktøynavn fra `tool.execution_start`; `success` og
  `error.code` fra `tool.execution_complete` (`denied` gir `outcome=denied`); `hookType` og `success` fra `hook.end`;
  `agentName` fra `subagent.selected`; antall `assistant.turn_start`;
  tidspunktet for `session.start` og `session.resume`; og `modelMetrics`,
  `totalApiDurationMs`, `currentModel`, `sessionStartTime` og `shutdownType`
  fra `session.shutdown`.
- `content`, `result`, `arguments`, meldinger, filstier og kodeendringer
  dekodes aldri: de er ikke med i strukturene loggen leses inn i.
- Navnet på en skill eller agent sendes bare hvis nav-pilot installerte den
  (står i `.nav-pilot-state.json` for brukeren eller repoet, uansett hvilken
  agentpakke den kom fra). Verktøynavn sendes bare for Copilots innebygde
  verktøy. Alt annet blir `other`. `model` er en kjent klient-modell-id eller
  `custom`. `source`, `trigger` og `shutdown_type` er Copilots egne korte
  verdier (små bokstaver, høyst 32 tegn), ellers `other`.
- Ingen `device_id` og ingen etikett per økt. Summer med `sum_over_time`, som for
  opencode-tellerne over.
- En linje som ikke er gyldig JSON eller har feil form, hoppes over og telles i
  `nav_pilot_session_events_skipped_total`.
- Med `NAV_PILOT_TELEMETRY_ENABLED=false` eller `DO_NOT_TRACK=1` leses ikke
  loggen i det hele tatt.

**Merk om `alpha decide` og hookene:**
- Spørsmålet, alternativene, evidensen og valget sendes aldri, bare antall og
  størrelse i bøtter. `model` er en modell-id fra lokal-manifestet, `custom` for
  alt annet, eller `unset`.
- `backend=endpoint` betyr at svaret kom fra en server brukeren kjører selv
  (`local_endpoint`: Ollama, llama-server). Modell-id-en der er skrevet inn av
  brukeren og sendes derfor alltid som `custom`; `backend=mlx` er serveren
  nav-pilot starter.
- `caller=hook` betyr at git kjørte kallet (`GIT_INDEX_FILE` eller
  `GIT_EXEC_PATH` er satt); `tty` at stdin og stdout er en terminal; ellers `script`.
- `--eval` teller som kommandoen `alpha decide eval` og gir ingen `decide_*`-punkter.
- Hookene sender ingenting selv: en eksport fra en hook-prosess er en ny
  TLS-forbindelse, målt til ca. 80 ms varm og 1,7 s kald, på et kall Copilot
  venter på. De legger en linje i `~/.copilot/session-state/<økt>/nav-pilot-hook-events`,
  og nav-pilot sender dem når en Copilot-økt startet med nav-pilot avslutter.
  `session=local` kommer fra loop guard foran den lokale modellen, og telles også
  ved avslutning.
- Handlingssjekken sender aldri kommandoen, bare utfallet og kategorien fra
  klassifiseringen. `flagged` betyr at modellen ga et risikabelt svar med
  sannsynlighet over 0,7 på minst ett av de tre spørsmålene, `passed` at den
  svarte på alle tre uten det. `skipped_*` er en sjekk som ikke ble gjort:
  fristen på 500 ms gikk ut, ingen lokal server kjørte, sandkassen stengte
  `~/.nav-pilot` ute, eller en annen feil. Kommandoen, maskert og forkortet til
  200 tegn, og svarene ligger bare lokalt, i `<økt>/nav-pilot-action-check.jsonl`.

`nav-pilot --version` og `nav-pilot --help` (også `version` og `help`) sender ingenting: de
svarer uten å sette opp telemetri.

`nav_pilot_staleness_check_total` med `result=cooldown` betyr at svaret kom fra forrige sjekk
(`cache.json`). Sjekken mot GitHub går i bakgrunnen, høyst én gang i døgnet, og neste kommando
leser svaret. `result=lookup_failed`, `stale` og `up_to_date` telles derfor ikke lenger:
sjekken i bakgrunnen rapporterer ikke utfallet. `nav_pilot_up_to_date` og
`nav_pilot_version_skew_days` kommer fortsatt, regnet ut fra forrige sjekk.

`command`-dimensjonen inkluderer også livssyklus-eventer:
- `startup` når brukeren kjører `nav-pilot` uten args (interaktiv flyt)
- `launch` når nav-pilot forsøker å starte `cplt`/`copilot`
- `alpha decide`, `alpha decide eval` og `alpha local <kommando>` (før: bare `alpha` for alle).
  Kommandoene er `init`, `start`, `stop`, `restart`, `status`, `models`, `use`, `on`, `off`,
  `ask`, `purge` og `doctor`; en ukjent underkommando telles som `alpha`

**Merk om `nav_pilot_install_present`:**
- `collection` er en bøtte, ikke navnet på en samling: `pakke` (scopet sporer en
  agentpakke), `all` (`(all)`-installasjonen), `alacarte` (plukket element for
  element) eller `legacy` (en av de fem gamle samlingene, eller en verdi vi ikke
  kjenner igjen). Spørsmålet metrikken svarer på er hvor mange installasjoner som
  står igjen å migrere, ikke hvilken samling noen har.

**Merk om `nav_pilot_config_info`:**
- `sandbox` er `cplt` når oppstarten går gjennom cplt, ellers `none`. `cplt_version`
  er bare datoen i cplt-utgivelsen (`2026.11.24`), aldri byggetid eller hash.
  Verdien hentes fra versjonsbufferen uten et nytt `cplt --version`-kall; er den
  ikke kjent, blir den `unknown`. Uten cplt er den `none`.
- `config_mode` er konfig-modus (`default`/`plan`/`autopilot`) — ikke å forveksle
  med `mode` på `nav_pilot_command_duration_ms` som er kjøremodus (`interactive`/`non_interactive`).
- `model` baseres på konfigurert/CLI modell-id (ikke launch-normalisert med
  `ToOpenCodeModel`) og kollapses til kjent klient-modell-id, `custom`
  (ukjent/egendefinert) eller `unset` for å holde kardinaliteten lav. For
  opencode betyr dette at `--model auto` kan rapporteres som `auto`, mens tom
  modellverdi rapporteres som `unset`.
- Tomme valg (`reasoning_effort`, `context_tier`, `model`) rapporteres som `unset`.
- `client_major` er hovedversjonen av opencode som startes (`1` eller `2`), så vi ser hvor mange som fortsatt bruker opencode 1 før støtten slutter (#1907). Versjoner som ikke kan leses, og 3 eller nyere, rapporteres som `unknown`; andre klienter som `unset`. Versjonen kommer fra den samme mellomlagrede `opencode --version`-sjekken som oppstarten bruker, og sjekken kjøres ikke når telemetri er slått av. Hele versjonsnummeret sendes ikke.
- `nav_pilot_client_available` PATH-sjekker `copilot` (cplt/copilot), `opencode` og `pi`
  ved oppstart, så vi ser hvilke klienter brukere faktisk har installert.

**Alle metrikker inkluderer også (resource-attributter):**
- `service.name` = `"nav-pilot"`
- `service.version` = CLI-versjon (f.eks. `"0.12.3"`, `"dev"`)
- `os` = `"darwin"`, `"linux"`, `"windows"`
- `arch` = `"amd64"`, `"arm64"` etc.
- `device_id` = pseudonymisert maskin-ID (se under)

`execution_context` følger alle løpende metrikker som datapunkt-dimensjon.
`device_id` er resource-attributt og datapunkt-dimensjon på de fleste metrikkene.
Det betyr at både resource-attributter og datapunkt-dimensjoner kan brukes i spørringer.

**`execution_context`-verdier:**
- `organic` = vanlig CLI-bruk
- `ci_github_actions` = kjøring i GitHub Actions
- `ci_other` = annen CI
- `unknown` = ikke klassifisert

Klassifisering prioriterer:
1. `NAV_PILOT_EXECUTION_CONTEXT` (eksplisitt override)
2. `GITHUB_ACTIONS=true`
3. generiske CI-signaler (`CI`, `GITLAB_CI`, `JENKINS_URL`, `BUILDKITE`, `CIRCLECI`, `TF_BUILD`, `BUILD_ID`)
4. fallback `organic`

**Hva sendes IKKE:**
- ✗ Filstier, reponavn, eller prosjektkontekst
  (unntak: navikt-reponavn som `nav.repo` på agent-sessions, se seksjon 3, og som
  `nav_repo` på tellerne for modellbruk)
- ✗ Innhold fra Copilot-instruksjoner eller agenter
- ✗ Bruker-ID (aldri NAVident, e-post, GitHub-brukernavn)
- ✗ Git-commit-info eller miljøvariabler

**Device ID (pseudonym):**
- `device_id` = Stabil, deterministisk identifikator per maskin
  - Genereres fra: hostname + CLI-installasjonssti + MAC-adresse (SHA256)
  - Lagret lokalt i `~/.nav-pilot/device-id` (persistent)
  - Samme maskin = alltid samme ID (reproducible)
  - **Pseudonym, ikke anonym:** inneholder ikke hostname, sti eller MAC i klartekst, men er stabil per maskin og kan knyttes til en person sammen med andre data (f.eks. `nav.repo` på Copilot CLI- og opencode-spor). Regnes derfor som personopplysning

**Usendte metrikker:**
- Den siste sendingen fra en kommando legges i `~/.nav-pilot/telemetry-spool/`. Rett etter at kommandoen er ferdig, sender en egen prosess den (se «Ved avslutning» under). Det den ikke rekker, sender neste nav-pilot i bakgrunnen
- Filene inneholder de samme metrikkene som ellers ville blitt sendt, og ikke noe mer
- Filer eldre enn sju dager slettes usendt, og det ligger aldri mer enn 50 filer der
- Slår du av telemetrien, slettes mappa ved neste kjøring, og ingenting i den sendes

**Dataoppbevaring:**
- Oppbevaringstid styres av backend (Prometheus/OTLP-collector), ikke av CLI-en.
- nav-pilot sender ikke en klientstyrt retention-innstilling.

---

## 2. Hvorfor?

### Adopsjonsovervåking
- Hvor mange Teams bruker `nav-pilot install` hver dag?
- Hvilke kommandoer brukes mest (install vs. sync vs. list)?
- Øker bruken etter nye releaser?

### Feildiagnose
- Høy feiltakt på `sync` i `interactive` mode → bug i konfliktdeteksjon?
- `command_duration_ms` spiker → nettverksproblemer eller IO-bottleneck?
- Mange `sync_conflicts` på `user` scope → dårlig merge-logikk?

### Brukeropplevelse
- Gjennomsnittlig kjøringstid per kommando på tvers av OS
- Andel mislykkede kommandoer → indikator for produktkvalitet
- Mode-fordelinger (interaktiv vs. automatisk) → brukerpreferanser

---

## 3. Hvordan brukes det?

### Aktivering (pilot-fase)

Telemetri er **aktivert som standard** i pilot-fase.

```bash
nav-pilot install nav-pilot
```

Standard endpoint er:

`https://collector-internet.nav.cloud.nais.io/v1/metrics`

Du kan overstyre endpoint ved behov med `NAV_PILOT_TELEMETRY_ENDPOINT` eller
`OTEL_EXPORTER_OTLP_ENDPOINT`.

Ved launch av `cplt`/`copilot` setter nav-pilot også `OTEL_EXPORTER_OTLP_ENDPOINT`
for Copilot CLI til collector-base uten `/v1/metrics`, slik at Copilot kan sende
både metrics og traces. Egen override for Copilot er `NAV_PILOT_COPILOT_OTEL_ENDPOINT`
(den har høyere prioritet enn en generell `OTEL_EXPORTER_OTLP_ENDPOINT`).
nav-pilot setter også `COPILOT_OTEL_ENABLED=true` hvis den ikke allerede er satt.
Alt dette er betinget av at telemetri er på; se avsnittet om opt-out under.

I tillegg injiserer nav-pilot egne resource-attributter i Copilots
`OTEL_RESOURCE_ATTRIBUTES`, slik at Copilot-traces kan attribueres tilbake til
nav-pilot. Eksisterende nøkler beholdes (append-merge, ingen overskriving):

| Attributt | Verdi | Hensikt |
| --- | --- | --- |
| `nav.pilot.launcher` | `nav-pilot` | Isolere Copilot-sessions startet via nav-pilot |
| `nav.pilot.version` | nav-pilot-versjon | Adopsjon/versjon av launcheren |
| `nav.pilot.device_id` | pseudonymt `nav-pilot-<hash>` | Join (på verdi) mot nav-pilots egen `device_id`-attributt |
| `nav.repo` | `navikt/<repo>`-slug fra `origin`-remote | Join (server-side, ved spørring) mot repo→team-mapping, slik at sessionsdata kan aggregeres per team (issue #344) |

Er nav-pilot-telemetri av, injiseres **ingenting av dette**. Med
`NAV_PILOT_TELEMETRY_ENABLED=false` eller `DO_NOT_TRACK=1` setter nav-pilot verken
endepunkt, `COPILOT_OTEL_ENABLED` eller resource-attributter, og klienten startes
med miljøet den ellers ville hatt. Det gjelder også når `NAV_PILOT_COPILOT_OTEL_ENDPOINT`
er satt eksplisitt: har du sagt begge deler, er det opt-out som gjelder.

Tidligere gjaldt dette bare `nav.pilot.device_id`. Resten ble injisert uansett, med
den begrunnelsen at launcher og versjon ikke identifiserer noen. Det stemmer, og det
dekker ikke `nav.repo`, som gikk ut ved siden av. En bruker som hadde reservert seg
havnet dermed i dataene som rader med repo og uten device_id — ikke til å skille fra
et oppslag som feilet, og dermed heller ikke til å filtrere bort i ettertid.

`nav.repo` settes kun når nav-pilot startes inne i et git-repo hvis
`origin`-remote peker på GitHub-organisasjonen `navikt` (både ssh-formen
`git@github.com:navikt/foo.git` og https-formen `https://github.com/navikt/foo`,
med eller uten `.git`, gjenkjennes). Attributten identifiserer en **kodebase,
ikke en person**.

**Hva `nav.repo` IKKE samler inn:**
- ✗ Ingen brukernavn, e-post eller NAVident
- ✗ Ingen hostname
- ✗ Ingen filstier — kun `owner/navn`-slug utledet fra remote-URL-en
- ✗ Utenfor navikt-repoer utelates attributten **helt** (ikke et git-repo,
  ingen `origin`-remote, eller remote utenfor navikt-org) — det gjettes aldri
- ✗ En bruker-satt `nav.repo` i `OTEL_RESOURCE_ATTRIBUTES` overskrives aldri

#### Per-device-spørringer på Copilot-data («vis brukeren egne data»)

Dette er hovednytten for en bruker som vil se **sin egen Copilot-bruk** (modell,
tokens, kostnad — Copilots egne `gen_ai.*`-signaler). nav-pilot kan ikke legge
`device_id` på selve datapunktene i Copilots metrikker (Copilot CLI er en
tredjeparts-binær vi ikke instrumenterer) — vi injiserer den som
**resource-attributt**. Det gir to ulike spørrestier:

- **Tempo (traces):** resource-attributter er direkte søkbare. Fungerer i dag:
  ```traceql
  { resource.nav.pilot.device_id = "nav-pilot-abc123" }
  ```
  Filtrer gjerne videre på Copilot-attributter, f.eks. `gen_ai.request.model`,
  `gen_ai.usage.output_tokens`, `github.copilot.cost`.

- **Mimir (metrics):** OTLP-resource-attributter havner på `target_info`, ikke
  som etikett på `gen_ai.*`-seriene. To alternativer:
  1. **Anbefalt — promotér attributten til etikett.** Konfigurer Mimir
     `promote_resource_attributes` (eller en `transform`/`groupbyattrs`-prosessor
     i OTel-collectoren) slik at `nav.pilot.device_id` blir en metrikk-etikett
     (`nav_pilot_device_id`). Da blir spørringen triviell og robust også for de
     kortlevde Copilot-prosessene:
     ```promql
     sum by (gen_ai_request_model) (
       increase(gen_ai_client_token_usage_sum{nav_pilot_device_id="nav-pilot-abc123"}[$__range])
     )
     ```
  2. **Uten promotering — join mot `target_info`.** Mulig, men skjørt for efemere
     prosesser (samme staleness-problem som for nav-pilots egne tellere):
     ```promql
     increase(gen_ai_client_token_usage_sum[$__range])
       * on (job, instance) group_left(nav_pilot_device_id) target_info
     ```

> Eksakte Copilot-metrikk-/etikettnavn (`gen_ai.*`, suffikser, hvordan punktum og
> bindestrek normaliseres til Prometheus-navn) bør verifiseres mot faktisk data i
> Mimir og justeres. Copilots egen pseudonyme `enduser.pseudo.id` finnes som
> span-attributt, men har ingen dokumentert kobling til GitHub-brukernavn —
> `nav.pilot.device_id` er derfor det stabile håndtaket for egen-data.

For å eksplisitt tvinge på i `~/.bashrc` / `~/.zshrc`:

```bash
# ~/.zshrc
export NAV_PILOT_TELEMETRY_ENABLED=1
```

### Verifisering

Kjør kommando med `--verbose` eller debug-logging for å se telemetri-status:

```bash
# Telemetri sendes stille. Hvis den feiler, ser du advarsel:
$ nav-pilot list
# ingen endpoint kreves; standard endpoint brukes automatisk
```

### Dashboard-eksempler (Grafana / Prometheus)

> **Tell ikke utviklerbygg som enheter.** Lokale bygg, tester og benchmark-kjøringer sender `version="dev"`, ofte fra en ny Linux-maskin hver gang. Filtrer dem bort med `version!="dev"` i spørringer mot `nav_pilot_info`, ellers kan antallet enheter hoppe i uker med mange slike kjøringer (#3197). Arkivet i copilot-metrics filtrerer dem allerede bort.

> **Viktig: bruk `sum_over_time`, ikke `increase()`.** Seriene har ingen etikett per prosess,
> så alle kjøringer på en maskin skriver til samme serie, og hver starter på sin egen 1.
> `increase()` ser det som en flat linje og gir 0. Derfor sender CLI-en hvert teller- og
> histogrampunkt som det som er nytt siden forrige eksport som kom fram, og sender ikke
> punkter som ikke har endret seg (`newOnlyExporter` i `internal/telemetry/telemetry.go`). Målere (gauges) sendes som før.
> Da er `sum_over_time` over samplene riktig antall, også for en lang økt som eksporterer
> hvert 10. sekund. Punktene er fortsatt merket kumulative, fordi det er formen som kommer
> fram til Mimir. Versjoner før #1246 sendte alt på nytt hver 10. sekund, så lange økter
> fra dem er talt mange ganger. Histogrammer aggregeres med
> `sum by (le) (sum_over_time(<metric>_bucket[<range>]))` før `histogram_quantile`.

**Daglige installs per scope:**
```promql
sum by (scope) (sum_over_time(nav_pilot_install_items_total[1d]))
```

**Kommando-varighet p95 per kommando:**
```promql
histogram_quantile(0.95, sum by (command, le) (sum_over_time(nav_pilot_command_duration_ms_bucket[$__range])))
```

**Feiltakt (% feil av alle kommandoer):**
```promql
100 * sum(sum_over_time(nav_pilot_command_error_total[$__range]))
    / clamp_min(sum(sum_over_time(nav_pilot_command_duration_ms_count[$__range])), 1)
```

**Sync-konflikter (totalt) per scope:**
```promql
sum by (scope) (sum_over_time(nav_pilot_sync_conflicts_total[$__range]))
```

**Antall kommandokjøringer per versjon:**
```promql
sum by (version) (sum_over_time(nav_pilot_command_duration_ms_count[$__range]))
```

### Aggregering til BigQuery og datakontrakt (mimir_daily)

Nattjobben `copilot-mimir-daily` samler gårsdagens Mimir-aggregater i tabellen `copilot_metrics_staging.mimir_daily`. Se [apps/copilot-metrics/README.md](../../apps/copilot-metrics/README.md#mimir-daily-copy) for den fullstendige datakontrakten (spørrelogikk for #902, terskel på minst fem enheter for enhetsmerkede serier, og skille mellom manglende rader, skjerming og observerte nullverdier).

Koden for `nav_pilot_session_*` ble lagt inn 12. oktober 2026 (commits `ee4b37e5` for Copilot og `14c5bde6` for opencode). Dette er datoen koden kom inn i repoet, ikke tidspunktet da alle utviklere installerte og tok i bruk den nye versjonen. Fravær av rader har ukjent årsak og kan ikke uten videre tolkes som null aktivitet.

## Metrikker som er fjernet

`nav_pilot_command_total` og `nav_pilot_local_server_total` finnes ikke lenger.

`command_total` var label for label identisk med `nav_pilot_command_duration_ms_count`:
samme funksjon, samme `attrs`-slice, ett `Add` og ett `Record`. Histogrammets `_count`
*er* antallet kommandoer. Bruk den. De så forskjellige ut en periode fordi tellere ble
sendt som delta og forkastet, mens histogrammer kom fram hele tiden.

`local_server_total` skrev samme hendelse fra samme kall som
`nav_pilot_local_ready_seconds`, som nå har `outcome`. Den ene verdien den hadde for seg
selv, `hung`, kunne aldri komme fram: kallet sender `Status()`, og bare `Health(ctx)`
produserer `hung`. Den har rapportert `ready` og ingenting annet.

**En måling per spørsmål.** To metrikker som svarer på det samme er ikke redundans,
det er to tall som kan bli uenige.

> En ferdig Grafana-dashboard ligger i [`dashboards/nais/nav-pilot-cli.json`](../../dashboards/nais/nav-pilot-cli.json)
> (uid `copilot-nav-pilot-cli`). nav-pilot-telemetrien finnes bare i nais-org-en, så dashboardet hører hjemme i Grafanaen som leser den (`X-Scope-OrgID: nais`). Spørringene er robuste mot manglende data under utrulling
> (`or vector(0)`, `clamp_min(...)`-vakter). Eksakte Prometheus-serienavn (suffiks som
> `_bucket`/`_sum`/`_count`, evt. enhetssuffiks, og `target_info` for ressursattributter)
> bør verifiseres mot den faktiske datakilden og justeres ved behov.
>
> Dashboardet for lokal inferens, [`dashboards/nais/nav-pilot-local.json`](../../dashboards/nais/nav-pilot-local.json),
> lages av `scripts/build-local-dashboard.py`. Endre skriptet, ikke JSON-fila. CI kjører
> `scripts/build-local-dashboard.py --check` og feiler hvis fila ikke stemmer med skriptet.
> Automatisk opplasting til Grafana er parkert: det krever et servicekonto-token for Grafana
> som hemmelighet i repoet, og den som eier Grafana-mappa må avgjøre det. Til det er avgjort,
> importeres begge dashboardene for hånd (#1206).

### Alarmer (foreslåtte)

| Alarm | Betingelse | Aksjon |
|-------|-----------|--------|
| Høy feiltakt | `error_rate > 10%` over 1 time | Sjekk feil-logg; rollback hvis kritisk |
| Lang kjøringstid | p95 `command_duration_ms` > 30s | Profilering; nettverksjekk |
| Mange konflikter | `sync_conflicts_total` > 100 per time | Gjennomgå merge-logikk |

---

## 4. Privacy & Security

### Tilgang
- **Nav Pilot-team** (DevOps, Platform): Les-tilgang til Prometheus/Grafana dashboard
- **Telemetry-operator**: Vedlikehold av OTLP-collector
- **Ingen**: Innholdet av filer, instruksjoner eller persondata

### Oppbevaringstid
- **Råmetrikker (Prometheus)**: 15 dager (default retention)
- **Aggregerte metrikker (Grafana dashboards)**: Lagret i repo; historikk beholdes på ubestemt tid
- **Stopp av innsamling**: Brukere kan stoppe videre innsamling ved å deaktivere telemetri (se under).
  Allerede sendte data styres av backend-retention.

### Personvern-garantier
- ✅ Ingen IP-adresser eller User-Agent som OTel-attributter i metrikksdata (merk: transport/ingress kan likevel se og evt. logge IP).
- ✅ Ingen rå maskinidentifikator (hostname/MAC); kun pseudonymisert `device_id` (SHA256-hash, 12 hex-tegn), som fortsatt er en personopplysning
- ⚠️ `device_id` gir likevel oppløsning per maskin på de fleste metrikkene (pseudonymt), ikke kun som globale aggregater.
  Den kan ikke knyttes til person/team uten en ekstern mapping.
- ⚠️ Kardinalitet: `device_id` (og `version`) er høy-kardinalitets-etiketter. I en stor pilot kan
  antall tidsserier vokse raskt i Prometheus — vurder å droppe/aggregere `device_id` i collector
  hvis kostnad/kardinalitet blir et problem.
- ✅ Telemetri kan deaktiveres eksplisitt (`NAV_PILOT_TELEMETRY_ENABLED=0`)
- ✅ Ikke delt med tredjeparter

### Deaktivering

For å **deaktivere telemetri**:

```bash
# Eksplisitt av
export NAV_PILOT_TELEMETRY_ENABLED=0
```

For å **permanent deaktivere** (foreslått for CI/automatisering):

```bash
# Legg i ~/.zshrc eller tilsvarende
export NAV_PILOT_TELEMETRY_ENABLED=0
```

**Effekt av deaktivering:**
- Ingen data sendes til collector
- Metrikker som ligger usendt i `~/.nav-pilot/telemetry-spool/`, slettes
- nav-pilot kjører identisk ellers
- Ingen overhead eller ytelsestap

---

## 5. Aktivering — Steg for steg for pilot-brukere

### A. Enkel aktivering (anbefalt for demo)

```bash
# 1. Kjør nav-pilot som vanlig (telemetri er på som standard)
nav-pilot install nav-pilot

# 2. Data sendes automatisk til backend
# (ingen output, veldig stille)
```

### B. Permanent eksplisitt aktivering (utviklermaskin, valgfritt)

```bash
# 1. Åpne shell-konfigfil
vim ~/.zshrc  # eller ~/.bashrc, ~/.config/fish/config.fish osv.

# 2. Legg til på slutten:
export NAV_PILOT_TELEMETRY_ENABLED=1

# 3. Last inn shell på nytt
source ~/.zshrc

# 4. Verifiser
echo $NAV_PILOT_TELEMETRY_ENABLED  # → 1
nav-pilot list
```

### C. Deaktivering (hvis du ombestemmer deg)

```bash
# Legg til i ~/.zshrc:
export NAV_PILOT_TELEMETRY_ENABLED=0

# Reload
source ~/.zshrc

# Verifiser
echo $NAV_PILOT_TELEMETRY_ENABLED  # → 0
```

### D. Sjekke status

```bash
# Er telemetri aktivert? (default er aktivert)
if [ "${NAV_PILOT_TELEMETRY_ENABLED:-1}" = "0" ] || [ "${NAV_PILOT_TELEMETRY_ENABLED:-1}" = "off" ]; then
  echo "✗ Telemetri deaktivert"
else
  echo "✓ Telemetri aktivert"
  echo "  Endpoint: ${NAV_PILOT_TELEMETRY_ENDPOINT:-https://collector-internet.nav.cloud.nais.io/v1/metrics}"
fi
```

---

## FAQ

**Sender nav-pilot data når telemetri er deaktivert?**  
Nei. Hvis `NAV_PILOT_TELEMETRY_ENABLED` settes til `0`/`off`, kjører en no-op telemetry recorder. Null overhead.

**Hva om standard-endpoint ikke er nåbar?**  
Telemetri logger en advarsel og feiler gracefully. Kommandoer kjører fortsatt normalt.

**Kan jeg se hva som blir sendt?**  
Ja. Se `internal/telemetry/telemetry.go` i `cli/nav-pilot/` for full liste over metrikker og dimensjoner.

**Hvordan rapporterer jeg telemetri-bug eller privacy-bekymring?**  
Kontakt `@nav-pilot-team` eller lag issue i `navikt/copilot#issues` med tag `telemetry`.

**Brukes telemetri fra CI/CD?**  
Ja. CI-kjøringer klassifiseres med `execution_context` (for eksempel `ci_github_actions`) slik at dashboards kan skille dem fra organisk CLI-bruk. Du kan fortsatt deaktivere telemetri i pipelines:
```yaml
# .github/workflows/ci.yml
env:
  NAV_PILOT_TELEMETRY_ENABLED: "0"
```

**Når avsluttes pilot-programmet?**  
Planlagt: Q4 2026. Da blir telemetri gjort obligatorisk (eller stilt av). Pilot-brukere får varsel.

---

## Teknisk referanse

- **Eksport**: OpenTelemetry (OTLP/HTTP) til NAV sin Prometheus/Grafana-stack
- **Sendefrekvens**: Hver 10. sekund (batch)
- **Timeout**: 2 sekunder per batch
- **Ved avslutning**: nav-pilot venter ikke på nettet. Den siste eksporten skrives til `~/.nav-pilot/telemetry-spool/`, og nav-pilot starter `nav-pilot __telemetry-send` i en egen sesjon før den avslutter. Denne prosessen sender fila og sletter den, og avslutter så. Den lever i høyst 15 sekunder, og du kan se den i `ps` så lenge. Den har ingen terminal og skriver ingenting. Feiler sendingen, for eksempel bak en brannmur, blir fila liggende, og neste nav-pilot sender den i bakgrunnen. En lås på `.send.lock` hindrer at to prosesser sender de samme filene samtidig. Låsen slippes når prosessen avslutter. Hver fil får i tillegg navnet `.sending` før den sendes, så den bare sendes av én prosess, også der låsen ikke virker. Dør prosessen midt i sendingen, blir fila liggende til den er en uke gammel og slettes da usendt. Får en sending ikke svar mens nav-pilot kjører, sendes den på nytt uendret, med de samme målingene og tidsstemplene, før neste sending. Hadde mottakeren allerede tatt imot den, forkaster Mimir kopien. nav-pilot tar vare på høyst fem slike sendinger. Blir det flere, legges tallene i den neste sendingen, som før. Mangler svaret når nav-pilot avslutter, eller avviser mottakeren kopien, havner sendingen i `telemetry-spool` og får nytt tidsstempel. Da kan den telles to ganger. Det er sjeldent og godtatt, fordi tallene viser bruk og ikke brukes til fakturering. `--version` og `--help` sender ingenting.
- **Ingen egen prosess**: inne i cplt-sandkassen (cplt reagerer på prosesser som forlater økten med `setsid`) og når telemetrien er slått av. Da venter fila på neste nav-pilot.
- **Tidsstempel**: En fil som sendes senere, får tidsstempelet til sendetidspunktet. Mimir avviser målinger som er eldre enn vinduet for målinger i feil rekkefølge (30–60 minutter), så en fil fra kvelden før ville ellers gått tapt. Starttidspunktet beholdes.
- **Språk**: Go 1.26+
- **Avhengigheter**: `go.opentelemetry.io/otel/*` (se `go.mod`)

For implementeringsdetaljer, se:
- `cli/nav-pilot/internal/telemetry/telemetry.go`: initialisering og recording
- `cli/nav-pilot/internal/cli/cli.go`: integrasjon med kommandoer
- `cli/nav-pilot/internal/telemetry/telemetry_test.go`: enhetstester
