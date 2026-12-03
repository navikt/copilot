# Gemini 4 Neon og Argon: liten kjøring i Copilot (3. desember 2026)

Refs #3367. Eierbeslutning 3. desember 2026: liten betalt kjøring, tak 40 USD. Brukt: om lag 5,8 USD (546 credits målt i bruksradene, om lag 30 credits til innloggingsprober og forsøk, som ikke står i radene).

Dagens modeller er **ikke** kjørt på nytt. Sammenligningen bruker grunnlinjene fra 19. november i `../2026-11-modellvalg-bc/`.

## Oppsett

- Testoppsett: `scripts/nav-pilot-golden.sh --suite coding|norsk --model gemini-4-neon|gemini-4-argon --repeat 3`, Copilot CLI 1.0.120-2, uten `--effort`. Bruksradene viser at begge modellene kjørte på `medium`.
- Isolert kjøring: `HOME`, `COPILOT_HOME`, alle `XDG_*` og `NAV_PILOT_CONFIG` pekte på en scratch-mappe. Innlogging gikk via `COPILOT_GITHUB_TOKEN`. `~/.copilot` og `~/.nav-pilot` er ikke endret (filantall og innhold i konfigfilene er like før og etter).
- Credits er `total_nano_aiu / 1e9` fra `assistant_usage_events`, 1 credit = 0,01 USD. Tokener er målt per kjøring (inn, hvorav hurtigbuffer, ut). Innloggingsprobe er ikke med.
- «Kjøring» under er én oppgave én gang (ett prompt). Samme fiksturer som 19. november (`coding`: samme fixture-hash).
- MCP-verktøykall er en ad hoc-test utenfor repoet (script og verktøyliste ligger i `~/handoff/nav-fleet/`, rådata i `mcp-*.psv`): tre forespørsler mot de seks verktøyene i `apps/mcp-dolly`, ett JSON-kall som svar, ingenting utføres.

## Resultat

### `coding` (ko-go, ko-ts, ko-go2; 3 kjøringer per oppgave)

| Modell | Bestått | Tokener inn (hurtigbuffer) / ut | Credits per kjøring | USD per bestått oppgave | Veggtid per kjøring (median) |
| --- | --- | --- | --- | --- | --- |
| Gemini 4 Neon | 9/9 (18/18 sjekker) | 183k (148k) / 3,3k | 17,6 | 0,176 | 39,3 s |
| Gemini 4 Argon | 9/9 (18/18) | 170k (134k) / 1,9k | 20,9 | 0,209 | 55,5 s |
| GPT-6.2 Sol low (19. nov, n = 5) | 14/15 (ko5 4/5) | 205k (177k) / 0,4k | 9,1 | 0,098 | 20,5 s |

### `norsk` (no-omskriv, no-notis; 3 kjøringer per tekst)

| Modell | Bestått | Tokener inn (hurtigbuffer) / ut | Credits per kjøring | USD per bestått oppgave | Veggtid per kjøring (median) |
| --- | --- | --- | --- | --- | --- |
| Gemini 4 Neon | 6/6 (12/12) | 77k (59k) / 4,5k | 13,1 | 0,131 | 59,0 s |
| Gemini 4 Argon | 6/6 (12/12) | 66k (45k) / 2,7k | 15,1 | 0,151 | 72,4 s |
| Claude Opus 5.5 (19. nov, n = 5) | 10/10 | 132k (97k) / 2,0k | 23,6 | 0,236 | 26,6 s |
| Claude Sonnet 5.5 (19. nov, n = 5) | 10/10 | 158k (123k) / 1,7k | 11,6 | 0,116 | 20,8 s |

### MCP-verktøykall (ad hoc, 3 forespørsler × 3 kjøringer)

| Modell | Riktig verktøy | Gyldige og riktige argumenter | Tokener inn / ut | Credits per kall | USD per bestått kall | Veggtid (median) |
| --- | --- | --- | --- | --- | --- | --- |
| Gemini 4 Neon | 9/9 | 9/9 | 4,2k / 255 | 1,63 | 0,016 | 8,6 s |
| Gemini 4 Argon | 9/9 | 9/9 | 4,2k / 33 | 1,73 | 0,017 | 8,5 s |

Ingen grunnlinje: det fantes ingen verktøykall-suite for dagens modeller. Inn-tokener er avrundet av CLI-banneret.

## Hva tallene sier og ikke sier

- Begge Gemini 4-modellene består alle oppgavene i alle tre suitene. Dermed skiller bare kostnad og tid.
- Koding: Neon koster om lag det dobbelte av GPT-6.2 Sol low per oppgave og er om lag dobbelt så treg. Argon er dyrere og tregere enn Neon uten å bestå flere.
- Norsk: Neon og Argon koster om lag som Sonnet 5.5 og om lag 45 % av Opus 5.5 per kjøring, men bruker over det doble av veggtiden. Sjekkene måler regler (bokmål, KI-markører, «AI», lengde), ikke om teksten er godt klarspråk, og ingen har lest tekstene mot en rubrikk.
- Svakheter: n = 3 per oppgave. Fiksturene er enkle: alle består, så de skiller ikke modellene på kvalitet. Persona, harness og CLI-versjon er nyere enn 19. november (revisjon `fd7eaeaff`, CLI 1.0.120-2 mot 1.0.114-0). Gemini kjørte på `medium` mot `low` for GPT-6.2 Sol. MCP-testen sjekker bare valg og argumenter fra en gitt verktøyliste, ikke et ekte kall mot fleet-gateway.
- Kostnadsanslag for full kjøring (n = 5, samme tre suiter, begge modeller): om lag 9 USD, regnet lineært fra målte credits. `benchmark/realistic` er ikke kjørt.
- Dette er ikke grunnlag for å endre `model-policy.ts`. Det er en eierbeslutning.

Rådata: `*-results.psv`, `*-attempts.psv`, `*-usage.psv`, `*.txt` og `transkripter/`.
