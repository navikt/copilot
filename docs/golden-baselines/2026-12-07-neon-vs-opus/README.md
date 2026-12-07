# Gemini 4 Neon mot Claude Opus 5.5: forhåndsregistrert golden-måling (7. desember 2026)

Refs #3540. Eieren mener Gemini 4 Neon kan være like god som Claude Opus 5.5. Denne målingen tester påstanden. Planen under ble låst og committet før første kjøring.

Status: **forhåndsregistrert, ikke kjørt.**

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
