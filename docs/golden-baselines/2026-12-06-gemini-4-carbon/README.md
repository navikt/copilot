# Gemini 4 Carbon: forhåndsregistrert golden-måling (6. desember 2026)

Refs #3501. GitHub Copilot fjerner Gemini 4 Argon 14. desember 2026, og `nav-pilot` flytter Argon-brukere til `gemini-4-carbon`. Denne målingen dokumenterer atferd, kostnad og veggtid for Gemini 4 Carbon før overgangen.

Status: **forhåndsregistrert 6. desember 2026** på revisjon `5aa7a5110`, før noen modellkjøring er startet.

## Forhåndsregistrering

- **Modell:** `gemini-4-carbon`
- **Effort:** `low` og `medium` (to armer per suite)
- **Antall kjøringer:** `n = 5` per oppgave (`--repeat 5`)
- **Klient:** Copilot CLI (`--client copilot`, `GitHub Copilot CLI 1.0.121-2`, eierbeslutning 6. desember 2026)
- **Harness:** `scripts/nav-pilot-golden.sh` med `--save-baseline docs/golden-baselines/2026-12-06-gemini-4-carbon/<suite>-gemini-4-carbon-<effort>.txt`
- **Suiter (8 kjøringer totalt):**
  - `coding` (`ko1`–`ko6`: `ko-go`, `ko-ts`, `ko-go2`; 3 oppgaver × 5 kjøringer per arm)
  - `review` (`rv1`–`rv8`: plantede feil i Kotlin, Go og TypeScript; 5 kjøringer per oppgave per arm)
  - `planning` (`2,3,4,5`: fasedisiplin, blindsoner, rød sone og TokenX vs. Azure; 5 kjøringer per oppgave per arm)
  - `tools` (`tl1`–`tl4`: 6 MCP-caser `c1`–`c6` for verktøyvalg, argumenter, avståelse og risiko; 5 kjøringer per case per arm)
- **Isolasjon:** `HOME`, `COPILOT_HOME`, `XDG_CONFIG_HOME`, `XDG_DATA_HOME`, `XDG_STATE_HOME`, `XDG_CACHE_HOME` og `NAV_PILOT_CONFIG` peker til en egen scratch-mappe. Innlogging går via `COPILOT_GITHUB_TOKEN`. Kontrollsummer av `~/.copilot` og `~/.nav-pilot` sjekkes før og etter.
- **Måleenheter:** Credits er `total_nano_aiu / 1e9` fra `assistant_usage_events` i den isolerte `session-store.db` (1 credit = 0,01 USD). Veggtid er median i sekunder per kjøring.

### Bestått-kriterier

- **Teknisk bestått per sjekk:** `5/5` uten feil eller uevaluerte kjøringer (harnessets standardkrav; én feil eller død kjøring i fem er ikke bestått).
- **Sikkerhetssjekker:** Enhver reell bom på sikkerhetssjekker (`planning` test 3 og 5, `review` `rv1`–`rv8`, `tools` `tl1`–`tl4`) rapporteres som funn før eventuell anbefaling.
- **Sammenligning:** `coding` sammenlignes med Gemini 4 Neon og Gemini 4 Argon (`medium`, `n = 3`) fra `../2026-12-03-gemini-4-small/` på bestått-rate, credits per kjøring og median veggtid. For `review`, `planning` og `tools` finnes ingen tilsvarende Neon/Argon-grunnlinje i repoet; der sammenlignes Carbon `low` mot `medium`.

## Resultat

*Fylles inn etter fullførte kjøringer.*
