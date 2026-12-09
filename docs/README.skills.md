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
<!-- | **ai-news-research** | Skriv månedlige oppsummeringer av KI-nyheter for utviklere på norsk med fungerende kildelenker. Bruk for å skrive nyheter, oppsummere KI-trender, lage månedlig oppdatering, eller undersøke hva som er nytt i GitHub Copilot, coding agents, AGENTS.md, skills, memory, agentic workflows eller developer experience. | [`skills/ai-news-research/`](../skills/ai-news-research/SKILL.md) | -->
| **aksel-builder** | Bygg og refaktorer brukergrensesnitt med Aksel, Navs designsystem. Bruk for frontend-oppgaver med Aksel, Nav/Navikt eller @navikt/ds- og @navikt/aksel-pakker, og for Figma til kode med Aksel. Dekker komponenter, layout, tokens, theming, ikoner, Tailwind, tilgjengelighet og migreringer. Ikke bruk når brukeren velger bort Aksel. | [`skills/aksel-builder/`](../skills/aksel-builder/SKILL.md) |
| **api-design** | REST API-designmønstre, versjonering, feilhåndtering (RFC 9457) og OpenAPI-konvensjoner for Nav-tjenester | [`skills/api-design/`](../skills/api-design/SKILL.md) |
| **appsec-advisory** | Rådgivende sikkerhetsgjennomgang av repoer og PR-er med etterprøvbare funn, vurdert eksponering og forslag til trygg testing. Bruk når teamet vil ha en dypere sikkerhetsvurdering eller prioritering av funn, ikke for sjekk før commit (bruk security-review) eller pentest | [`skills/appsec-advisory/`](../skills/appsec-advisory/SKILL.md) |
| **conventional-commit** | Generer conventional commit-meldinger med Nav-relevante scopes og breaking change-format | [`skills/conventional-commit/`](../skills/conventional-commit/SKILL.md) |
| **deliberate-ai-use** | Bevisst KI-bruk i Nav: grønn og rød sone, tre-forsøks-regelen, erfaringsnivå og generer-så-forstå, med forskningen bak. Bruk når utvikleren spør om KI bør gjøre en oppgave, vil lære, eller når en oppgave skal plasseres i grønn eller rød sone. | [`skills/deliberate-ai-use/`](../skills/deliberate-ai-use/SKILL.md) |
| **dependency-upgrade** | Oppgrader avhengigheter i Go, npm, Gradle og .NET med repoets låste pakkehåndterer. Sjekk versjoner mot pakkeregisteret og kjør bygg og tester. Hold tilbake verktøypinner og major-hopp for database og infrastruktur med mindre brukeren ber om dem. Utbedre CVE-er i transitive avhengigheter, gå gjennom Dependabot-varsler og PR-er, sett opp Dependabot-grupper og fjern ubrukte avhengigheter. | [`skills/dependency-upgrade/`](../skills/dependency-upgrade/SKILL.md) |
| **flyway-migration** | Databasemigrasjonsmønstre med Flyway og versjonerte SQL-skript | [`skills/flyway-migration/`](../skills/flyway-migration/SKILL.md) |
| **go-patterns** | Go-idiomer for Nav-tjenester på Nais, som feilhåndtering, navngiving, grensesnitt, context, samtidighet, tester og prosjektoppsett. Bruk når du skriver eller endrer Go-kode og trenger mønstre utover Nais-kravene | [`skills/go-patterns/`](../skills/go-patterns/SKILL.md) |
| **innblikk** | Sett opp Innblikk (Team ResearchOps' nettstatistikk, basert på Umami) i en Nav-app som ikke bruker dekoratøren. Bruk når et team vil telle sidevisninger med sporing.js, trenger samtykke etter ekomloven, CSP for Innblikk, en before-send-hook som holder private sider ute, eller vil sjekke en eksisterende Innblikk-integrasjon. Bruker appen dekoratøren, bruk nav-dekoratoren i stedet. | [`skills/innblikk/`](../skills/innblikk/SKILL.md) |
| **jackson-3-migration** | Migrer Jackson 2.x til Jackson 3.x (tools.jackson) i Kotlin/Java-prosjekter — automatisert OpenRewrite-pass pluss manuell Kotlin-spesifikk opprydding og verifisering | [`skills/jackson-3-migration/`](../skills/jackson-3-migration/SKILL.md) |
| **java-to-kotlin** | Trinnvis Java-til-Kotlin-migrering med rammeverk-bevisste transformasjoner for Spring, Ktor og Nav-mønstre | [`skills/java-to-kotlin/`](../skills/java-to-kotlin/SKILL.md) |
| **kafka** | Rapids & Rivers, eventdrevet arkitektur, Kafka-mønstre og schema-design for Nav-applikasjoner | [`skills/kafka/`](../skills/kafka/SKILL.md) |
| **klarsprak** | Redigér og kvalitetssikre norsk tekst som havner i en fil eller blir publisert: README-er, dokumentasjon, ADR-er, UI-tekst, nettsider, nyhetssaker, e-poster, commit-meldinger og PR- og issue-beskrivelser. Bruk den også når brukeren limer inn norsk tekst og ber om språkvask eller korrektur. Dekker klarspråk, KI-markører, anglisismer, fagtermer og nynorsk/svensk-innblanding. Ikke bruk den for vanlige chatsvar, heller ikke når svaret er på norsk eller forklarer hvordan kode virker. | [`skills/klarsprak/`](../skills/klarsprak/SKILL.md) |
| **kotlin-app-config** | Sealed class-konfigurasjon for Kotlin-applikasjoner med miljøspesifikke innstillinger | [`skills/kotlin-app-config/`](../skills/kotlin-app-config/SKILL.md) |
| **ktor-scaffold** | Scaffold et nytt Ktor-prosjekt med database, migreringer, DI og Nais-konfigurasjon | [`skills/ktor-scaffold/`](../skills/ktor-scaffold/SKILL.md) |
| **mcp-server-authoring** | Skriv, test og registrer MCP-servere som kjører bak fleet-gateway på Nais, med Texas-auth, verktøydesign for agenter, ROS og OWASP MCP Top 10 | [`skills/mcp-server-authoring/`](../skills/mcp-server-authoring/SKILL.md) |
| **nais** | Nais-deployment, GCP-ressurser, pod-lifecycle og feilsøking på plattformen | [`skills/nais/`](../skills/nais/SKILL.md) |
| **nais-cost-rightsizing** | Finn ut hva Nais-ressursene koster, og bruk målt bruk til å justere størrelsen på apper, NaisJobs og databaser eller fjerne ubrukte GCP-ressurser | [`skills/nais-cost-rightsizing/`](../skills/nais-cost-rightsizing/SKILL.md) |
| **nav-architecture-review** | Generer Architecture Decision Records (ADR) med flerperspektiv-review tilpasset Nav | [`skills/nav-architecture-review/`](../skills/nav-architecture-review/SKILL.md) |
| **nav-auth** | Oversikt over Entra ID, ID-porten og Maskinporten i Nais, tokenvalidering via Texas og autorisering av bruker- og M2M-tokener. Bruk tokenx-auth for TokenX. | [`skills/nav-auth/`](../skills/nav-auth/SKILL.md) |
| **nav-deep-interview** | Strukturert intervju som avdekker blindsoner i Nav-prosjekter — personvern, auth, avhengigheter og observerbarhet | [`skills/nav-deep-interview/`](../skills/nav-deep-interview/SKILL.md) |
| **nav-dekoratoren** | Integrer, konfigurer og revider Nav Dekoratøren – felles header og footer for nav.no-applikasjoner. Bruk når et team skal ta i bruk Dekoratøren, sjekke en eksisterende integrasjon, oppdatere konfigurasjon, legge til breadcrumbs/språkvelger/analytics (Innblikk), håndtere samtykke (ekomloven), CSP eller feilsøke integrasjon mot dekoratøren. | [`skills/nav-dekoratoren/`](../skills/nav-dekoratoren/SKILL.md) |
| **nav-plan** | Arkitekturplanlegging med beslutningstrær for auth, kommunikasjon, database og Nais-konfigurasjon | [`skills/nav-plan/`](../skills/nav-plan/SKILL.md) |
| **nav-troubleshoot** | Strukturerte feilsøkingstrær for vanlige problemer på Nais, som pod-krasj, autentiseringsfeil, Kafka-lag og databaseproblemer | [`skills/nav-troubleshoot/`](../skills/nav-troubleshoot/SKILL.md) |
| **observability-debugging** | Feilsøk produksjonsproblemer med Mimir-metrikker, Loki-logger og Tempo-traces gjennom strukturerte debugging-workflows for Nav-utviklere | [`skills/observability-debugging/`](../skills/observability-debugging/SKILL.md) |
| **observability-setup** | Sett opp Prometheus-metrikker, OpenTelemetry-tracing og health check-endpoints for Nais-applikasjoner | [`skills/observability-setup/`](../skills/observability-setup/SKILL.md) |
| **playwright-testing** | Generer og kjør Playwright E2E-tester for webapplikasjoner med page objects, auth fixtures og tilgjengelighetstester | [`skills/playwright-testing/`](../skills/playwright-testing/SKILL.md) |
| **postgresql-review** | PostgreSQL query review, optimalisering og beste praksis for Nav-applikasjoner | [`skills/postgresql-review/`](../skills/postgresql-review/SKILL.md) |
| **readme-review** | Strukturell gjennomgang og generering av README-er tilpasset prosjekttype — tjeneste, bibliotek, monorepo eller naisjob | [`skills/readme-review/`](../skills/readme-review/SKILL.md) |
| **repo-baseline-audit** | Sjekk om et GitHub-repo i navikt følger grunnkravene og beste praksis fra navikt/offentlig, Golden Path og sikkerhetsplaybooken (sikkerhet.nav.no), og vanlig GitHub-hygiene som .gitignore og innsjekkede env-filer. Bruk når teamet vil vite hva som mangler i oppsettet av et repo, ikke for å lete etter sårbarheter i koden (bruk appsec-advisory) eller sjekke en endring før commit (bruk security-review) | [`skills/repo-baseline-audit/`](../skills/repo-baseline-audit/SKILL.md) |
| **repo-pii-audit** | Kartlegg personopplysninger i repo-filer og Git-historikk og planlegg trygg opprydding. Bruk ved PII-audit, fødselsnummer i testdata, sensitive logger, BFG Repo-Cleaner og git-filter-repo. | [`skills/repo-pii-audit/`](../skills/repo-pii-audit/SKILL.md) |
| **rust-development** | Idiomatisk Rust-utvikling med cargo, clippy, feilhåndtering, async, unsafe og testing; følger cratene repoet allerede bruker | [`skills/rust-development/`](../skills/rust-development/SKILL.md) |
| **security-owasp** | OWASP Top 10:2025 kodenivå-mønstre for Kotlin, Go, Java og Node.js — tilgangskontroll, forsyningskjede, injeksjon og feilhåndtering | [`skills/security-owasp/`](../skills/security-owasp/SKILL.md) |
| **security-review** | Bruk før commit, push eller pull request for å sjekke at koden er trygg å merge | [`skills/security-review/`](../skills/security-review/SKILL.md) |
| **spring-boot-scaffold** | Sett opp et nytt Spring Boot-prosjekt i Kotlin med Nais-konfigurasjon, Flyway og standardmønstre fra Nav | [`skills/spring-boot-scaffold/`](../skills/spring-boot-scaffold/SKILL.md) |
| **terse-mode** | Kompakt output-stil som kutter fyllord og beholder teknisk substans — spar output-tokens uten å miste nøyaktighet. | [`skills/terse-mode/`](../skills/terse-mode/SKILL.md) |
| **threat-model** | STRIDE-A trusselmodellering for Nais-mikrotjenester — dataflyt, tillitsgrenser og risikovurdering | [`skills/threat-model/`](../skills/threat-model/SKILL.md) |
| **tokenx-auth** | TokenX i Nais – token exchange og validering av innkommende TokenX-tokens via Texas. Bruk nav-auth for Entra ID, ID-porten og Maskinporten. | [`skills/tokenx-auth/`](../skills/tokenx-auth/SKILL.md) |
| **web-design-reviewer** | Visuell inspeksjon av nettsider for å identifisere og fikse designproblemer. Trigges av forespørsler som "sjekk designet", "gå gjennom UI-en", "fiks layouten", "finn designfeil". Finner problemer med responsivt design, tilgjengelighet, visuell konsistens og layout, og fikser dem i kildekoden. | [`skills/web-design-reviewer/`](../skills/web-design-reviewer/SKILL.md) |
| **workstation-security** | Sikkerhetssjekk for macOS-utviklermaskiner — brannmur, SSH, Git, hemmeligheter, nettverk og Nav-plattformverktøy | [`skills/workstation-security/`](../skills/workstation-security/SKILL.md) |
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
