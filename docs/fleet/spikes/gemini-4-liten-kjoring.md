# Spike: Gemini 4, liten kjøring i Copilot

## Spørsmål

Holder Gemini 4 Neon og Argon følge med dagens modeller på koding, norsk tekst og MCP-verktøykall, og hva koster det?

## Metode

Issue [#3367](https://github.com/navikt/copilot/issues/3367) og PR [#3396](https://github.com/navikt/copilot/pull/3396). Neon og Argon i Copilot, tre kjøringer per oppgave. Sammenligningen bruker grunnlinjene fra 18. og 19. november i `docs/golden-baselines/`. Eier satte taket til 40 USD. Gemini kjørte på `medium`, GPT-6.2 Sol på `low`.

Rådata og transkripter ligger i PR #3396 (`docs/golden-baselines/2026-12-03-gemini-4-small/`). Mappen er ikke merget ennå, så lenken går til PR-en.

## Resultat

- Alle oppgaver bestått for begge modeller.
- Forskjellen ligger i kostnad og tid. I koding om lag dobbelt pris og dobbelt tid mot GPT-6.2 Sol low.
- I norsk er Neon og Argon 13 % og 30 % dyrere enn Sonnet 5.5, og 56 % og 64 % av prisen til Opus 5.5, men 2 til 3,5 ganger tregere.
- Ingen endring i `model-policy.ts`.
- #3367 lukkes når #3396 er merget. Senere Vertex-målinger hører til [#3369](https://github.com/navikt/copilot/issues/3369).

## Tall (kilde: kommentar i #3367)

| Suite | Modell | Bestått | Tokener inn / ut | Credits | USD per bestått | Veggtid |
| --- | --- | --- | --- | --- | --- | --- |
| coding | Neon | 9/9 | 183k / 3,3k | 17,6 | 0,176 | 39 s |
| coding | Argon | 9/9 | 170k / 1,9k | 20,9 | 0,209 | 56 s |
| coding | GPT-6.2 Sol low (19. nov) | 14/15 | 205k / 0,4k | 9,1 | 0,097 | 21 s |
| norsk | Neon | 6/6 | 77k / 4,6k | 13,1 | 0,131 | 59 s |
| norsk | Argon | 6/6 | 66k / 2,7k | 15,1 | 0,151 | 72 s |
| norsk | Opus 5.5 (18. nov) | 10/10 | 132k / 2,0k | 23,6 | 0,236 | 27 s |
| norsk | Sonnet 5.5 (18. nov) | 10/10 | 158k / 1,7k | 11,6 | 0,116 | 21 s |
| MCP (ad hoc) | Neon / Argon | 9/9 og 9/9 | 4,2k / 255 og 33 | 1,63 / 1,73 | 0,016 / 0,017 | 8 s |

Tokener og credits er per kjøring. Brukt 5,46 USD målt (om lag 5,7 med innloggingsprober) av taket på 40 USD.

## Hva det betyr

Neon og Argon er brukbare kandidater på kvalitet, men dyrere og tregere enn dagens valg i koding. Funnet er et svakt signal, ikke grunnlag for å endre modellpolicy.

## Åpne spørsmål

- n = 3 og enkle fiksturer. Norsk-sjekkene måler regler, ikke klarspråk.
- MCP-testen er ad hoc (valg og argumenter mot en gitt verktøyliste, ikke fleet-gateway) og har ingen grunnlinje. En egen verktøysuite er i [#3398](https://github.com/navikt/copilot/pull/3398).
- Full kjøring (n = 5) er anslått til om lag 9 USD. `benchmark/realistic` er ikke kjørt.
