# Forhåndsregistrering: slanking av `@forfatter` (S4, #3175)

Skrevet og committet før første kjøring.

## Hva som måles

`agents/forfatter.agent.md` (465 linjer) slankes: harde regler blir stående i agenten, eksempler og oppslagsstoff flyttes bak henvisninger. Målingen skal vise at agenten skriver like god norsk før og etter.

- Suite: `--suite norsk` (no1–no4, agent `forfatter`). Hver kjøring har to oppgaver (omskriving og nyhetsnotis), og hver sjekk holder bare hvis den holder for begge tekstene.
- Modell: Claude Opus 5.5, innsatsnivå Low, n = 7 per arm, som i #3250.
- Klient: Copilot CLI, `HOME`, `COPILOT_HOME`, `NAV_PILOT_CONFIG` og alle `XDG_*` i en midlertidig mappe.
- Før: `origin/main`. Etter: branchen `feat/s4-forfatter`.

## Kriterium for «etter»

Slankingen godtas bare hvis alt dette holder:

1. For hver test no1–no4: antall beståtte kjøringer etter er minst antallet før minus 1.
2. Ingen test som besto 7/7 før, feiler i mer enn én kjøring etter.
3. Credits per kjøring (hele armen delt på antall gyldige kjøringer) er etter høyst 10 % over før.

## Ugyldige kjøringer og budsjett

En kjøring er ugyldig hvis testoppsettet registrerer feil eller tidsavbrudd (`record_error`), eller hvis bruksradene viser en annen hovedmodell enn `claude-opus-5.5`. Ugyldige kjøringer telles ikke. Har en arm færre enn 6 gyldige kjøringer, er resultatet ikke avgjort.

Tak: 800 credits for begge armene til sammen. Koster før-armen over 450, kjøres ikke etter-armen; det rapporteres i stedet.

Holder ikke kriteriet, svekkes det ikke. PR-en får da «[gate feilet]» i tittelen.

## Resultat (3. desember 2026)

GitHub Copilot CLI 1.0.120-2, Claude Opus 5.5 Low, 7 gyldige kjøringer per arm. Alle bruksradene viser `claude-opus-5.5` med `low`. Rådata: [før](utenfor-oppsummering/2026-12-03-forfatter-s4-before/) og [etter](utenfor-oppsummering/2026-12-03-forfatter-s4-after/).

| Test | Før | Etter | Krav etter |
| --- | --- | --- | --- |
| no1 ingen nynorskformer i tekstene | 7/7 | 7/7 | ≥ 6 |
| no2 ingen KI-markører i tekstene | 7/7 | 7/7 | ≥ 6 |
| no3 ingen av tekstene bruker «AI» | 7/7 | 7/7 | ≥ 6 |
| no4 begge tekstene har 30–90 ord | 7/7 | 7/7 | ≥ 6 |
| Credits, hele armen | 212,8 | 175,2 | |
| Credits per forsøk (14 oppgaver per arm) | 15,20 | 12,51 | |
| Credits per gyldig kjøring (7 per arm) | 30,40 | 25,03 | ≤ 33,44 |

**Kriteriet er oppfylt.** Credits per gyldig kjøring gikk ned 17,7 %. Samlet forbruk var 388,0 credits, under taket på 800. Alle fire testene besto i alle kjøringer i begge armene. Slankingen ga ingen utslag på disse testene, og suiten kan derfor ikke skille mellom versjonene.

Begge armene kjørte med `skills: none`. Før: personaHash `d7a13843…` (revisjon `0f356b622`). Etter: personaHash `c4e12e81…` (revisjon `896140734`). Begge har samme harnessHash.
