# 🎯 Agent Skills

Skills er selvstendige mapper med instruksjoner og referansedata som gir Copilot spesialisert Nav-kunnskap.

📖 **Utforsk og installer:** [ki-utvikling.nav.no/verktoy](https://ki-utvikling.nav.no/verktoy)

### Installer

```bash
mkdir -p .github/skills
nav-pilot install <skill-name>
```

For en avgrenset sikkerhetsgjennomgang, installer `appsec-advisory` og be om
«Vurder denne PR-en med appsec-advisory. Skill kodefunn fra antatt eksponering,
oppgi hva som ikke er undersøkt, og foreslå trygge tester. Ikke kjør pentest.»
Sammenlign med `security-review` på samme commit og samme scope. Kontroller
funn, falske positiver og uavklarte spørsmål mot teamets fasit før dere sier
at den nye skillen gir bedre resultater.

## Skriv en skill

Se [Skriv en skill for teamet](https://ki-utvikling.nav.no/praksis/guide/skrive-skills) for hvordan du skriver og tester en skill. Kortversjonen for agenter står i [skill-authoring.md](skill-authoring.md).

## Tilgjengelige skills

<!-- BEGIN GENERATED TABLE -->
| Name | Description | Location |
| ---- | ----------- | -------- |
<!-- | **ai-news-research** | Skriv månedlige oppsummeringer av KI-nyheter (AI news) for utviklere på norsk, med kildelenker som virker. Bruk når brukeren vil skrive nyhetssaker, oppsummere KI-trender, lage en månedlig oppdatering eller finne ut hva som er nytt i GitHub Copilot, coding agents, AGENTS.md, skills, memory, agentic workflows eller developer experience. | [`skills/ai-news-research/`](../skills/ai-news-research/SKILL.md) | -->
| **aksel-builder** | Bygg og refaktorer brukergrensesnitt med Aksel, Navs designsystem. Bruk for frontend-oppgaver med Aksel, Nav/Navikt eller @navikt/ds- og @navikt/aksel-pakker, og for Figma til kode med Aksel. Dekker komponenter, layout, tokens, theming, ikoner, Tailwind, tilgjengelighet og migreringer. Ikke bruk når brukeren velger bort Aksel. | [`skills/aksel-builder/`](../skills/aksel-builder/SKILL.md) |
| **api-design** | Designmønstre for REST API-er i Nav: versjonering, feilhåndtering med Problem Details (RFC 9457) og OpenAPI-konvensjoner. Bruk når du designer, endrer eller går gjennom et REST API (endpoints, error responses, API versioning). | [`skills/api-design/`](../skills/api-design/SKILL.md) |
| **appsec-advisory** | Rådgivende sikkerhetsgjennomgang av repoer og PR-er med etterprøvbare funn, vurdert eksponering og forslag til trygg testing. Bruk når teamet vil ha en dypere sikkerhetsvurdering eller prioritering av funn, ikke for sjekk før commit (bruk security-review) eller pentest | [`skills/appsec-advisory/`](../skills/appsec-advisory/SKILL.md) |
| **conventional-commit** | Lag commit-meldinger etter Conventional Commits, med Nav-relevante scopes og format for breaking changes. Bruk når brukeren vil skrive eller rette en commit-melding (commit message) eller PR-tittel. | [`skills/conventional-commit/`](../skills/conventional-commit/SKILL.md) |
| **deliberate-ai-use** | Bevisst KI-bruk i Nav: grønn og rød sone, tre-forsøks-regelen, erfaringsnivå og generer-så-forstå, med forskningen bak. Bruk når utvikleren spør om KI bør gjøre en oppgave, vil lære, eller når en oppgave skal plasseres i grønn eller rød sone. | [`skills/deliberate-ai-use/`](../skills/deliberate-ai-use/SKILL.md) |
| **dependency-upgrade** | Oppgrader avhengigheter (dependency upgrade) i Go, npm, Gradle og .NET med repoets låste pakkehåndterer. Sjekk versjoner mot pakkeregisteret og kjør bygg og tester. Hold tilbake verktøypinner og major-hopp for database og infrastruktur med mindre brukeren ber om dem. Bruk når brukeren vil oppdatere avhengigheter, utbedre CVE-er i transitive avhengigheter, gå gjennom Dependabot-varsler og PR-er, sette opp Dependabot-grupper eller fjerne ubrukte avhengigheter. | [`skills/dependency-upgrade/`](../skills/dependency-upgrade/SKILL.md) |
| **flyway-migration** | Mønstre for databasemigrasjoner med Flyway og versjonerte SQL-skript. Bruk når du skal lage, endre eller feilsøke en Flyway-migrasjon (database migration, schema change). | [`skills/flyway-migration/`](../skills/flyway-migration/SKILL.md) |
| **go-patterns** | Go-idiomer for Nav-tjenester på Nais, som feilhåndtering, navngiving, grensesnitt, context, samtidighet, tester og prosjektoppsett. Bruk når du skriver eller endrer Go-kode og trenger mønstre utover Nais-kravene | [`skills/go-patterns/`](../skills/go-patterns/SKILL.md) |
| **innblikk** | Sett opp Innblikk (Team ResearchOps' nettstatistikk, basert på Umami) i en Nav-app som ikke bruker dekoratøren. Bruk når et team vil telle sidevisninger med sporing.js, trenger samtykke etter ekomloven, CSP for Innblikk, en before-send-hook som holder private sider ute, eller vil sjekke en eksisterende Innblikk-integrasjon. Bruker appen dekoratøren, bruk nav-dekoratoren i stedet. | [`skills/innblikk/`](../skills/innblikk/SKILL.md) |
| **jackson-3-migration** | Migrer Jackson 2.x til Jackson 3.x (tools.jackson) i Kotlin- og Java-prosjekter: automatisk OpenRewrite-kjøring, deretter manuell Kotlin-opprydding og verifisering. Bruk når et prosjekt skal oppgradere til Jackson 3 (Jackson 3 migration). | [`skills/jackson-3-migration/`](../skills/jackson-3-migration/SKILL.md) |
| **java-to-kotlin** | Trinnvis migrering fra Java til Kotlin, med omskriving tilpasset Spring, Ktor og Nav-mønstre. Bruk når brukeren vil konvertere Java-kode til Kotlin (Java to Kotlin migration). | [`skills/java-to-kotlin/`](../skills/java-to-kotlin/SKILL.md) |
| **kafka** | Rapids & Rivers, hendelsesdrevet arkitektur (event-driven), Kafka-mønstre og skjemadesign for Nav-applikasjoner. Bruk når du skal produsere eller konsumere Kafka-meldinger, lage en river eller designe hendelser og topics. | [`skills/kafka/`](../skills/kafka/SKILL.md) |
| **klarsprak** | Redigér og kvalitetssikre norsk tekst som havner i en fil eller blir publisert: README-er, dokumentasjon, ADR-er, UI-tekst, nettsider, nyhetssaker, e-poster, commit-meldinger og PR- og issue-beskrivelser. Bruk den også når brukeren limer inn norsk tekst og ber om språkvask eller korrektur. Dekker klarspråk, KI-markører, anglisismer, fagtermer og nynorsk/svensk-innblanding. Ikke bruk den for vanlige chatsvar, heller ikke når svaret er på norsk eller forklarer hvordan kode virker. | [`skills/klarsprak/`](../skills/klarsprak/SKILL.md) |
| **kotlin-app-config** | Konfigurasjon med sealed classes for Kotlin-applikasjoner, med egne innstillinger per miljø. Bruk når du setter opp eller endrer app-konfigurasjon (environment config) i en Kotlin-app. | [`skills/kotlin-app-config/`](../skills/kotlin-app-config/SKILL.md) |
| **ktor-scaffold** | Sett opp et nytt Ktor-prosjekt med database, migreringer, dependency injection og Nais-konfigurasjon. Bruk når brukeren vil starte en ny Ktor-tjeneste (scaffold a new Ktor app). | [`skills/ktor-scaffold/`](../skills/ktor-scaffold/SKILL.md) |
| **mcp-server-authoring** | Skriv, test og registrer MCP-servere som kjører bak fleet-gateway på Nais, med Texas-auth, verktøydesign for agenter, ROS og OWASP MCP Top 10. Bruk når du bygger eller endrer en MCP-server (MCP server, tools for agents). | [`skills/mcp-server-authoring/`](../skills/mcp-server-authoring/SKILL.md) |
| **nais** | Deploy til Nais, GCP-ressurser, livssyklusen til pods og feilsøking på plattformen. Bruk når du skriver eller endrer nais.yaml, deployer en app eller undersøker hvorfor en pod ikke starter (deployment, pod, manifest). | [`skills/nais/`](../skills/nais/SKILL.md) |
| **nais-cost-rightsizing** | Finn ut hva Nais-ressursene koster, og bruk målt bruk til å justere størrelsen på apper, NaisJobs og databaser eller fjerne ubrukte GCP-ressurser. Bruk når brukeren vil kutte kostnader (cost, rightsizing) eller lurer på om ressursene er for store. | [`skills/nais-cost-rightsizing/`](../skills/nais-cost-rightsizing/SKILL.md) |
| **nav-architecture-review** | Lag arkitekturbeslutninger (Architecture Decision Records, ADR) med review fra flere perspektiver, tilpasset Nav. Bruk når en arkitekturbeslutning skal tas, dokumenteres eller vurderes. | [`skills/nav-architecture-review/`](../skills/nav-architecture-review/SKILL.md) |
| **nav-auth** | Oversikt over Entra ID, ID-porten og Maskinporten i Nais, tokenvalidering via Texas og autorisering av bruker- og M2M-tokener. Bruk når du setter opp innlogging eller tokenvalidering (authentication, authorization). Bruk tokenx-auth for TokenX. | [`skills/nav-auth/`](../skills/nav-auth/SKILL.md) |
| **nav-deep-interview** | Strukturert intervju som avdekker blindsoner i Nav-prosjekter: personvern, auth, avhengigheter og observerbarhet. Bruk når et prosjekt eller en funksjon er i startfasen og kravene er uklare (requirements, discovery). | [`skills/nav-deep-interview/`](../skills/nav-deep-interview/SKILL.md) |
| **nav-dekoratoren** | Integrer, konfigurer og revider Nav Dekoratøren – felles header og footer for nav.no-applikasjoner. Bruk når et team skal ta i bruk Dekoratøren, sjekke en eksisterende integrasjon, oppdatere konfigurasjon, legge til breadcrumbs/språkvelger/analytics (Innblikk), håndtere samtykke (ekomloven), CSP eller feilsøke integrasjon mot dekoratøren. | [`skills/nav-dekoratoren/`](../skills/nav-dekoratoren/SKILL.md) |
| **nav-plan** | Arkitekturplanlegging med beslutningstrær for auth, kommunikasjon, database og Nais-konfigurasjon. Bruk når du planlegger en ny tjeneste eller en større endring før du skriver kode (architecture planning). | [`skills/nav-plan/`](../skills/nav-plan/SKILL.md) |
| **nav-troubleshoot** | Strukturerte feilsøkingstrær for vanlige problemer på Nais, som pod-krasj, autentiseringsfeil, Kafka-lag og databaseproblemer. Bruk når en app på Nais feiler og du ikke vet hvor du skal begynne (troubleshooting, CrashLoopBackOff). | [`skills/nav-troubleshoot/`](../skills/nav-troubleshoot/SKILL.md) |
| **observability-debugging** | Feilsøk produksjonsproblemer med Mimir-metrikker, Loki-logger og Tempo-traces, steg for steg. Bruk når noe er galt i produksjon og du må finne årsaken i metrikker, logger eller traces (debugging, incident). | [`skills/observability-debugging/`](../skills/observability-debugging/SKILL.md) |
| **observability-setup** | Sett opp Prometheus-metrikker, OpenTelemetry-tracing og health checks for Nais-applikasjoner. Bruk når en app skal få metrikker, tracing eller helsesjekker (observability, monitoring). | [`skills/observability-setup/`](../skills/observability-setup/SKILL.md) |
| **playwright-testing** | Lag og kjør Playwright-tester (E2E tests) for webapplikasjoner, med page objects, auth fixtures og tilgjengelighetstester. Bruk når brukeren vil skrive, kjøre eller fikse ende-til-ende-tester i nettleseren. | [`skills/playwright-testing/`](../skills/playwright-testing/SKILL.md) |
| **postgresql-review** | Gjennomgang og optimalisering av PostgreSQL-spørringer, med beste praksis for Nav-applikasjoner. Bruk når en spørring er treg, du skal vurdere indekser eller gå gjennom SQL (query review, performance). | [`skills/postgresql-review/`](../skills/postgresql-review/SKILL.md) |
| **readme-review** | Gå gjennom eller skriv README-er tilpasset prosjekttypen: tjeneste, bibliotek, monorepo eller naisjob. Bruk når en README skal lages, struktureres eller vurderes (README review). | [`skills/readme-review/`](../skills/readme-review/SKILL.md) |
| **repo-baseline-audit** | Sjekk om et GitHub-repo i navikt følger grunnkravene og beste praksis fra navikt/offentlig, Golden Path og sikkerhetsplaybooken (sikkerhet.nav.no), og vanlig GitHub-hygiene som .gitignore og innsjekkede env-filer. Bruk når teamet vil vite hva som mangler i oppsettet av et repo, ikke for å lete etter sårbarheter i koden (bruk appsec-advisory) eller sjekke en endring før commit (bruk security-review) | [`skills/repo-baseline-audit/`](../skills/repo-baseline-audit/SKILL.md) |
| **repo-pii-audit** | Kartlegg personopplysninger i repo-filer og Git-historikk og planlegg trygg opprydding. Bruk når du skal gjøre en PII-audit eller finner fødselsnummer i testdata eller sensitive data i logger, og ved opprydding med BFG Repo-Cleaner eller git-filter-repo. | [`skills/repo-pii-audit/`](../skills/repo-pii-audit/SKILL.md) |
| **rust-development** | Idiomatisk Rust med cargo, clippy, feilhåndtering, async, unsafe og testing, med de cratene repoet allerede bruker. Bruk når du skriver, endrer eller går gjennom Rust-kode. | [`skills/rust-development/`](../skills/rust-development/SKILL.md) |
| **security-owasp** | Mønstre på kodenivå for OWASP Top 10:2025 i Kotlin, Go, Java og Node.js: tilgangskontroll, forsyningskjede, injeksjon og feilhåndtering. Bruk når du skriver eller retter kode som håndterer input, tilgang eller avhengigheter, og vil unngå sårbarheter (vulnerabilities, secure coding). | [`skills/security-owasp/`](../skills/security-owasp/SKILL.md) |
| **security-review** | Sikkerhetssjekk av endringene dine før commit, push eller pull request. Bruk når brukeren ber om en sikkerhetsgjennomgang (security review) eller vil vite om koden er trygg å merge. | [`skills/security-review/`](../skills/security-review/SKILL.md) |
| **spring-boot-scaffold** | Sett opp et nytt Spring Boot-prosjekt i Kotlin med Nais-konfigurasjon, Flyway og standardmønstre fra Nav. Bruk når brukeren vil starte en ny Spring Boot-tjeneste (scaffold a new Spring Boot app). | [`skills/spring-boot-scaffold/`](../skills/spring-boot-scaffold/SKILL.md) |
| **terse-mode** | Kompakt svarstil som kutter fyllord og beholder teknisk innhold, så svarene bruker færre tokens uten å miste presisjon. Bruk når brukeren ber om korte eller konsise svar (terse, concise, fewer tokens). | [`skills/terse-mode/`](../skills/terse-mode/SKILL.md) |
| **threat-model** | Trusselmodellering med STRIDE-A for mikrotjenester på Nais: dataflyt, tillitsgrenser og risikovurdering. Bruk når du skal lage eller oppdatere en trusselmodell (threat model) for en tjeneste. | [`skills/threat-model/`](../skills/threat-model/SKILL.md) |
| **tokenx-auth** | TokenX i Nais: token exchange og validering av innkommende TokenX-tokener via Texas. Bruk når en tjeneste skal kalle en annen på vegne av en innlogget bruker. Bruk nav-auth for Entra ID, ID-porten og Maskinporten. | [`skills/tokenx-auth/`](../skills/tokenx-auth/SKILL.md) |
| **web-design-reviewer** | Visuell inspeksjon av nettsider som finner og fikser designfeil i responsivt design, tilgjengelighet, visuell konsistens og layout, rett i kildekoden. Bruk når brukeren ber deg sjekke designet, gå gjennom UI-en, fikse layouten eller finne designfeil (design review, UI review). | [`skills/web-design-reviewer/`](../skills/web-design-reviewer/SKILL.md) |
| **workstation-security** | Sikkerhetssjekk av macOS-maskiner for utviklere: brannmur, SSH, Git, hemmeligheter, nettverk og Nav-plattformverktøy. Bruk når brukeren vil sjekke eller herde sin egen maskin (workstation security, hardening). | [`skills/workstation-security/`](../skills/workstation-security/SKILL.md) |
<!-- END GENERATED TABLE -->

## For bidragsytere

Hver skill ligger i `skills/<name>/`:

```
skills/
└── skill-name/
    ├── SKILL.md              # Instruksjonsfil
    └── references/           # Referansedata (beslutningstrær, maler, sjekklister)
```

Se [Agent Skills-spesifikasjonen](https://agentskills.io/specification) og [AGENTS.md](../AGENTS.md) for retningslinjer.
