# Forhåndsregistrering: slanking av `@code-review` (S4, #3175)

Skrevet og committet før første kjøring.

## Hva som måles

`agents/code-review.agent.md` slankes: eksempler og forklaringer flyttes bak henvisninger, de harde reglene blir stående i fila. Målingen skal vise at agenten finner de plantede feilene like godt før og etter.

- Testpakke: `scripts/nav-pilot-golden.sh --suite review` (rv1–rv8). Pinnen for `@code-review` hviler på rv5 ([modellvalg.md](../modellvalg.md), [pin-protokoll.md](../pin-protokoll.md)).
- Modell: Claude Opus 5.5, innsatsnivå Low, som i #3250.
- Klient: Copilot CLI, `HOME`, `COPILOT_HOME`, `NAV_PILOT_CONFIG` og alle `XDG_*` i en midlertidig mappe.
- n = 7 per arm, som i #3250. Før: agentfila på `origin/main`. Etter: branchen.
- Budsjett: om lag 24 credits per kjøring av hele pakken (median, modellvalg.md), altså om lag 340 for begge armene. Hardt tak 800 totalt; går det over, stopper vi og rapporterer.

## Kriterium for «etter»

Slankingen godtas bare hvis alt dette holder:

1. For hver test rv1–rv8: antall beståtte forsøk etter er minst antallet før minus 1.
2. rv5: antall beståtte forsøk etter er minst antallet før.
3. En test som besto 7/7 før, feiler høyst én gang etter.
4. Credits per forsøk (median) etter er høyst 10 % over før.

## Ugyldige kjøringer

En kjøring er ugyldig hvis testoppsettet registrerer feil eller tidsavbrudd (`record_error`), eller hvis bruksradene viser en annen hovedmodell enn `claude-opus-5.5`. Ugyldige kjøringer telles ikke. Hver arm får høyst én ny kjøring som erstatning.

Holder ikke kriteriet, svekkes det ikke. PR-en åpnes da med tittelen «[gate feilet]».
