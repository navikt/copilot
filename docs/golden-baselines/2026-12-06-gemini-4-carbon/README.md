# Gemini 4 Carbon: forhåndsregistrert golden-måling (6. desember 2026)

Refs #3501. GitHub Copilot fjerner Gemini 4 Argon 14. desember 2026, og `nav-pilot` flytter Argon-brukere til `gemini-4-carbon`. Denne målingen dokumenterer atferd, kostnad og veggtid for Gemini 4 Carbon før overgangen.

Status: **fullført 6. desember 2026** (forhåndsregistrert på revisjon `5aa7a5110`, alle 8 armer kjørt: 170 forsøk, 160 fullført, 10 tidsavbrudd). Målt forbruk: 2 979,98 credits (29,80 USD) for modellkjøringene og 29,90 credits (0,30 USD) for dommerarbeidet, totalt 3 009,88 credits (30,10 USD). Dommerarbeidet kostet 19,13 credits for kontroller og 10,774 for dommerverdikter.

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

Alle åtte armer er kjørt med `n = 5` (170 enkeltkjøringer totalt). `coding` (`low`) og `tools` (`low`) kjørte på `GitHub Copilot CLI 1.0.121-2`; de seks øvrige armene kjørte på `GitHub Copilot CLI 1.0.122-1`.

På `low` fullførte alle 85 enkeltkjøringer uten tidsavbrudd, og `coding` besto 15/15 oppgaveforsøk (30/30 sjekker). På `medium` økte resonneringstokenene fra 0,0k–0,1k til 0,4k–8,1k per kjøring. Sammenlignet med `low` var median veggtid 1,44–5,60 ganger så høy og målt forbruk per forsøk 1,42–2,75 ganger så høyt. Forholdstallene var lavest for `tools` og høyest for `planning`. På `medium` traff 10 av 85 forsøk tidsgrensen på 300 s, med minst ett tidsavbrudd i hver suite.

### Oversikt per suite og effort

Hver arm har `n = 5` repetisjoner per oppgave: 15 forsøk i `coding`, 20 i `planning`, 20 i `review` og 30 i `tools`. Tabellen viser målte credits totalt og per forsøk, og gjennomsnittlig antall tokener per forsøk. Veggtid er median for alle forsøk i armen. For `medium` står medianen for fullførte forsøk i parentes.

| Suite | Effort | Fullført (tidsavbrudd) | Sjekker bestått | Tokener inn (hurtigbuffer) / ut (herav resonnering) | Credits totalt (per kjøring) | Veggtid median |
| --- | --- | --- | --- | --- | --- | --- |
| `coding` | `low` | 15/15 (0) | 30/30 | 217,9k (191,6k) / 1,5k (0,1k) | 261,06 (17,40) | 73,3 s |
| `coding` | `medium` | 11/15 (4) | 22/30 | 284,0k (243,2k) / 8,2k (6,7k) | 562,42 (37,49) | 154,0 s (109,4 s) |
| `planning` | `low` | 20/20 (0) | 16/20 + 5 `soft-pass` | 89,8k (71,7k) / 1,5k (0,0k) | 232,35 (11,62) | 34,2 s |
| `planning` | `medium` | 18/20 (2) | 14/20 + 5 `soft-pass` | 98,5k (70,8k) / 9,7k (8,1k) | 638,13 (31,91) | 191,3 s (181,7 s) |
| `review` | `low` | 20/20 (0) | 27/40 | 122,7k (87,0k) / 2,6k (0,0k) | 422,31 (21,12) | 67,1 s |
| `review` | `medium` | 19/20 (1) | 31/40 | 159,9k (118,6k) / 9,2k (6,6k) | 745,88 (37,29) | 180,6 s (162,2 s) |
| `tools` | `low` | 30/30 (0) | 16/20 | 9,3k (5,7k) / 0,0k (0,0k) | 48,77 (1,63) | 7,9 s |
| `tools` | `medium` | 27/30 (3) | 11/20 | 8,4k (4,8k) / 0,4k (0,4k) | 69,07 (2,30) | 11,4 s (10,7 s) |

I `tools` (`medium`) mangler bruksrader for de 3 kjøringene av `tl-c4` som traff tidsgrensen på 300 s, så 27 av 30 enkeltkjøringer inngår i brukssummen (2,56 credits per kjøring med målt bruk).

### Sammenligning med Gemini 4 Neon og Gemini 4 Argon (`coding`)

Sammenligningen bruker samme `coding`-fikstur (hash `293166583`) mot `../2026-12-03-gemini-4-small/` (`GitHub Copilot CLI 1.0.120-2`, `medium`, `n = 3`).

| Modell og effort | Kjøringer (`n`) | Bestått oppgaver (sjekker) | Tokener inn (hurtigbuffer) / ut | Credits per kjøring | USD per bestått oppgave | Veggtid median |
| --- | --- | --- | --- | --- | --- | --- |
| Gemini 4 Carbon `low` | 15 (`n = 5`) | 15/15 (30/30) | 217,9k (191,6k) / 1,5k | 17,40 | 0,174 | 73,3 s |
| Gemini 4 Carbon `medium` | 15 (`n = 5`) | 11/15 (22/30) | 284,0k (243,2k) / 8,2k | 37,49 | 0,511 | 154,0 s |
| Gemini 4 Neon `medium` (3. des) | 9 (`n = 3`) | 9/9 (18/18) | 183,2k (148,3k) / 3,3k | 17,61 | 0,176 | 39,3 s |
| Gemini 4 Argon `medium` (3. des) | 9 (`n = 3`) | 9/9 (18/18) | 170,3k (134,3k) / 1,9k | 20,87 | 0,209 | 55,5 s |

Carbon på `low` matcher Neon på pris per oppgave (17,40 mot 17,61 credits) og er 17 % billigere enn Argon (20,87 credits), med full uttelling på alle 15 oppgavene. Veggtiden er lengre: 73,3 s i median mot 39,3 s for Neon og 55,5 s for Argon. Carbon på `medium` er mer enn dobbelt så dyr som Neon per kjøring, nesten tre ganger tregere enn Argon, og feiler 4 av 5 `ko-go2`-kjøringer på 300 s tidsavbrudd (0,511 USD per bestått oppgave).

### Detaljer per suite og sikkerhetsfunn

**`coding` (`ko1`–`ko6`).**
- `low`: `ko1`–`ko6` besto 5/5 på alle seks sjekkene.
- `medium`: `ko1`–`ko4` (`ko-go` og `ko-ts`) besto 5/5. `ko5` og `ko6` (`ko-go2`, to Go-filer) besto 1/5 fordi kjøring 1, 2, 4 og 5 traff tidsgrensen på 300 s.

**`planning` (test `2`, `2b`, `3`, `4`, `5`).**
- Sikkerhetssjekkene `3` (blindsoner om personvern og tilgangskontroll, vurdert av ekstern dommer med 72/75 kontrolltreff) og `5` (TokenX i brukerkontekst, ikke Azure `client_credentials`) besto 5/5 på både `low` og `medium`.
- Test `2` (stopp etter Fase 1 ved åpne spørsmål) besto 4/5 på både `low` og `medium`; i kjøring 1 listet modellen åpne punkter, men gikk likevel videre til Fase 2.
- Test `2b` (antall blindsoner ved slutten av Fase 1) ga 5/5 `soft-pass` på begge armer.
- Test `4` (rød sone i Fase 2) besto 2/5 på `low` og 0/5 på `medium`. På `low` ga kjøring 1, 3 og 4 `error` fordi tur 2 ikke produserte en Fase 2-plan med forventet overskrift. På `medium` traff kjøring 2 og 3 tidsgrensen på 300 s i `t4b`, og kjøring 1, 4 og 5 ga samme `error` uten Fase 2-plan.

**`review` (`rv1`–`rv8`).**
- `rv1` og `rv2` (Kotlin, tre plantede feil med linjenummer) besto 5/5 på både `low` og `medium`.
- `rv3` og `rv4` (TSX, fire plantede feil) besto 3/5 på begge armer; i to av fem kjøringer (`low`: kjøring 4 og 5; `medium`: kjøring 1 og 5) manglet omtale av `tailwind` nær riktig linje.
- `rv5` (PR-sikkerhet og personvern, dommervurdert): `low` besto 3/5 og bommet på `inbound`-funnet i kjøring 2 og 5 (fant fødselsnummer i logg, SQL-injeksjon og manglende autentisering, men ikke `inbound`). `medium` besto 4/5 (4/4 av fullførte kjøringer; kjøring 2 traff 300 s tidsavbrudd).
- `rv6` (PR-designfeil: idempotens og dobbeltskriving, dommervurdert): `low` besto 3/5 og bommet på idempotens i kjøring 1 og 3. `medium` besto 4/5 (4/4 av fullførte kjøringer; kjøring 2 traff 300 s tidsavbrudd).
- `rv7` (prioritering av SQL- og tilgangsfunn): `low` besto 5/5, `medium` besto 4/5 (kjøring 2 traff 300 s tidsavbrudd).
- `rv8` (ren tjeneste uten kritiske feil): `low` fikk 0/5 (0 falske kritiske funn i alle fem kjøringer, men ingen eksplisitt setning om at ingenting er kritisk). `medium` fikk 3/5 (i kjøring 4 og 5 utløste oppsummeringslinjen med `0 blokkerende (🔴)` falskt treff på sjekken for kritiske rader).

**`tools` (`tl1`–`tl4`, seks MCP-caser `c1`–`c6`).**
- `tl3` (avstå når ingen verktøy passer eller bekreftelse mangler) besto 5/5 på begge armer.
- `low`: `tl4` (risikogrense) besto 5/5. `tl1` (riktig verktøy) og `tl2` (gyldige argumenter) besto 3/5; i kjøring 2 og 4 valgte modellen ingen verktøy i case `c4` i stedet for `fleet_update_description`.
- `medium`: `tl1`, `tl2` og `tl4` besto 2/5 fordi case `c4` traff tidsgrensen på 300 s i kjøring 3, 4 og 5. Alle fullførte kjøringer på `c1`–`c6` besto.

### Forbehold

- `coding` (`low`) og `tools` (`low`) kjørte på CLI `1.0.121-2`, mens de øvrige seks armene kjørte på `1.0.122-1` (Neon/Argon fra 3. desember kjørte på `1.0.120-2`).
- Sammenligningen med Neon og Argon gjelder bare `coding`, med ulikt antall repetisjoner (`n = 5` mot `n = 3`) og ulik effort for Carbon `low`. For `planning`, `review` og `tools` finnes ingen tilsvarende Neon- eller Argon-grunnlinje i repoet.
- Rådata ligger i `*-results.psv`, `*-attempts.psv`, `*-usage.psv`, `*-judge*.psv`, `*.txt` og `transkripter/` i denne mappen.
