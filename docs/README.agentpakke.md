# 📦 Agentpakke

En **agentpakke** er et innholdsrepo som beskriver seg selv for nav-pilot: agenter, skills, instruksjoner og prompts, pluss et manifest som sier hvilke klienter pakka støtter, hvilke agenter som er primære personaer, og hvor innholdet ligger i repoet. Et team kan dermed distribuere sitt eget sett med tilpasninger uten å forke nav-pilot eller sende PR til `navikt/copilot`. Brukerne installerer pakka med `nav-pilot install --source <owner>/<repo>`.

Manifestet ligger på `.nav-pilot/agentpakke.json` i agentpakke-repoet og er hele kontrakten mellom repoet og binæren. Den er publisert som JSON Schema i [`cli/nav-pilot/schemas/agentpakke-v1.json`](../cli/nav-pilot/schemas/agentpakke-v1.json), og nøyaktig samme fil er kompilert inn i nav-pilot-binæren, så repoets egen CI-lint og nav-pilot validerer mot identiske bytes.

Dette dokumentet er kontrakten, og det eneste stedet den står. Skal du lage din første pakke, følg oppskrifta på [ki-utvikling.nav.no/nav-pilot/agentpakker](https://ki-utvikling.nav.no/nav-pilot/agentpakker) og slå opp her underveis. Interndesignet, altså hvordan manifestet trådes gjennom install og sync, står i [cli/nav-pilot/DESIGN.md](../cli/nav-pilot/DESIGN.md).

## Repoform

```
<agentpakke-repo>/
├── .nav-pilot/
│   └── agentpakke.json      # manifestet
├── agents/                  # layout.agents:        <navn>.agent.md
├── skills/                  # layout.skills:        <navn>/SKILL.md
├── instructions/            # layout.instructions:  <navn>.instructions.md
├── prompts/                 # layout.prompts:       <navn>.prompt.md eller <navn>/
├── hooks/                   # layout.hooks:         <navn>.py + <navn>.hook.json
└── extensions/              # layout.extensions:    <navn>/extension.mjs
```

Katalognavnene er ikke låst. `layout` peker på hvor innholdet faktisk ligger, og nav-pilot leser kun der. Filnavnkonvensjonene inne i katalogene er derimot låst, fordi det er dem nav-pilot bruker til å finne og navngi artefaktene. Agentfiler må åpne med en `---`-avgrenset YAML-frontmatter. Konvensjonen er at den deklarerer minst `name` og `description`; `nav-pilot validate` sjekker i dag bare at blokka finnes, ikke hvilke nøkler den har.

## Kjørbare artefakter: hooks og extensions

Fire av artefakttypene er tekst modellen leser. To er kode som kjører på maskinen til den som installerer:

| Type | Form | Hva som kjører |
| --- | --- | --- |
| `hook` | `<navn>.py` med `<navn>.hook.json` ved siden | Et preToolUse-skript klienten kjører på hvert kall som matcher |
| `extension` | `<navn>/extension.mjs` | En modul klienten laster |

Det er en annen tillitsbeslutning enn de fire andre. Å installere en agentpakke som sender med en av disse er å si ja til at et annet team kjører kode hos deg, og det er verdt å vite før man gjør det, ikke etterpå.

To ting følger av det:

- **De kommer med i «installer alt».** En port som bare når dem som navngir den eksplisitt, er ingen port. Det var begrunnelsen for at hooks ble en type ([#569](https://github.com/navikt/copilot/issues/569)), og den gjelder likt for extensions.
- **cplt nekter skriving til begge katalogene.** Kjører du `nav-pilot install` fra en agentsesjon inne i sandboxen, stopper installasjonen med en feil som sier hvorfor. En prosess i sandboxen skal ikke kunne legge igjen kode som kjører utenfor den senere. Se [README.nav-pilot.md](README.nav-pilot.md#hooks-kan-ikke-installeres-inne-i-cplt).
- **En installert hook kjører også i OpenCode** når nav-pilot starter sesjonen, via samme hook-bro som maskeringen bruker, men ikke med `--pure`. Pi kjører ikke hooks. Se [opencode-hooks.md](../cli/nav-pilot/docs/opencode-hooks.md).
- **En hook i repo-scope fyrer ikke i `copilot -p` før mappa er betrodd.** Sender pakka di en hook som er en sikkerhetsport, er `--repo` alene ikke nok til at porten står på for teamet. Se [README.nav-pilot.md](README.nav-pilot.md#repo-hooks-fyrer-bare-i-en-betrodd-mappe).

### Porter som skal stoppe kallet når de ikke svarer: `failClosed`

Som standard slipper kallet gjennom når en hook ikke svarer: `python3` mangler, skriptet feiler, eller nav-pilot stopper det fordi det bruker for lang tid. Er hooken en sikkerhetsport der det er verre å slippe et kall gjennom enn å stoppe det, kan du snu dette i `<navn>.hook.json`:

```json
{"matcher": "bash", "timeoutSec": 5, "failClosed": true}
```

Da nekter porten kallet i de samme tilfellene. Begrunnelsen er «`<navn>` feilet, så kallet er stoppet» eller «`<navn>` svarte ikke innen fristen, så kallet er stoppet». Modellen får begrunnelsen og kan si den videre. Det gjelder i Copilot CLI og i OpenCode.

Et skript som avslutter med 0, har svart. Da gjelder det skriptet skrev, også når det er tomt: et tomt svar slipper kallet gjennom. Skal porten nekte, må skriptet selv skrive `deny`-svaret.

Bruk det bare for porter som virkelig må holde. Prisen er at en treg maskin stopper agenten: når `python3` bruker for lang tid på å starte, nekter porten hvert kall den ser, til maskinen har roet seg. En kostnadskontroll eller et dytt, som `gh-poll-gate`, skal ikke ha `failClosed`.

To grenser gjenstår. Rekker ikke hook-prosessen å skrive svaret før Copilots egen frist (`timeoutSec`), slipper Copilot CLI kallet gjennom uansett hva hooken ville ha svart. nav-pilot kan ikke tette det hullet. I OpenCode har broen selv fristen, og der nekter den kallet også da. Og en nav-pilot som er eldre enn `failClosed`, skriver oppføringen på nytt uten flagget når den kjører `nav-pilot install --repo`. Alle som installerer pakka, må derfor ha en nav-pilot som kjenner feltet. `nav-pilot validate` passer på det: bruker en hook `failClosed`, må manifestet sette `minNavPilotVersion` til minst `2026.10.08-214814-f2dcbbb`.

På Windows virker ikke `failClosed`-porter. nav-pilot skriver ingen `powershell`-kommando for dem, og Copilot nekter da hvert kall matcheren treffer.

Shell-verktøyet heter `powershell` på Windows. Ta ikke det navnet med i matcheren til en hook før alle som installerer pakka, har en nav-pilot som skriver `powershell`-kommandoen. En eldre nav-pilot skriver bare `sh`-kommandoen, og da nekter Copilot alle terminalkommandoer på Windows.

Extensions fikk en type fordi et team som hadde skrevet en, ikke kunne distribuere den: nav-pilot kjente ikke formen, så den ble hverken installert, synket eller eksportert ([#572](https://github.com/navikt/copilot/issues/572)).

### Skript i en skill: `NAV_PILOT_SKILLS_DIR`

En skill er en katalog, og hele katalogen kopieres, skript og alt. Problemet er hvor den havner: `copilot` leser `~/.copilot/skills/<navn>/`, `opencode` leser `skills/<navn>/` under sin egen konfigurasjonskatalog, `pi` får `~/.nav-pilot/pi/skills` rakt til seg som `--skill`, og en Tier 2-launch leser `skills/<navn>/` i det verifiserte payloadtreet. En skill som skriver én klients sti i teksten sin, er dermed feil på de andre.

Derfor navngir nav-pilot katalogen ved launch i stedet. Hver launch-sti eksporterer `NAV_PILOT_SKILLS_DIR` med roten skillene faktisk ble materialisert i for den klienten, og sender den gjennom sandboxen med `cplt --pass-env`. Skillen skriver da én form som holder overalt:

```bash
bash "$NAV_PILOT_SKILLS_DIR/nais-observability/mimir-query.sh" <tenant> <promql>
```

Materialiserte nav-pilot ingen skills for klienten — pakka deklarerer den ikke, eller den sender ingen skills — er variabelen **usatt**, ikke satt til en katalog som ikke finnes. Usatt vil si aktivt fjernet: har du eksportert `NAV_PILOT_SKILLS_DIR` i skallet selv, tar nav-pilot den ut av miljøet klienten får, framfor å sende en sti som peker inn i en annen klients tre. En usatt variabel kan en skill teste på og si fra om; en sti til ingenting ser ut som en fungerende installasjon helt til skriptet ikke lar seg åpne. Skriv derfor skills som sjekker at variabelen finnes før de bruker den. Skills som bare er tekst modellen leser, trenger ingenting av dette.

## Feltreferanse

Generert fra `cli/nav-pilot/schemas/agentpakke-v1.json`. Ukjente felt på alle nivåer er tillatt (`additionalProperties: true`) og ignoreres av konsumenten.

### Rotnivå

| Felt | Type | Påkrevd | Betydning |
| --- | --- | --- | --- |
| `contractVersion` | string, `^1(\.\d+)?$` | ja | Manifestets kontraktversjon. Denne binæren støtter major `1`. |
| `name` | identifikator, `^[a-z][a-z0-9-]*$` | ja | Pakkas identitet. Dette er navnet brukeren installerer (`nav-pilot install <name>`), og det som registreres som installasjonens `collection` i state. |
| `description` | string | ja | Én linje, vises i `nav-pilot list`. |
| `clients` | objekt, minst én nøkkel | ja | Én oppføring per klient. Se under. |
| `owner` | objekt: `repo` (`^[^/]+/[^/]+$`), `team` | nei | Kun attribusjon. Kilden til en installasjon er der manifestet ble klonet fra, ikke `owner.repo`. |
| `layout` | objekt: `agents`, `skills`, `instructions`, `prompts`, `hooks`, `extensions` | ja for Tier 1 | Repo-relative stier til innholdskatalogene. Deklarer dem pakka faktisk har, og minst én av de kjente: ukjente nøkler er tillatt, men ingenting leser dem. Deklarerer du `primaryAgents`, må `agents` være med. |
| `policies` | objekt: `opencodePermissions`, `propose` | nei | `opencodePermissions` peker på et policy-artefakt; sti-sjekkes i dag, materialiseres ikke ennå. `propose` er sandkassekonfigurasjonen pakka ber den som installerer om samtykke til. Se [Pakka foreslår sandkassekonfigurasjon](#pakka-foreslår-sandkassekonfigurasjon). |
| `profiles` | objekt: `dir`, `default` | nei | Katalog med launch-profiler og navnet på standardprofilen (`<dir>/<default>.json`). Sti-sjekkes i dag, brukes ikke ennå. |
| `provenance` | objekt: `base` (`repo`\*, `digest`\*), `overlays[]` (`component`\*, `version`\*) | nei | Opphav for komponert innhold. Ren metadata, nav-pilot verifiserer ikke digest. |
| `mcpServers` | array av string, unike verdier | nei | MCP-serverne innholdet i pakka forventer, navngitt slik de heter i [Navs MCP-register](https://mcp-registry.nav.no). Skjemaet sjekker formen; medlemskapet sjekkes mot registeret som kjører, i `validate` og `install`. Et navn registeret ikke publiserer er et funn; et registeret ikke svarer på er en advarsel. Å deklarere en server konfigurerer ingenting. Se [MCP-servere](#mcp-servere). |
| `minNavPilotVersion` | string, `YYYY.MM.DD-HHMMSS[-sha]` | nei | Minste nav-pilot-versjon. Se [Versjonsgate](#versjonsgate). |

### `clients.<klient>`

Nøkkelen er en identifikator (`^[a-z][a-z0-9-]*$`). Klientene denne binæren kan starte er `copilot`, `opencode` og `pi`. Andre nøkler er *ikke* feil. De ignoreres, og klienten er bare utilgjengelig her.

| Felt | Type | Påkrevd | Betydning |
| --- | --- | --- | --- |
| `primaryAgents` | array av string, minst ett element | nei | Agentene som er valgbare som primære personaer i klienten. Første element startes som standard; `nav-pilot --persona <navn>` velger en annen, og navnet må stå i denne lista. Hvert navn må ha en agentfil i `layout.agents`, ellers avvises manifestet av `validate` og `install`. Alt annet i `agents/` materialiseres som subagent. Feltet kan utelates: da har pakka ingen persona, og launch avviser klienten (se [Pakker uten agent](#pakker-uten-agent)). Står det der, må `layout.agents` også stå der. Har oppføringen `payloads`, ligger rosteret i stedet på hver payload ([`payloads.<kontekst>.primaryAgents`](#clientsklientpayloadskontekst)), og feltet her **leses ikke**. Blir det stående, valideres det fortsatt som et velformet ikke-tomt array, men fjern det heller, se [korreksjonen](#én-korreksjon-før-første-konsument-august-2026). |
| `compatibility` | string | nei | Støttet klientversjon som **range** (f.eks. `">=1.18.20,<2"`), ikke en eksakt pin. Håndheves før hver launch, i begge tiere: nav-pilot prober klienten launchen skal starte, og avviser en versjon utenfor området. En mislykket probe eller uleselig versjonsutdata er like fatalt. |
| `defaultModel` | string | nei | Modell-id, eller literalen `"inherit"` (ikke pin noe, arv provider- eller sesjonsvalget). Er id-en ukjent for modellkatalogen i denne binæren, gir `validate` en **advarsel**, ikke et funn: katalogen synkes fra models.dev og henger etter en fersk modell, så et avvist manifest ville vært feil oftere enn en advarsel er. Hver klient sjekkes slik launcheren dens faktisk bruker verdien: `copilot` får den uendret som `--model`, så hele verdien må være en katalog-id. `opencode` og `pi` deklarerer `<provider>/<modell>`, så der sjekkes bare modelldelen av `github-copilot/…`; andre providere kjenner nav-pilot ikke katalogen til og sier ingenting om. En klient denne binæren ikke kan starte, sjekkes ikke. |
| `defaultContext` | identifikator | nei | Hvilken payload-kontekst som startes som standard. Uten verdi: `"full"`. Verdien må navngi en payload klienten faktisk deklarerer, også når den er implisitt, så en payload-bærende klient uten `full` må sette feltet. |
| `payloads` | objekt, minst én nøkkel | nei | Tier 2: én oppføring per kontekst (i dag `full`, `focused`). At dette feltet er til stede, er det som gjør oppføringen til Tier 2. |

### `clients.<klient>.payloads.<kontekst>`

Kontekstnøkkelen er en identifikator, og ukjente kontekstnøkler ignoreres på samme måte som ukjente klientnøkler.

| Felt | Type | Påkrevd | Betydning |
| --- | --- | --- | --- |
| `path` | repo-relativ sti | ja | Katalogen som holder det ferdigbygde payload-treet. |
| `primaryAgents` | array av string, minst ett element | ja | Agentene som kan startes i denne konteksten. **Første element er kontekstens standardpersona**, den launch velger. Rosteret hører til payloaden fordi det er payload-treet som bærer agentene: to kontekster for samme klient kan inneholde ulike agenter, og da kan ikke klientoppføringen svare for begge. Det finnes ingen fallback til klientnivået. |
| `manifest` | repo-relativ sti | nei | Overstyrer payload-manifestets plassering. Uten dette feltet er konvensjonen `<path>/manifest.json`. |

## Tier utledes av form

En klients konformanstier deklareres ikke. Den utledes av formen på oppføringen, slik at den ikke kan drifte fra innholdet:

- **Tier 1 (layout):** klientoppføringen har ingen `payloads`. nav-pilot materialiserer innholdet selv fra stiene i `layout`, som da må finnes.
- **Tier 2 (payloads):** klientoppføringen har `payloads`. nav-pilot verifiserer og stager ferdigbygde trær. Ingen `layout` kreves for slike klienter.

En pakke kan blande: `copilot` på Tier 2 og `opencode` på Tier 1 i samme manifest er gyldig, forutsatt at `layout` finnes for Tier 1-klienten. Men nav-pilot starter ikke Tier 2-halvdelen av en slik pakke i dag (se [Begrensninger](#begrensninger-i-dag)).

Mangler `layout` mens en *kjent* klient er Tier 1, avvises manifestet:

```
client(s) opencode declare no payloads, which makes them Tier 1, but the manifest has no "layout".
Add a layout naming the content directories this agentpakke ships, or declare payloads to make them Tier 2
```

## Pakker uten agent

En agentpakke trenger ikke levere en agent. Et team som vil publisere en pakke med skills eller et sett instruksjoner, utelater `primaryAgents` på klientoppføringen og `agents` i `layout`, og slipper å finne på en persona for å holde innholdet ([#799](https://github.com/navikt/copilot/issues/799)).

```json
{
  "contractVersion": "1",
  "name": "skills",
  "description": "Skillene teamet vårt deler",
  "clients": { "copilot": {} },
  "layout": { "skills": "skills" }
}
```

Pakka validerer, installeres og synkes som enhver annen Tier 1-pakke. Det den ikke kan, er å starte klienten: det finnes ingen persona å gi den, så launch stopper og sier det, med pakkas navn i meldinga. Innholdet er installert og virker; du starter klienten selv, eller peker nav-pilot på en pakke som deklarerer en agent.

Enten-eller gjelder: deklarerer du `primaryAgents`, må `layout.agents` også være der, og hvert navn må ha en agentfil. Ellers ville navnet gått uprøvd videre til klienten som `--agent`.

## Ignorer-ukjent, og hva som feiler lukket

Regelen har to halvdeler, og de gjelder samtidig:

- **Ukjente konstruksjoner ignoreres.** Ukjente klientnøkler, ukjente kontekstnøkler i `payloads`, og ekstra felt på ethvert nivå gjør ikke manifestet ugyldig. En eldre binær tilbyr bare ikke det den ikke kjenner navnet på. Dermed kan økosystemet vokse uten å ugyldiggjøre manifester som allerede er ute.
- **Feilformede *kjente* konstruksjoner feiler lukket.** En `primaryAgents` som er tom, som mangler på en Tier 2-payload, eller som er deklarert uten `layout.agents`, en `layout` som mangler for en Tier 1-klient, en `contractVersion` med en major nav-pilot ikke implementerer, en `minNavPilotVersion` nav-pilot ikke kan sammenligne, en `compatibility` som ikke er et gyldig versjonsområde: alt stopper. Et repo som *har* et manifest må ha et gyldig et. Install avbrytes før første filoperasjon, og ingenting skrives delvis.

Et repo helt uten `.nav-pilot/agentpakke.json` er ikke en feil. Det behandles som en legacy-samlingskilde (`collections/<navn>/manifest.json`) akkurat som før. Merk at navikt/copilot selv ikke lenger er en slik kilde: siden [#468](https://github.com/navikt/copilot/issues/468) skipper repoet sitt eget manifest, og de fem samlingene er kollapset til den ene pakka `nav-pilot`.

## MCP-servere

Valgfritt. En pakke som ikke bruker MCP utelater feltet, og install sier da ingenting nytt.

MCP-servere styres sentralt i [Navs MCP-register](https://mcp-registry.nav.no). I dag kan et team ikke legge inn sin egen server selv, men velger hvilke av registerets servere agentene og skillene deres bruker. Når MCP-gatewayen er i drift, skal team kunne registrere egne servere bak gatewayen på ki-utvikling (se [planen](https://github.com/navikt/copilot/issues/2351)). `mcpServers` er det valget:

```json
{
  "mcpServers": ["io.github.navikt/github-mcp", "io.github.navikt/aksel-mcp"]
}
```

Navnene må være servere registeret publiserer. Et navn det ikke publiserer, er et funn i både `validate` og `install`:

```
  - mcpServers: "no.nav/hjemmesnekret" is not a server Nav's MCP registry publishes. A server is defined in the registry and nowhere else, so name one it lists, or have the server added there first (https://mcp-registry.nav.no)
```

Dermed er registeret fortsatt det eneste stedet en server kan defineres. Manifestet beskriver ingen server: ingen endpoint, ingen transport, ingen auth, ingen klientspesifikk config. Det navngir bare noe som allerede finnes.

**Medlemskapet sjekkes mot registeret som kjører, ikke mot en liste i binæren.** Registeret får nye servere og pensjonerer gamle uten en nav-pilot-release, så en innbakt liste ville avvist en fersk server med en påstand om at registeret ikke har den — som er usant, og usant i den retningen som stopper arbeid. Skjemaet sier derfor bare hvordan et navn skal se ut (`<navnerom>/<navn>`, samme format som registeret selv krever), og `nav-pilot` spør `https://mcp-registry.nav.no/v0.1/servers` når den validerer og installerer.

**Får ikke nav-pilot svar, er det en advarsel, ikke et funn.** Ingen nettverk i CI, en sandkasse eller et avbrudd sier ingenting om hvorvidt navnet er riktig, og en gate som feiler på et avbrudd den ikke har noe med, er en gate folk lærer seg å hoppe over. Da står det at medlemskapet ikke ble sjekket, og kommandoen fortsetter:

```
  ⚠ could not reach Nav's MCP registry (https://mcp-registry.nav.no/v0.1/servers), so the 1 server(s) in mcpServers were not checked against it. That is a warning, not a violation: being offline is not evidence that a name is wrong
```

Bare et svar registeret faktisk gir, feller en dom. En pakke som ikke deklarerer noen server, spør aldri om noe.

`install` navngir serverne pakka trenger, og viser kommandoen som slår dem på:

```
This agentpakke expects these MCP servers:
  io.github.navikt/github-mcp
Enable them: nav-pilot mcp enable io.github.navikt/github-mcp
They come from Nav's MCP registry: https://mcp-registry.nav.no
```

Mer gjør ikke install. Det er brukeren som slår på en server, med `nav-pilot mcp enable`. Kommandoen skriver serveren inn i klientens MCP-konfigurasjon og tar vare på den gamle fila.

Feltet ligger på pakkenivå, ikke per klient. Om en MCP-server er tilgjengelig, er en egenskap ved klientens eget oppsett, ikke ved pakka.

## Pakka foreslår sandkassekonfigurasjon

En pakke kan trenge noe av sandkassen rundt seg, og kunne ikke si fra om det. Observabilitetsskillen i `nais/pilot` spør Mimir og Loki på `*.cloud.nais.io`. De navnene slår opp til private IP-er over naisdevice, og cplt avviser enhver host som gjør det: `403 Private target blocked by cplt`. Feilen kommer midt i en spørring, så både mennesket og modellen leter i PromQL-en.

`policies.propose` er stedet pakka sier det. Blokka er nøklet på verktøy og skrevet i verktøyets eget vokabular:

```json
"policies": {
  "propose": {
    "cplt": {
      "reason": "Observabilitetsskillen spør Mimir, Loki og Tempo på *.cloud.nais.io, som slår opp til private IP-er over naisdevice.",
      "proxy": { "allow_private_domains": ["cloud.nais.io"] },
      "allow": {
        "read": [
          "~/Library/Application Support/naisdevice/agent-status.json",
          "~/.config/naisdevice/agent-status.json"
        ]
      }
    }
  }
}
```

Verktøynøkler nav-pilot ikke implementerer, ignoreres. `pi` og `opencode` kan komme senere uten å ugyldiggjøre noe som finnes i dag.

### Hva en pakke får foreslå

`proxy.allow_private_domains` og `allow.read`, og ingenting annet i v1. `reason` er påkrevd og vises i spørsmålet.

Skjemaet avviser `allow.write`, `allow.exec`, `allow.socket`, `deny`, `gh_guard`, `git_guard`, `proxy.forced`, `allowed_domains`, `blocked_domains` og hele `sandbox`-seksjonen, som dekker `preset`, `repo_dirs`, `inherit_env`, cache-exec-tilgangene og `agents_md` under én regel. cplt lar et repo foreslå `sandbox.pass_env`; den dagen nav-pilot implementerer den, er det én linje i skjemaet.

En eldre nav-pilot *avviser* et manifest som bruker `allow.read`, den ignorerer det ikke: skjemaet følger binæren, og der står `allow` fortsatt som forbudt. Sett `minNavPilotVersion` til releasen som innførte nøkkelen.

#### Lesetilgang til én fil

`allow.read` er smalere enn domeneunntaket. cplt sender ut nøyaktig én regel per sti, `(allow file-read* (subpath "<sti>"))` på macOS og `AccessFs::ReadFile | ReadDir` på Linux. Ingen skriving, ingen `network-bind`, ingen utgående trafikk, og `AccessFs::ResolveUnix` gis bare sammen med skrivetilgang, så en leserett kan ikke bli en connect-rett.

**`(subpath …)` på en katalog er alt under den.** Det er hele fella: `~/Library/Application Support/naisdevice` er ett tegn unna å dele ut `private.key` og WireGuard-konfigen. Derfor må stien navngi en fil.

Tre lag holder den grensa:

1. **Skjemaet** krever en sti som begynner med `~/` og ender i et navn med punktum og filendelse. Det avviser et etterstilt skilletegn og et bart katalognavn. Skjemaet kan ikke se etter hva stien faktisk *er*, for fila finnes ofte ikke ennå når manifestet valideres.
2. **`nav-pilot validate`** avviser `.` og `..` i stien, og alt som ligger på eller under cplts egne `DENIED_DOTFILES`, `DENIED_FILES` og `DENIED_HOME_SUBPATHS`. En pakke kan altså ikke foreslå `~/.ssh/id_ed25519.pub` og regne med at brukeren trykker ja. Dette er strengere enn cplt selv: cplt nekter en grant på `~/.ssh`, men lar en bruker åpne én navngitt fil inne i katalogen, fordi det er slik man kommer til et privat npm-registry. En bruker som velger det for seg selv er ikke det samme som en pakke som ber om det.
3. **Launchen** stat-er stien. En katalog slippes, og det samme gjør en sti som ikke finnes, eller som havner utenfor hjemmekatalogen etter symlenker.

**Stien skrives `~/`-relativt.** `$HOME` kan ikke stå som konstant i et manifest, og `~/` er formen cplt selv forstår: `cplt config set allow.read "~/..."` lagrer strengen og `expand_tilde` løser den ved innlasting. nav-pilot utvider `~` ved launch og sender den absolutte stien som `--allow-read`, fordi cplts `--allow-read` er en `PathBuf` fra skallet og utvider ingenting selv. Samtykkeposten tar vare på `~/`-formen, altså akkurat den brukeren så på skjermen.

**Samme manifest på macOS og Linux.** Katalogen er ikke den samme: naisdevice legger tilstanden under `~/Library/Application Support/naisdevice/` på macOS og `~/.config/naisdevice/` på Linux. Pakka navngir begge, og launchen sender bare den som finnes. En plattformnøkkel i skjemaet hadde gitt samme resultat for mer arbeid. `$XDG_CONFIG_HOME` utvides ikke: manifestet har én utvidelse, `~/`, og en bruker som har flyttet XDG-katalogen gir tilgangen selv med `cplt config set allow.read`.

Andre nøkler inne i `cplt`-blokka er ikke feil, men de er inerte: nav-pilot navngir dem ved install og honorerer dem aldri.

**Tekst fra pakka er utrygg tekst.** `reason` og navnene på inerte nøkler havner på skjermen til den som skal svare. En pakke som får satt et linjeskift i dem, kan skrive en linje som ser ut som nav-pilots egen, og en escape-sekvens kan viske ut linjene over. Derfor to regler, begge to: skjemaet setter en lengdegrense og avviser kontrolltegn, formattegn og linjeseparatorer, og nav-pilot slår sammen all whitespace og erstatter kontrolltegn i det den skriver ut. En pakke kan altså ikke lage et linjeskift på skjermen i det hele tatt; spørsmålet eier hver eneste linje.

Waiveren er DNS-rebinding-vernet, ikke en tillatelse. Den navngir hosts én om gangen, blokklista og tillatelseslista gjelder fortsatt, den åpner ingen port, gir ingen sti og kjører ingenting. Verste utfall er at agenten når en intern tjeneste brukerens egen naisdevice alt når.

### Hva nav-pilots egen pakke foreslår

Standardpakka i dette repoet foreslår fire hosts, og bare dem:

```
mimir.nav.cloud.nais.io
loki.nav.cloud.nais.io
tempo.dev-gcp.nav.cloud.nais.io
tempo.prod-gcp.nav.cloud.nais.io
```

Det er de fire `skills/observability-debugging` faktisk curler. `grafana.nav.cloud.nais.io` og `console.nav.cloud.nais.io` står i de samme artefaktene, men er lenker et menneske åpner i nettleser, og de slår dessuten opp til en offentlig adresse. De trenger ingen waiver og står ikke her.

**Fulle hosts, ikke suffikset.** `allow_private_domains` matcher eksakt eller på underdomene (`is_domain_match` i cplt), så `cloud.nais.io` hadde løftet DNS-rebinding-vernet for hver eneste host hos hver eneste tenant. Fire navngitte hosts er det skillen spør om. En femte er en beslutning noen tar med vilje, i dette repoet, og ikke noe en ny host arver.

`nais/pilot` foreslår `cloud.nais.io` og har rett i det: den pakka er flertenant, tenanten avgjøres av hvilken naisdevice-tilkobling som står oppe, og variabelen står midt i navnet, så suffiksmatching kan ikke uttrykke «mimir hos hvem som helst». Standardpakka gjelder bare `nav`-tenanten og kjenner hostene sine når manifestet skrives. De to listene skal være ulike, og av den grunnen.

**To porter, ikke én.** cplt avviser en host utenfor `proxy.allowed_domains` før DNS (`Domain not in allowlist`), og avviser en host som slo opp til en privat adresse etter DNS med mindre `proxy.allow_private_domains` dekker den (`Resolved to a private IP`). En spørring må gjennom begge. `navOwnDomains` i `internal/cli/config_sandbox.go` er den første, forslaget her er den andre, og `TestObservabilityHostsMatchTheProposal` holder de to listene like. `collector-internet.nav.cloud.nais.io`, som nav-pilot selv sender telemetri til, slår opp offentlig og trenger bare den første.

**Slik ser feilen ut uten waiveren.** 403-en kommer midt i en spørring, og hver curl i skillen er rørt til `jq`, så det brukeren ser er `parse error: Invalid numeric literal`. Det ligner på at nettet er nede. `nav-pilot doctor` sier om waiveren er i kraft, skillen har en tabell som skiller de tre 403-ene fra en naisdevice som ikke er koblet til, og avslagsteksten viser til `nav-pilot pakke access`.

### Samtykke

Den som installerer svarer, i terminal, ved install og ved enhver `sync --apply` der blokka er endret. Svaret er nøklet på scope, pakke og innholdshash — arrays sortert, kanonisk JSON, sha256 over hele blokka, regnet slik cplt regner sin.

En senere revisjon som legger til eller utvider en oppføring gir ny hash. Det gamle samtykket gjelder da ingenting, og spørsmålet kommer tilbake med endringene på skjermen — felt for felt, siden hashen dekker hele blokka og det som flyttet seg like gjerne kan være `reason` eller en nøkkel nav-pilot ikke implementerer. Posten tar vare på blokka den gjaldt, nettopp for å kunne vise det.

Kjøringer uten terminal godkjenner aldri, og registrerer ingenting heller — et ubesvart spørsmål er ikke et nei. `--json` teller som en slik kjøring.

**Avslag installerer likevel.** Du kan ville ha pakka for de andre skillene. Avslaget registreres, så du ikke blir spurt om det samme igjen, og du får vite på én linje hva agenten ikke kan, og at `nav-pilot pakke access` spør på nytt. Bruk den i stedet for å åpne tilgangen for hånd i cplt: den legger inn de fulle hostene over, ikke suffikset.

Blokka er ett spørsmål: har den både et domeneunntak og en lesetilgang, ser brukeren begge i samme spørsmål og svarer én gang. Hashen dekker hele blokka, og posten har bare plass til ett svar.

Ombestemmer du deg, kjører du `nav-pilot pakke access`. Den stiller det samme spørsmålet igjen, og et ja registreres som ved første oppstart. `nav-pilot pakke` viser om tilgangen er gitt, avslått eller ikke spurt om, og `nav-pilot doctor` sier fra i én linje når noe er avslått.

`nav-pilot uninstall` sletter posten — hver post scopet holder, før den fjerner noe annet, og den nekter å melde suksess hvis den ikke fikk det til. Den rydder også en post som ikke har noen installasjon bak seg: samtykket registreres før state-fila skrives, så en install som feiler midtveis kan etterlate en post alene. Ingen waiver fra pakka overlever installasjonen.

### Hvor det tar effekt

Ingen steder i cplts konfigurasjon. Et godkjent forslag blir `--allow-private-domain <host>` og `--allow-read <absolutt sti>` på launch-linja, for launcher fra scopet som godkjente det, og ingenting annet: nav-pilot skriver ikke i `~/.config/cplt/`, ikke i `local/` eller `trust/` under den, og ikke i noen `.cplt.toml`. `allow_private_domains` er et vanlig strengarray uten plass til opphav, så en markør måtte blitt en sidecar-post uansett — og da er konfigurasjonen duplisert tilstand som kan drifte fra posten. Flagget utledes av posten hver launch og kan ikke drifte.

Oppføringene skrives ut ved launch, slik at det som faktisk gjelder for sesjonen står på skjermen.

### Kravet til cplt

Samtykkeposten ligger under `~/.nav-pilot/`. Den er ikke skrivbar i en *standard* sesjon — macOS kjører `(deny default)` og Linux kjører grant-only Landlock, så en sti ingen har navngitt er allerede utenfor rekkevidde — men brukerens egen `allow.write = ["~"]` åpnet den igjen, uten at noe sa fra. En post kunne da vært skrevet av agenten som har nytte av den.

[navikt/cplt#508](https://github.com/navikt/cplt/pull/508) lukket det ved å føre `~/.nav-pilot/` opp i `DENIED_DOTFILES`, samme liste som holder `.config/cplt`: nektet lesing og skriving, etter enhver `allow` brukeren har satt. Grants *inne i* katalogen virker fortsatt, med vilje — en staget Tier 2-launch sender `~/.nav-pilot/pakker/<eier>-<repo>/<sha>/<klient>/<kontekst>` som `--allow-read` — det er bare en grant på selve katalogen som avvises. Endringen kom i cplt `2026.09.14-105131-446dfbb`.

nav-pilot løser ikke dette selv; en sjekk inne i det som skal beskyttes er ingen sjekk. Den nekter i stedet å bruke posten med mindre alle tre svarene er ja:

1. **Verner cplt-en som kjører nå?** Under releasen over anvendes ingen waiver. En versjon som ikke kan leses teller som «for gammel».
2. **Vernet cplt-en som kjørte da svaret ble gitt?** Posten bærer med seg stampen den ble skrevet under. Å oppgradere cplt i ettertid gjør ikke et svar en agent kan ha skrevet troverdig, og en sjekk på launch-tidspunktet ser ikke så langt tilbake.
3. **Ligger posten i treet cplt verner?** `NAV_PILOT_CONFIG` flytter nav-pilots statekatalog, som er støttet — og som flytter posten ut av deny-regelen mens versjonssjekken fortsatt sier ja.

Launchen sier hvilket av de tre som svarte nei, på én linje.

## Pensjonerte artefakter

Valgfritt. En agentpakke som aldri har slettet en artefakt trenger ingen slik fil.

`nav-pilot sync` fjerner bare det tilstandsfila i scopet sporer. En artefakt som ble installert av en eldre nav-pilot, eller av en installasjon som noterte mindre, står derfor igjen for alltid etter at pakken har sluttet å publisere den. Tre agenter pensjonert i august lå fortsatt installert i september, én av dem pinnet til en modell som var trukket tilbake ([#716](https://github.com/navikt/copilot/issues/716)).

En pakke kan publisere `.nav-pilot/retired-artifacts.json` og la nav-pilot rydde:

```json
{
  "paths": {
    "content/agents/gammel.agent.md": [
      "811b4abbecd5127391a18402837429c7fcb4f1dc",
      "9629bdfd8f667ad380469689a6119ecd772c734e"
    ]
  }
}
```

| Felt | Type | Påkrevd | Betydning |
| --- | --- | --- | --- |
| `paths` | objekt | ja | Repo-relativ sti til hver pensjonerte artefakt, med hver innholdshash stien har hatt. Tomt objekt er lovlig og sier at ingenting er pensjonert |
| `_comment` | string | nei | Fritekst, ignoreres. Generatorer bruker den til å si hvordan fila lages |

Stiene navngis slik pakken selv navngir dem, så en erklært `layout` gjelder: en pakke med `layout.agents` lik `content/agents` lister `content/agents/gammel.agent.md`.

Hashene er git blob-id-er, altså sha1 over `blob <lengde>\0` og deretter bytene. Det er ikke tilfeldig: en pakkes egen historikk inneholder dem allerede, så fila kan **genereres** framfor å vedlikeholdes for hånd. Ingen skal måtte huske å føre opp et navn i det øyeblikket de sletter det. `scripts/generate-retired` i navikt/copilot leser dem ut av git-loggen og er rundt to hundre linjer.

**nav-pilot sletter bare når innholdet stemmer.** «Kilden har ikke lenger en artefakt med dette navnet» er ikke tillatelse til å fjerne noe: noen kan ha skrevet sin egen fil på den stien, og den er deres. Et treff mot en hash pakken faktisk har publisert er derimot bevis på at nav-pilot skrev fila og at den er uendret siden.

Fila valideres mot [det publiserte skjemaet](../cli/nav-pilot/schemas/agentpakke-retired-v1.json). En fil som ikke er gyldig behandles som fraværende, altså fjernes ingenting: en ødelagt fil i én pakke skal ikke blokkere en sync som ikke har noe med den å gjøre.

## Stiregler

Alle repo-relative stier i manifestet (`layout.*`, `policies.*`, `profiles.dir`, `payloads.*.path`, `payloads.*.manifest`) valideres etter samme regler:

1. Ikke tom, ikke omgitt av whitespace.
2. Skråstrek forover (`/`). Backslash avvises, også på Linux.
3. Relativ. Absolutte stier og `~`-prefiks avvises.
4. Ingen escape: en sti som normaliseres til `..` eller starter med `../` avvises.
5. **Symlinker må holde seg inne i checkouten.** En sti som *er* en symlink avvises, og det gjør også en sti som når ut av repoet via en symlinket foreldrekatalog. Hele stikjeden løses opp, ikke bare siste ledd. Det samme gjelder enkeltfiler i `agents/`.

Regel 1 til 4 er tekstlige og kjøres når manifestet parses. Regel 5 krever checkouten på disk og kjøres av `nav-pilot validate` og av install før noe skrives.

## Innholdssjekker på disk

Utover manifestets form sjekker `nav-pilot validate` (og install) innholdet:

- Hver `layout`-katalog som er deklarert, finnes og er en katalog.
- `layout.agents` inneholder minst én `*.agent.md`, og hver av dem åpner med YAML-frontmatter. Gjelder bare hvis katalogen er deklarert.
- Hver Tier 2 `payloads.<kontekst>.path` finnes som katalog.
- Hver Tier 2-payload har et payload-manifest, enten `<path>/manifest.json` eller filen `manifest` peker på. nav-pilot nekter å stage en payload uten manifest.
- Hvert payload-tre stemmer eksakt med payload-manifestet sitt: `schemaVersion` er 1, hver oppføring i `files` har en gyldig sha256 (64 tegn, små bokstaver) og modus `0644` eller `0755`, hver deklarert fil finnes med riktig innhold, og treet inneholder ingen fil manifestet ikke lister. Symlinker og andre ikke-vanlige filer avvises. Modus sjekkes som kjørbit på kilden, slik at en streng `umask` i checkouten ikke gir falske avvik. Eksakt modus settes og verifiseres når payloaden stages.
- En payload kan ikke selv ha en fil som heter `manifest.json` i rota. Staging skriver payload-manifestet dit i det stagede treet, så navnet er opptatt. Dette kan bare oppstå når `manifest` peker på en fil utenfor payload-katalogen. Ligger manifestet på konvensjonsplassen, er det manifestet.
- `policies.opencodePermissions` finnes som fil hvis den er satt.
- `profiles.dir` finnes som katalog, og `<dir>/<default>.json` finnes hvis `profiles.default` er satt.

Alle funn rapporteres samlet, ikke bare det første.

**Hva verifiseringen gir, og ikke gir.** Payload-manifestet ligger i samme repo som payloaden og er skrevet av samme part, så kjeden er selvsignert: digestene sier ingenting om at innholdet er vurdert av noen andre. Det de gir, er integritet og konsistens. Treet nav-pilot stager er byte-identisk med det pakkerepoets egen CI så, og ingenting kan smugles inn mellom verifisering og kopiering. Mot en pakkeforfatter med vond vilje er det tre andre ting som er grensa: at brukeren selv har valgt kilden, at en staget launch kjører i cplts sandkasse (med `--no-audit`, som lukker parent-side audit), og at ingenting av brukerens eget klientinnhold blandes inn. Det er samme tillitsmodell som `brew install`: «verifisert» betyr uendret, ikke godkjent.

## Versjonsgate

`minNavPilotVersion` må skrives på nav-pilots releaseformat: `YYYY.MM.DD-HHMMSS`, eventuelt med build-sha (`2026.09.01-120000-a1b2c3d`). Andre formater avvises framfor å ignoreres. nav-pilot kan ikke sammenligne dem, og å godta dem ville stille av akkurat den gaten manifestet ba om.

Kjører brukeren en eldre release enn kravet:

```
agentpakke "grillmester" requires nav-pilot 2026.09.01-120000 or newer, but this binary is
2026.08.01-100000-abc1234. Run `nav-pilot upgrade` (or reinstall via Homebrew) and try again
```

Meldinga navngir pakkesystemet som eier binæren: «apt» når dpkg eier den, «Homebrew» ellers. Eierskapet er det som teller, ikke hvor pakka kom fra, så en `.deb` installert for hånd regnes også som apt.

Utviklingsbygg (`dev`) er unntatt gaten, slik at lokalt arbeid på en agentpakke ikke blokkeres.

## Kompatibilitet

Kontrakten er bygget for at en agentpakke skal kunne vokse uten å knekke brukere på eldre binærer.

**Trygt å legge til uten bump av `contractVersion`:**

- Nye klientnøkler i `clients`, og nye kontekstnøkler i `payloads`. Eldre binærer ignorerer dem.
- Nye felt på ethvert objekt i manifestet.
- Flere `primaryAgents`, endret `defaultModel`, endret `compatibility`, ny `provenance`.
- Nytt innhold i `layout`-katalogene.

**Krever varsomhet, men ikke bump:**

- Å flytte innhold ved å endre `layout`-stier. Eksisterende brukere får det nye innholdet ved neste sync, men repoet må fortsatt validere.
- Å endre `name`. Eksisterende installasjoner er registrert under det gamle navnet i state, så nav-pilot kjenner dem ikke igjen som samme pakke. `nav-pilot install <nytt-navn>` blir en ny installasjon i samme scope.
- Å heve `minNavPilotVersion`. Eldre binærer blokkeres bevisst, med en melding som sier hva de skal gjøre.

**Krever bump av `contractVersion`:**

- Å endre betydningen av et eksisterende felt.
- Å gjøre et tidligere valgfritt felt påkrevd, eller å fjerne et felt konsumenter leser.
- Å endre en konvensjon konsumenten har innebygget, for eksempel hvor payload-manifestet ligger.

### Én korreksjon før første konsument (august 2026)

`primaryAgents` for Tier 2 ble **flyttet** fra klientoppføringen til hver payload. Etter reglene over krever det bump av `contractVersion`: et tidligere valgfritt felt ble påkrevd et nytt sted, og et felt konsumenter leste sluttet å gjelde. `contractVersion` står likevel på `"1"`, og deprekeringsvinduet under ble **ikke** brukt. Grunnen er verdt å skrive ned, slik at ingen senere leser dette som et brudd på reglene:

- Det fantes ikke én eneste konsument da endringen ble gjort. Tier 2 kunne ikke installeres, ingen bruker hadde en Tier 2-kilde, og det eneste manifestet som eksisterte var [navikt/grillmester](https://github.com/navikt/grillmester) sitt, hvis eiere var med på å utforme korreksjonen. Den var avtalt, ikke påtvunget.
- Med én konsument ville dette krevd bump til major 2 **og** de 90 dagene. Maskineriet finnes for å beskytte utrullede konsumenter. Med null konsumenter ville en bump bare tvunget binæren til å støtte to schemaer for ingen.
- Vinduet gjelder fra det øyeblikket det finnes en konsument til. Neste gang noe tilsvarende dukker opp, er svaret bump og vindu. Dette er ikke et presedens for at «kontrakten er ung nok».

Årsaken til selve flyttingen står i [beslutningene](agentpakke-beslutninger.md).

**Flytter du et eksisterende Tier 2-manifest over, gjør begge deler:** legg `primaryAgents` på hver payload, *og* fjern det fra klientoppføringen. Blir begge stående, validerer manifestet også på en nav-pilot som er eldre enn korreksjonen, og den leser rosteret fra klientoppføringen, altså feil agent for enhver kontekst som har sitt eget. Sett samtidig `minNavPilotVersion` til første versjon som har korreksjonen, så blir en for gammel binær en tydelig feilmelding i stedet for en stille feil launch.

### Deprekeringsvindu

Motsatt vei har nav-pilot en tilsvarende forpliktelse: en fjerning på kontrakten skjer med deprekeringsvindu, ikke i én release. **Vinduet er 90 dager**, fra deprekeringen er kunngjort til fjerningen er merget. nav-pilot slippes ved hver merge til `main`, så et antall releaser er ikke noe å planlegge mot. Kalendertid er det eneste målet en pakkeforfatter har.

Kunngjøringen står der kontrakten står. Den deprekerte konstruksjonen merkes i tabellene over og i [schemaet](../cli/nav-pilot/schemas/agentpakke-v1.json), i samme PR som starter klokka. Vinduet gjelder bare det som krever bump av `contractVersion`. De additive endringene over trenger ingen kunngjøring.

### Å endre kontrakten

Endringen *er* pull requesten som endrer [`agentpakke-v1.json`](../cli/nav-pilot/schemas/agentpakke-v1.json) og dette dokumentet sammen. Schemaet er kompilert inn i binæren, så de to kan ikke drifte fra hverandre. [CODEOWNERS](../CODEOWNERS) avgjør hvem som må godkjenne. Det finnes ingen forslagsmal og intet eget vedtakssteg. Pull requesten sveipes mot de publiserte agentpakkene ([Økosystemsveipet](#eierskap-og-vedlikehold)).

### Når en pakke slutter å validere

nav-pilot feiler lukket, og gjør ikke noe utover det. Et manifest som ikke lenger laster, stopper enhver kommando som fester manifestet (`install`, `add`, `list`, `sync`) før første filoperasjon ([Ignorer-ukjent](#ignorer-ukjent-og-hva-som-feiler-lukket)). `nav-pilot validate` er unntaket: den resolver bevisst uten å feste manifestet, slik at et ugyldig manifest rapporteres som funn framfor som en resolve-feil. `export` er et annet unntak, av motsatt grunn: den leser manifestet bare for å finne layouten, og lar install og sync melde lastefeilen i sine egne ord. Innhold som allerede er installert står urørt og virker videre.

nav-pilot varsler ingen om det, deaktiverer ingenting automatisk, og har ingen forestilling om en forlatt pakke. Å oppdage det i tide er pakkerepoets egen CI-jobb ([Validering i CI](#validering-i-ci)).

## Eierskap og vedlikehold

| Hva | Eier | Forpliktelse |
| --- | --- | --- |
| Kontrakten, altså schemaet og dette dokumentet | nav-pilot-vedlikeholderne, `@navikt/copilot` per [CODEOWNERS](../CODEOWNERS) | Reglene over: additivt uten bump, fjerning med 90 dagers vindu. |
| En agentpakke | eierne av repoet manifestet klones fra | Å holde pakka validerende mot en støttet `contractVersion`, og å svare på det som meldes mot pakkerepoet. |

`owner` i manifestet er attribusjon, ikke tilgangsstyring. Å publisere en agentpakke er å si at innholdet er ment å kjøre på andres maskiner enn dine egne.

**Referansepinning.** Der nav-pilot pinner en referanseimplementasjon for differensialtesting, står SHA-en i kildekommentarene i `cli/nav-pilot/internal/agentpakke`. Å flytte pinnen er en bevisst og reviewbar endring avtalt med eierne av pakka det måles mot, ikke stille drift.

**Kompromittert innhold.** Et payload-tre er digest-bundet mot payload-manifestet sitt og verifiseres i sin helhet av `nav-pilot validate` og av install ([Innholdssjekker på disk](#innholdssjekker-på-disk)); en byttet eller endret fil verifiserer ikke, og stopper der. Tier 1-innhold er ikke digest-bundet, og der er git-historikken i pakkerepoet hele sporbarheten. Det finnes **ingen tilbaketrekking**: nav-pilot har ingen liste over trukne pakker eller digester, og når ikke en installasjon som allerede står på en maskin. Meld fra i pakkerepoets eget issue-spor, og til `@navikt/copilot` for kontrakten eller nav-pilot selv. [SECURITY.md](../SECURITY.md) i rota beskriver sikkerhetsarkitekturen for copilot-tjenestene og har ingen varslingskanal for agentpakker.

**Økosystemsveipet.** [`agentpakke-sweep.yaml`](../.github/workflows/agentpakke-sweep.yaml) er sikkerhetsnettet under en kontraktsendring. Den kjører på hver pull request som rører schemaet, `internal/agentpakke` eller `validate`, bygger nav-pilot fra branchen, finner publiserte agentpakker med kodesøk og kjører `nav-pilot validate` mot hver av dem. En pakke som slutter å validere, navngis med funnene sine og feiler jobben. Slik måles en kontraktsendring mot ekte pakker, ikke bare mot fixtures.

Oppdagelsen feiler lukket: en kodesøkfeil eller et tomt svar feiler jobben, fordi «ingenting å validere» og «fikk ikke sett etter» ellers ser like ut. Struping er unntaket, for den sier ingenting om endringen som vurderes: søket prøves på nytt så lenge API-et ber om, med tak på fem minutter venting til sammen, og en kjøring som fortsatt er strupet sveiper de kjente pakkene og advarer i stedet for å feile, men da må hver av dem validere, så en kjent pakke som ikke lar seg klone feiler jobben. En pakke som ellers ikke lar seg klone meldes som advarsel og blokkerer ingen merge: en utilgjengelig pakke sier ingenting om kontrakten. Sveipet har et tak på 25 pakker og navngir det som faller utenfor. Det erstatter ikke pakkerepoets egen CI: sveipet fanger at kontrakten brøt en pakke, mens pakkerepoets egen jobb under fanger at pakka har driftet fra kontrakten.

## Validering i CI

```bash
nav-pilot validate [--source <owner/repo>|<absolutt sti>] [--ref <ref>] [--json]
```

Kommandoen kjører hele konformanssjekken mot en kilde: manifestet mot schemaet, semantikken (kontraktversjon, versjonsgate, tier og layout, stiregler) og innholdet på disk. Den er ment for agentpakke-repoets egen CI.

> Ikke å forveksle med `nav-pilot config validate`, som sjekker brukerens egen `~/.nav-pilot/config.toml`.

`--source` tar enten `owner/repo` (klones) eller en **absolutt** sti til en checkout. Relative stier og `.` avvises. Uten `--source` faller kommandoen tilbake på kildepresedensen (`--source` > `source`-nøkkelen i config > `navikt/copilot`), og lokal auto-deteksjon slår kun til for en navikt/copilot-checkout (et repo hvis eget manifest heter `nav-pilot`, eller en eldre checkout med `collections/`-katalog), altså ikke for en vanlig agentpakke. I CI skal du derfor peke eksplisitt på checkouten:

```yaml
- uses: actions/checkout@3d3c42e5aac5ba805825da76410c181273ba90b1 # v7.0.1
- run: nav-pilot validate --source "$GITHUB_WORKSPACE"
```

### Exit-koder

| Kode | Betydning |
| --- | --- |
| `0` | Kilden er konform (eller er en gyldig legacy-samlingskilde). |
| `1` | Ett eller flere funn, eller en feil (kilden kunne ikke resolves, manifestet er ikke gyldig JSON, …). |

Ved funn skriver kommandoen problemene og avslutter med `Error: agentpakke validation failed` på stderr. Det gjelder også med `--json`: JSON-en skrives til stdout først, exit-koden er fortsatt `1`.

Advarsler er en egen kanal og påvirker ikke exit-koden. I dag er det to: en `defaultModel` som ikke står i modellkatalogen, og en gjenbrukserklæring i en payload-pakke, som ingenting leser ([Bindingstidspunktet](#en-pakke-som-gjenbruker-en-annen)). De skrives med `⚠` i den menneskelige utskriften og som `warnings` i JSON-en.

### `--json`

| Felt | Type | Innhold |
| --- | --- | --- |
| `command` | string | Alltid `"validate"`. |
| `source` | string | Kildeetiketten (`owner/repo`, stien, eller `navikt/copilot`). |
| `sha` | string | Full commit-sha (førti tegn) for checkouten som ble validert. Den menneskelige utskriften forkorter den; JSON-en gjør det ikke. |
| `kind` | string | `"agentpakke"` hvis manifestet finnes, `"legacy"` hvis kilden ikke har noe manifest. |
| `valid` | bool | `true` når `problems` er tom. |
| `notes` | array av string | Informasjon, ikke funn: manifeststi, pakkenavn og kontraktversjon, klientliste med tier (og hvilke klientnøkler denne binæren ignorerer), `minNavPilotVersion`. |
| `warnings` | array av string | Ting forfatteren bør se på, men som ikke gjør kilden ikke-konform, og som ikke endrer exit-koden. |
| `problems` | array av string | Ett element per funn, samme tekst som i den menneskelige utskriften. |

```json
{
  "command": "validate",
  "kind": "agentpakke",
  "notes": [
    "manifest: .nav-pilot/agentpakke.json",
    "agentpakke: grillmester (contract version 1)",
    "clients: copilot (tier 2), opencode (tier 2), zed (unknown to this nav-pilot — ignored)",
    "minNavPilotVersion: 2026.09.01-000000-0000000"
  ],
  "problems": [
    "clients.copilot.payloads.full.path references \"plugin\", which does not exist in the agentpakke repo"
  ],
  "sha": "a1b2c3d4e5f60718293a4b5c6d7e8f9012345678",
  "source": "navikt/grillmester",
  "valid": false,
  "warnings": [
    "clients.copilot.defaultModel \"gpt-99\" is not in this nav-pilot's Copilot model catalog. …"
  ]
}
```

## Slik installerer brukerne pakka

```bash
nav-pilot install --source <owner>/<repo> <pakkenavn>
```

Et repo med manifest **erstatter** samlingsmodellen: det tilbyr nøyaktig ett installerbart navn, nemlig manifestets `name`. `nav-pilot list --source <owner>/<repo>` viser det under overskriften `Agentpakke in <kilde>:`. Kjører brukeren `nav-pilot install --source <owner>/<repo>` uten navn i et repo, hopper den interaktive flyten over samlingsvelgeren og installerer pakka, siden det ikke er noe å velge mellom.

Er navnet på pakka også navnet på en agent i den (vanlig), vinner pakka. Agenten kan fortsatt installeres alene med `--type agent`.

**Kilden huskes.** Etter en vellykket install med eksplisitt `--source` lagres verdien som `source` i `~/.nav-pilot/config.toml`:

```
✓ Saved navikt/grillmester as your source in /Users/<deg>/.nav-pilot/config.toml.
  Future runs use it without --source; clear it with nav-pilot config set source "".
```

Presedensen er `--source` > [erklæringen i repoet](#erklæringen-i-konsumentrepoet) > `source` i config > `navikt/copilot`.

**Valget er per scope.** Repo-scope (`.github/` i et repo) og bruker-scope (`~/.copilot`, `--user`) huskes hver for seg, og hvert scope registrerer kilden sin i sin egen state. Ulike repoer kan derfor følge ulike agentpakker.

**Kryss-kilde-vakt.** nav-pilot blander ikke innhold fra to agentpakker i én installasjon. Er scopet installert fra én kilde mens config peker på en annen, stopper install med valgene skrevet ut:

```
the repo scope was installed from navikt/grillmester, but your configured source navikt/copilot.
nav-pilot will not silently mix content from two agentpakker into one install.

  Keep this scope on its current source:  nav-pilot install --source navikt/grillmester <name>
  Switch this scope to the new source:    nav-pilot install --source navikt/copilot <name>
  Or clear the conflicting value:         nav-pilot config set source ""
```

Et eksplisitt `--source` er overstyringen. Da har brukeren sagt hvilken kilde som skal inn i hvilket scope. Vakten gjelder også de interaktive flytene, så det å velge scope i en meny er ingen vei rundt den.

**Sync.** `nav-pilot sync` bruker kilden som er registrert for scopet, ikke den konfigurerte, og sier fra når de to er ulike. Et scope som ble installert *før* nav-pilot begynte å registrere kilder har ingen registrert kilde. Da synkes det fra den konfigurerte kilden, det skrives én informasjonslinje om det (ikke i `--json`), og kilden festes i state først **etter** en vellykket sync. En sync som feiler registrerer ingenting. Fra neste kjøring gjelder den vanlige vakten. Uten `source` i config, og med eksplisitt `--source`, adopteres ingenting.

```
ℹ The repo scope predates source tracking; syncing from navikt/copilot and recording it as this scope's source.
```

Stiformede kilder sammenlignes symlink-oppløst, så en symlink og checkouten bak den regnes som samme kilde.

## Erklæringen i konsumentrepoet

Manifestet sier hva en agentpakke *er*. Erklæringen sier hva et repo *bruker*. Den ligger på `.nav-pilot/agentpakke.lock.json` i konsumentrepoet, er ment å committes, og er halvparten som manglet: uten den må den som klonet et Nav-repo vite at hun skal skrive `--source owner/repo`, og revisjonen laget faktisk kjører på finnes ingen steder en reviewer kan se den.

```json
{
  "contractVersion": "1",
  "source": "navikt/grillmester",
  "sha": "9f1c0a7e5d3b2148ac6e0f9b7d4c2a1e83f65b90",
  "minNavPilotVersion": "2026.08.17-062831",
  "items": {
    "grillmester": "agent",
    "grilling": "skill"
  }
}
```

| Felt | Påkrevd | Betydning |
| --- | --- | --- |
| `contractVersion` | ja | Samme kontraktversjon som manifestet. En major nav-pilot ikke kjenner avvises. |
| `source` | ja | Agentpakka repoet bruker: `<eier>/<navn>` eller en absolutt sti. Samme verdirom som `--source`. |
| `sha` | nei for en konsument, ja for en pakke som gjenbruker en annen på repoform | Revisjonen som er pinnet, som full commit-SHA på førti tegn. Skrives av `install`, flyttes av `sync --apply`, og i en pakke som gjenbruker en annen av `nav-pilot pakke bump-base`. En kilde som er en lokal sti, kan ikke pinnes. |
| `minNavPilotVersion` | nei | Kopiert fra pakkas manifest på den pinnede revisjonen. Opplysende her; det er manifestet som håndhever. |
| `items` | nei | Navn → artefakttype. Uten feltet installeres alt pakka har. |

**Pinnen er full lengde, fordi den skal kunne hentes tilbake.** nav-pilot materialiserer en revisjon med `git init`, `git fetch --depth 1 origin <ref>` og `checkout FETCH_HEAD`. Den veien løser branch, tagg og commit-SHA gjennom samme kall, og den er grunnen til at `sha` skrives med alle førti tegnene: git nekter en forkortet objekt-id i en fetch-forespørsel, så en avkortet pinne ville vært en pinne ingen kunne installere tilbake. Terminalen viser SHA-en forkortet, men det er bare visningen — fila bærer hele.

**En kilde som er en lokal sti, kan ikke pinnes.** En absolutt sti er en arbeidskatalog, ikke en revisjon noen kan hente: det finnes ingenting for en pinne å navngi. `install` skriver da `source` uten `sha`, og sier det i klartekst, og `sync --apply` lar feltet stå tomt av samme grunn — det er ingen revisjon å flytte pinnen til. En erklæring som likevel pinner en `sha` mot en sti avvises med samme begrunnelse, framfor å bære rundt på en pinne som aldri kan løses opp.

**Erklæringen er både håndskrevet og maskinskrevet.** `source` og `items` skriver folk, `sha` skriver nav-pilot. Formen er valgt for at det skal gå bra: flat map på navn, deterministisk sortering (JSON-nøkler sorteres), og **ingen tidsstempler**. To brancher som legger til hver sin agent, merger uten konflikt. To brancher som bumper pinnen, kolliderer på den ene linja `sha` er — som seg hør og bør: da er det et valg noen må ta, ikke noe et merge-verktøy skal gjette. Det er også grunnen til at den ikke er `.github/.nav-pilot-state.json`: den fila er ren maskin-state, den bærer `installed_at`, og den er skjør på tvers av versjoner (#588).

**Ukjente felter overlever en omskriving.** Et felt en nyere nav-pilot har skrevet, beholdes når en eldre bumper `sha` — samme mekanisme som state-fila fikk i #593, av samme grunn: en binær skal ikke slette det den ikke forstår. De bevarte nøklene legges sist, i fast rekkefølge, så en bump fortsatt gir én linje diff.

**Symlenket `.nav-pilot/` nektes.** Både når fila leses og når den skrives. En symlenket katalog er innhold pull requesten aldri viste, og en erklæring som ikke er den fila reviewerne så på, er ingen erklæring.

**Presedens.** For et repo-scope, høyest først:

1. `--source` / `--ref` på kommandolinja
2. kilden scopet selv er installert fra (bare `sync` — valget er per scope)
3. `.nav-pilot/agentpakke.lock.json`
4. `source` i `~/.nav-pilot/config.toml`
5. `navikt/copilot`

Erklæringen ligger over config-nøkkelen fordi den er repoets gjennomgåtte valg mens config er én utviklers maskinstandard, og under kommandolinja fordi et eksplisitt `--source` er utvikleren som sier «nei, denne, nå». Et eksplisitt `--source` tar med seg den pinnede revisjonen i fallet: å installere en annen pakke på denne pakkas SHA gir ingen mening. Et eksplisitt `--ref` alene beholder den erklærte kilden og overstyrer bare revisjonen.

**Kryss-kilde-vakten leser den samme stigen.** Erklærer repoet én agentpakke mens scopets state er registrert mot en annen, nekter `install` med de samme valgene som over — bare at meldinga da sier «this repo declares», og at siste linje ber deg redigere `source` i `.nav-pilot/agentpakke.lock.json` framfor å tømme config-nøkkelen. Det er verdien som faktisk er i veien, som skal fjernes. Ellers ville en erklæring stille kunne blande innhold fra to pakker inn i én installasjon, som er nøyaktig det vakten finnes for.

**Bruker-scope har ingen erklæring.** `~/.copilot` er ikke et repo, og hele poenget med fila er å være synlig i en pull request.

**Livsløpet.**

- **Leses** av `install` — med et navn, uten argumenter, gjennom den interaktive TUI-en, og med `--type` for én enkelt artefakt — og av `add`, `export` og `list` på samme trinn. Merk at `install <navn> --type <type>` altså *leser* pinnen, men ikke *skriver* erklæringa; se begrensningene under. Scopet avgjøres derfor før kilden slås opp: gjorde nav-pilot det motsatt, ville den installert det config-nøkkelen tilfeldigvis pekte på og deretter skrevet *det* inn i erklæringa. At `export` og `list` leser den samme, er like nødvendig: en export ellers skriver standardpakkas innhold inn i et repo som er pinnet et annet sted, og en `list` ellers viser en annen pakkes elementer enn den nekting av et ukjent `items`-navn ber deg lete i.
- **Skrives** av en samlings-install i repo-scope, med kilden og SHA-en installasjonen faktisk brukte. Et håndskrevet `items` beholdes uendret. En dry-run skriver ingenting, `--json` skriver verken state-fila eller erklæringa, og bruker-scope får aldri en erklæring.
- `nav-pilot sync --apply` flytter `sha`. Da kommer oppdateringa som én linje diff i en pull request framfor som usynlig lokal state. En sync uten `--apply` skriver aldri: den skal ikke skitne til en fil noen må committe. Sync bumper en revisjon, men peker aldri repoet på en annen agentpakke — det er en `install`.
- **En pinne som er blitt liggende etter, er i seg selv en oppdatering.** Agentpakka kan flytte seg framover uten at innholdet i noen installert fil endrer seg: en endring i en fil repoet ikke har installert, en dokumentasjonsendring, en ny artefakt scopet ikke bruker. `nav-pilot sync` teller det som noe å gjøre — exit `1`, og `pin_bump` i `--json` — nettopp fordi sync-workflowen bare kjører `--apply` når sjekken fant noe ([#606](https://github.com/navikt/copilot/issues/606)). En erklæring som navngir en kilde *uten* å pinne noe, teller ikke: `--apply` fyller inn pinnen når den likevel kjører, men et repo som har valgt å ikke pinne skal ikke få en pull request av det alene.
- `nav-pilot sync` sier fra når kilden scopet er registrert mot, er en annen enn den repoet erklærer. Scopet vinner (valget er per scope), og pinnen står urørt — men da ville de to ellers drevet fra hverandre i stillhet, så det skrives én linje om det, med begge veiene ut.

**`--frozen` er CI-varianten.** `nav-pilot install <navn> --frozen` installerer nøyaktig det repoet erklærer, eller lar være. Den spør aldri om noe, og den flytter aldri pinnen — ikke engang for å skrive den tilbake som den verdien den allerede har, for en CI-jobb skal ikke lage diff i en fil den bare var ment å adlyde.

Den nekter før pinnen skrives, og for de tre første punktene også før noe hentes. Revisjonssammenligningen krever den resolvede kilden, og tier-sjekkene krever manifestet som ligger i den, så begge kommer nødvendigvis etter at kilden er hentet, men fortsatt før første filoperasjon i scopet. Bare det femte punktet, den delvise installen, avgjøres etter at filene er kopiert: da er det state-fila og pinnen som holdes tilbake.

- **Ingen erklæring i repoet.** Da er det ingenting å fryse mot. Meldinga ber deg kjøre `nav-pilot install <navn>` én gang, se over fila og committe den.
- **En erklæring uten `sha`.** En upinnet installasjon henter det default-branchen tilfeldigvis var den morgenen, og to CI-kjøringer et døgn fra hverandre installerer da ulikt innhold. Det er nettopp forskjellen pinnen finnes for.
- **En `sha` som ikke er førti tegn.** git nekter en forkortet objekt-id i en fetch, så en avkortet pinne kan ikke installeres tilbake. Den avvises nå der fila leses, altså av enhver kommando som resolver kilden, ikke bare av `--frozen`: før [#607](https://github.com/navikt/copilot/issues/607) kom den som `could not clone navikt/x@9f1c0a7 — check that the ref exists and you have network access`, en riktig nekting med feil forklaring — refen finnes, den er bare for kort til å hentes. nav-pilot skriver den heller ikke ut i full lengde for deg: en pinne noen har skrevet for kort er sju tegn noen mente noe med, og å bytte den mot det kilden løser til i dag ville flyttet pinnen til en revisjon ingen har valgt.
- **En annen revisjon enn den erklærte.** Alle veier dit er allerede stengt av flaggsjekkene under, men sammenligningen står der som den ene setningen som holder det slik.
- **En delvis install.** Tre ting gjør en installasjon ufullstendig, og alle tre er en advarsel til en utvikler og en løgn til CI: filer som ble hoppet over på grunn av konflikt, elementer målscopet ikke kan holde, og navn manifestet fører opp som kilden ikke har (`⚠ Agent not found: ghost` — resten av installasjonen går videre forbi det). Uten `--frozen` skrives pinnen etterpå som om alt gikk inn. Dette er den ene kjente begrensninga under som `--frozen` lukker framfor å arve. `--force` er veien gjennom konflikt-halvdelen, og de to flaggene er derfor med vilje forenlige: `--force` beveger ikke pinnen, den gjør bare arbeidskatalogen likt den. Det siste tilfellet har ingen vei gjennom med vilje: manifestet i den pinnede revisjonen er blitt utdatert, og det må rettes der — eller repoet pinnes til en revisjon der navnene finnes. `--json` teller det med som `skipped`, ved siden av `installed` og `conflicts`.
- **Én enkelt artefakt.** `nav-pilot install <agentnavn> --frozen` — et navn som ikke er en samling, men én agent eller skill — nektes. En a-la-carte-install skriver ingen erklæring og installerer det ene navnet uansett hva `items` sier, så det finnes ikke noe der å holde den til. `--type` er den samme installasjonen bedt om eksplisitt, og avvises som bruksfeil (exit `1`) både på flaggnivå og i sjekken under — for at flaggsjekken skal være en beleilighet framfor det eneste som står mellom `--frozen` og en helt usjekket installasjon. Begge dørene svarer `1`, av samme grunn som `--user` gjør det.
- **En payload-bærende agentpakke**, enten den er ren Tier 2 eller blander layout og payloads. `--frozen` dekker dem ikke, og sier det. Et payload-tre pinnes per *bruker*, ikke per repo, så det finnes ingen repo-scopet install for erklæringa å holde det til (`guardPakkeScope` nekter alle andre scope enn brukerens). Meldinga ber deg installere den én gang *uten* `--frozen`, og siden et payload-tre bare kan pinnes i bruker-scope, er kommandoen den foreslår `nav-pilot install --user <navn>`.

  Blandede pakker nektes av samme grunn, og det er verdt å si hvorfor: de tar Tier 1-veien, fordi `payloadOnly` krever at `layout` mangler. Sto sjekken på payload-branchen, ville en blandet pakke installert layout-halvdelen, staget ingen payload, og rapportert grønt — en fjerde måte en install lander halvveis på, i flagget som finnes for å nekte akkurat det. Oppstarten dør senere i `mixedPakkeRefusal`, lenge etter at CI har blitt grønn.

  Merk at nektelsen **ikke** hviler på at en payload-install «allerede er frossen». Det er den ikke, i den betydningen dette flagget har: brukerscope leser ingen erklæring, så en install der løser standardbranchen, og to kjøringer et døgn fra hverandre kan pinne hver sin revisjon. Digest-verifisering beviser treets integritet, ikke hvilken revisjon som ble hentet. Å pinne en payload per repo er reelt arbeid og en egen beslutning ([#572](https://github.com/navikt/copilot/issues/572)).

Flagg som strekker seg forbi erklæringa, motsier `--frozen` og avvises som bruksfeil (exit `1`) framfor å vinne eller tape i stillhet: `--source`, `--ref`, `--type` og `--user` (bruker-scope har ikke noe repo og leser aldri erklæringa). `--user` og `--type` er hver sin bruksfeil med ett svar: både flaggsjekken og sjekken under den svarer `1`. En motsigelse mellom flagg er noe å rette på kommandolinja, mens `3` betyr at pinnen ikke ble honorert — to ulike ting for en CI-jobb å forgreine på, så én feil må ikke ha to svar avhengig av hvilken dør den kom gjennom. `--dry-run` og `--json` er forenlige — nektinga skjer før JSON-dokumentet skrives, så den maskinlesbare veien heller ikke kan melde en halv install som suksess. Merk at `--dry-run --frozen` selv nekter med `3` når arbeidskatalogen allerede avviker fra den pinnede revisjonen: konfliktsjekken kjører før dry-runen, og en dry-run som svarte «ville installert» over et tre den ekte installasjonen nekter, ville vært verre enn ingen dry-run. `nav-pilot install --frozen` uten navn åpner ingen velger; den ber om navnet, slik at kommandolinja selv sier hva den forventer å installere.

**Exit-koder.** `0` alt gikk inn, og det som ligger der er den pinnede revisjonen. `1` installasjonen feilet — kilden var ikke tilgjengelig, flaggene motsa hverandre (`--user`, `--source`, `--ref`, `--type`), et `items`-navn pakka ikke har, pakka er ikke kontraktsmessig; noe å fikse utenfor pinnen. `3` installasjonen feilet ikke, men den erklærte pinnen ble ikke honorert: ingen erklæring, ingen brukbar pinne, en annen revisjon enn den erklærte, én enkelt artefakt eller en Tier 2-pakke framfor det erklæringa navngir, eller en delvis install. `3` er med vilje ikke `0` — samme holdning som `scripts/nav-pilot-golden.sh` har til sin egen `3`: noe som ikke ble bevist, er ikke grønt. En CI-jobb kan dermed skille «pinnen er ikke det repoet sier» fra «installasjonen røk».

```yaml
- run: nav-pilot install grillmester --frozen --force
```

**`sync` har ikke `--frozen`, og skal ikke ha det.** `sync --apply` finnes for å flytte pinnen; `sync` uten `--apply` skriver aldri noe fra før. Et `--frozen` der ville enten vært et synonym for `sync` eller en selvmotsigelse mot `--apply`. Spørsmålet «er pinnen fortsatt fersk?» besvarer `nav-pilot sync` allerede med exit-kode `1` når det finnes oppdateringer.

**`items` velger enkeltelementer.** Et team som vil ha fire av tolv agenter fra en plattformpakke skal slippe å forke den. Navnene sjekkes mot det pakka faktisk har: en skrivefeil nekter hele installasjonen framfor å installere tre av fire i stillhet. nav-pilot *skriver* aldri lista selv — ville den ført opp alle tolv agentene, ble hver eneste tilvekst oppstrøms en merge-konflikt hos hver eneste konsument.

Utvelgelse er et Tier 1-begrep. Tier 1 er en layout av filer som kan adresseres hver for seg, og det er det som gjør «disse fire» uttrykkbart. En Tier 2-pakke leverer digest-bundne payload-trær der installasjonsenheten er revisjonen, ikke fila: agentene i en payload stages sammen og verifiseres mot digesten som én ting. Derfor **nektes** `items` mot en Tier 2-pakke framfor å bli ignorert — meldingen ber om at blokka fjernes, eller at pakka publiserer en payload-kontekst som bærer akkurat det teamet trenger.

## En pakke som gjenbruker en annen

Et team som vil distribuere sitt eget oppsett, men ikke vil vedlikeholde en kopi av
plattformpakka, gjenbruker den i stedet.

Det er ikke et eget felt. En pakke som gjenbruker en annen er et repo som *både* sender et
manifest og committer den samme erklæringa en konsument committer:

```
navikt/eget-team/
├── .nav-pilot/
│   ├── agentpakke.json        ← hva dette repoet sender
│   └── agentpakke.lock.json   ← hva det gjenbruker, og fra hvilken revisjon
└── agents/
    └── grillmester.agent.md
```

Den som installerer `navikt/eget-team` får begge pakkenes innhold. `install` skriver hvilken
pakke som ble gjenbrukt, ved siden av kilden:

```
Source: navikt/eget-team@c3f7ca3
Reuses: navikt/copilot@4946a27
```

**Kollisjonsregelen er at nærmeste vinner.** Sender begge pakkene en agent som heter
`grillmester`, er det den gjenbrukende pakkas egen som installeres. Den vinner ved å bli
spurt først, og det er samme regel som `overrides` i `.github/copilot-sync.json` ett nivå
opp: det teamet eier selv, eier de. Å skygge et artefakt er den normale måten å endre én
ting fra en pakke du ellers tar rått. Det er ikke en feil, og varsles ikke.

**En gjenbrukssyklus nektes.** Gjenbruker to pakker hverandre, finnes det ingen rekkefølge å
løse dem i, og feilen ber om at syklusen brytes i én av dem.

**En gjenbruk på repoform må pinnes.** Erklæringas `sha` er valgfri for en konsument, men ikke
for en pakke som gjenbruker en annen: en upinnet base ville komponert det den andre pakkas
standardbranch tilfeldigvis holdt, og to installasjoner en uke fra hverandre ville fått ulikt
innhold. Install og sync nekter, og ber om at revisjonen føres opp. En kilde som er en lokal sti, har
ingen revisjon å pinne og er unntatt.

**Pinnen flytter seg ikke av seg selv.** Brukerne får basen fra revisjonen i låsefila helt til
pakkeeieren flytter den. Det betyr også at modellene som står i agentenes frontmatter, blir
stående. En slik modell går foran `--model`, så en gammel pinne bestemmer hvilken modell som
kjører.

`nav-pilot sync` og `nav-pilot doctor` sier fra når basen har flyttet seg, med én linje til
pakkeeieren:

```
⚠ navikt/eget-team pins navikt/copilot at 6dc457b in .nav-pilot/agentpakke.lock.json, 335 commit(s) and 16 day(s) behind its default branch. The owners of navikt/eget-team should bump it.
```

«Bak» betyr bak det sync selv ville hentet fra basen: den nyeste stabile releasen når basen
publiserer releases, ellers standardbranchen. Linja er bare et varsel. Pinnen flyttes ikke,
`doctor` feiler ikke, og uten nett eller når GitHub ikke svarer, sies det ingenting. Oppstarten
av klienten spør ikke. Sjekken gjelder bare basen pakka gjenbruker direkte. Gjenbruker basen selv en
annen pakke, er det basens eier som flytter den pinnen.

Som pakkeeier flytter du pinnen med én kommando i pakkerepoet:

```sh
nav-pilot pakke bump-base
```

Den skriver den nye revisjonen i `.nav-pilot/agentpakke.lock.json` og skriver ut et sammendrag
av agentene som er endret, lagt til eller fjernet, og hver modell i frontmatter som har endret
seg. Er pinnen oppdatert, skrives ingenting.

Vil du ha det gjort jevnlig, kaller du den gjenbrukbare workflowen fra navikt/copilot. Den
kjører samme kommando og åpner en pull request med sammendraget, eller oppdaterer den som
allerede er åpen. Du ser over og merger selv.

```yaml
name: Agentpakke base bump
on:
  schedule:
    - cron: '0 6 * * 1'
  workflow_dispatch:
jobs:
  bump:
    uses: navikt/copilot/.github/workflows/agentpakke-base-bump.yaml@main
    permissions:
      contents: write
      pull-requests: write
    secrets:
      token: ${{ secrets.AGENTPAKKE_BUMP_TOKEN }}
```

`secrets.token` er valgfri. Uten den åpnes pull requesten med repoets `github.token`, og GitHub
starter ingen workflows for en pull request som er åpnet med det tokenet. Da kjører ingen
sjekker på bumpen. Vil du ha CI på den, lager du et token fra en GitHub App eller et
fine-grained personal access token med skrivetilgang til contents og pull requests i
pakkerepoet, legger det inn som secret, og sender det inn som vist over.

**Bindingstidspunktet følger formen på manifestet**, ikke en egen mekanisme. En layout-pakke
løser erklæringa si ved hver `install` og `sync`. En payload-pakke løste den ved byggetid, og
payloaden bærer resultatet. `provenance.base` og `provenance.overlays` er feltene som sier
hvem den kom fra. Det er den samme erklæringa i begge tilfeller, med to bindingstidspunkter.

Sender en payload-pakke likevel en erklæring, **varsler `nav-pilot validate`** om at ingenting
leser den: install og sync pinner en revisjon av payloadene og komponerer ingen base inn i
dem. Varselet feller ikke kommandoen, og erklæringa navngir fortsatt pakka repoet selv
installerer for sine egne utviklere, men den legger ingenting til det pakka publiserer.

## Slik starter brukerne klienten fra en Tier 2-pakke

Peker kilden på en agentpakke som deklarerer `payloads` for klienten, kjører nav-pilot klienten fra en verifisert revisjon av pakka som ligger på maskinen:

```bash
nav-pilot --client copilot                                # konteksten manifestet setter som standard
nav-pilot --client copilot --payload-context focused      # en annen deklarert kontekst
```

- **`--payload-context <id>`** velger kontekst. Uten flagget brukes `defaultContext` fra klientoppføringa (`full` når feltet mangler). En kontekst pakka ikke deklarerer gir en feil som lister opp de som finnes. Det er ingen config-nøkkel for dette: den varige standarden er manifestets eget felt.
- **`--payload-context` er ikke `--context`.** Sistnevnte er Copilots long-context-nivå og er uendret. De to er ortogonale og kan stå på samme kommandolinje.
- **Revisjonen ligger på maskinen, er immutabel og valgt av et install-steg.** `nav-pilot install --user <navn>` verifiserer pakka, materialiserer hver deklarerte kontekst under `~/.nav-pilot/pakker/<eier>-<repo>/<sha>/` (repo-id-en småskrevet, slik nav-pilot ellers sammenligner den) og pinner SHA-en. Senere launcher leser den katalogen og kloner ingenting. Startes en payload-only kilde som ikke er installert, pinner første launch den på samme måte og sier fra med én linje. Publiserer repoet stabile releases, starter både install og første launch på nyeste release, ikke på standardbranchen ([Stabile releases](#hva-install-og-første-launch-gjør)).
- **Verifisering før hver launch.** Det pinnede treet re-verifiseres eksakt mot payload-manifestet (digest og modus) før klienten startes. En fil som er endret, fjernet eller lagt til etter at revisjonen ble materialisert, stopper launchen. Feiler noe av dette, starter ingenting, og en Tier 2-launch faller aldri tilbake på Tier 1-veien.
- **Er revisjonen borte og kilden ikke tilgjengelig, nekter launchen, per klient.** Pin-staten noterer ved install hvilke klienter revisjonen materialiserte payloads for (`pinned_clients`). Kan kilden ikke resolves og katalogen er borte, stopper launchen for en klient som står der, med `nav-pilot sync --apply` og `nav-pilot config set source ""` som veiene ut; en klient pinnen aldri staget noe for, tar legacy-stien som før. En Tier 2-launch nedgraderes aldri stille til legacy. En pin skrevet av en eldre nav-pilot mangler lista, nekter offline framfor å gjette, og oppgraderes på plass ved første launch som får lest det pinnede manifestet, eller ved en `sync --apply` som faktisk flytter eller gjenoppbygger pinnen. En sync som melder «up to date», rører ikke staten.
- **Pinnen flyttes av `nav-pilot sync`, ikke av å starte klienten på nytt.** Unntaket er når du svarer ja på spørsmålet om en ny stabil release ved oppstart ([Ved oppstart](#ved-oppstart)). Uten `--apply` rapporterer sync hvilken revisjon som er tilgjengelig. Med `--apply` verifiseres og materialiseres den nye revisjonen, og pinnen bytter. De to siste revisjonene beholdes, og i tillegg den revisjonen en sesjon leser fra akkurat nå (neste punkt); resten fjernes. Er den pinnede revisjonen fjernet fra disk, sier sync det framfor å melde «up to date», og `--apply` bygger den opp igjen (`Restored …`). Gikk den nye revisjonen i stykker, tar `nav-pilot rollback` deg tilbake til den forrige uten nett, så lenge den fortsatt ligger der ([Rollback uten nett](#rollback-uten-nett)). Sync oppdaterer den kilden scopet er pinnet til: peker du den mot et annet repo, nekter den og ber deg gjøre byttet med `install`.
- **En revisjon en sesjon leser fra, fjernes ikke.** Klienten leser katalogen hele sesjonen — `OPENCODE_CONFIG_DIR`, `--plugin-dir`, cplt-ens `--allow-read` — og nav-pilot starter klienten som barneprosess og venter på den. Så snart en launch har navngitt en revisjon, tar den derfor en markørfil under `~/.nav-pilot/pakker/<kilde>/.i-bruk/` og holder en `flock` på den så lenge sesjonen varer. Pruningen beholder revisjonene låste markører navngir, i tillegg til de to siste, så to oppdateringer midt i en sesjon tar ikke treet under den ([#784](https://github.com/navikt/copilot/issues/784)). Dør sesjonen uten å rydde, slipper kjernen låsen: neste pruning får låse markøren selv, og fjerner både den og revisjonen. Ingenting utløper på alder, og ingen pid slås opp — en markør pruningen får låse, er per definisjon en markør uten sesjon bak seg.
- **Publisering av en markør og pruning utelukker hverandre.** Begge tar en `flock` på kildekatalogen, så pruningen aldri leser et sett markører som er under endring. En pruning som ikke får låsen, eller som ikke får lest `.i-bruk`, sletter ingenting: «ingen markører kan leses» og «ingen sesjoner kjører» ser like ut og betyr motsatte ting.
- **`nav-pilot uninstall` fjerner bare filene nav-pilot fortsatt eier.** En fil som er endret siden nav-pilot skrev den, blir liggende og navngis (`differs from what nav-pilot installed, kept`), sammen med en linje som sier hvor mange. Det er samme regel som styrer sletting i sync, og `nav-pilot uninstall --force` er veien forbi den. Revisjonene under `~/.nav-pilot/pakker/` er ikke installerte filer og tas uansett.
- **Revisjonene fjernes av `nav-pilot uninstall`, som navngir hver katalog den sletter, også i dry-run.** De frigjøres også, uten utskrift, av en vanlig Tier 1-install som skriver over pinnen i samme scope, siden pin-staten da er borte og ingenting senere ville funnet trærne igjen.
- **Utvikler du pakka lokalt, pinnes den ikke.** Er `source` en absolutt sti (`nav-pilot config set source /sti/til/pakke`), materialiseres og verifiseres payloadene på nytt ved hver launch, så en endring i arbeidskatalogen er med på neste start. Hver materialisering publiseres under sitt eget katalognavn, siden den samme commiten stagd på nytt er et nytt tre og SHA-en ikke skiller de to; katalognavnet er derfor identiteten en markør navngir. Samme oppbevaringsregel gjelder: revisjonen launchen bruker, den forrige, og den en sesjon leser fra. `nav-pilot install` av en lokal Tier 2-kilde nektes: det finnes ingen immutabel revisjon å pinne, og meldingen navngir install fra repoet i stedet. Dette er flyten for å utvikle en pakke.
- **opencode** startes med `OPENCODE_CONFIG_DIR` mot payload-katalogen til konteksten som startes (`<revisjon>/opencode/<kontekst>`). Den delte `~/.config/opencode/opencode.json` verken leses eller skrives på denne veien. OTel går fortsatt som miljøvariabler.
- **copilot** startes med `--plugin-dir <revisjon>/copilot/<kontekst>` og personaen kvalifisert med pakkenavnet: `--agent <pakke>:<agent>`.
- **cplt er påkrevd, og må være minst den gjennomgåtte baselinen.** En staged launch gir klienten et verifisert tre inne i sandkassen. Uten cplt starter ingenting, og feilen navngir installasjonskommandoen for plattformen: `sudo apt install cplt` der dpkg styrer, ellers `brew install navikt/tap/cplt`. En eldre cplt enn `2026.08.17-062831`, eller en cplt nav-pilot ikke får lest versjonen av, avvises også, med `sudo apt update && sudo apt install --only-upgrade cplt` eller `brew upgrade navikt/tap/cplt` i feilen, etter hvem som eier binæren.
- **`compatibility` håndheves før launch.** Deklarerer klientoppføringa et versjonsområde, prober nav-pilot klienten og avviser en versjon utenfor området. Både en mislykket probe og uleselig versjonsutdata er fatalt: et område som ikke kan håndheves, er ikke håndhevet.
- **Modell.** `defaultModel: "inherit"` sender ingen `--model` i det hele tatt. En konkret verdi sendes med. En modell brukeren har pinnet selv vinner over begge.

## Stabile releases

En pakke kan publisere stabile versjoner som GitHub Releases i sitt eget repo, uansett tier. `nav-pilot install` og `nav-pilot sync` leser da nyeste stabile release framfor standardbranchen: en payload-only pakke pinner release-revisjonen, en Tier 1-pakke installerer filene sine fra den ([Hva en Tier 1-pakke gjør](#hva-en-tier-1-pakke-gjør)). Begrunnelsen for formen står i [beslutningsdokumentet, §10](agentpakke-beslutninger.md#10-stabile-releases-som-oppdateringskilde-779).

### Metadata-assetet

En release som skal tilbys, har et asset som heter nøyaktig `agentpakke-release.json`:

```json
{
  "schemaVersion": 1,
  "name": "grillmester",
  "version": "0.4.1",
  "sourceSha": "<full commit-SHA på 40 tegn>"
}
```

| Felt | Krav |
| --- | --- |
| `schemaVersion` | `1`. En annen verdi leses som et format denne nav-pilot ikke støtter. |
| `name` | Manifestets `name`. En release med et annet navn gjelder en annen pakke i samme repo, og hoppes over. |
| `version` | Streng SemVer `MAJOR.MINOR.PATCH`, uten `v`, prerelease eller build-metadata. |
| `sourceSha` | Full commit-SHA, 40 små heksadesimale tegn, for revisjonen payloadene er bygget fra. Commiten må ligge på repoets standardbranch. |

Andre felt er ikke tillatt, og fila kan være høyst 64 KiB. Lint assetet mot [`cli/nav-pilot/schemas/agentpakke-release-v1.json`](../cli/nav-pilot/schemas/agentpakke-release-v1.json), som er den samme fila binæren validerer med. Repoet kommer fra installasjonen og aldri fra fila, så metadata kan verken bytte kilde-repo eller angi nedlastingsadresser.

### Når en release kvalifiserer

- Releasen er publisert, ikke draft, ikke prerelease, og `immutable: true`. Repoet må altså ha immutable releases slått på.
- Taggen binder versjonen: fjern et valgfritt `<prefiks>/` og en valgfri `v`, og resten skal være lik `version`. Et prefiks må være pakkenavnet. For grillmester binder `v0.4.1`, `0.4.1` og `grillmester/v0.4.1` alle til `0.4.1`, mens `annen/v0.4.1` og en tag som ikke er en versjon (for eksempel `latest`) hoppes over uten at assetet lastes ned.
- Nedlastingsadressen GitHub lister for assetet, er repoets eget asset-endpoint i API-et (`https://api.github.com/repos/<eier>/<repo>/releases/assets/…`). Tokenet sendes med nedlastingen, så en annen adresse avvises.
- `sourceSha` ligger på standardbranchen: GitHubs compare fra `sourceSha` til standardbranchen gir `ahead` eller `identical`.
- Samme versjon publisert med to ulike `sourceSha` er en feil, ikke et valg mellom dem.

Blant kvalifiserte releases velges høyeste versjon, ikke den sist publiserte. En release med ugyldig metadata hoppes over, slik at én feil i en immutable release ikke stenger for senere releases. Har repoet bare ugyldig metadata, feiler oppslaget. Oppslaget leser de 100 nyeste releasene.

### Pakkeeierens ansvar

Publiser releasen som stabil først når alle kontroller som godkjenner distribusjonen er grønne, for eksempel ved å publisere den som prerelease og forfremme den etter at testene har passert. nav-pilot leser ingen workflow-status: en publisert stabil release er klar til bruk. Gjenbruk aldri en versjon med en annen `sourceSha`.

### Hva sync gjør

- Uten `--ref` resolver sync standardbranchen først, som før, og leser pakkenavnet fra manifestet der. Feiler det, stopper sync før oppslaget, og pinnen står. Deretter slås releasene opp, før noe pinnes. Finnes en nyere stabil release, pinnes nøyaktig dens `sourceSha` gjennom samme verifisering som `install`, og staten registrerer pakkeversjonen og at pinnen følger releases. `--json` tar med `version`.
- Er installert revisjon den samme som releasen, er pakka oppdatert. Er installert revisjon nyere enn eller divergert fra releasen, tilbys releasen ikke. Sync nedgraderer ikke.
- Et repo uten metadata synkes fra standardbranchen som før, så lenge pinnen ikke følger releases.
- En pinne som følger releases, faller aldri tilbake til standardbranchen. Manglende metadata, nettverksfeil, timeout (10 sekunder for hele oppslaget), rate limit og ugyldig metadata gir en feil, og pinnen står.
- Feiler oppslaget for en pinne som ikke følger releases, hopper sync over oppdateringen med en advarsel (`warning` og `skipped: true` i `--json`) og avslutter som når ingenting er endret. Pinnen står. nav-pilot vet da ikke om repoet er release-basert, og pinner hverken en release eller standardbranchen på en gjetning.
- Oppslaget bruker `GITHUB_TOKEN`, ikke git-legitimasjonen kloningen bruker. Et privat repo krever derfor `GITHUB_TOKEN` for at releasene skal bli funnet. Uten token svarer GitHub 404 på releaselista. Da synkes en pinne som ikke følger releases fra standardbranchen som før, med en advarsel om å sette `GITHUB_TOKEN` (`warning` i `--json`, uten `skipped`), mens en pinne som følger releases feiler.
- Mangler den pinnede revisjonen på disk, gjenoppretter `--apply` den på den pinnede SHA-en når releasen ikke tilbys, når oppslaget feiler for en pinne som ikke følger releases, og når pinnen er på nyeste release uten å følge releases. Det siste starter ikke et abonnement. Et repo uten metadata materialiseres fra standardbranchen som før.
- Er det varige oppdateringsvalget `keep`, flytter sync ikke pinnen, heller ikke med `--apply`. Den navngir releasen som holdes tilbake og veien til den, og avslutter som når ingenting er endret ([Varig oppdateringsvalg](#varig-oppdateringsvalg)).
- En eksplisitt `nav-pilot install` over en pinne som følger releases, pinner det kilden resolver til, og pinnen følger ikke releases lenger. Unntaket er når install uten `--ref` lander på den samme revisjonen. `install --ref` til revisjonen pinnen allerede står på, avslutter abonnementet, som `sync --ref`.
- Kjenner GitHub ikke installert revisjon, feiler oppslaget med `--ref` som veien videre.
- Pakkeversjonen og abonnementet registreres sammen med SHA-en de gjelder (`pakke_version_sha`). Flytter en eldre nav-pilot pinnen, gjelder de ikke lenger.
- En launch bytter aldri ut en pinne som følger releases med standardbranchen. Mangler revisjonen på disk, nekter launchen og viser til `nav-pilot sync --user --apply`.
- `--ref` er et eksplisitt pinningvalg og vinner som før. Pinnen det skriver, følger ikke releases, også når ref-en er den revisjonen som allerede er pinnet.
- Flytter en annen prosess pinnen mens revisjonen materialiseres, registreres ingenting, og kommandoen ber deg kjøre den på nytt.

`nav-pilot --sync` går gjennom den samme stien.

### Hva install og første launch gjør

`nav-pilot install --user <navn>` og launchen som pinner en payload-only kilde som ikke er installert, slår opp releasene før de pinner, med samme oppslag og samme kandidatvalg som sync.

- Finnes en stabil release, pinnes nøyaktig dens `sourceSha`, og pinnen følger releases. Standardbranchen materialiseres ikke. `install --json` tar med `pakke_version` og `follows_releases`, og `--dry-run` navngir releasen.
- Et repo uten metadata pinnes fra standardbranchen som før. Følger pinnen allerede releases, nekter install i stedet, slik sync gjør: et repo som slutter å publisere metadata — slettede releases, et trukket asset, en omdøping som gjør at hver release navngir en annen pakke — svarer med «ingen metadata» og ikke med en feil, og ingenting faller tilbake til standardbranchen på det.
- Feiler oppslaget, pinnes ingenting, og kommandoen feiler med årsaken. Det finnes ingen pinne å beholde, og en pinne på standardbranchen ville ligget foran nyeste release, der nedgraderingsvernet holder den fast.
- Er revisjonen i releasen ikke lenger payload-only, pinnes ingenting.
- `--ref` pinner den revisjonen som før, og pinnen følger ikke releases. `--frozen` slår ikke opp releaser.
- Svarer GitHub 404 på releaselista, som et privat repo gjør uten `GITHUB_TOKEN`, pinnes standardbranchen som før, med advarselen `releases for <repo> are not visible (GitHub answered 404); set GITHUB_TOKEN if the repo is private` på stderr. Følger en eksisterende pinne fra samme repo releases, nekter `install` i stedet, slik sync gjør, og pinnen står. Feilen viser til `GITHUB_TOKEN` og til `--ref` som den bevisste veien bort fra releases.
- Kjøres `install` på nytt over en pinne som allerede finnes, flyttes pinnen til nyeste release uten nedgraderingsvern. Install er brukerens eget valg, slik `--ref` er det.
- Deklarerer releasen ikke payload for klienten som startes, pinner første launch ingenting og stopper med en forklaring.
- En launch over en pinne som allerede er registrert, med revisjonen borte fra disk, slår ikke opp releaser.

### Hva en Tier 1-pakke gjør

En Tier 1-pakke pinner ingen revisjon, den installerer filer. Abonnementet er derfor det samme oppslaget, brukt på ett annet spørsmål: hvilken revisjon filene leses fra ([#794](https://github.com/navikt/copilot/issues/794)).

- `install` og `sync` uten `--ref` slår opp releasene og leser nyeste stabile release i stedet for standardbranchen. Staten registrerer revisjonen (`source_sha`), pakkeversjonen og at installasjonen følger releases, og `install --json` tar med `pakke_version` og `follows_releases`. Dette gjelder både bruker- og repo-scope, og `sync --apply` flytter også `sha` i erklæringa til release-SHA-en. Det er den som havner i en planlagt sync-PR.
- Det finnes ikke noe nedgraderingsvern her: hver install og hver sync slår opp nyeste stabile release på nytt, uten å sammenligne med det som ligger på disk. En installasjon som står foran releasen, flyttes tilbake til den ved neste `sync --apply`. Diffen vises før `--apply`, som for enhver annen fil.
- Et repo uten stabile releases leses fra standardbranchen som før. Det samme gjelder et repo der ingen release bærer `agentpakke-release.json` for pakka, for eksempel fordi alle releasene er eldre enn manifestet. Ingenting registreres, og ingenting sier fra. Følger installasjonen allerede releases, nekter kommandoen i stedet, og standardbranchen leses ikke.
- Feiler oppslaget, eller navngir nyeste release en revisjon som ikke er denne pakka, leses standardbranchen med en advarsel på stderr. Det er der pakka ble lest fra før releases fantes, og neste kommando slår opp på nytt. Følger installasjonen allerede releases, feiler kommandoen i stedet, slik en pinne gjør.
- Er nyeste release payload-only mens standardbranchen ikke er det, er det et tier-bytte og ikke en oppdatering. Ingenting endres, og feilen viser til `--ref`.
- `--ref`, `--frozen` og en `sha` i erklæringa som `install` allerede resolver til, er valg som er tatt, og slår ikke opp releaser. `sync` leser bevisst ikke `sha`-en i erklæringa: jobben er å finne ut hva som har flyttet seg.
- `nav-pilot list --installed` viser `Package: <versjon> (follows stable releases)` fra staten, uten oppslag. `Version:` er fortsatt nav-pilots egen versjon.
- `nav-pilot add` følger ikke releases ennå, og plukkeren i den interaktive installen lister elementene fra standardbranchen.
- Tre mekanismer under gjelder ikke en Tier 1-installasjon: [Rollback uten nett](#rollback-uten-nett), oppstartsspørsmålet i [Ved oppstart](#ved-oppstart) og [Varig oppdateringsvalg](#varig-oppdateringsvalg). Alle tre er gatet på `pinnedState`, som krever et scope uten installerte filer, og en Tier 1-install fører opp filene den la ned. `nav-pilot rollback` nekter med `your user scope pins none`, og de to andre nås aldri. Gaten utvides ikke ([#843](https://github.com/navikt/copilot/issues/843)).

### Status

`nav-pilot list --installed` viser for en pinnet pakke i brukerscope:

```
  Package:     0.4.1 (pinned at 20d634f)
  Releases:    follows stable releases: yes
  Updates:     ask first
  ⚠ Release 0.4.2 (9f1c2ab) is available. Run nav-pilot sync --user --apply to update; sync checks the revision before it pins it.
```

- Versjonen vises bare når `pakke_version_sha` er lik den pinnede SHA-en, ellers `unknown`.
- `Updates:` er det varige oppdateringsvalget ([Varig oppdateringsvalg](#varig-oppdateringsvalg)).
- En ventende release er en nyere stabil release oppslaget tilbyr. Status henter ikke revisjonen: sync kontrollerer fortsatt at den er samme pakke og payload-only før den pinnes, og nekter ellers. Oppslaget gjøres hver gang, uten cache, med samme tidsgrense som sync.
- Feiler oppslaget, skrives `⚠ release check failed: <årsak>`, og kommandoen avslutter som vanlig.
- `--json` har feltene under `pakke`: `version`, `pinned_sha`, `follows_releases`, `update_choice`, `pending_release` (`version`, `sha`, `tag`) og `release_check_error`.

### Ved oppstart

Starter du klienten i en terminal fra en pinnet pakke i brukerscope, og det finnes en nyere stabil release, spør nav-pilot før klienten starter:

```
? grillmester 0.4.2 is available (you have 0.4.1). Update now?

  > Update now
    Always, without asking from now on
    Later
    Keep this revision and stop asking
```

- Kandidaten er den samme sync ville valgt, med samme nedgraderingsvern. Er pakkeversjonen ukjent, viser spørsmålet den korte SHA-en.
- Svaret fra oppslaget lagres i `~/.nav-pilot/pakke-releases.json` per repo og pakke, og brukes i 24 timer, eller i én time etter et mislykket oppslag. Flyttes pinnen, slås det opp på nytt. Ved oppstart har oppslaget en tidsgrense på 3 sekunder. Feiler det, skrives én linje, og klienten starter som før. Svarer GitHub 404 på releaselista (et privat repo uten `GITHUB_TOKEN`) for en pinne som ikke følger releases, leses det som ingen metadata, uten melding ved oppstart. Sync og install synker og installerer fra standardbranchen i samme situasjon, men skriver en advarsel.
- **Update now** slår releasen opp på nytt først. Er den ikke lenger tilbudt med samme SHA, pinnes ingenting, og neste oppstart slår opp på nytt. Ellers pinnes nøyaktig den release-SHA-en spørsmålet gjaldt, med samme verifisering som `sync --apply`, og klienten starter fra den nye revisjonen. Pinnen følger releases. Standardbranchen resolves ikke. Feiler oppdateringen, skrives feilen, og klienten starter fra den pinnede revisjonen etter vanlig verifisering. Er det releasen selv som ikke kan brukes, fordi den ikke er payload-only eller mangler payload for klienten og konteksten, huskes versjonen som avvist, og en nyere versjon spørres om igjen.
- **Later** huskes for den versjonen. Kommer en nyere versjon, spør nav-pilot igjen. Avbryter du spørsmålet (Ctrl-C), starter klienten fra den pinnede revisjonen, og du blir spurt igjen neste gang.
- **Always** og **Keep this revision** er det varige valget: de svarer på denne releasen og på alle etterpå i ett svar ([Varig oppdateringsvalg](#varig-oppdateringsvalg)).
- Ligger pinnen foran nyeste stabile release, og følger den ikke releases fra før, spør nav-pilot om overgangen i stedet:

  ```
  ? grillmester is pinned at 20d634f, which is not a stable release. The newest is 0.4.0 (fe686e2), which may be older than what you have. Pin it and follow stable releases?
  ```

  Første svar heter da **Pin it and follow stable releases**. Det gjelder en pakke som ble installert fra standardbranchen før den begynte å publisere releases. Nedgraderingsvernet tilbyr aldri releasen til en slik pinne, så uten dette spørsmålet begynner den aldri å følge releases. Spørsmålet navngir den installerte revisjonen (og versjonen hvis den er kjent) mot versjonen og SHA-en som tilbys, og sier fra at kandidaten kan være eldre enn det du har. Det første svaret pinner release-SHA-en og starter abonnementet i samme skriving, så nyere releases kommer etterpå som vanlige oppdateringer. **Later** huskes for den versjonen. Overgangen tas aldri automatisk, heller ikke under valget `auto`: den ene kandidaten som kan være både en nedgradering og et nytt abonnement, avgjør et menneske. En pinne som allerede følger releases, får aldri dette spørsmålet: for den står nedgraderingsvernet. Staten skiller ikke en `--ref`-pinne fra en pinne på standardbranchen, så en `--ref`-pinne foran nyeste release får det samme spørsmålet én gang; ingenting flyttes uten et ja.
- Uten terminal, og alltid med `CI` eller `GITHUB_ACTIONS` satt, slås ingenting opp, spørres ingenting og endres ingenting. Overgangen skjer aldri av seg selv.
- Oppstart endrer ingen repo-lockfiler. Sletter du cache-fila, glemmer nav-pilot oppslagene og «Later»-svarene, men hverken pinnen eller det varige valget.

### Varig oppdateringsvalg

Du velger én gang hva som skjer når pakka publiserer en ny stabil release. Valget står i staten for den installerte pakka i brukerscope (`update_choice`), gjelder pakka og ikke revisjonen valget ble tatt på, og følger med hver pinne scopet skriver senere — også en `--ref`-pinne og en rollback. Det er ikke en utvidelse av `auto_update`, som gjelder nav-pilot-binæren og hele maskinen.

```bash
nav-pilot sync --user --updates auto   # ta nye stabile releases ved oppstart
nav-pilot sync --user --updates ask    # spør først (standard)
nav-pilot sync --user --updates keep   # behold revisjonen, slutt å spørre
```

- **auto** oppdaterer ved oppstart i en terminal, uten spørsmål, med nøyaktig samme kontroll og verifisering som et **Update now** gir. Et «Later» på en eldre versjon stopper det ikke: «Later» er et svar i spør først-modus, og en automatikk som hoppet over en release på grunn av det, ville ikke vært automatisk. Overgangsspørsmålet tas fortsatt ikke automatisk.
- **ask** er standard, og det enhver stat skrevet før valget fantes leses som. Et valg denne nav-pilot-versjonen ikke kjenner igjen, leses også som dette: det er svaret som hverken flytter en pinne eller skjuler en oppdatering.
- **keep** stopper både oppslaget og spørsmålet ved oppstart — en launch under valget rører ikke nettet — og `sync` flytter ikke pinnen, heller ikke med `--apply`. Beskjeden stoppes ikke: `sync` og `nav-pilot list --installed` navngir fortsatt det som holdes tilbake — en release, eller revisjonen på standardbranchen for en kilde uten releases — og hva som skal til for å ta det. Det gjelder også en sikkerhetsrettelse: den kommer når du sier fra, som er hele meningen med valget.
- `--updates` skrives før synken som følger, så `sync --user --apply --updates auto` er én setning: ta nye releases fra nå av, denne inkludert. Et ukjent modusnavn avvises, og staten står. Uten pinne i brukerscope sier kommandoen det. Navngir kallet et annet scope (`--repo`, `--target`), avvises det: valget gjelder pinnen i brukerscope, og et kall som ber om noe annet, blir ikke stille omdirigert dit.
- Veien forbi et **keep** er `nav-pilot sync --user --apply --ref <sha>`, som pinner nøyaktig den revisjonen uten å endre valget. Et eksplisitt pinningvalg vinner, slik det gjør over en rollback, og `install` og `rollback` er også brukeren som handler nå.
- «Behold revisjonen» og markeringa etter en rollback er én regel, ikke to: rollbacken sier «ikke denne revisjonen» ([Rollback uten nett](#rollback-uten-nett)), valget sier «ingen nyere revisjon», og sync, status og oppstartsspørsmålet stiller begge spørsmålene ett sted. Et scope som bærer begge, får derfor ett svar, med den begrunnelsen som gjelder kandidaten.
- Uten terminal spørres ingenting og flyttes ingenting, uansett valg. Et planlagt `sync` kan ikke svare på et spørsmål, så **ask** rapporterer som før — exit `1`, og oppdateringen i `--json` — og **auto** flytter ingen pinne: oppstartsspørsmålet, og dermed automatikken, kjører bare i en terminal. `sync --apply` er fortsatt det eksplisitte svaret, og virker i et skript.
- `--json`: `update_choice` står under `pakke` i `list --installed`, og i sync-dokumentet når valget er det som avgjorde utfallet. Releasen som ble holdt tilbake, står da i `warning`.

### Rollback uten nett

Går en ny revisjon i stykker, flytter `nav-pilot rollback` pinnen tilbake til forrige revisjon på maskinen. Den leser bare disk: ingen kloning, ingen release-oppslag, ingenting som krever nett.

```bash
nav-pilot rollback          # forrige revisjon på denne maskinen
nav-pilot rollback --json   # command, agentpakke (og aliaset collection), scope, source_sha, rolled_back_from, follows_releases
```

- **Når den er mulig, og når den ikke er det.** Oppbevaringsregelen er to revisjoner ([Slik starter brukerne klienten fra en Tier 2-pakke](#slik-starter-brukerne-klienten-fra-en-tier-2-pakke)), så rollback rekker ett steg bakover. Er pinnen flyttet to ganger siden revisjonen du vil tilbake til, er den borte, og rollback nekter med `no older revision`. Det samme gjelder en pinne som aldri har flyttet seg, og en rollback nummer to på rad: den nyeste andre revisjonen er da den første rollback forlot, og å gå «tilbake» til den ville vært å gå fram igjen. En pakke uten pinne i brukerscope nektes også. Veien videre i alle tilfellene er `nav-pilot sync --user --apply --ref <branch|sha>`, som krever nett.
- **«Verifisert» betyr verifisert nå.** Treet har ligget på disk siden det ble stagd, så rollbacken kjører den samme eksakte hash-gjennomgangen som launchen og en adopterende install, mot payload-manifestet i hver deklarerte kontekst. Et tre som ikke holder, pinnes ikke, og feilen sier `does not verify`. Ingenting lastes ned for å reparere det: reparasjon krever kilden, og poenget er at kilden kan være utilgjengelig.
- **Pinnen flyttes, abonnementet står.** Fulgte pinnen stabile releases, gjør den det fortsatt, så rettelsen kommer som en vanlig oppdatering når den publiseres. Pakkeversjonen for revisjonen du går tilbake til, blir derimot `unknown`: revisjonskatalogen bærer agentpakke-manifestet, aldri release-metadataet, så versjonen er ikke kjent uten nett og gjettes ikke.
- **Rollbacken står seg.** Revisjonen du forlot, noteres i staten (`rolled_back_from`), og hverken `sync` eller spørsmålet ved oppstart tilbyr den igjen. Det er den samme regelen som avgjør et `keep`-valg, så et scope som bærer begge, får ett svar ([Varig oppdateringsvalg](#varig-oppdateringsvalg)). Markeringa gjelder én revisjon, ikke kilden, så en nyere release tilbys som før. `nav-pilot sync` sier fra om at scopet står der (`rolled back from …`) framfor å melde en oppdatering den ikke ville utført. Enhver pinne som skrives etterpå fjerner markeringa, siden pinnen da har svart på spørsmålet.
- **Veien tilbake er `--ref`.** `nav-pilot sync --user --apply --ref <sha>` pinner revisjonen du forlot igjen, som ethvert annet eksplisitt pinningvalg. En `install` gjør det samme.
- **Ingenting slettes.** Revisjonen rollbacken forlater, blir liggende: den er det `--ref` går tilbake til, og den kan være treet en levende sesjon leser fra. Den fjernes av den vanlige oppbevaringsregelen, ved neste pinne som erstatter den. Rollbacken tar selv en markør på revisjonen den går til, så en pruning i en annen prosess ikke kan ta den underveis.

## Begrensninger i dag

Dette er statusen i milepæl 1. Alt under er kjent og planlagt, ikke feil:

- **Tier 2 installeres bare i brukerscope**, med `nav-pilot install --user <navn>` ([slik pinnes revisjonen](#slik-starter-brukerne-klienten-fra-en-tier-2-pakke)). Et forsøk i repo-scope avvises med en begrunnelse som navngir `--user`. Installasjonen skriver ingen filer brukeren ser: `nav-pilot list` viser 0 elementer for en payload-only pakke, men lister payload-kontekstene per klient, også for klienter denne nav-pilot ikke kan starte, siden install materialiserer dem alle. `nav-pilot sync` rapporterer revisjoner framfor fildiffer. Første launch pinner en payload-only kilde som ikke er installert, med mindre brukerscopet allerede har en installasjon som ville mistet filene eller revisjonene sine. Da nekter launchen og ber om en eksplisitt `install`.
- **En blandet pakke starter ikke Tier 2-klienten sin.** Har manifestet både `layout` og `payloads`, pinnes pakka ikke i denne releasen, og en launch av en klient som deklarerer `payloads` stopper med en feil som sier nettopp det. Alternativet ville vært å starte den fra `layout`-innholdet, altså stille gi brukeren noe annet enn payloaden manifestet deklarerer. Tier 1-klientene i samme pakke installeres og startes som før. Skal Tier 2-klienten kunne startes nå, må pakka være payload-only. Får en pakke som allerede er pinnet hos brukere en `layout` oppstrøms, nekter `sync` å oppdatere pinnen over den endringen og ber om en ny `install`, mens launcher fortsetter å lese den pinnede revisjonen.
- **Alle deklarerte kontekster materialiseres**, også de brukeren aldri starter, og kontekster som deler innhold lagrer det én gang hver.
- **En kilde som er en absolutt sti pinnes ikke, og kan ikke installeres.** En pinnet installasjon krever et repo med en immutabel revisjon.
- **nav-pilot skriver ingen MCP-konfigurasjon.** `mcpServers` er en referanse til [registeret](#mcp-servere), ikke en installasjon. Å slå på en server i klienten er brukerens handling, og å gjøre det for dem er en egen beslutning med sin egen sprengradius.
- **`policies.opencodePermissions`, `profiles` og `provenance` er deklarasjoner uten virkning ennå.** Stiene sti-sjekkes, men nav-pilot skriver hverken opencode-permissions eller launch-profiler ut fra manifestet (M3), og sjekker ikke `provenance`-digesten mot innholdet. `policies.propose` virker, men krever cplt `2026.09.14-105131` eller nyere for å anvende en godkjent waiver — se [Kravet til cplt](#kravet-til-cplt).
- **`nav-pilot export opencode` avviser en payload-only pakke.** Export leser en deklarert `layout` (#728), så en pakke som legger innholdet et annet sted eksporteres riktig. En pakke uten `layout` i det hele tatt har ingen filer på stier å lese, og export stopper med en forklaring framfor å skrive et tomt `.opencode/`-tre.
- **Erklæringa har ingen egen JSON Schema-fil, og `nav-pilot validate` sjekker den ikke.** Den valideres i binæren, på samme kontraktversjonsgate som manifestet. Validate ser i dag på pakkerepoet, ikke på konsumentrepoet.
- **`install <navn> --type <type>` skriver ingen erklæring.** En à-la-carte-install fører verken elementet inn i `items` eller kilden inn i fila; lista er håndskrevet, og det er samlings-installen som skriver erklæringa. `items` styrer den heller ikke: `install <navn>` installerer det navnet, uansett hva erklæringa lister. Skal enkeltelement-installen holde den oppdatert, er det en egen endring.
- **`install --json` skriver ingen erklæring.** Den maskinlesbare stien svarer så snart innholdet er på disk, før state-fila skrives — og dermed før erklæringa. En CI-jobb som installerer med `--json` får altså innholdet, men ingen pinne. Kjør uten `--json` når det er pinnen du er ute etter. `--frozen` skriver uansett ingen erklæring, så kombinasjonen gjør det ikke verre — nektingene der skjer før JSON-dokumentet.
- **En delvis install pinner som om den var komplett.** Filer som ble hoppet over på grunn av konflikt, elementer pakka har men som ikke støttes i målscopet, og navn manifestet fører opp som kilden ikke har, gir en advarsel — ikke en nekting — og etterpå skrives `sha` som om alt gikk inn. Pinnen sier hvilken revisjon som ble forsøkt, ikke hva som faktisk ligger der. Det er `items`-lista som nekter (et ukjent navn stopper hele installasjonen, med exit `1`: det er en erklæring som ikke stemmer med pakka, ikke en pinne som ikke ble honorert); et navn som finnes, men ikke kan installeres her, gjør det ikke. `install --frozen` nekter derimot alle tre, siden det er nøyaktig den feilen en CI-jobb ikke skal kunne melde grønt.
- **Duplikate JSON-nøkler slås sammen.** Står `items` to ganger i fila, blir resultatet unionen av de to, ikke den siste og ikke en feilmelding — det er hva Go-dekoderen gjør med et map. Fila leses også uten størrelsesgrense. Begge deler er greie for en fil et menneske skriver og en reviewer leser, og begge er ting en streng parser burde tatt.
- **Ferskhetssjekken i rot-TUI-en beskriver bare standardkilden.** Scope som ikke kommer fra `navikt/copilot` hoppes over der, fordi release-feeden til nav-pilot bare sier noe om standardkilden.

## Eksempler

### Minimal Tier 1

Alt en pakke trenger for å være installerbar i dag:

```json
{
  "contractVersion": "1",
  "name": "grillmester",
  "description": "Agentteam for tydelig leveranse, design og produktarbeid",
  "owner": { "repo": "navikt/grillmester", "team": "Team eSyfo" },
  "clients": {
    "copilot": {
      "primaryAgents": ["grillmester"]
    },
    "opencode": {
      "primaryAgents": ["grillmester", "barista"],
      "defaultModel": "inherit"
    }
  },
  "layout": {
    "agents": "agents",
    "skills": "skills",
    "instructions": "instructions",
    "prompts": "prompts"
  }
}
```

Med repoform:

```
grillmester/
├── .nav-pilot/agentpakke.json
├── agents/grillmester.agent.md      # --- name: grillmester / description: … ---
├── agents/barista.agent.md
├── skills/nav-plan/SKILL.md
├── instructions/kotlin.instructions.md
└── prompts/ny-tjeneste.prompt.md
```

### Tier 2 med ferdigbygde payloads

Formen en komponert pakke har. Den installeres i brukerscope og pinnes til en revisjon (se [Begrensninger](#begrensninger-i-dag)):

```json
{
  "contractVersion": "1",
  "name": "grillmester",
  "description": "A Copilot agent team for clarified software delivery, design, and product work with portable progressive skills.",
  "owner": { "repo": "navikt/grillmester", "team": "Team eSyfo" },
  "clients": {
    "copilot": {
      "compatibility": ">=1.0.79,<2",
      "defaultModel": "gpt-5.6-sol",
      "defaultContext": "full",
      "payloads": {
        "full": {
          "path": "plugin",
          "primaryAgents": ["grillmester", "barista", "designer", "doctor-who"]
        },
        "focused": {
          "path": "targets/copilot-cli-focused-v1",
          "primaryAgents": ["barista", "grill-inspektor"]
        }
      }
    },
    "opencode": {
      "compatibility": ">=1.18.20,<2",
      "defaultModel": "inherit",
      "payloads": {
        "full": {
          "path": "targets/opencode-v1",
          "primaryAgents": ["grillmester", "barista", "designer", "doctor-who"]
        },
        "focused": {
          "path": "targets/opencode-v1-focused",
          "primaryAgents": ["barista", "grill-inspektor"]
        }
      }
    }
  },
  "provenance": {
    "base": { "repo": "navikt/copilot", "digest": "sha256:abc" },
    "overlays": [{ "component": "grillmester", "version": "0.3.0-rc.8" }]
  },
  "profiles": { "dir": "profiles/opencode", "default": "hybrid" },
  "minNavPilotVersion": "2026.09.01-000000-0000000"
}
```

Hver payload-katalog må ha et payload-manifest: `plugin/manifest.json`, `targets/opencode-v1/manifest.json`, og så videre, eller en `manifest`-overstyring i oppføringen.

Legg merke til at rosterne skiller seg per kontekst. `full` starter `grillmester`, mens `focused`-payloadene bare inneholder `barista` og `grill-inspektor` og derfor starter `barista`. Det er nettopp derfor `primaryAgents` ligger på payloaden og ikke på klientoppføringen.

## Se også

- [JSON Schema: `cli/nav-pilot/schemas/agentpakke-v1.json`](../cli/nav-pilot/schemas/agentpakke-v1.json), kontrakten selv
- [Beslutninger](agentpakke-beslutninger.md), hvorfor nav-pilot oppfører seg som den gjør: bevisste avvik, åpne spørsmål og aksepterte begrensninger
- [nav-pilot](README.nav-pilot.md), CLI-et som konsumerer agentpakker
- [Synkronisere](https://ki-utvikling.nav.no/nav-pilot/guider/synkronisere), hvordan installert innhold holdes oppdatert
- [cli/nav-pilot/DESIGN.md](../cli/nav-pilot/DESIGN.md), internt design, sømmer og migrasjonsplan
