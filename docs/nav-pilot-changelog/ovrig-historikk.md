# Øvrig historikk

Tidligere oppføringer om nettappen, spørreundersøkelser, bruksstatistikk og annet arbeid utenfor nav-pilot. Ikke legg til nye oppføringer her.

## 2026-10-14

### Har du svart på nettet, spør ikke nav-pilot igjen

- **`nav-pilot survey` og påminnelsene**: Svarte du på en undersøkelse på ki-utvikling.nav.no, spurte nav-pilot likevel, fordi den bare husket svar gitt i terminalen. Nå spør nav-pilot copilot-cli om du allerede har svart, før den minner deg på undersøkelsen eller viser den. Har du svart, får du ikke spørsmålet igjen. Får ikke nav-pilot kontakt, spør den som før. Prøver du å svare en gang til, får du beskjed om at du allerede har svart.

### Svaret i undersøkelsen forsvinner ikke ved «for mange forespørsler»

- **`nav-pilot survey`**: Hvis copilot-cli svarte «429 for mange forespørsler» da du sendte inn svaret, ble svaret slettet og du fikk beskjed om at det ikke ble lagret. Nå beholder nav-pilot svaret og sender det på nytt etter neste sesjon, på samme måte som ved serverfeil.

## 2026-10-13

### Påstandene i undersøkelsen er én liste

- **`nav-pilot survey`**: Påstandene under «Hvor enig er du i disse påstandene?» kommer fra to spørsmål i q4-2026. Før startet tellingen på nytt, så det så ut som du fikk samme spørsmål to ganger. Nå teller den videre, for eksempel fra «7 av 9» til «8 av 9». Svarene som sendes inn, er de samme som før.

## 2026-10-12

### Forhåndsvis en brukerundersøkelse før den åpner

- **I terminalen**: `nav-pilot survey preview <id>` viser undersøkelsen slik den ligger på main, også før den åpner. Svarene skrives ut og sendes ikke.
- **På nettsiden**: Admins (team copilot) kan åpne `/nav-pilot/undersokelse?forhandsvis=<id>`. Skjemaet sjekker svarene, men sender dem ikke.

### Bedre grafer og innholdsfortegnelse på /modeller

- **Grafen**: Credits-aksen er logaritmisk, og en linje binder sammen innsatsnivåene til hver modell. Du kan filtrere på modell og innsats, og vise de beste avveiningene mellom bestått og pris.
- **Innholdsfortegnelse**: Siden har en fast meny med lenke til hver seksjon og hver måling, og et nytt avsnitt om innsatsnivå. «Median tid» vises som for eksempel «1 min 23 s».

## 2026-08-31

### my-copilot: modellpriser og prisside

- **Prisdata synket etter drift**: `mise run pricing:check` fantes, men sto i ingen workflow, så `model-pricing.ts` drev fra GitHubs publiserte tall uten at noen oppdaget det. GPT-5.6 Sol gikk fra $5,00/$30,00 til $2,00/$10,00, Gemini 3.6 Flash halverte seg, og MAI-Code-1.1-Flash og Gemini 3.7 Flash manglet. Korreksjonen velter to konklusjoner i `docs/modellvalg.md`, som ikke er rettet i samme PR (#486).
- **Daglig drift-workflow**: Kjører daglig og åpner PR med regenerert fil når tallene flytter seg. Den gater bevisst ikke PR-er: priser er tredjepartsdata på GitHubs tidsplan, og en påkrevd sjekk ville gjort deres prisendring til rødt bygg på `main` for den som pushet neste gang (#486).
- **Prissiden åpnet**: `/priser` var lukket ved et uhell. Ruta står ikke i `PRIVATE_PAGE_PATHS`, men manglet også i `autoLoginIgnorePaths` og fikk dermed Wonderwalls auto-login-redirect. Siden er en server-komponent uten datahenting og viser kun GitHubs offentlige modellpriser. Lagt til i navigasjon og `sitemap.ts` med etiketten «Modellpriser» (#495).

## 2026-08-30

### CI: gitleaks blokkerte alle PR-er mot main

- **Modellmanifestet allowlistet på main**: Gitleaks-jobben henter hele historikken, men bruker `.gitleaks.toml` fra branchen som er sjekket ut. Regelen som dekker `cli/nav-pilot/internal/local/models.json` fantes bare på `local-inference` (#483), så alle brancher ut fra `main` så commitene i historikken, manglet regelen og feilet. Regelen er kopiert uendret til `main`. Skanneomfanget er ikke rørt (#489).

## 2026-08-28

### Dokumentasjon: språkvask og komprimering av hele settet

- **20 filer, 1 456 linjer inn og 1 057 ut**: `AGENTS.md`, `ARCHITECTURE.md`, `README.md`, `SECURITY.md`, klientstøttematrisen, alle `docs/README.*` og `docs/agent-harness.md`, `docs/ai-for-arkitekter.md`, `docs/modellvalg.md` og `docs/nav-planning-skills-rfc.md` (#479).
- **G4-baselinen flyttet**: Team eSyfo merget grillmester#63 og ba om at den vurderte baselinen flyttes. Arbeidet avdekket at to ulike ting delte én SHA: baselinen som begge prosjekter differansetester mot, og linjenummer-sitatene i kildekommentarer, som registrerer hva vi faktisk leste da koden ble skrevet og ikke blir usanne av at baselinen beveger seg (#480).

## 2026-07-29

- **Feilsøkingsguiden krasjet**: `/praksis/guide/feilsoking` traff error-boundaryen. `@navikt/ds-react` har `"use client"` i pakkeroten, så `Accordion` er en klientmodul: en server-komponent kan rendre den, men ikke lese felter av den. Samlet med en rettelse av Linux-installasjonen (#402).
- **`v_repository_usage` opprettet og manglende repo-dager backfilt**: Viewet fantes ikke i noen av BigQuery-prosjektene, `/api/v1/copilot/usage/repositories` svarte 500, og Repoer-fanen var nede i to døgn uten at noen alarm gikk (#401).
## 2026-07-26

<a id="copilot-metrics-og-my-copilot-bruk-på-repositoriumsnivå"></a>

### copilot-metrics og my-copilot: bruk på reponivå

- **Inntak av Copilot-bruksmetrikk per repo** (#388), **`v_repository_usage` med personvernundertrykking** (#389), **endpointet `/api/v1/copilot/usage/repositories`** (#390) og **Repoer-fanen i my-copilot** med sorterbar, paginert og søkbar tabell (#391). Designet er beskrevet i #387; designdokumentet ble senere fjernet til fordel for PRD-en (#394).
- **PR review-velocity**: `avg_pull_requests_minutes_to_review` og `avg_pull_requests_review_cycles` fra Copilot usage-API-et, som GitHub la til 7. juli, hentes fram per fase i `totals_by_ai_adoption_phase[]` (#369, oppfølging i #386).

## 2026-07-25

- **Juli-nyheter**: Claude Opus 5 (`claude-opus-5`, lansert 24. juli) med ny artikkel og oppdatert `modellvalg.md` og prisdata. Gemini 2.5 Pro og Gemini 3 Flash utfases 31. juli, med oppdaterte anbefalinger. Seks øvrige julisaker, og kostnadskalkulatoren er fjernet (#385).

## 2026-07-23

- **Fem nye modeller slått på for Nav i GitHub Copilot**: GPT-5.6 Luna, Sol og Terra, Kimi K2.7 Code (første open-weight-modell i Copilot) og Gemini 3.6 Flash. Én nyhetsartikkel per modell, pluss en utviklerguide for hele modellflåten (#379).

## 2026-07-05

- **cplt security-hardening i my-copilot**: Landingsside og config explorer gjenspeiler bubblewrap-isolasjon, tvunget proxy-modus og oppstrøms proxy-kjeding, med norsk nyhetsartikkel. Underveis ble det funnet at config explorer-parseren stille droppet 9 av 53 nøkler (#352).
- **`ci-ok`-port kompatibel med merge queue**: Ingen workflow hadde `merge_group:`-trigger og hovedrulesettet hadde ingen påkrevde sjekker, så køoppføringer ble merget etter fem minutters venting uten å ha kjørt CI mot den mergede kombinasjonen. Én påkrevd sjekk for alle PR-er (#353).
- **gitleaks-skanning innført**: Skanner full git-historikk på push og PR mot main, med pinnet binær og sha256-verifisering i stedet for actionen, som krever betalt lisens for organisasjoner. `.gitleaks.toml` allowlister tre bekreftede falske positive (#348).
- **CodeQL-varsler og Dependabot npm-varsler ryddet** (#349).

## 2026-07-03

### my-copilot og copilot-api: herdingsrunde etter adversarial review

Runden fra 1. til 3. juli ligger som direktecommits uten PR-numre.

- **Tilgangskontroll**: Eierskap håndheves på leseendpoints per bruker, og en router-nivå-test beviser at `/api/v1/` krever auth.
- **Datariktighet**: `GENERATE_DATE_ARRAY` off-by-one og delvis dag i prognosen, PR-median-fallback, `formatMinutes`-overflow, månedslogikk samlet i delte `month-utils`, faktureringsgrafer hentes fra daglig modelltabell, og hull i inntaket av supplerings- og budsjettdata er tettet.
- **Ytelse**: OBO-tokenveksling dedupliseres per request, SAML-identitetsoppslag caches i 10 minutter, `/statistikk` hentes parallelt med Suspense per fane, og bruksfordelingens caching er herdet.
- **Statistikk**: Ukedagsbevisst prognose i graf og backend, «Meg og team» omdøpt til «Team i Nav» med personlig statistikk fjernet, histogram for AI Credits-bruk lagt til, og redundant faktureringsbanner fjernet.
- **nav-pilot**: Uendelig re-exec-løkke ved auto-oppdatering rettet, Claude Sonnet 5 lagt til i modellkatalogene, og oppsettveiviseren spør om auto-launch.

## 2026-06-05

### my-copilot — navigasjon og prising

- La til hash-anchor scrolling ved hard reload (`HashAnchorScroll` i root layout)
- Robust håndtering av ugyldig URL-fragment (fallback når `decodeURIComponent` feiler)
- Synket model-pricing-data (inkludert oppdatert dato og modelliste)

---

## 2026-06-04

### nav-pilot web docs — README-audit og riktig integrasjon

Fjernet README-embedding fra `/nav-pilot/docs` og gjorde i stedet en målrettet innholdsjustering i web docs:

- La til lenke til primær dokumentasjon: `https://ki-utvikling.nav.no/nav-pilot`
- La til lenke til changelog i ressursseksjonen
- Beholdt docs-siden som kuratert dokumentasjon i stedet for å rendere README rått
- Fjernet duplikatinnhold i leseflyten:
  - «Første kommandoer» ble erstattet med pekere til «CLI-referanse»
  - «Livssyklus» ble fjernet fra TOC og erstattet med kort krysslenke til relevante seksjoner

### my-copilot — nav-pilot README inn i web docs

Denne tilnærmingen ble testet og deretter erstattet samme dag med kuratert docs-side (se «README-audit og riktig integrasjon» over).

- Rå README-embedding i docs-side er fjernet

## 2026-04-28

### AI Credits-kalkulator

Ny side på ki-utvikling.nav.no som estimerer månedlig Copilot-kostnad basert på modellvalg og bruksmønster.

---

## 2026-04-22

### `/fleet` og Git worktrees-artikkel

Dokumentasjon om hvordan bruke Copilot `/fleet` med Git worktrees for parallell utvikling.

---

## 2026-04-20

### Adopsjonssiden — 4 nye kategorier og verktøysammenligning

Surfacet 4 manglende skannerkategorier og lagt til verktøysammenligningsgraf:

- **BQ-views** — 4 nye kolonner i `v_adoption_summary`, `v_team_adoption`; 2 nye UNION ALL-seksjoner i `v_customization_details`
- **Nye kategorier**: copilot_setup_steps, agentic_workflows, agents_skills, nav_pilot_state
- **Gruppert CustomizationTypeChart** — delt i Copilot/Agentic/nav-pilot-seksjoner med filtrering av tomme grupper
- **Ny ToolComparisonChart** — Copilot vs Cursor vs Claude vs Windsurf sammenligning
- **TopCustomizationsChart** — 2 nye kategorier med automatisk filtrering av tomme kort

---

