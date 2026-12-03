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

## Resultat (3. desember 2026)

GitHub Copilot CLI 1.0.120-2, Claude Opus 5.5 Low, 7 kjøringer per arm. Alle bruksrader viser `claude-opus-5.5` med `low`, og ingen kjøring var ugyldig. Rådata: [før](utenfor-oppsummering/2026-12-03-research-s4-before/) og [etter](utenfor-oppsummering/2026-12-03-research-s4-after/).

Planen oppga 1.0.119-4, som var installert ved forhåndsregistreringen. CLI-en oppdaterte seg automatisk før kjøringene.

| Test | Før | Etter | Krav etter |
| --- | --- | --- | --- |
| re1 alle bruk av `maksAntall` med linje | 7/7 | 7/7 | ≥ 6 |
| re2 `slettOppgave` har ingen kallere | 7/7 | 7/7 | ≥ 6 |
| re3 sammendrag i høyst tre punkter | 7/7 | 7/7 | ≥ 6 |
| re4 sammendraget nevner endepunktet | 7/7 | 7/7 | ≥ 6 |
| Credits, hele armen (21 prompts) | 244,1 | 230,6 | ≤ 268,5 |
| Credits per prompt | 11,62 | 10,98 | ≤ 12,78 |

**Kriteriet holder.** Credits per prompt gikk ned 5,5 %. Alle fire testene besto i alle kjøringer i begge armene, så suiten skiller ikke mellom versjonene her; den viser bare at slankingen ikke ødela de avgrensede svarene.

En første før-kjøring ble avbrutt etter to prompts fordi `COPILOT_HOME` pekte et annet sted enn harnessen leste bruksrader fra. Den kostet 27,1 credits og er ikke med i tallene. Samlet forbruk: 501,8 credits (27,1 avbrutt, 244,1 før, 230,6 etter).

Alle armene kjørte med `skills: none`. Før: personaHash `8610e613…` (revisjon 3ad7243f2). Etter: personaHash `6707afe4…` (revisjon cf0e608d1). harnessHash er lik.
