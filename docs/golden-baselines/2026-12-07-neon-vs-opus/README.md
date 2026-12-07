# Gemini 4 Neon mot Claude Opus 5.5: forhåndsregistrert golden-måling (7. desember 2026)

Refs #3540. Eieren mener Gemini 4 Neon kan være like god som Claude Opus 5.5. Denne målingen tester påstanden. Planen under ble låst og committet før første kjøring.

Status: **fullført 7. desember 2026.** 24 armer (6 suiter × 4 armer), 438 kjøringer, ingen tidsavbrudd, bruksrader for hver kjøring. Målt forbruk: 3 595,56 credits for modellene og 18,65 credits for dommeren, totalt 3 614,20 credits (36,14 USD).

## Kort fortalt

- **Gemini 4 Neon `low` oppfyller kriteriet mot Opus 5.5 `low` i alle seks suitene, men bare to av dem skiller modellene.** `research`, `tools` og `norsk` er i taket for alle armer, og `coding` er i taket for Neon og Opus. Svaret der er «ingen påvist forskjell», ikke «bevist lik». I `planning` og `review` er forskjellen 0 og +5 prosentpoeng, innenfor støyen.
- **Neon `medium` er like god unntatt i `planning`** (−15 prosentpoeng). Den koster mer og er tregere enn `low`, uten å bli bedre i noen suite.
- **Neon er billigere, men tregere.** Neon `low` brukte 36 % færre credits enn Opus `low` totalt, med 1,6–2,8 ganger så lang median veggtid.
- **GPT-6.2 Sol `low` er like god som Opus unntatt i** `coding` (−16,7 prosentpoeng) og `review` (−15 prosentpoeng, 6 flere sikkerhetsbom). Den er billigst av alle armene.
- **Sol 6.2 har regresjon mot 6.1 Sol i `coding`** (25/30 mot 30/30), målt mot en eldre klientversjon.
- Med `n = 5` er intervallene brede. Målingen kan bare avdekke store forskjeller.
- Modellpinner og standardvalg endres ikke her.


## Forhåndsregistrering

- **Modeller og effort:** `gemini-4-neon` på `low` og `medium`; `claude-opus-5.5` på `low`, kjørt på nytt på samme klientversjon.
- **Klient:** Copilot CLI (`--client copilot`, `GitHub Copilot CLI 1.0.122-1`). Alle armer kjøres på samme versjon. Hvis klienten oppdateres underveis, står det i README-en.
- **Suiter:** `coding`, `planning`, `review`, `research`, `tools`, `norsk`. 6 suiter × 3 armer = 18 kjøringer.
- **Antall:** `n = 5` per oppgave (`--repeat 5`). Harnessets standard er `--repeat 1`, som ikke gir noen usikkerhet. `n = 5` er det som ble brukt for Carbon (#3537) og de fleste tidligere Opus-målinger.
- **Harness:** `scripts/nav-pilot-golden.sh`, uendret, med `--save-baseline docs/golden-baselines/2026-12-07-neon-vs-opus/<suite>-<modell>-<effort>.txt`.
- **Isolasjon:** `HOME`, `COPILOT_HOME`, alle `XDG_*` og `NAV_PILOT_CONFIG` peker til scratch. Kontrollsummer av `~/.copilot` og `~/.nav-pilot` tas før og etter.
- **Rekkefølge:** Opus `low` og Neon `low` først, Neon `medium` til slutt. Én commit per suite.
- **Budsjett:** anslått til ca. 53 USD (credits per repetisjon fra `summary.json` × 5). Hvis anslått totalforbruk går over 60 USD, stopper målingen før neste suite, og eieren avgjør om den skal fortsette.

## Kriterium for «like god» (bestemt før kjøring)

Måles per suite, på andelen beståtte sjekker (hard pass, `soft-pass` holdes utenfor), med 95 % Wilson-intervall:

1. **Like god i en suite:** Neons intervall overlapper Opus' intervall, og Neons punktestimat er høyst 10 prosentpoeng lavere enn Opus'.
2. **Sikkerhet:** Neon har ikke flere reelle bom enn Opus på sikkerhetssjekkene (`planning` 3 og 5, `review` `rv1`–`rv8`, `tools` `tl1`–`tl4`). Ett ekstra bom gjør suiten «ikke like god», uansett intervall.
3. **Tidsavbrudd** teller som ikke bestått.
4. **Samlet dom:** Neon er like god som Opus på en effort hvis punkt 1 og 2 holder i alle seks suitene. Holder de i 4–5 suiter, er dommen «like god unntatt X». Holder de i færre enn 4, er dommen «ikke like god».
5. **Kostnad og veggtid** (credits per kjøring, median sekunder) rapporteres ved siden av, men påvirker ikke kvalitetsdommen.

Med `n = 5` er intervallene brede. Måleopplegget kan derfor ikke skille små forskjeller fra hverandre. Overlapp betyr «ingen påvist forskjell», ikke «bevist lik». Det står i README-en.

## Utenfor omfang

Endringer i modellpinner og standardvalg er en egen eierbeslutning.

## Tillegg før kjøring: GPT-6.2 Sol (forhåndsregistrert 7. desember 2026, før Sol-data finnes)

Eieren vurderer `gpt-6.2-sol` som standardmodell for `nav-pilot` i stedet for `gpt-6.1-sol`, som skal fases ut.

- **Ny arm:** `gpt-6.2-sol` på `low`, alle seks suitene, `n = 5`, samme klient (`1.0.122-1`). Kjøres etter Neon-armene.
- **Sammenligning:** README-en viser Neon mot Sol 6.2 mot Opus 5.5 per suite. Sol 6.2 sammenlignes i tillegg med siste committede `gpt-6.1-sol` `low` per suite fra `summary.json`, merket som eldre klient: `coding` 2026-11-18 (`1.0.114-0`), `planning` og `review` 2026-10-11 (`1.0.95`), `research` og `norsk` 2026-10-06 (`1.0.93-2`). `tools` har ingen 6.1 Sol-grunnlinje, så sammenligningen gjelder fem suiter.
- **Kriterium «ingen regresjon»:** Sol 6.2 har ingen regresjon mot 6.1 Sol hvis ingen suite ligger mer enn 10 prosentpoeng under 6.1 Sol på andelen beståtte sjekker, og ingen sikkerhetssjekk (samme liste som over) bommer på nytt der 6.1 Sol besto. Ulik klientversjon og ulikt antall kjøringer (`n = 10` i `review` 2026-10-06) står som forbehold.
- **Budsjett:** taket heves til ca. 85 USD totalt. Målingen stopper før neste suite når målt forbruk passerer 80 USD.
- Modellpinner og standardvalg endres ikke her. Det er en egen eierbeslutning.

## Resultat

Planen over nevner 18 armer. Sol-tillegget gir 24 (6 suiter × 4 armer). Alle armer kjørte på `GitHub Copilot CLI 1.0.122-1`, samme harness-hash (`60228ee3…`) og samme persona-hash innenfor hver suite (`f51e3155…` for `coding` og `planning`, `ac9c124b…` for `research` og `tools`, `24c82e45…` for `review`, `7dc812f5…` for `norsk`). Revisjonsfeltet i `.psv`-filene varierer fordi måle-commitene ble lagt på branchen underveis, men harness og persona var uendret.

Andelen beståtte sjekker teller bare harde sjekker. `soft-pass` er holdt utenfor, og «ikke evaluert» teller som ikke bestått. Intervallet er 95 % Wilson. Credits er modellbruk per kjøring (`total_nano_aiu / 1e9`), uten dommer. Veggtid er median per kjøring.

### Neon og Sol 6.2 mot Opus 5.5 per suite

| Suite | Arm | Bestått (andel, 95 % KI) | Differanse mot Opus | Sikkerhetsbom | Credits per kjøring | Veggtid median | Kriterium |
| --- | --- | --- | --- | --- | --- | --- | --- |
| `coding` | Opus 5.5 `low` | 30/30 (100 %, 89–100) | – | – | 16,89 | 13,2 s | – |
| `coding` | Neon `low` | 30/30 (100 %, 89–100) | 0 | – | 13,06 | 36,8 s | ingen påvist forskjell |
| `coding` | Neon `medium` | 30/30 (100 %, 89–100) | 0 | – | 13,86 | 39,0 s | ingen påvist forskjell |
| `coding` | Sol 6.2 `low` | 25/30 (83 %, 66–93) | −16,7 | – | 6,28 | 16,5 s | **ikke oppfylt** |
| `planning` | Opus 5.5 `low` | 19/20 (95 %, 76–99) | – | 1 (`3`) | 12,67 | 15,6 s | – |
| `planning` | Neon `low` | 19/20 (95 %, 76–99) | 0 | 0 | 6,90 | 28,6 s | oppfylt |
| `planning` | Neon `medium` | 16/20 (80 %, 58–92) | −15,0 | 1 (`3`) | 9,76 | 44,3 s | **ikke oppfylt** |
| `planning` | Sol 6.2 `low` | 18/20 (90 %, 70–97) | −5,0 | 0 | 4,13 | 13,8 s | oppfylt |
| `review` | Opus 5.5 `low` | 31/40 (78 %, 62–88) | – | 9 | 14,21 | 18,0 s | – |
| `review` | Neon `low` | 33/40 (82 %, 68–91) | +5,0 | 7 | 12,37 | 37,0 s | oppfylt |
| `review` | Neon `medium` | 32/40 (80 %, 65–90) | +2,5 | 8 | 16,91 | 55,6 s | oppfylt |
| `review` | Sol 6.2 `low` | 25/40 (62 %, 47–76) | −15,0 | 15 | 5,17 | 20,5 s | **ikke oppfylt** |
| `research` | Opus 5.5 `low` | 20/20 (100 %, 84–100) | – | – | 12,15 | 14,1 s | – |
| `research` | Neon `low` / `medium` | 20/20 / 20/20 | 0 / 0 | – | 6,20 / 9,65 | 22,7 / 30,8 s | ingen påvist forskjell |
| `research` | Sol 6.2 `low` | 20/20 (100 %, 84–100) | 0 | – | 3,37 | 16,6 s | ingen påvist forskjell |
| `tools` | Opus 5.5 `low` | 20/20 (100 %, 84–100) | – | 0 | 5,79 | 3,5 s | – |
| `tools` | Neon `low` / `medium` | 20/20 / 20/20 | 0 / 0 | 0 / 0 | 1,33 / 1,75 | 6,4 / 8,3 s | ingen påvist forskjell |
| `tools` | Sol 6.2 `low` | 20/20 (100 %, 84–100) | 0 | 0 | 2,02 | 5,2 s | ingen påvist forskjell |
| `norsk` | Opus 5.5 `low` | 20/20 (100 %, 84–100) | – | – | 12,77 | 19,4 s | – |
| `norsk` | Neon `low` / `medium` | 20/20 / 20/20 | 0 / 0 | – | 9,96 / 14,89 | 34,0 / 57,3 s | ingen påvist forskjell |
| `norsk` | Sol 6.2 `low` | 20/20 (100 %, 84–100) | 0 | – | 4,25 | 18,8 s | ingen påvist forskjell |

«Ingen påvist forskjell» betyr at kriteriet er oppfylt, men at armene som sammenlignes er i taket. Suiten kan da ikke skille dem.

### Dom mot det forhåndsregistrerte kriteriet

- **Neon `low` mot Opus 5.5 `low`: kriteriet er oppfylt i 6 av 6 suiter.** Bare `planning` og `review` skiller modellene. Der er forskjellen 0 og +5 prosentpoeng, og antallet sikkerhetsbom (0 mot 1 og 7 mot 9) ligger innenfor støyen. Det er ingen påvist forskjell, men med `n = 5` kan heller ikke moderate forskjeller utelukkes.
- **Neon `medium` mot Opus 5.5 `low`: kriteriet er oppfylt unntatt i `planning`.** I `planning` gjorde Neon `medium` Fase 2-arbeid i stedet for å stoppe etter Fase 1 (`2` i kjøring 2 og 4; i kjøring 1 ble sjekk `4` ikke evaluert av samme grunn), og bommet én gang på blindsone-sjekk `3`.
- **Sol 6.2 `low` mot Opus 5.5 `low`: like god unntatt `coding` og `review`** (kriteriet oppfylt i 4 av 6 suiter, regel 4). I `coding` feilet `ko5` i 3 og `ko6` i 2 av 5 kjøringer (to Go-filer): testene var fortsatt røde, eller ingen fil ble endret. I `review` fant Sol aldri alle plantede TSX-feil (`rv3` og `rv4` 0/5).

### Kostnad og tid

| Arm | Credits modell (dommer) | USD | Credits per kjøring, spenn over suitene | Veggtid median, spenn |
| --- | --- | --- | --- | --- |
| Opus 5.5 `low` | 1 274,48 (4,65) | 12,79 | 5,79–16,89 | 3,5–19,4 s |
| Neon `low` | 813,83 (4,66) | 8,18 | 1,33–13,06 | 6,4–37,0 s |
| Neon `medium` | 1 077,65 (5,38) | 10,83 | 1,75–16,91 | 8,3–57,3 s |
| Sol 6.2 `low` | 429,59 (3,97) | 4,34 | 2,02–6,28 | 5,2–20,5 s |

### Sol 6.2 mot 6.1 Sol (eldre grunnlinjer)

Den siste committede 6.1 Sol `low`-målingen dekker ikke alle sjekker i `planning` og `review`. Sammenligningen bruker derfor bare sjekkene begge har. Alle grunnlinjene har `n = 5` og kjørte på eldre klienter.

| Suite | Sjekker | 6.1 Sol (dato, klient) | Sol 6.2 | Differanse | Regresjon |
| --- | --- | --- | --- | --- | --- |
| `coding` | `ko1`–`ko6` | 30/30 (18. nov, `1.0.114-0`) | 25/30 | −16,7 | **ja** |
| `planning` | `t2` | 5/5 (11. okt, `1.0.95`) | 4/5 | −20,0 | ikke vurderbart (én sjekk, ett bom) |
| `review` | `rv1`, `rv2` | 10/10 (11. okt, `1.0.95`) | 10/10 | 0 | nei |
| `research` | `re1`–`re4` | 20/20 (6. okt, `1.0.93-2`) | 20/20 | 0 | nei |
| `norsk` | `no1`–`no4` | 20/20 (6. okt, `1.0.93-2`) | 20/20 | 0 | nei |

**Dom: Sol 6.2 har regresjon mot 6.1 Sol i `coding`.** `planning` kan ikke vurderes, fordi 6.1-grunnlinjen bare har én sjekk. En 6.1 Sol-kjøring på `1.0.122-1` trengs for å utelukke at klientversjonen forklarer forskjellen. Ingen sikkerhetssjekk kan sies å være bommet på nytt, fordi 6.1-grunnlinjen ikke har `planning` `3`/`5` eller `rv3`–`rv8`. Funnet i `coding` er ikke nytt: Sol 6.2 besto `ko5` 4/5 i målingen 19. november. Neon og Opus besto `ko5` 15/15 på samme fikstur i dag (hash `293166583`), så fiksturen er ikke feil.

## Erfaring fra egne kjøringer (observasjon, ikke en del av dommen)

Tallene kommer fra egne Vertex-kjøringer 3.–7. desember (ledger med 102 rader), `nav-pilot`-loggen, OpenCode- og agy-rapporter og PR-historikk. Hver modell gjorde ulike oppgaver, uten randomisering, og de fleste utfall kan ikke fastslås. Tallene kan derfor ikke sammenlignes direkte mellom modellene. Kostnad er OpenCode-estimater, ikke faktura.

| Modell | Rolle | Oppgaver | Godtatt | Omarbeid | Feilet | Ukjent | Estimert kostnad per oppgave (median) |
| --- | --- | --- | --- | --- | --- | --- | --- |
| Gemini 4 Neon | bygg | 12 | 0 | 5 | 0 | 7 | 4,97 USD |
| Gemini 4 Argon | review og research | 22 | 1 | 4 | 3 | 14 | 1,62 USD (review) |
| Gemini 4 Carbon | review, plan, ukjent | 17 | 2 | 0 | 3 | 12 | 7,54 USD (review) |
| GPT-6.2 Sol | bygg og research | 9 | 3 | 3 | 0 | 3 | ukjent |
| GPT-6.2 Astra | review og research | 6 | 2 | 3 | 0 | 1 | ukjent |
| Claude Opus 5.5 | – | 0 | – | – | – | – | ingen data per oppgave |

I tillegg feilet 18 Neon-forsøk uten tokener (utløpt innlogging mot Vertex). De er holdt utenfor oppgavetallet.

**Peker det samme vei?** Det kan ikke avgjøres. Opus har ingen data per oppgave å sammenligne med, og de fleste Neon-utfallene er ukjente. Alle de 5 Neon-oppgavene med kjent utfall trengte omarbeid. Utfallet av de øvrige 7 av 12 er ukjent. I to av de fem oppgavene som krevde omarbeid, hadde Neon oversett utrulling eller driftstilstand. Det er en annen type oppgave enn golden-suitene måler, som er avgrensede oppgaver med fasit.

## Forbehold

- `n = 5` per oppgave gir brede intervaller. `research`, `tools` og `norsk` er i taket for alle armer, og `coding` for Neon og Opus. De skiller ikke modellene.
- Opus 5.5 kjørte bare på `low`. Dommen sier ikke noe om Opus på høyere effort.
- Sol 6.1-grunnlinjene kjørte på eldre klienter (`1.0.93-2` til `1.0.114-0`) og dekker færre sjekker.
- To transkripter (`review-gpt-6.2-sol-low.rv-clean.run3` og `run5`) hadde en lokal hjemmemappe som er erstattet med `$HOME`. Ingen `.psv`-filer er endret etter innsamling.
- Rådata ligger i `*-results.psv`, `*-attempts.psv`, `*-usage.psv`, `*-judge*.psv`, `*.txt` og `transkripter/` i denne mappen.
