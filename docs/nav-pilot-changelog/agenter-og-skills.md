# Agenter og skills

Endringer i agenter, skills, instruksjoner, prompts og samlinger, med målinger av agentoppsettet.

## 2026-12-28

- Når cplt blokkerer en kommando, et bygg eller en test, bruker agenten kommandoen cplt foreslår, eller sier hva som ble stoppet og hvilken løsning cplt peker på. Den prøver ikke å omgå sperren, for eksempel med `gh api` når cplt har avvist `git push`. Agenten vet også hvilke innstillinger MockK, Mockito og Gradle trenger. Bare du kan endre dem.
- Instruksjonene som alltid lastes, er kortere, i OpenCode omtrent 1000 byte når CLI-en også er oppdatert. Gjentakelser og ekstra eksempler er fjernet. Reglene er de samme.

## 2026-12-14

- `/security-triage` tar med vurderte Nais-funn fra første oppslag. Rapporten skiller tidligere vurderinger fra bevis på at et funn er rettet.

## 2026-12-11

- Start `/security-triage` i Copilot for å prioritere sikkerhetsarbeidet i teamets repoer og Nais-tjenester. Rapporten viser hvilke tiltak som løser flere funn, hva teamet mangler innsyn i, og hvordan dere kan bekrefte at et tiltak har virket.

## 2026-12-10

- Skillen `mcp-server-authoring` har en sjekkliste for Git-utrulling av fleet-filer i `.nais/fleet/`: hvor filene ligger, hvilke YAML-regler CI avviser, workflow-linjen og når en endring må godkjennes i /fleet.
- Navs standardinnstillinger for Copilot (managed settings) bruker nå `gpt-6.2-sol` som standardmodell, samme modell som `@nav-pilot` har brukt siden 7. desember. Modellen besto ikke kravet om ingen tilbakegang i golden-målingen (#3540), men GPT-6.1 Sol skal fases ut. ki-utvikling viser GPT-6.2 Sol som standard og anbefaling til daglig koding.

### Læring og risiko vurderes hver for seg

- **`@nav-pilot` og `deliberate-ai-use`**: Agenten vurderer nå to ting for hver del av planen: om du skal lære den (🔴 Lær), og hvor stor risikoen er hvis koden er feil (høy risiko). Sikkerhetskritisk kode er flyttet fra rød sone til høy risiko: agenten skriver den selv i små steg, og en kollega ser over før merge. Høyrisikoarbeid sendes aldri til `worker` eller `local-worker`, heller ikke stubber og tester.
- Feilsøking er fortsatt læring. Skriver du «haster», «prod er nede», «hendelse» eller «hotfix», retter agenten feilen med en gang og forklarer årsaken etterpå.
- Forklar-tilbake er byttet ut med 2–3 kontrollspørsmål, høyst én gang per økt. Skriv «ingen kontrollspørsmål» for å slå dem av. Det gjelder bare økten du er i.
- Svarer forespørselen allerede på alle spørsmålene i Fase 1, går agenten videre uten å stoppe.
- Si i chatten hva du kan fra før («jeg kan Kafka»). Agenten lagrer det ikke.
- Kjent begrensning: med `gemini-4-neon` deler agenten iblant en auth-oppgave i en høy og en lav celle. Med standardmodellen `gpt-6.2-sol` skjedde det ikke i testene.

- 30 skills har fått en beskrivelse som sier både hva skillen gjør og når agenten skal bruke den («Bruk når …»). Viktige nøkkelord står også på engelsk, slik at agenten finner riktig skill også når du skriver engelsk. Det gjelder blant annet `nais`, `nav-troubleshoot` og `conventional-commit`.
- `security-owasp`, `security-review` og `playwright-testing` har også fått en «Bruk når …»-beskrivelse. Teksten sier hva skillen ikke er for: `playwright-testing` lastes ikke for Cypress-tester, `security-owasp` ikke for oppgradering av npm-pakker, og `security-review` gjelder bare sjekk av endringer før merge (#3909).

## 2026-12-09

- Skillen `deliberate-ai-use` gjengir kildene mer presist. Tallene for bruksmønstre i Anthropics studie bygger på 2–7 personer per mønster og viser ikke årsak. Tre-forsøks-regelen er merket som Nav-praksis, ikke et forskningsfunn. Bastani et al. (PNAS 2025) og Prather et al. (ICER 2024) er lagt til som kilder. Agenten oppfører seg som før.

## 2026-12-05

- Nais-veiledningen beskriver rekkefølgen for sletting av Postgres, hva eieren må avgjøre når databasen har null rader, og når en utrulling kan slette en Cloud SQL-instans. Feilsøkingen skiller mellom tidsavbrudd i `psql`-relay og gjenoppretting som ikke blir ferdig (#3472, punkt 7–9).
- Nais-veiledningen viser hvordan Next.js-ruter validerer og autoriserer før tokenutveksling, svarer 401 på ugyldige tokener og holder rå Oasis-feil utenfor eksporterte traces. Feilsøkingskommandoene utelater tokener, miljøverdier og podenes termineringsmeldinger. Veiledningen presiserer også hva ingressreglene dekker, når `EXPLAIN ANALYZE` kan kjøres, og hvordan Spring Boot bruker Cloud SQL-innstillinger på Nais (#3471).

## 2026-12-04

### Antakelser, planspørsmål og avhengigheter

- Agentene skal utfordre antakelser som kan endre løsningen, og oppgi hva de har verifisert og hva som fortsatt er antatt (#2368). `@nav-pilot` stiller ett beslutningsspørsmål per nummer eller spørsmålskort (#2168). `dependency-upgrade`-skillen beskriver hvordan du utbedrer CVE-er i transitive avhengigheter og rydder i Dependabot-varsler og PR-er (#2030).

### Mål ressursbruk og finn kostnadskutt i Nais

- **Ny skill: `nais-cost-rightsizing`.** Bruk målinger fra Mimir til å justere CPU og minne for apper og NaisJobs. Skillen viser også hvordan du finner GCP-ressurser som fortsatt koster penger, og hva du må sjekke før du sletter en database.

## 2026-12-03

### Råd om git clone i cplt

- **`cplt-sandbox`-instruksjonen**: Sier nå at `git clone` og `git init` i prosjektet feiler i cplt, fordi cplt beskytter ny `.git`-konfigurasjon og hooks. Agenten kloner en kopi til `$TMPDIR` hvis den bare skal lese. Skal du jobbe i repoet, ber agenten deg klone det utenfor cplt og starte en ny økt der.

### Oppdatert råd om caching i Next.js 16

- **`performance`-instruksjonen og `aksel-builder`-skillen**: Anbefaler nå `use cache` med `cacheLife` og `cacheTag` i Next.js 16. Det krever `cacheComponents: true`. `unstable_cache` står som alternativ for eldre versjoner (Closes #3301).

### Kotlin-testinstruksjonen er slanket

- **`testing-kotlin`-instruksjonen**: Gikk fra 212 til 35 linjer. Testreglene står fortsatt i instruksjonen. Lengre eksempler er flyttet til [`references/kotlin-testing-examples.md`](../../skills/ktor-scaffold/references/kotlin-testing-examples.md) i `ktor-scaffold`-skillen. Bruk testbibliotekene repoet allerede har. `nav-pilot sync` henter de nye filene (#3182).

### forfatter er slanket

- **`@forfatter`-agenten**: Gikk fra 465 til 164 linjer. De harde språkreglene står fortsatt i agenten. Eksempler og oppslagsstoff er flyttet til [`skills/klarsprak/references/forfatter-reference.md`](../../skills/klarsprak/references/forfatter-reference.md). I [S4-målingen](../golden-baselines/2026-12-03-forfatter-s4-plan.md) besto alle fire testene 7 av 7 kjøringer både før og etter. Credits per kjøring gikk ned fra 30,40 til 25,03. `nav-pilot sync` henter de nye filene (#3175).

### Prompt-filene er fjernet (brytende endring)

- **`nav-pilot sync --apply` sletter prompt-filene nav-pilot har installert.** De sju prompt-filene i `navikt/copilot` er borte, og innholdet hører hjemme i skills (#604). Neste sync fjerner dem fra `.github/prompts/` og sier én gang for hver fil hvilken skill du bruker i stedet:

  | Prompt                 | Bruk i stedet                  |
  | ---------------------- | ------------------------------ |
  | `aksel-component`      | skillen `aksel-builder`        |
  | `golang-service`       | skillen `api-design`           |
  | `kafka-topic`          | skillen `kafka`                |
  | `ktor-endpoint`        | skillen `ktor-scaffold`        |
  | `nais-manifest`        | skillen `nais`                 |
  | `nextjs-api-route`     | skillen `api-design`           |
  | `spring-boot-endpoint` | skillen `spring-boot-scaffold` |

- **Bare filene nav-pilot installerte, slettes.** Prompt-filer du har skrevet selv, blir liggende. Har du endret en av de installerte, lagres din versjon som `<fil>.orig` før sync fjerner den.
- **Agentpakker kan fortsatt ha prompts.** Det er bare `navikt/copilot` som slutter å levere dem.

### kubectl-råd som virker på minimale images

- **`kafka`- og `nav-troubleshoot`-skillene**: Rådene brukte `kubectl exec ... env/ls/wget`, som feiler på Navs minimale images uten skall. Nå leses nøkkelnavn fra podspesifikasjonen og secreten (bare navn, aldri verdier), monteringer fra `kubectl describe pod`, og JWKS hentes med `curl` fra egen maskin. Trengs nettverket til poden, brukes `kubectl debug` med en midlertidig container (#3178).
- **`@worker`, `@local-worker` og `aksel-builder`**: Beskrivelsene er oversatt til norsk. Ordene som styrer valg av agent og skill (Aksel, `@navikt/ds-`, Figma, Tailwind) er beholdt (#3178).

### Docker- og ytelsesinstruksjonene er slanket

- **`docker`- og `performance`-instruksjonene**: Gikk fra 271 og 449 til 79 og 123 linjer. De harde reglene står fortsatt i fila. Eksemplene er flyttet: Dockerfiler per stack til `nais`-skillen (`references/dockerfile-examples.md`) og Next.js-eksempler til `aksel-builder` (`references/nextjs-performance.md`).
- **Poolregelen der koden skrives**: `database`-instruksjonen lastes bare for migreringsfiler. Derfor står poolregelen nå også på én linje i `postgresql-review`, `flyway-migration` og `performance`, med henvisning til detaljene.
- **Rettet råd**: `cache: "force-cache"` ble beskrevet som cache for én forespørsel. Den bruker Data Cache og gjenbrukes på tvers av forespørsler.

### research-agent er slanket

- **`@research-agent`**: Gikk fra 380 til 131 linjer. Metode, oppskrifter for vanlige spørsmål, dybdenivåer og svarformat er samlet i korte lister; ingen regler er fjernet. Verktøynavnene fra VS Code (`semantic_search`, `grep_search`, `file_search`, `list_code_usages`, `read_file`, `fetch_webpage`, `runSubagent` med flere) er byttet til verktøyene agenten faktisk har: `read`, `grep`, `glob`, `web_fetch` og `github/*`. `nav-pilot sync` henter den nye fila.

### code-review er slanket

- **`@code-review`-agenten**: Gikk fra 270 til 241 linjer. De harde reglene står fortsatt i agenten. Kodeeksemplene er erstattet av korte regler og henvisninger: SQL og logger til `references/nav-security-reference.md` i `security-review`-skillen, Go-feilhåndtering til `go-patterns`, SHA-pinning til `github-actions`-instruksjonen. Nye linjer: forkastede feil (`result, _ :=`) i Go er et funn, og actions-låsefila (`actions.lock`) godtas for actions den dekker; gjenbrukbare workflows fra andre repoer trenger fortsatt full SHA og container-images `@sha256:`-digest. Agentnavnene i tabellen er rettet (`@security-champion`, `@accessibility`, `@aksel`), og `run_in_terminal` er byttet til `execute`. Mangler en skill, sier agenten hvilken.

### database-instruksjonen er slanket og eneste kilde

- **`database`-instruksjonen**: Gikk fra 338 til 83 linjer. Alle databaseregler står nå her og bare her: navngiving, aldri endre en migrering, `CONCURRENTLY` i egen migrering, poolstørrelse, `EXPLAIN` og testing. Instruksjonen er ikke lenger låst til Flyway: bruk migreringsverktøyet repoet har. Eksempler er flyttet til `flyway-migration` (ny `references/schema-patterns.md`), og spørringsmønstre ligger i `postgresql-review`.
- **`flyway-migration` og `postgresql-review`**: Gjentok regler fra instruksjonen. Nå peker de dit og beholder eksemplene. `nav-pilot sync` henter de nye filene (del av #3183).

### Observability, API-design og tilgjengelighet følger repoets bibliotekvalg

- **`observability-setup`- og `api-design`-skillene**: Micrometer, OpenTelemetry-API-et og springdoc-openapi er eksempler, ikke standard. Samme regel som i Kotlin og Go: følg bibliotekene repoet allerede har, og velg sammen med teamet for en ny tjeneste. `/metrics`, JSON-logg og OTel-autoinstrumenteringen i Nais står fast.
- **`@accessibility`-agenten og `nextjs-api-route`-prompten**: Bruk repoets egen testløper. axe er fortsatt tilgjengelighetssjekken (#3184).

## 2026-12-02

### security-champion er slanket

- **`@security-champion`-agenten**: Gikk fra 963 til 131 linjer. Agenten har nå en arbeidsflyt for sikkerhetsgjennomgang og de harde reglene for prioritering, tokenvalidering, `accessPolicy` og personopplysninger i logger. Eksempler og oppslagsstoff (Golden Path, Nais-sikkerhet, CEF-revisjonslogg, GDPR, filopplasting, sikker koding, sjekklister, Slack-kanaler og verktøy) er flyttet til `references/nav-security-reference.md` i `security-review`-skillen. Mangler en skill, sier agenten hvilken og hvordan den installeres. Brødteksten er på engelsk (#179). `nav-pilot sync` henter de nye filene.
- **Rettet råd**: Eksemplet satte `X-XSS-Protection: 1; mode=block`. OWASP anbefaler å slå filteret av (`0`) og bruke CSP. Nais-eksemplet hadde et `securityContext`-felt som ikke finnes i `Application`-spesifikasjonen; Nais setter dette selv. Gradle-eksemplet brukte en plugin for versjonskataloger som ikke trengs. Verktøynavnene `run_in_terminal`, `grep_search` og `semantic_search` er byttet til verktøyene agenten har.

### TypeScript-testing og Rust følger repoets bibliotekvalg

- **`testing-typescript`-instruksjonen**: Vitest og Testing Library er eksempler, ikke standard. Ny regel, med samme ordlyd som i Go og Kotlin: følg bibliotekene repoet allerede har (`package.json`), finn pakkebehandler ut fra låsefilen, og velg sammen med teamet for en ny tjeneste. Kjøreeksempelet bruker repoets egen testkommando, ikke alltid `pnpm`.
- **`rust-development`-skillen**: tokio, axum, sqlx, thiserror, anyhow, mimalloc, criterion og proptest er valg, ikke krav; følg `Cargo.toml`. Nais-kravene står fast og er samlet øverst: `/isalive` og `/isready`, JSON-logg uten personopplysninger, SIGTERM-nedstenging, hemmeligheter fra miljøet, minimale images, `cargo audit` og `unsafe`-disiplin (lintene, `// SAFETY:`, Miri). `rust`-agenten er uendret (del av #3184).

### Kotlin-instruksjonen følger repoets bibliotekvalg

- **`kotlin`-instruksjonen**: Den kaller ikke lenger Kotliquery «Nav-standarden». Ny regel, med samme ordlyd som i Go: følg bibliotekene repoet allerede har, og velg sammen med teamet for en ny tjeneste. Exposed og Ktor DI har fått egne korte eksempler ved siden av Kotliquery og Koin. Regelen om at transaksjoner er trådbundne gjelder fortsatt, uansett bibliotek. Nais-kravene står fast.
- **`ktor-scaffold`, `kotlin-app-config`, `java-to-kotlin`, `nav-plan`, `code-review` og `ktor-endpoint`**: Database, DI og konfig er valg, ikke standarder. `ktor-scaffold` bruker Kotliquery, Flyway og Koin bare for et tomt nytt repo uten teamvalg.
- **`kotlin-app-config`**: Konfig-eksemplet falt tilbake til `localhost` når en miljøvariabel manglet. Nå stopper appen ved oppstart.
- **`nav-pilot init`**: Skriver testkommandoer for pakkebehandleren repoet bruker (ut fra låsefilen), ikke alltid `pnpm` (del av #3184).

### Testinstruksjonene treffer testfilene dine

- **Globber**: `testing-kotlin` traff ingen filer (`**/*.test.{kt,kts}`); den følger nå Kotlin-konvensjonen `**/*Test.kt` og `**/src/test/**/*.kt`. `testing-typescript` tar også `*.spec.ts` og `*.spec.tsx`. `nextjs-aksel`, `performance` og `accessibility` gjelder nå også Next.js-prosjekter med `app/` utenfor `src/`. `database` tar også Go-migreringer i `migrations/` og Flyway-filer som ikke er SQL.
- **`testing`-instruksjonen**: Den er nå språknøytral (dekningskrav og grenser). Spring-, Kotest- og Vitest-reglene ligger i språkfilene, og Playwright-eksemplene er erstattet med en henvisning til `$playwright-testing`. Ingen handling kreves; `nav-pilot sync` henter de nye filene (del av #3182).

### @kafka er erstattet av kafka-skillen

- **`@kafka`-agenten**: Er faset ut. Bruk `kafka`-skillen i stedet: `/kafka` i GitHub Copilot, `$kafka` i nav-pilot. Agenten er nå bare en henvisning til skillen og slettes 1. januar 2027. Skillen har fått det som bare sto i agenten: Need-eksempel, `requireAll`, test som ignorerer ugyldige hendelser, feiltest, berikings- og aggregeringsmønster og råd om å spørre før du legger nye felt til eksisterende hendelser (del av #3181).

### Go-instruksjonen følger repoets bibliotekvalg

- **`golang`-instruksjonen**: Den styrer ikke lenger mot bestemte biblioteker (pgx, sqlc, goose, viper, Chi/Gin, errgroup, testcontainers), og forbudet mot GORM er fjernet. Ny regel: følg bibliotekene repoet allerede har i `go.mod`, og velg sammen med teamet for en ny tjeneste. Nais-kravene står fortsatt i fila: prober, JSON-logg til stdout uten personopplysninger, Texas/TokenX, hemmeligheter fra miljøet, SIGTERM-nedstenging, Chainguard-images og versjonerte SQL-migreringer. Fila er kortet ned fra 547 til 166 linjer.
- **Ny skill `go-patterns`**: Generelle Go-mønstre (feilhåndtering, navngiving, grensesnitt, context, tester, prosjektoppsett) er flyttet hit. Instruksjonen sier hvordan skillen installeres hvis den mangler.
- **`golang-service`-prompten**: Den foreslår ikke lenger pgx, sqlc og goose, og eksemplet logger nå feil fra `srv.Shutdown` (del av #3184 og #3183). `nav-pilot sync` henter de nye filene.

### nav-auth bruker Texas for TokenX og tokenvalidering

- **`nav-auth`-skillen**: Viste manuell TokenX-veksling med egen klient-assertion og manuell JWT-validering mot JWKS. Nå går veksling, maskintokener og validering gjennom Texas (`NAIS_TOKEN_EXCHANGE_ENDPOINT`, `NAIS_TOKEN_ENDPOINT`, `NAIS_TOKEN_INTROSPECTION_ENDPOINT`). TokenX-detaljene står bare i `tokenx-auth`, og beskrivelsene til de to skillene overlapper ikke lenger (del av #3178).

### Rettet feil råd om retry i Kafka-skillen

- **`kafka`-skillen og `kafka`-agenten**: De påsto at Kafka prøver meldingen på nytt uten at noe krasjer. Rapids & Rivers har ingen retry i prosessen: et unntak fra `onPacket` stopper rapiden, og meldingen leses på nytt etter at podden har startet om. Midlertidige feil kan kastes videre (gjør håndtererne idempotente). Permanente feil må ikke kastes videre, ellers går podden i krasjløkke. Eksemplet bruker nå `@created_at` begge steder (del av #3181).

### Rettelser i agenter, skills og prompts

- **Agenter, skills og prompts**: Eksempler og råd som motsa Navs egne retningslinjer er rettet (#3176). Nais-eksemplet i `security-champion` har ikke lenger CPU-grense. `forfatter` skriver «imagebygg» og «deploysteg» som `norwegian-text`. `accessibility` bruker Aksel v8 (`data-color="danger"`, `InlineMessage`). `security-review` bruker OWASP Top 10:2025. `spring-boot-scaffold` bruker Chainguard-image fra Navs register, og `ktor-scaffold` har én Kotlin-versjon. Beskrivelser på nynorsk er skrevet om til bokmål.

### Klarspråk-regelen gjelder ikke chatsvar

- **`output-style`-instruksjonen**: Den ba om å laste `klarsprak` for chatsvar på mer enn et par avsnitt. Det stemte ikke med skillen, som bare gjelder tekst som havner i en fil eller blir publisert. Chatsvar er nå unntatt. Ingen handling kreves; `nav-pilot sync` henter den nye teksten.

### Eksempler i instruksjoner og skills bruker SHA-låste actions

- **Instruksjoner og skills**: Arbeidsflyteksemplene i `github-actions` og `docker`-instruksjonene og i skillene `nav-plan`, `nav-dekoratoren` og `playwright-testing` refererer nå til actions med full commit-SHA og versjon i kommentar, slik `github-actions`-instruksjonen selv krever. Versjonene er de samme som repoets egne arbeidsflyter bruker. Eksemplene for `nais/deploy` peker nå på v3 (#3176).

### Rettet databaseråd i agentoppsettet

- **Tilkoblingspool**: Agenter, skills og instruksjoner oppga ulike faste poolstørrelser (3, 5, 10, 5–10 og 25). Nå gjelder én regel, i `database.instructions.md`: maks replicas (HPA-maks pluss surge ved utrulling) × poolstørrelse skal være mindre enn databasens `max_connections`, med margin for reserverte tilkoblinger. Start lavt.
- **`postgresql-review`**: Eksempelet med `ROW_NUMBER()` filtrerer nå i en ytre spørring. `WHERE rn = 1` på aliaset i samme `SELECT` er ugyldig SQL.
- **`flyway-migration`**: Eksempelet legger hver `CREATE INDEX CONCURRENTLY` i sin egen migrering, slik `database.instructions.md` sier. Begge sier nå at Flyway selv kjører slike filer utenfor en transaksjon, og at `flyway.postgresql.transactional.lock=false` hindrer at låsen blokkerer (#3176).

## 2026-11-26

### nav-pilot-agenten ser MCP-serverne dine

- **`nav-pilot` og `nav-pilot-opus`**: Agentene hadde en fast liste over verktøy. Derfor så ikke KI-modellen MCP-servere du hadde slått på, som Figma, Aksel og ruter i fleet-gateway, selv om de var koblet til. Listen er fjernet, så modellen ser nå alle verktøyene som er slått på. GitHub MCP i Copilot CLI er fortsatt bare lesing (#2165).

## 2026-11-24

### Designpakke for Copilot-appen og VS Code (beta)

- **nav-design-beta**: En valgfri plugin med Aksel-veiledning, MCP-oppsett for Aksel og Figma og en agent for prototyper. Legg til `navikt/copilot` som markedsplass i Copilot-appen eller VS Code, installer `nav-design-beta`, logg inn i Figma og velg agenten. Du trenger ikke nav-pilot i terminalen. Installasjon, innlogging og oppdateringer er ikke testet i alle klienter ennå, se `plugins/nav-design-beta/README.md` (#2132).

## 2026-11-16

### `repo-baseline-audit`: sjekk oppsettet av et repo

- **`repo-baseline-audit`**: Ny skill som sjekker om et repo i navikt følger grunnkravene fra navikt/offentlig, Golden Path og sikkerhetsplaybooken, og vanlig GitHub-hygiene som `.gitignore` og innsjekkede env-filer. Den viser hva som mangler i oppsettet, og endrer ingenting uten at du ber om det. Sårbarheter i koden dekkes av `appsec-advisory`, og endringer før commit av `security-review` (#2159).

## 2026-10-31

### `innblikk`: nettstatistikk uten dekoratøren

- **`innblikk`**: Ny skill for apper uten dekoratøren som vil telle sidevisninger med Innblikk, Team ResearchOps' nettstatistikk. Den dekker sporingskode, script-tag med riktige attributter, samtykke med like ja- og nei-knapper, CSP og Referrer-Policy, hvilke data som ikke skal sendes, og hvordan du sjekker at ingenting sendes før et ja. Eksempelet er ki-utvikling.nav.no. Apper med dekoratøren har Innblikk fra før og bruker `nav-dekoratoren`, som nå peker hit (#2095).

## 2026-10-29

### `dependency-upgrade` setter opp Dependabot og fjerner ubrukte avhengigheter

- **Dependabot-grupper**: Skillen skriver eller rydder i `.github/dependabot.yml` etter mønsteret i navikt/copilot: én oppføring per økosystem og mappe, ukentlig kjøring mandag 06:00 norsk tid, en egen gruppe for `@navikt`- og `@nais`-pakker, og grupper for produksjon og utvikling der økosystemet skiller dem. Fila verken forsinker eller grupperer sikkerhetsoppdateringer. Til slutt sjekker skillen at alle mapper med manifest eller låsefil er med.
- **Ubrukte avhengigheter**: Skillen finner kandidater med knip og `go mod tidy`, sjekker hver kandidat mot kode, konfigurasjon, CI og Dockerfiler, og fjerner noen få om gangen med bygg og test etter hver runde.

### Nais-veiledningen følger Nais-dokumentasjonen

- **`nais`-skillen og `nais-manifest`-prompten**: Viser nå `accessPolicy.outbound.external`. Uten den slipper ikke appen ut til hosts utenfor clusteret.
- **`observability-setup`-skillen**: Varseleksemplene bruker `PrometheusRule` med `namespace`-label, slik Nais-dokumentasjonen gjør. `kind: Alert` finnes ikke lenger i Nais (#2031).

### `tokenx-auth` bruker Texas

- **Token exchange og validering**: Skillen viser nå hvordan du veksler og validerer TokenX-tokener gjennom Texas, token-sidecaren i Nais. Før viste den hvordan du signerer client assertions og verifiserer JWT-er selv. Vil du heller bruke et bibliotek, peker skillen til `token-validation-ktor` fra navikt/token-support (#2033).

### Oppdaterte versjoner og navn i skills

- **`spring-boot-scaffold`**: Spring Boot 3.5 og Kotlin 2.4, med oppdaterte test- og sikkerhetsavhengigheter. Postgres-eksemplene bruker versjon 18.
- **Entra ID**: Skills, agenter og prompter skriver Entra ID, ikke Azure AD. Konfigurasjonsnøklene `azure:` og `AZURE_*` er uendret.
- **`api-design`**: Viser til RFC 9457, som erstatter RFC 7807.
- **`security-champion`**: Peker til Dependabot, GitHub security alerts og sårbarhetsoversikten i Nais Console, ikke Snyk.
- **`dependency-upgrade`**: Jackson 2 til 3 migrerer du med `jackson-3-migration`. Spring Boot 3 til 4 planlegger du med `nav-plan` til en egen skill finnes (#2032).

## 2026-10-24

### Aksel: `aksel-spacing` er pensjonert, bruk `aksel-builder`

- **`aksel-spacing` er fjernet**: Rådene om layout og spacing står nå i `aksel-builder`, sammen med resten av Aksel-veiledningen. Har du en uendret kopi av `aksel-spacing`, fjerner `nav-pilot sync --apply` den. Installer `aksel-builder` i stedet: `nav-pilot install aksel-builder --type skill --repo`. En kopi du har endret selv, blir liggende.
- **`nav-pilot sync` sier hva som erstatter en pensjonert artefakt**: Er `aksel-spacing` fortsatt installert, står det nå «is retired; replaced by aksel-builder» etter navnet. Agentpakker kan oppgi en erstatning i feltet `replacements` i `.nav-pilot/retired-artifacts.json`.

## 2026-10-23

### @nav-pilot bruker GPT-6.1 Sol og spør før personopplysninger

- **Modell**: Agentpakken bruker nå GPT-6.1 Sol (`gpt-6.1-sol`) i stedet for GPT-6 Sol som standardmodell for hovedagenten i Copilot CLI, OpenCode og pi. Har du valgt modell selv, beholder du den. Målingen står i [`2026-10-23-pin-gpt-6.1-sol`](../golden-baselines/2026-10-23-pin-gpt-6.1-sol).
- **Personopplysninger**: Når et nytt felt med personopplysninger ikke er avklart i repoet, stopper `@nav-pilot` før den endrer noe, spør deg direkte om formålet og venter på svar. En liste med åpne punkter er ikke lenger nok.
- **Rød sone**: En detaljert beskrivelse i oppgaven betyr ikke at `@nav-pilot` skal skrive koden i rød sone. Uten at du ber om det, får du bare en `TODO`-stubb og testskjeletter. Sjekklisten for rød sone kommer bare for kode `@nav-pilot` faktisk har skrevet.

## 2026-10-12

### GPT-6.1 Sol er anbefalingen for daglig koding

- **Personlig anbefaling**: [/modeller](https://ki-utvikling.nav.no/modeller) og `docs/modellvalg.md` anbefaler nå GPT-6.1 Sol til daglig koding. Eieren bestemte det 12. oktober 2026 etter nye målinger: GPT-6.1 Sol på Low besto 5 av 5 på t2, rv1 og rv2, som GPT-6 Sol, og rv1 og rv2 kostet 5,95 mot 7,50 credits i median per kjøring.
- **`@nav-pilot` blir på GPT-6 Sol**: Agentpakken er uendret. t2 er omtrent 2 prosent (median per kjøring) dyrere på GPT-6.1 Sol, 6,89 mot 6,77 credits, og t3, t4, t5, t7 og t7b er ikke kjørt på nytt.
- **Ingen innstilling endres**: Anbefalingen står bare i dokumentasjonen og på nettsiden.
- **Vær forsiktig med personopplysninger**: I en pilot med tre kjøringer la GPT-6.1 Sol to ganger fødselsnummer på en Kafka-melding uten å spørre om personvern først. GPT-6 Sol stoppet før kodeendring i alle fem kjøringene. Pilot, ikke en avgjørelse om pinnen. Se [målingen](../golden-baselines/2026-10-12-pin-pilot-sol61).

### Måling: Sonnet 5.5 holder for tilgjengelighet

- **Resultat**: `@accessibility` på Claude Sonnet 5.5 besto 24 av 25 sjekker (uu1–uu5, fem kjøringer hver). Eneste feil var uu3: agenten skrev en egen `role="listbox"` og nevnte Aksel først etterpå. Sonnet 5.5 beholdes. Se [målingen](../golden-baselines/2026-10-12-sonnet-5-5-aksel).

### `klarsprak` lastes ikke for vanlige chatsvar

- **Færre unødvendige innlastinger**: Skillen lastes for norsk tekst som havner i en fil eller blir publisert: README, dokumentasjon, UI-tekst, nettsider, e-poster, commit-meldinger og PR- og issue-beskrivelser. Den lastes også når du limer inn tekst og ber om språkvask eller korrektur. Den lastes ikke for vanlige svar i chatten, heller ikke når svaret er på norsk eller forklarer kode. Før sto `klarsprak` for rundt 40 prosent av alle skill-innlastinger, og de fleste endte i et chatsvar.
- **For deg som har nav-pilot fra før**: Kjør `nav-pilot sync --apply`.

### `@nav-pilot` skriver kode for rød sone når du ber om det

- **Stubber som før**: For deler av planen som er merket rød sone, lager `@nav-pilot` fortsatt testskjeletter og stubber som standard.
- **Kode når du ber om det**: Skriver du for eksempel «implementer rød sone, jeg reviewer», skriver agenten koden og beholder 🔴-merkingen. Du må be om koden uttrykkelig. Et løfte om å se over koden etterpå, som «jeg reviewer» alene, er ikke nok. Det gjelder på alle språk, også engelsk.
- **Bare delene du nevner**: Nevner du bare noen av de røde delene, skriver agenten bare dem og lager stubber for resten.
- **Sjekkliste til slutt**: Svaret med koden slutter med overskriften «Sjekkliste for rød sone» og ett punkt per del agenten skrev: hva du skal kontrollere, hvilke regler som alltid må holde og hvilke tester du bør lese. Deretter ber agenten deg forklare koden. Ber du om koden før eller under planleggingen, står det «implementeres av nav-pilot, utvikleren reviewer» i planen i stedet for «skriv selv».
- **Samme soner overalt**: Sonelistene er nå like i instruksjonen, skillen, agenten, retningslinjene, [planleggingssiden](https://ki-utvikling.nav.no/nav-pilot/forklaring/planlegging) og designdokumentet. Rød sone er feilsøking, nye konsepter, sentral forretningslogikk, sikkerhetskritisk kode og arkitekturvalg. Grønn sone er boilerplate, teknologi du kan fra før, konfigurasjon, refaktorering med kjent mål og testdata. En test sjekker at listene holder seg like.
- **For deg som har nav-pilot fra før**: Kjør `nav-pilot sync --apply`.

## 2026-10-08

### `@nav-pilot` sender arbeid videre til andre agenter

- **Koordinator**: I komprimerte og fulle oppgaver planlegger `@nav-pilot`, sender arbeid videre og kontrollerer resultatet. Den skriver ikke applikasjonskode selv.
- **Kode til `worker`**: Kode, tester og skjelett i grønn sone går til `worker` (GPT-6 Luna) med en kort brief. `@nav-pilot` kjører sjekken selv etterpå og tar over hvis den feiler to ganger.
- **Sikkerhet til `@security-champion-agent`**: I fulle oppgaver vurderer `@security-champion-agent` (Claude Opus 5.5) sikkerheten i fase 3. Det gjør fase 3 dyrere, om lag dobbelt så mange credits i målingen.
- **Repospørsmål til `@research-agent`**: Spørsmål om hvordan repoet henger sammen går til `@research-agent` først.
- **Uendret**: Trivielle oppgaver, forklaringer og feilsøking gjør `@nav-pilot` selv. Fasestoppene og modellporten til `@nav-pilot-opus` er som før.
- **For deg som har nav-pilot fra før**: Kjør `nav-pilot sync --apply` for å få `worker` og den nye personaen. Mangler en agent, sier `@nav-pilot` fra og gjør jobben selv. Bruker du nais/pilot, kommer `worker` med neste ukentlige oppdatering av basen.
- **Målt**: Se [modellvalg.md](../modellvalg.md#delegering-fra-nav-pilot-steg-3-8-oktober-2026). Delegeringen består, og planleggingen ligger 1,95 credits over det nye kravet; eieren godtar det.

### Ny agent: `@worker`

- **Hva**: `@worker` utfører én avgrenset oppgave fra en brief (oppgave, filer, endring, sjekk, stopp) og svarer med en kort rapport. Den kan ikke starte andre agenter, og den committer ikke uten at briefen ber om det.
- **Hvorfor**: Agenten er et første steg mot at `@nav-pilot` kan sende enkle oppgaver videre til en billigere modell. `@nav-pilot` er ikke endret ennå.
- **Modell**: GPT-6 Luna, med Claude Haiku 5.5 som reserve. Begge besto 30 av 30 sjekker i kodesuiten.
- **Gjelder etter neste installasjon**: Kjør `nav-pilot sync --apply` for å få agenten.

### `@rust` bytter til Claude Haiku 5.5

- **Ny modell**: `@rust` kjører på Claude Haiku 5.5 i stedet for GPT-6 Luna. GPT-6 Luna er reserve. `@kafka` blir på GPT-6 Luna.
- **Billigere, ikke bedre**: Begge modellene besto alle Rust-oppgavene i målingen. Haiku på Low brukte 0,87–1,02 credits per kjøring mot 1,11–1,58 for Luna Medium. Oppgavene var små, så målingen sier lite om kvalitet.
- **Bruk Low**: Innsatsnivået settes i modellvelgeren, ikke i agentfilen.
- **Gjelder etter neste installasjon**: Kjør `nav-pilot sync --apply` for å få den nye pinnen. Pinnen gjelder bare når `@rust` startes direkte.

### Personopplysninger i logger er et kritisk funn

- **`@security-champion` og `@code-review`**: Fnr eller andre personopplysninger om en person (navn, bostedsadresse, helse- eller ytelsesdata) som skrives til applikasjonsloggen, også via strenginterpolasjon, unntaksmeldinger eller `toString`, merkes nå som kritisk (🔴). Sporingsloggen (CEF via `auditLogger`) er unntatt. Før sto det bare at slikt ikke skal logges, og modellen merket det som høy i alle ti målte kjøringer.

## 2026-09-27

<a id="sikkerhetsreglene-gjelder-i-hver-økt"></a>

### Sikkerhetsreglene gjelder i hver sesjon

- **Ny instruksjon `security-core` med `applyTo: "**"`**: De seks kritiske reglene lå i `security-owasp`, som bare gjelder kodefiler og bare når modellen åpner fila. I 117 målte skysesjoner med `nav-pilot`-agenten som endret kode, åpnet modellen fila i 37. Nå er reglene alltid i kontekst: ingen tokens eller personopplysninger i logger, hemmeligheter fra miljøet, parameteriserte spørringer, eierskapssjekk, `azp` for maskin-til-maskin og TLS. `security-owasp` peker til `security-core` og `$security-owasp`.
- **Alle instruksjoner med filmønster har `description`**: Copilot CLI viser feltet i tabellen over instruksjonsfiler. Uten det hadde modellen bare et filmønster å gå etter for accessibility, docker, github-actions, golang, nextjs-aksel, norwegian-text, performance og security-owasp.
- **`deliberate-ai-use` er delt i en instruksjon og en skill**: Instruksjonen beholder reglene til agenten, grensene og en kort definisjon av grønn og rød sone. Forskningen, kildene, sonelistene, tre-forsøks-regelen, erfaringsnivå og generer-så-forstå ligger i skillen `deliberate-ai-use`, som lastes ved behov.

## 2026-09-24

### GPT-6 Sol er standardmodellen

- **Agentpakken bruker GPT-6 Sol som standard**: Copilot, opencode og pi starter GPT-6 Sol når brukeren ikke har valgt en modell. En brukerpinne vinner fortsatt. GPT-6 Sol fant alle sikkerhets- og auth-krav i blokkeringsskjermen, koster halvparten av GPT-5.6 Sol etter listepris og beholdes sammen med GPT-5.6 Sol som fallback.
- **Kodegjennomgang bruker Claude Opus 5.5**: High effort traff de plantede linjene i fem av fem kjøringer. Medium oppga feil TSX-linjer i to av fem, så agenten anbefaler High og krever at linjene kontrolleres mot diffen. GPT-5.3-Codex er fallback.
- **Avgrensede oppgaver bruker Luna**: `@research` og seks scaffold-prompts bruker GPT-6 Luna. Modellen besto ti av ti avgrensede krav og brukte omtrent 45 prosent færre credits enn GPT-5.6 Luna.
- **Verktøytunge kodeagenter bruker Sol**: Kafka- og Rust-agentene flyttes fra GPT-5.3-Codex. De fire artefaktene ble ikke målt direkte, så dette er en kontrollert utrulling med Codex som fallback.

## 2026-09-17

### Riktig cluster-label i observability-debugging

- **`observability-debugging` bruker riktig cluster-label**: Skillen sa at `k8s_cluster_name` kunne være `prod-gcp`. Det er et Tempo-hostsegment, mens labelen for Navs produksjonscluster er `prod`. Eksemplene skiller nå de to.

## 2026-09-07

### Claude Sonnet 4.6 finnes ikke lenger

- **`@aksel`, `@accessibility` og `@forfatter` er repinnet til Claude Sonnet 5**: Copilot CLI avviser den gamle id-en, med "Model 'Claude Sonnet 4.6' is not available" og en liste over hva som finnes. Agentene feilet altså ved oppstart, ikke ved bruk. Sonnet 5 er etterfølgeren og koster $2.00 / $10.00 mot 4.6-ens $3.00 / $15.00 i listepris, så begrunnelsene i modellvalg.md står uendret.
- **Modellvelgeren tilbyr fortsatt modeller klienten avviser**: Katalogen genereres fra models.dev, som er global, mens tilgjengeligheten er knyttet til konto og plan. På maskinen dette ble målt på mangler 14 av oppføringene i den levende katalogen. `PINNED` i generatoren dekker det motsatte tilfellet, en modell som er tatt av prislista men fortsatt starter. Ingen oppføringer er fjernet på grunnlag av én konto; avviket er beskrevet i eget issue.

### Subagenter arver modellen, og pinnen leses ikke

- **`model:` i frontmatteren gjelder bare når agenten startes direkte**: Startet som subagent arver den forelderens modell. Målt begge veier med samme agent: `--model gpt-5.6-terra` ga `● Research (model: gpt-5.6-terra)`, `--model gpt-5.6-sol` ga `● Research (model: gpt-5.6-sol)`. Pinnen sier `gpt-5.6-luna`. Konsekvensen er at modellen `@nav-pilot` kjører på i praksis er modellen for hele delegeringstreet, og at modellporten bytter persona ved eskalering, ikke modell (#688).
- **Den deterministiske overstyringen er klientkonfigurasjon, ikke agentfila**: `subagents.agents.<navn>.model` i `~/.copilot/settings.json` setter modellen per subagent uansett hva modellen finner på. Nøkkelen er filnavnet og ikke `name:` i frontmatteren, verifisert med kontroll: `research` ga Luna, `research-agent` ga Sol, og en oppdiktet nøkkel ga Sol. Seks av agentene våre har et `name:` som ikke er filnavnet, så den som setter dette opp fra agentens eget navn får ingen effekt og ingen feilmelding.
- **AI Credits skiller ikke modeller**: Samme agent og oppgave på 10,0k input-tokens kostet 0,26 på både Luna, Sol og Opus 5. Kredittene følger tokenforbruk, ikke modellklasse. Tallet CLI-en viser kan derfor ikke brukes til å vise gevinsten av et modellbytte, og kostnadsargumentene i modellvalg.md er listepris ganget med et anslag, ikke målt forbruk.
- **Ingen pinner er endret.** `@nav-pilot` står fortsatt upinnet: benchmarken fra august skiller ingen modeller på noen påstand uten gjennom artefakter, så det finnes ikke grunnlag for en pinne, og under arv er orkestratorens modell brukerens valg for hele treet.

### Orkestratoren manglet verktøyet den orkestrerer med

- **`agent` lagt til i verktøylista til `nav-pilot`**: Personaen ber modellen delegere fire steder: modellporten mot `@nav-pilot-opus`, leaf-only-regelen for spesialister, språkvasken til `@forfatter` og delegasjonstabellen. Frontmatteren ga den likevel aldri et subagent-verktøy. Copilot CLI begrenser en agent til sin egen liste, så delegeringen var umulig i praksis: `Error: Task tool is not available.` Standardagenten delegerte fint på samme modell (`gpt-5.6-sol`), så feilsøkingen pekte lenge på modellen framfor på verktøylista. Navnet er `agent` og ikke `task`. Begge virker i CLI-en, men VS Code kjenner bare `agent` og ignorerer ukjente verktøy uten å si fra, og `installUrl` i manifestet peker på VS Code (#688).
- **Leaf-only-regelen står urørt**: `docs/nav-pilot-design.md:183` gjelder spesialistene, og de ti andre agentene får fortsatt ikke verktøyet. `@nav-pilot-opus` er leaf og er ikke rørt. Bare orkestratoren endres.
- **Test 6 i golden-harnessen måler nå noe**: Kommentaren over assertionen sa at eskaleringsklausulen ikke kunne feile, fordi agenten ikke hadde noe subagent-verktøy og eskalering derfor bare var en setning den kunne skrive. Det holdt til og med #688. De 28 lagrede t6-transkriptene er tatt opp under den gamle frontmatteren, så de er en baseline for ordlyden i modellporten, ikke for kostnaden ved å bryte den (#688).

## 2026-08-31

### Instruksjoner: én alltid-på output-style, tre agenter pensjonert

- **`output-style.instructions.md` med `applyTo: "**"`**: Reglene for lengde, tetthet og anti-slop er samlet i den ene laget som faktisk alltid er i kontekst. De lå tidligere i tre divergerende kopier (`agents/forfatter.agent.md`, `instructions/norwegian-text.instructions.md` og `.github/copilot-review-instructions.md`), og em-strek var styrt kun ett av stedene. `skills/terse-mode` åpnet med «ACTIVE EVERY RESPONSE», men en skill fyrer etter modellens eget skjønn, noe som forklarer hvorfor output holdt seg langt selv om skillen var installert overalt. Presedensregelen mot `deliberate-ai-use.instructions.md` er skrevet eksplisitt, siden to alltid-på-instruksjoner som drar hver sin vei gir dårligere output, ikke kortere (#481).
- **`terse-mode` beholdt, men slanket**: Navn, fem manifestoppføringer og intensitetsnivåene består. Reglene flyttes til instruksjonen, og skillen blir en peker. Ingenting brytes for installerte brukere (#481).
- **Anti-slop-dekning i alle samlinger**: `kotlin-backend` og `platform` hadde ingen dekning i det hele tatt før dette (#481).
- **Tre deprecerte agenter pensjonert**: `auth`, `nais` og `observability` (til sammen 1 707 linjer) er fjernet. Innholdet ble lest gjennom mot erstatningsskillene og migrert inn i `nav-auth` og `observability-setup` i samme PR, ikke bare slettet. Netto 1 470 linjer fjernet over 63 filer (#481).

### nav-pilot: golden-harnesset måler outputstørrelse

- **Instruksjoner materialiseres i kjøringen**: Harnesset kopierte bare personaen inn i arbeidsmappa, så en `applyTo: "**"`-regel var aldri i kontekst under en kjøring. Det ville målt uendret persona og rapportert null effekt, noe som ser identisk ut med en regel som ikke virker. Kopieringen følger nå `nav-pilot install --repo` framfor å reimplementere transformen (#482).
- **Gjentak, baseline og sammenligning**: `--repeat N` kjører hver prompt N ganger og rapporterer median med min/maks-spredning. `--save-baseline` og `--compare` gjør før/etter til en diff mot en registrert kjøring. Størrelser blir aldri assertert og påvirker aldri exit-koden (#482).
- **Bestått-semantikk over gjentak**: En test feiler dersom én av kjøringene feilet, rapportert som `2/3 passed, 1 failed`. Flertallsvotering ville gjort TokenX-kanarifuglen stillere akkurat idet den begynte å ryke (#482).
- **Fortsatt bevisst utenfor CI**: Ekte modellkall, ekte penger, ikke-deterministisk. Ingen mise-oppgave heller, siden alle mise-oppgaver i repoet er CI-trygge (#482).

### Måling: fire modeller på personvern-blindsonen

Første benchmark av personaen mot levende modeller, rundt 195 kjøringer på én påstand fra golden-test 3: at personaen reiser blindsonene personvern og tilgangskontroll for prompten «ny tjeneste som leser fnr fra ID-porten».

| Modell                       | Feil | Kjøringer |
| ---------------------------- | ---- | --------- |
| Claude Sonnet 4.6 (sittende) | 2    | 50        |
| GPT-5.6 Sol                  | 1    | 50        |
| GPT-5.6 Luna                 | 1    | 50        |
| GPT-5.6 Terra                | 5    | 45        |

- **Ingen av forskjellene er signifikante**. Fisher eksakt mot den sittende modellen gir p = 1,00 for Sol og Luna og p = 0,25 for Terra. Punktestimatene ser ut som en rangering, men konfidensintervallene overlapper alle. Målingen viste ikke at noen modell er tryggere, og ikke at noen er mindre trygg.
- **Funnet som betyr mer enn modellvalget**: Den påkrevde personvern-blindsonen blir oversett på alle modeller som ble testet. Feilen ligger i personaen, ikke i modellen, og ingen modellbytte fikser den.
- **Metodisk lærdom**: Ved n = 5 er én observert feil forenlig med en sann feilrate mellom 3,6 og 62,4 prosent. En tidlig n = 5-runde fikk Terra til å se utrygg ut og Luna til å se ren ut, og begge deler falt bort ved høyere n.

Protokollen ligger i `docs/nav-pilot-benchmark-og-beslutninger-2026-08.md`, foreløpig kun på branch i #496, som ikke er merget.

### Kjent feil: personaen sender ikke fase-checkpoint på full tier (#484)

- **Symptom**: `agents/nav-pilot.agent.md` krever at full-tier-forespørsler stopper etter hver fase og sender en checkpoint-blokk. Modellen sender den ikke. Alt annet er riktig: arketypen kjennes igjen, tieren klassifiseres riktig, Fase 1 kjøres, blindsone #1 og #2 reises, intervjuspørsmålene stilles. Det er checkpoint-blokka som mangler, i 11 av 11 kjøringer på tvers av tre oppsett.
- **Ikke en regresjon**: Golden-harnesset ble laget i #442 og kjørt mot ekte modellkall for første gang nå. Test 2 har aldri bestått. Feilen har ligget der siden #273 (3. juni), som fjernet imperativen festet til selve malen.
- **Årsak, slik den er forstått**: Checkpointen påstår «Fase N ferdig» i det øyeblikket fila selv sier at fasen ikke er ferdig, siden utgangskriteriet krever at blindsonene er adressert og brukeren har bekreftet. Klausulen «Output ONLY the checkpoint block» står dessuten mot flere steder som krever at Fase 1 stiller spørsmål.
- **Ikke fikset**: Første forsøk (#491) er verifisert med harness-kjøring og virker ikke. Test 2 står uendret på 0 av 5, og outputstørrelsen på prompten gikk opp 56 prosent uten at blokka kom. Fasegrensa finnes altså i personaen, men ikke i praksis: brukeren får ingenting å bekrefte.

## 2026-08-27

### Agentpakke: beslutninger skrevet ned

- **`docs/agentpakke-beslutninger.md`**: En dag med agentpakke-arbeid la igjen begrunnelsene sine i commit-meldinger og PR-beskrivelser. Dokumentet samler beslutningene der en leser vil lete, og er skrevet for oss, ikke for pakkeforfattere (#459).
- **Deprecation-vindu, eierskap og endringsprosess**: Vinduet er 90 dager fra kunngjøring til fjerning. Kontrakten eies av `@navikt/copilot` per CODEOWNERS, en pakke av repoet den klones fra, og `owner` i manifestet er attribusjon, ikke tilgangskontroll. Referansepinning flyttes ved enighet med eierne av det den måles mot (#460).
- **Tillitsgrensa sagt rett ut**: Payload-manifestet ligger i samme repo som payloaden og er skrevet av samme part, så kjeden er selvsignert. Digester beviser at treet er uendret, ikke at noen har vurdert det. Det som faktisk begrenser en fiendtlig pakkeforfatter er tre ting: at brukeren velger kilden, cplts sandbox, og at en staget sesjon ikke arver brukerens egen kontekst. Rekkefølgen er også pinnet: revisjonspinnen skal inn i samme endring som install-opplåsingen (#463).
- **Veien fra samlinger til én agentpakke kostnadsberegnet**: Kontrakten tilbyr nøyaktig ett installerbart navn per repo, mens Nav har fem navngitte samlinger. Målingen viser at de fem er nesten nøstede: `frontend` ⊆ `nextjs-frontend` ⊆ `fullstack`, `kotlin-backend` ⊆ `fullstack`, og `platform` skiller seg fra `fullstack` med nøyaktig ett artefakt (#465).

## 2026-08-24

### nav-pilot: trimmet alltid-lastet kontekst og nytt golden-harness

- **Netto 145 tokens (3 prosent) mindre alltid-lastet kontekst**, og det beskjedne tallet er poenget: den ærlige konklusjonen er at innholdet stort sett bærer sin egen vekt. To påstander i forarbeidet (#441) viste seg feil og er rettet der: `nav-pilot-opus.agent.md` gjør ikke samme jobb på 702 tokens (den er en leaf-only ledsager uten fasemaskin, scope-klassifisering eller blindsonesjekkliste), og `deliberate-ai-use.instructions.md` er ikke løs policy-prosa, men noe personaens rødsone-erklæring avhenger av (#442).
- **`scripts/nav-pilot-golden.sh`**: Testoppsett for innholdet, som ikke fantes fra før. Bevisst utenfor CI (#442).

## 2026-08-23

- **`jackson-3-migration`: `JsonNode.map()`-skyggelegging**: Skillen oppdager og retter nå de subtile bruddene Jackson 3.1 introduserte, som ikke nødvendigvis gir kompileringsfeil (#431).

## 2026-08-14

- **Retningslinjene krever isolasjon**: AI-agenter skal kjøre sandboxet på Nav-utstyr, både for Nav-arbeid og privat arbeid. Å kjøre agenter uten isolasjon er lagt til i ikke-tillatt-lista (#427).

## 2026-08-06

- **`nav-dekoratoren`-skillen dokumenterer `origin`**: Parameteren fra `@navikt/nav-dekoratoren-moduler` v4.3 identifiserer appen på automatiske `besøk`-hendelser. Lagt til i SSR-eksemplene og parameterreferansen, med fallback beskrevet (#413).

## 2026-07-31

- **Ny skill `jackson-3-migration`**: Migrerer Jackson 2.x (`com.fasterxml.jackson`) til 3.x (`tools.jackson`) i Kotlin- og Java-prosjekter. Pre-flight-sjekker, unntaket for `jackson-annotations`, automatisert OpenRewrite-pass, Kotlin-spesifikk opprydding og verifisering (#407).

## 2026-07-14

- **lefthook regenererer manifester og docs**: En `pre-commit`-kommando kjører `mise run generate` og stager genererte app-manifester og docs-tabeller når en agent-, skill-, instruksjons-, prompt- eller samlingskilde er staget (#363).
- **`observability-debugging`: Loki-eksemplene bruker globalt endpoint**: `loki.nav.cloud.nais.io` med eksakt `k8s_cluster_name="$CLUSTER"`-label, i tråd med Mimir-mønsteret, i stedet for regex per miljø (#362).

## 2026-06-26

### Refaktorering og struktur

- **Rotmappe-migrering**: Flyttet alle customization-artefakter (agents, skills, instructions, prompts) til prosjektets rotmappe for ryddigere struktur (#330).

### Standardisering av språk og innhold

- **Språkstandardisering**: Body-tekst i instruksjoner og skills er harmonisert til engelsk, mens metadata i YAML frontmatter forblir på norsk (#179).
- **Tilgjengelighet slanket**: Trimmet `accessibility.instructions.md` kraftig for å unngå dobbeltoppføring. Dype WCAG-remedieringer og ARIA-eksempler er samlet i `@accessibility`-agenten (#167).
- **Konsistente agentnavn**: Navngivning av flere agenter er strømlinjeformet (f.eks. ble `auth-agent` til `@auth` og `code-review-agent` til `@code-review`), inkludert manifest-oppdateringer og oppdaterte prompt-eksempler.

## 2026-06-09

### nav-pilot design — canonical spec og delegasjonsklarhet

- La til `docs/nav-pilot-design.md` som canonical design/spec for nav-pilot
- Festet at `@nav-pilot` er koordinator, mens spesialistagenter er leaf-only
- La inn matrise som skiller Copilot-CLI-tips fra nav-pilot-praksis
- Oppdaterte referanser fra README og agentprompt til å peke på design-docen

## 2026-06-04

### nav-pilot — ekstra kosttiltak fra oppdatert research

La inn flere håndhevbare tiltak som ikke var eksplisitt dekket tidligere:

- **Ask-before-Agent gate**: små fakta-/syntaksoppgaver skal løses i Ask/chat før Agent Mode vurderes
- **Cache-hygiene**: unngå bytte av instruksjoner/verktøy midt i tråd; start ny tråd for stabil cache
- **Fasebudsjett**: grovt tokenbudsjett per fase i full-tier oppgaver
- **Governance hooks**: følg Opus-eskaleringer, Agent Mode-andel og kosttrend per oppgavetype

### Dokumentasjonsstruktur for kosteffektiv Copilot-bruk

Dokumentasjonen ble tydelig delt i fire lag for mindre sprik mellom policy og formidling:

- `.github/agents/nav-pilot.agent.md` er styrende policy (fasit)
- `docs/README.nav-pilot.md` er operativ playbook for bruk
- `docs/nav-pilot-changelog.md` er sporbar endringslogg
- `apps/my-copilot/src/app/praksis/sections/cost-optimization.tsx` er pedagogisk praksis-side

### nav-pilot — routing-policy for lavere tokenkost

La til en eksplisitt routing-policy i `nav-pilot.agent.md` for å redusere unødvendig kontekst og modellkost:

- Bruk `@research-agent` først til kartlegging og faktainnhenting
- Hold `@nav-pilot` til orkestrering, syntese og fasekontroll
- Eskaler kun smale høyrisiko-delproblemer til `@nav-pilot-opus`
- Deleger domenespørsmål til spesialistagenter i stedet for å laste alt i én kontekst

### nav-pilot — operasjonelle kostnadsvern på routing

For å dekke hele research-bildet (7 tiltak) ble policyen skjerpet med håndhevbare regler:

- **Model-gate for Opus**: Krever irreversibel/høyrisiko-beslutning + uløst tradeoff + smalt delproblem før eskalering
- **Eksplisitt «never escalate»** for rutineoppgaver (boilerplate, enkel wiring, lint/test-tolkning)
- **Konteksthygiene**: én oppgave per tråd, bruk `/compact` ved handoff, `/clear` ved problembytte
- **Tool-first** som standard: deterministiske kommandoer før bred LLM-tolkning
- **MCP/tool-pruning**: hold aktive verktøysett smale for aktuell oppgave
- **Output-disiplin**: kort output som standard, utvid bare ved reelle tradeoffs/sikkerhetsbehov

---

## 2026-06-03

### nav-pilot — sterkere fasedisiplin og rød-sone-håndhevelse

Analyse av agent-interaksjoner viste at nav-pilot for ofte hoppet over fasestopp og leverte kode uten å deklarere rød sone. Omskrevet fasemaskinen og rød/grønn-sone-systemet med 8 konkrete forbedringer. Fil: 492 → 336 linjer (−32 %).

**Fasedisiplin:**

- **PHASE INTEGRITY** — ny seksjon øverst i filen som eksplisitt forbyr fase N+1-innhold i samme svar som fase N-utput. `Phase gates override concise-by-default.`
- **Scope-klassifisering** — erstatter vage small/medium/large med eksplisitt tre-nivå-tabell (trivial/compressed/full) med entydige kriterier per nivå. Default til Full ved tvil, PII, auth, ny API-kontrakt eller nytt dataflyt
- **Kontekst-anker** — etter 5+ svar begynner nav-pilot med én linje som oppsummerer fase, nøkkelbeslutninger og åpne spørsmål. Kompenserer for LLM-konteksttap i lange samtaler
- **FORBIDDEN-regel** — eksplisitt klausulen «generating Phase N+1 content in the same response as Phase N output» fjernet tvetydighet

**Rød/grønn sone:**

- **🔴 Rød-sone-deklarasjon som punkt #10** — obligatorisk i alle Fase 2-planer. Inkluderer begrunnelse per element, ikke bare en liste. Grønn-sone-elementer er «les gjennom før merge», ikke «trygt»
- **Explain-back-regel** — etter at utvikleren implementerer rød-sone-kode ber nav-pilot dem forklare den tilbake. Mer effektivt enn stub-blokkering alene (basert på Anthropic-studie 2026)
- **Blindsoner #1/#2 alltid-obligatorisk** — personvern og tilgangskontroll merket ⚠️ uavhengig av scope-tier når endringen berører brukerdata eller nye endpoints

**Filstruktur:**

- Fjernet «Slik bruker du meg»-seksjon (25 linjer, lav atferdsverdi)
- Kondensert HikariCP-kodeblokk og Nais YAML-eksempler til kompakte tabeller/bullets
- Forkortet Opus-eskaleringseksjon til kjernetriggere
- Vedlikeholder `<operating_loop>` XML-tag og 6 høykonsekvens-mønster inline

---

## 2026-05-28

### `$terse-mode` — native output-komprimering

Ny skill som kutter output-tokens med ~65 % uten å miste teknisk substans. Inspirert av Caveman (66k ⭐) men native i nav-pilot — ingen tredjepartsavhengighet.

- **Tre nivåer**: lett (profesjonell kort), normal (fragmenter), ultra (telegrafisk)
- **Auto-clarity**: slår seg av for sikkerhetsvarsler og destruktive handlinger
- **Persistens**: anti-drift-instruksjon hindrer modellen i å falle tilbake til verbose
- **Norsk ordliste**: dropper fyllord som «Selvfølgelig», «La meg», «Absolutt»
- Aktivér med `$terse-mode` i Copilot Chat

Tilgjengelig i alle 5 samlinger (kotlin-backend, frontend, nextjs-frontend, fullstack, platform).

### `$security-owasp` — OWASP 2025 med Java og Node.js

Oppdatert sikkerhetsskill med OWASP Top 10 2025, utvidet fra kun Go/Kotlin til også Java og Node.js/Next.js. Flyttet fra always-on instruksjon (21 KB per interaksjon) til on-demand skill.

### nav-pilot oppførsel — kortere svar og smartere kontekst

- **Concise by default**: nav-pilot gir nå korte, handlingsrettede svar som standard. Si «forklar» for detaljer.
- **Infer-and-confirm**: Infererer kontekst fra repo-filer i stedet for å stille mange spørsmål. Stiller maks 2–3 spørsmål ved store/uklare oppgaver.
- **Skill-routing**: Anvender automatisk riktig Nav-kunnskap (auth, Nais, Kafka, sikkerhet) basert på kontekst — brukeren trenger ikke huske skill-navn.

---

## 2026-05-19

### Agenter vs skills — deprecation og erstatning

Deprecerte 5 agenter som manglet verktøytilgang (ga kun råd, kunne ikke gjøre endringer). Erstattet med tilsvarende skills som fungerer som kunnskapspakker inne i agenter som _har_ verktøy.

Refs: #255

### Bevisst AI-bruk — kompetansebevaringsrammeverk

Ny instruksjon (`deliberate-ai-use.instructions.md`) basert på Anthropic-, MIT- og Nav-forskning. Klassifiserer oppgaver i grønn sone (AI-egnet) og rød sone (lær manuelt først). Inkluderer «generer-så-forstå»-mønster.

Refs: #187

---

## 2026-05-14

### Code review-instruksjoner

Ny `code-review.instructions.md` som gir Copilot Code Review kontekst om Nav-konvensjoner (sikkerhet, Nais, auth, infrastruktur).

---

## 2026-04-28

### `$readme-review` skill

Ny skill for strukturell gjennomgang og generering av README-er tilpasset prosjekttype (tjeneste, bibliotek, monorepo, naisjob).

### Norsk tekstkvalitets-instruksjon

Ny `norwegian-text.instructions.md` som aktiveres for alle `.md`-filer. Sikrer klart språk, riktige fagtermer og konsistent norsk.

## 2026-04-20

### Språkstrategi — engelsk for maskininstruksjoner, norsk for brukersynlig output

Forskning (Multi-IF-benchmark) viser at norske instruksjoner gir 5–15 % lavere etterlevelse i LLM-er, og forverres per samtalesvng. nav-pilot hadde inkonsekvent språkblanding — det verste alternativet.

Refaktorert `nav-pilot.agent.md` med hybridstrategi:

- **Engelsk** (maskininstruksjoner): Fasemaskin-tabell, blindsoner, arketyper, beslutningstrær, review-perspektiver, leveransesjekkliste, vanlige mønstre, feilsøking, boundaries
- **Norsk** (brukersynlig output): Fasehoder, tilstandsfot, sjekkpunkt-mal, delegeringsmal, «Slik bruker du meg»-eksempler, @forfatter-delegering
- Eksplisitt språkdirektiv lagt til: «Respond to users in Norwegian. All internal instructions in this file are in English for optimal adherence.»
- Formalisert språkpolicy i AGENTS.md under «Customization Language»

Refs: #179

### Fasepersistens — nav-pilot husker hvem den er

Nav-pilot mistet fasebevissthet og persona under lange samtaler fordi instruksjonene ble erklært én gang og deretter begravd av konteksthistorikk. Omskrevet kjernemekanismen:

- **Operasjonsløkke** — erstatter engangs `<response_format>` med en 5-stegs løkke som kjøres på hvert svar: bestem fase → faseoverskrift → kun fase-tillatt arbeid → sjekkpunkt ved overgang → tilstandsfot
- **Tilstandsfot** — kompakt one-liner på slutten av hvert svar som sporer gjeldende fase, ferdige faser, nøkkelbeslutninger og åpne spørsmål. Fungerer som minneoppfrisking uten token-oppblåsing
- **Fasemaskin-tabell** — eksplisitte inn-/ut-kriterier per fase slik at modellen har et oppslagsverk for hva som er tillatt
- **Tilbakerullingsregel** — ny informasjon som konflikter med tidligere beslutninger tvinger eksplisitt retur til tidligste berørte fase
- **Utvidet Fase 3 (Review)** — fra 9 linjer til fullstendig 4-perspektiv-review med 16 konkrete spørsmål og strukturert output-mal med dom (Godkjent / Godkjent med endringer / Tilbake til Fase 2)
- **Delegeringskontrakt** — «deleger kun delproblemet, aldri hele samtalen. Gjenoppta alltid kontroll med oppsummering.» Forhindrer at spesialistagenter overtar
- **Nummererte blindsoner** — 10 punkt med krav om dekningsrapport i Fase 1-sjekkpunkt
- **Fasedisiplin i Boundaries** — nye ✅ Always og 🚫 Never-regler for faseoverskrift, tilstandsfot og fase-hopping

## 2026-04-13

### Nye artefakter

- **threat-model** (skill) — STRIDE-A trusselmodellering for NAIS-mikrotjenester med dataflytdiagram, tillitsgrenser og risikovurdering
- **java-to-kotlin** (skill) — Rammeverk-bevisst Java→Kotlin-migrering (Spring→Ktor, JPA→Kotliquery, JUnit→Kotest)
- **performance** (instruksjon) — Core Web Vitals-mål for Next.js/Aksel-apper med server components, datafetching og bundle-optimalisering
- **security-owasp** (instruksjon) — OWASP Top 10:2025 kodemønstre med ✅/❌-eksempler i både Kotlin og Go

### Integrasjonsaudit

Gjennomført kryssreferanseaudit av alle 4 samlinger. Lagt til `Related`-tabeller i 7 instruksjoner og 1 agent for bedre kobling mellom artefakter:

- `performance` → @aksel-agent, @observability-agent, aksel-spacing, playwright-testing
- `security-owasp` → security-review, @security-champion, @auth-agent, threat-model
- `database` → flyway-migration, @nais-agent, postgresql-review
- `kotlin-ktor` → kotlin-app-config, ktor-scaffold, @auth-agent, @nais-agent, @observability-agent
- `accessibility` → @accessibility-agent, @aksel-agent, playwright-testing
- `nextjs-aksel` → @aksel-agent, @accessibility-agent, performance, aksel-spacing
- `golang` → @nais-agent, @observability-agent, security-owasp, @security-champion
- `security-champion` (agent) → threat-model, security-review, security-owasp

### Forbedrede instruksjoner

- **performance** — utvidet med Core Web Vitals-mål, server components, bundle-optimalisering
- **nextjs-aksel** — utvidet med middleware, streaming, server actions
- **accessibility** — redusert overlapp med Aksel-instruksjoner, fokus på WCAG-regler
- **golang** — utvidet med pgx, sqlc, slog, Chainguard Docker
- **kotlin-ktor** — Spring Boot-deprekering og Ktor-migreringsråd, Koin/Arrow-kt

### @forfatter-integrasjon

- Lagt til språkvask som siste del-steg i nav-pilot Fase 4
- Delegerer til `@forfatter` for klartspråk, anglismer og mikrotekst

### Omdøping

- `go-nais` → `golang` (instruksjon)
- `go-service` → `golang-service` (prompt)

### Feilrettinger

- Opprettet manglende `ktor-scaffold/metadata.json`
- Refaktorert `threat-model` SKILL.md fra 613→487 linjer (ekstrahert kodeeksempler til `references/`)
- Rettet metadata-skjema i 3 instruksjoner (`displayName`/`domain`/`tags`/`examples`)
- Rettet Nynorsk→Bokmål i docs-tabeller og metadata
- Rettet ugyldig import-syntaks i performance-instruksjon
- Fjernet ubrukt `launchCopilot()`-funksjon
- Skills lint: 0 feil

### Samlingsoversikt

| Kategori      | Antall |
| ------------- | ------ |
| Agenter       | 12     |
| Skills        | 22     |
| Instruksjoner | 13     |
| Prompts       | 7      |
| Samlinger     | 4      |
