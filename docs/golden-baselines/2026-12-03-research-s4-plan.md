# Forhåndsregistrering: slanking av `@research-agent` (S4, #3175)

Skrevet og committet før første kjøring.

## Hva som måles

`agents/research.agent.md` slankes fra 380 linjer, og verktøynavnene fra VS Code byttes til verktøyene i frontmatter. Målingen skal vise om agenten svarer like godt på de avgrensede spørsmålene før og etter.

- Suite: `--suite research` (re1–re4).
- Modell: Claude Opus 5.5, innsatsnivå Low, som i #3250.
- Klient: Copilot CLI, `HOME`, `COPILOT_HOME`, `NAV_PILOT_CONFIG` og alle `XDG_*` i en midlertidig mappe.
- n = 7 per arm, som i #3250. Før: `origin/main`. Etter: branchen.
- Tak: 800 credits for begge armene til sammen. Går forbruket over, stopper målingen og resultatet rapporteres uavgjort.

## Kriterium for «etter»

Slankingen godtas bare hvis alt dette holder:

1. For hver test re1–re4: antall beståtte kjøringer etter er minst antallet før minus 1.
2. En test som besto 7/7 før, feiler høyst én gang etter.
3. Credits per kjøring (hele armen delt på antall prompt-kall) øker med høyst 10 %.

## Ugyldige kjøringer

En kjøring er ugyldig hvis testoppsettet registrerer feil eller tidsavbrudd (`record_error`), eller hvis bruksradene viser en annen hovedmodell enn `claude-opus-5.5`. Ugyldige kjøringer telles ikke som bestått eller feilet. Har en arm færre enn 6 gyldige kjøringer for en test, er resultatet ikke avgjort.

Holder ikke kriteriet, svekkes det ikke. PR-en får da tittelprefikset «[gate feilet]».
