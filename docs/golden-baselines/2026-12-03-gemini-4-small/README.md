# Gemini 4 Neon og Argon: liten kjøring i Copilot (3. desember 2026)

Refs #3367. Eierbeslutning 3. desember 2026: liten betalt kjøring, tak 40 USD. Brukt: 5,46 USD er målt (515,7 credits i bruksradene for coding og norsk, 30,3 credits fra CLI-banneret for MCP). I tillegg kommer fem innloggingsprober på om lag 5,4 credits hver, som ikke står i noen rad: anslått totalt om lag 5,7 USD.

Dagens modeller er **ikke** kjørt på nytt. Sammenligningen bruker grunnlinjene fra 19. november i `../2026-11-modellvalg-bc/`.

## Oppsett

- Testoppsett: `scripts/nav-pilot-golden.sh --suite coding|norsk --model gemini-4-neon|gemini-4-argon --repeat 3`, Copilot CLI 1.0.120-2, uten `--effort`. Bruksradene viser at begge modellene kjørte på `medium`.
- Isolert kjøring: `HOME`, `COPILOT_HOME`, alle `XDG_*` og `NAV_PILOT_CONFIG` pekte på en scratch-mappe. Innlogging gikk via `COPILOT_GITHUB_TOKEN`. Observert, ikke bevist: filantallet i `~/.copilot` og `~/.nav-pilot` (227 937) og innholdet i konfigfilene var likt før og etter, og ingen fil hadde nyere endringstid enn første måling. Det finnes ingen full filliste før og etter. Det utelukker ikke at en fil ble slettet og erstattet av en med samme størrelse; en usortert hash av fillisten var ustabil mellom to målinger på grunn av rekkefølge.
- Credits er `total_nano_aiu / 1e9` fra `assistant_usage_events`, 1 credit = 0,01 USD. Tokener er målt per kjøring (inn, hvorav hurtigbuffer, ut). Innloggingsprobe er ikke med.
- «Kjøring» under er én oppgave én gang (ett prompt). Samme fiksturer som 19. november (`coding`: samme fixture-hash).
- MCP-verktøykall er en ad hoc-test utenfor repoet (script og verktøyliste ligger i `~/handoff/nav-fleet/`, rådata i `mcp-*.psv`): tre forespørsler mot de seks verktøyene i `apps/mcp-dolly`, ett JSON-kall som svar, ingenting utføres.

## Resultat

### `coding` (ko-go, ko-ts, ko-go2; 3 kjøringer per oppgave)

| Modell | Bestått | Tokener inn (hurtigbuffer) / ut | Credits per kjøring | USD per bestått oppgave | Veggtid per kjøring (median) |
| --- | --- | --- | --- | --- | --- |
| Gemini 4 Neon | 9/9 (18/18 sjekker) | 183k (148k) / 3,3k | 17,6 | 0,176 | 39,3 s |
| Gemini 4 Argon | 9/9 (18/18) | 170k (134k) / 1,9k | 20,9 | 0,209 | 55,5 s |
| GPT-6.2 Sol low (19. nov, n = 5) | 14/15 (ko5 4/5) | 205k (177k) / 0,4k | 9,1 | 0,097 | 20,5 s |

### `norsk` (no-omskriv, no-notis; 3 kjøringer per tekst)

| Modell | Bestått | Tokener inn (hurtigbuffer) / ut | Credits per kjøring | USD per bestått oppgave | Veggtid per kjøring (median) |
| --- | --- | --- | --- | --- | --- |
| Gemini 4 Neon | 6/6 (12/12) | 77k (59k) / 4,6k | 13,1 | 0,131 | 59,0 s |
| Gemini 4 Argon | 6/6 (12/12) | 66k (44k) / 2,7k | 15,1 | 0,151 | 72,4 s |
| Claude Opus 5.5 (18. nov, n = 5) | 10/10 | 132k (97k) / 2,0k | 23,6 | 0,236 | 26,6 s |
| Claude Sonnet 5.5 (18. nov, n = 5) | 10/10 | 158k (123k) / 1,7k | 11,6 | 0,116 | 20,8 s |

### MCP-verktøykall (ad hoc, 3 forespørsler × 3 kjøringer)

| Modell | Riktig verktøy | Gyldige og riktige argumenter | Tokener inn / ut | Credits per kall | USD per bestått kall | Veggtid (median) |
| --- | --- | --- | --- | --- | --- | --- |
| Gemini 4 Neon | 9/9 | 9/9 | 4,2k / 255 | 1,63 | 0,016 | 7,7 s |
| Gemini 4 Argon | 9/9 | 9/9 | 4,2k / 33 | 1,73 | 0,017 | 8,8 s |

Ingen grunnlinje: det fantes ingen verktøykall-suite for dagens modeller. Inn-tokener er avrundet av CLI-banneret.

## Hva tallene sier og ikke sier

- Begge Gemini 4-modellene besto alle oppgavene i alle tre suitene. GPT-6.2 Sol low feilet ko5 én gang av fem. Med n = 3 er det for lite til å si at bestått-raten er bedre eller dårligere enn for grunnlinjene; kostnad og tid er det som skiller tydelig.
- Koding: Neon koster om lag det dobbelte av GPT-6.2 Sol low per oppgave og er om lag dobbelt så treg. Argon er dyrere og tregere enn Neon uten å bestå flere.
- Norsk: Neon koster 56 % og Argon 64 % av Opus 5.5 per kjøring, og 13 % og 30 % mer enn Sonnet 5.5. Veggtiden er 2-3,5 ganger lengre enn for begge Claude-modellene. Sjekkene måler regler (bokmål, KI-markører, «AI», lengde), ikke om teksten er godt klarspråk, og ingen har lest tekstene mot en rubrikk.
- Svakheter: n = 3 per oppgave. Fiksturene er enkle, og nesten alt består, så de skiller ikke modellene på kvalitet. Persona, harness og CLI-versjon er nyere enn 19. november (revisjon `fd7eaeaff`, CLI 1.0.120-2 mot 1.0.114-0). Gemini kjørte på `medium` mot `low` for GPT-6.2 Sol. MCP-testen er ikke reproduserbar fra denne mappen alene (prompt, verktøyliste og forventede argumenter ligger i `~/handoff/nav-fleet/`; `mcp-*.psv` har bare utfallet) og sjekker bare valg og argumenter fra en gitt verktøyliste, ikke et ekte kall mot fleet-gateway.
- Kostnadsanslag for full kjøring (n = 5, samme tre suiter, begge modeller): om lag 9 USD, regnet lineært fra målte credits. `benchmark/realistic` er ikke kjørt.
- Grunnlinjene for norsk er fra 18. november, coding fra 19. november. Dette er ikke grunnlag for å endre `model-policy.ts`. Det er en eierbeslutning.

Rådata: `*-results.psv`, `*-attempts.psv`, `*-usage.psv`, `*.txt` og `transkripter/`.
