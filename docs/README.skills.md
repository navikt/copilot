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

Med `security-triage` prioriterer du sikkerhetsarbeidet i ett repo, noen
tjenester eller hele teamet. Skillen starter bare når du ber om den. Skriv
`/security-triage` i Copilot CLI eller i Copilot-chatten i VS Code eller
IntelliJ, for eksempel:

```text
/security-triage Hjelp meg å analysere sårbarheter i alle appene og jobbene til <teamslug>. Hva bør vi fikse først?
```

I IntelliJ må skills være slått på under Settings > GitHub Copilot > Chat >
Agent. I OpenCode 2 starter du den med `@security-triage`, og i Pi med
`/skill:security-triage`.

Koble til Nais MCP og logg inn med `nais login -n` før du starter. I Copilot CLI
og OpenCode slår du på serveren med `nav-pilot mcp enable io.github.nais/nais-mcp`
og starter en ny sesjon. Det krever cplt, se
[MCP gjennom cplt](https://ki-utvikling.nav.no/nav-pilot/guider/mcp-gjennom-cplt).
Vi beskriver ikke oppsett av Nais MCP i VS Code og IntelliJ. Der, og ellers
uten MCP, kan skillen bruke daterte, maskerte uttrekk som du legger ved. En
triage av et helt team krever mye vurdering, så velg en sterk modell med høyt
resonneringsnivå.

Arbeidsflyten kommer fra
[Grillmester](https://github.com/navikt/grillmester/tree/6f89822a900af0a66c51086c0f6477d6b6ac916f/plugin/skills/security-triage).
Se [et eksempel på en teamrapport](../skills/security-triage/references/example-report.md).
Eksemplet er på engelsk, men rapporten skrives på språket du bruker.

## Skriv en skill

Se [Skriv en skill for teamet](https://ki-utvikling.nav.no/praksis/guide/skrive-skills) for hvordan du skriver og tester en skill. Kortversjonen for agenter står i [skill-authoring.md](skill-authoring.md).

## Tilgjengelige skills

<!-- BEGIN GENERATED TABLE -->
| Name | Description | Location |
| ---- | ----------- | -------- |
<!-- | **ai-news-research** | Månedlige oppsummeringer av KI-nyheter (AI news) for utviklere, med kildelenker som virker. Bruk når du skriver nyhetssaker eller vil vite hva som er nytt i Copilot, coding agents og skills. | [`skills/ai-news-research/`](../skills/ai-news-research/SKILL.md) | -->
| **aksel-builder** | Bygg og refaktorer brukergrensesnitt med Aksel, Navs designsystem. Bruk for frontend-oppgaver med Aksel, Nav/Navikt eller @navikt/ds- og @navikt/aksel-pakker, og for Figma til kode med Aksel. Dekker komponenter, layout, tokens, theming, ikoner, Tailwind, tilgjengelighet og migreringer. Ikke bruk når brukeren velger bort Aksel. | [`skills/aksel-builder/`](../skills/aksel-builder/SKILL.md) |
| **api-design** | REST API-design for Nav: versjonering, feilhåndtering (RFC 9457) og OpenAPI. Bruk når du designer eller går gjennom et API (endpoints, error responses). | [`skills/api-design/`](../skills/api-design/SKILL.md) |
| **appsec-advisory** | Rådgivende sikkerhetsgjennomgang av repoer og PR-er med etterprøvbare funn, vurdert eksponering og forslag til trygg testing. Bruk når teamet vil ha en dypere sikkerhetsvurdering eller prioritering av funn, ikke for sjekk før commit (bruk security-review) eller pentest | [`skills/appsec-advisory/`](../skills/appsec-advisory/SKILL.md) |
| **conventional-commit** | Commit-meldinger etter Conventional Commits, med Nav-scopes og breaking changes. Bruk når du skal skrive en commit-melding (commit message). | [`skills/conventional-commit/`](../skills/conventional-commit/SKILL.md) |
| **deliberate-ai-use** | Bevisst KI-bruk i Nav: lære eller gjøre, og hvor stor risikoen er, med tre-forsøks-regelen, erfaringsnivå og generer-så-forstå, og forskningen bak. Bruk når utvikleren spør om KI bør gjøre en oppgave, vil lære, eller når en oppgave skal plasseres. | [`skills/deliberate-ai-use/`](../skills/deliberate-ai-use/SKILL.md) |
| **dependency-upgrade** | Oppgrader avhengigheter i Go, npm, Gradle og .NET med repoets låste pakkehåndterer, og kjør bygg og tester. Bruk når du oppdaterer avhengigheter, retter CVE-er eller går gjennom Dependabot (dependency upgrade). | [`skills/dependency-upgrade/`](../skills/dependency-upgrade/SKILL.md) |
| **flyway-migration** | Databasemigrasjoner med Flyway og versjonerte SQL-skript. Bruk når du lager eller endrer en migrasjon (database migration, schema change). | [`skills/flyway-migration/`](../skills/flyway-migration/SKILL.md) |
| **go-patterns** | Go-idiomer for Nav-tjenester på Nais, som feilhåndtering, navngiving, grensesnitt, context, samtidighet, tester og prosjektoppsett. Bruk når du skriver eller endrer Go-kode og trenger mønstre utover Nais-kravene | [`skills/go-patterns/`](../skills/go-patterns/SKILL.md) |
| **innblikk** | Sett opp Innblikk (Team ResearchOps' nettstatistikk, basert på Umami) i en Nav-app som ikke bruker dekoratøren. Bruk når et team vil telle sidevisninger med sporing.js, trenger samtykke etter ekomloven, CSP for Innblikk, en before-send-hook som holder private sider ute, eller vil sjekke en eksisterende Innblikk-integrasjon. Bruker appen dekoratøren, bruk nav-dekoratoren i stedet. | [`skills/innblikk/`](../skills/innblikk/SKILL.md) |
| **jackson-3-migration** | Migrer fra Jackson 2 til Jackson 3 (tools.jackson) i Kotlin og Java med OpenRewrite og manuell opprydding. Bruk når et prosjekt skal over på Jackson 3. | [`skills/jackson-3-migration/`](../skills/jackson-3-migration/SKILL.md) |
| **java-to-kotlin** | Trinnvis migrering fra Java til Kotlin, tilpasset Spring, Ktor og Nav-mønstre. Bruk når du konverterer Java-kode til Kotlin (Java to Kotlin). | [`skills/java-to-kotlin/`](../skills/java-to-kotlin/SKILL.md) |
| **kafka** | Rapids & Rivers, hendelsesdrevet arkitektur og Kafka-mønstre for Nav. Bruk når du produserer eller konsumerer Kafka-meldinger eller designer topics (event-driven). | [`skills/kafka/`](../skills/kafka/SKILL.md) |
| **klarsprak** | Redigér og kvalitetssikre norsk tekst som havner i en fil eller blir publisert: README-er, dokumentasjon, ADR-er, UI-tekst, nettsider, nyhetssaker, e-poster, commit-meldinger og PR- og issue-beskrivelser. Bruk den også når brukeren limer inn norsk tekst og ber om språkvask eller korrektur. Dekker klarspråk, KI-markører, anglisismer, fagtermer og nynorsk/svensk-innblanding. Ikke bruk den for vanlige chatsvar, heller ikke når svaret er på norsk eller forklarer hvordan kode virker. | [`skills/klarsprak/`](../skills/klarsprak/SKILL.md) |
| **kotlin-app-config** | Konfigurasjon med sealed classes og innstillinger per miljø i Kotlin-apper. Bruk når du setter opp app-konfigurasjon i Kotlin (environment config). | [`skills/kotlin-app-config/`](../skills/kotlin-app-config/SKILL.md) |
| **ktor-scaffold** | Nytt Ktor-prosjekt med database, migreringer, DI og Nais-konfigurasjon. Bruk når du starter en ny Ktor-tjeneste (scaffold Ktor app). | [`skills/ktor-scaffold/`](../skills/ktor-scaffold/SKILL.md) |
| **mcp-server-authoring** | Skriv, test og registrer MCP-servere bak fleet-gateway på Nais, med Texas-auth, ROS og OWASP MCP Top 10. Bruk når du bygger en MCP-server (MCP server, tools). | [`skills/mcp-server-authoring/`](../skills/mcp-server-authoring/SKILL.md) |
| **nais** | Deploy til Nais, GCP-ressurser og pods. Bruk når du skriver eller endrer nais.yaml og deployer (deployment, manifest). Krasjer appen i drift, bruk nav-troubleshoot. | [`skills/nais/`](../skills/nais/SKILL.md) |
| **nais-cost-rightsizing** | Finn hva Nais-ressurser koster, og juster apper, NaisJobs og databaser etter målt bruk. Bruk når du vil kutte kostnader (cost, rightsizing). | [`skills/nais-cost-rightsizing/`](../skills/nais-cost-rightsizing/SKILL.md) |
| **nav-architecture-review** | Arkitekturbeslutninger (ADR) med review fra flere perspektiver. Bruk når en arkitekturbeslutning skal tas eller dokumenteres (architecture decision record). | [`skills/nav-architecture-review/`](../skills/nav-architecture-review/SKILL.md) |
| **nav-auth** | Entra ID, ID-porten og Maskinporten i Nais, tokenvalidering via Texas og autorisering. Bruk når du setter opp innlogging (authentication). Bruk tokenx-auth for TokenX. | [`skills/nav-auth/`](../skills/nav-auth/SKILL.md) |
| **nav-deep-interview** | Strukturert intervju som finner blindsoner: personvern, auth, avhengigheter og observerbarhet. Bruk når kravene til et nytt prosjekt er uklare (requirements). | [`skills/nav-deep-interview/`](../skills/nav-deep-interview/SKILL.md) |
| **nav-dekoratoren** | Integrer, konfigurer og revider Nav Dekoratøren – felles header og footer for nav.no-applikasjoner. Bruk når et team skal ta i bruk Dekoratøren, sjekke en eksisterende integrasjon, oppdatere konfigurasjon, legge til breadcrumbs/språkvelger/analytics (Innblikk), håndtere samtykke (ekomloven), CSP eller feilsøke integrasjon mot dekoratøren. | [`skills/nav-dekoratoren/`](../skills/nav-dekoratoren/SKILL.md) |
| **nav-plan** | Arkitekturplanlegging med beslutningstrær for auth, kommunikasjon, database og Nais. Bruk når du planlegger en ny tjeneste før du koder (architecture planning). | [`skills/nav-plan/`](../skills/nav-plan/SKILL.md) |
| **nav-troubleshoot** | Feilsøkingstrær for Nais: pod-krasj, CrashLoopBackOff, auth-feil, Kafka-lag og databaseproblemer. Bruk når en app som er deployet feiler eller krasjer og du ikke vet hvor du skal begynne (troubleshooting). | [`skills/nav-troubleshoot/`](../skills/nav-troubleshoot/SKILL.md) |
| **observability-debugging** | Feilsøk produksjonsproblemer med Mimir, Loki og Tempo. Bruk når noe er galt i produksjon og du må lete i metrikker, logger eller traces (debugging, incident). | [`skills/observability-debugging/`](../skills/observability-debugging/SKILL.md) |
| **observability-setup** | Sett opp Prometheus-metrikker, OpenTelemetry-tracing og health checks på Nais. Bruk når en app skal få metrikker eller tracing (observability, monitoring). | [`skills/observability-setup/`](../skills/observability-setup/SKILL.md) |
| **playwright-testing** | Bruk når du skriver eller kjører Playwright E2E-tester for webapper, med page objects, auth fixtures og tilgjengelighetstester. Ikke for Cypress, Jest, React Testing Library eller lasttester. | [`skills/playwright-testing/`](../skills/playwright-testing/SKILL.md) |
| **postgresql-review** | Gjennomgang og optimalisering av PostgreSQL-spørringer for Nav-apper. Bruk når en spørring er treg eller du vurderer indekser (query review, performance). | [`skills/postgresql-review/`](../skills/postgresql-review/SKILL.md) |
| **readme-review** | Gå gjennom eller skriv README-er for tjeneste, bibliotek, monorepo eller naisjob. Bruk når en README skal lages eller vurderes (README review). | [`skills/readme-review/`](../skills/readme-review/SKILL.md) |
| **repo-baseline-audit** | Bruk når du sjekker oppsettet av et GitHub-repo i navikt mot krav i navikt/offentlig, anbefalinger i Golden Path og sikkerhetsplaybooken (sikkerhet.nav.no) samt GitHub-hygiene (.gitignore, innsjekkede env-filer). Bruk appsec-advisory for sårbarheter i kode og security-review for endringer før commit. | [`skills/repo-baseline-audit/`](../skills/repo-baseline-audit/SKILL.md) |
| **repo-pii-audit** | Finn personopplysninger i repo og Git-historikk, og planlegg trygg opprydding. Bruk når du gjør PII-audit eller finner fødselsnummer i testdata (BFG, git-filter-repo). | [`skills/repo-pii-audit/`](../skills/repo-pii-audit/SKILL.md) |
| **rust-development** | Idiomatisk Rust med cargo, clippy, feilhåndtering, async og testing. Bruk når du skriver eller går gjennom Rust-kode. | [`skills/rust-development/`](../skills/rust-development/SKILL.md) |
| **security-owasp** | Bruk når du skriver eller sjekker Kotlin-, Go-, Java- eller Node.js-kode mot OWASP Top 10:2025 (tilgangskontroll, injeksjon, supply chain, feilhåndtering). Ikke for pakkeoppgradering (npm audit, Dependabot) eller sjekk av diff før merge. | [`skills/security-owasp/`](../skills/security-owasp/SKILL.md) |
| **security-review** | Bruk når endringene dine (diff, commit, push, PR) skal sikkerhetssjekkes før merge (pre-merge security check). Ikke for OWASP-mønstre i eksisterende kode (security-owasp) eller kodestil. | [`skills/security-review/`](../skills/security-review/SKILL.md) |
| **security-triage** | Bruk når teamet vil prioritere sikkerhetsfunn i GitHub og Nais for sine repoer og tjenester (security triage). | [`skills/security-triage/`](../skills/security-triage/SKILL.md) |
| **spring-boot-scaffold** | Nytt Spring Boot-prosjekt i Kotlin med Nais-konfigurasjon, Flyway og Nav-mønstre. Bruk når du starter en ny Spring Boot-tjeneste (scaffold Spring Boot app). | [`skills/spring-boot-scaffold/`](../skills/spring-boot-scaffold/SKILL.md) |
| **terse-mode** | Kompakt svarstil som kutter fyllord og beholder teknisk innhold. Bruk når brukeren ber om korte svar (terse, concise, fewer tokens). | [`skills/terse-mode/`](../skills/terse-mode/SKILL.md) |
| **threat-model** | STRIDE-A-trusselmodellering for Nais-tjenester: dataflyt, tillitsgrenser og risiko. Bruk når du lager en trusselmodell (threat model). | [`skills/threat-model/`](../skills/threat-model/SKILL.md) |
| **tokenx-auth** | TokenX i Nais: token exchange og validering via Texas. Bruk når en tjeneste kaller en annen på vegne av en innlogget bruker. Bruk nav-auth for Entra ID, ID-porten og Maskinporten. | [`skills/tokenx-auth/`](../skills/tokenx-auth/SKILL.md) |
| **web-design-reviewer** | Visuell inspeksjon av nettsider som finner og fikser feil i layout, responsivt design og tilgjengelighet. Bruk når du vil sjekke designet eller fikse layouten (design review, UI review). | [`skills/web-design-reviewer/`](../skills/web-design-reviewer/SKILL.md) |
| **workstation-security** | Sjekk og herd din egen macOS-maskin: brannmur, SSH, Git, hemmeligheter og nettverk. Bruk når det gjelder maskinen, ikke koden (workstation security, hardening). | [`skills/workstation-security/`](../skills/workstation-security/SKILL.md) |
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
