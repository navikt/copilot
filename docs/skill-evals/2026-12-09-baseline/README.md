# Utløsnings-eval for skills: baseline 2026-12-09

## Kort fortalt

- Måler om de fem mest lastede skillene fyrer på promptene de er laget for, og holder seg unna nesten-treff.
- Harness: [`scripts/skill-utlosning-eval.sh`](../../../scripts/skill-utlosning-eval.sh). Nesten-treff: [`naer-treff.tsv`](../../../scripts/skill-utlosning-eval/naer-treff.tsv).
- Resultatet er et hint, ikke en dom (som i #3242): få prompter, få kjøringer, to modeller.

## Når evalen kjøres

Ved behov, ikke etter en tidsplan: før en PR som endrer description på en skill, og før bytte av standardmodell. Taket er 1500 credits per kjøring. Eierbeslutning 2026-12-09.

## Forhåndsregistrering

Skrevet og committet før første baseline-kjøring.

### Skills

De fem navngitte skillene med flest lastinger siste 30 dager i `nav_pilot_session_skill_loads_total` (Mimir, se [`mimir-topp.psv`](mimir-topp.psv)): klarsprak, aksel-builder, security-owasp, playwright-testing, security-review. `other` er ikke en skill og er utelatt. Etter de to første er tallene små (rundt 2 lastinger), så rekkefølgen mellom plass 3 og 7 er tilfeldig.

### Prompter

- Positive: `examples[]` i `skills/<navn>/metadata.json`, uendret (25 prompter: 4, 9, 5, 5, 2).
- Nesten-treff: 4 per skill, 2 på norsk og 2 på engelsk (20 prompter). Valgt så de ligner skillens domene, men ikke ber om det skillen gjør.

### Armer og kjøringer

| Arm | Modell | Installert | n per prompt | Tak (credits) |
|---|---|---|---|---|
| A | gpt-6.2-sol, low | de fem + kontroll | 3 | 700 |
| B | gpt-6.2-sol, low | alle 41 skills + kontroll | 1 | 300 |
| C | gemini-4-neon, low | de fem + kontroll | 1 | 400 |

Kuttet for budsjettet: B og C kjører med n = 1, ikke 3. Pilot (6 kjøringer per modell på security-review) brukte 62,6 credits, med snitt 3,6 credits per kjøring på gpt-6.2-sol og 6,8 på gemini-4-neon. Pilotkjøringene teller ikke i resultatet. Samlet tak med pilot: 1463 av 1500 credits.

Shell og skriving er nektet (`--deny-tool shell --deny-tool write`). Arbeidsmappa er et tomt git-repo, og `GIT_CEILING_DIRECTORIES` hindrer git i å finne repoer over den. HOME, COPILOT_HOME, XDG_* og NAV_PILOT_CONFIG peker til scratch.

### Mål

- Treffrate: andel gyldige kjøringer på positive prompter der skillen selv ble lastet (`● skill(<navn>)` i transkriptet).
- Falsk utløsning: andel gyldige kjøringer på nesten-treff der skillen ble lastet.
- Død kjøring: transkript under 200 byte uten skill-linje. Telles ikke i n.

### Gyldighet

- Kontrollskillen `tidevann` skal aldri fyre. Fyrer den én gang i en arm, er armen ugyldig.
- En skill uten treff på noen positiv prompt får falsk-raten merket ugyldig, ikke 0 (#583).

### Regel for senere description-PR-er

En PR som endrer description på en av skillene består når begge disse gjelder på to modeller (arm A og C, samme prompter og n):

1. Treffraten på positive prompter er ikke lavere enn i denne baselinen.
2. Antall falske utløsninger på nesten-treff er likt eller lavere.

Med n = 3 og 4–9 prompter per skill er én kjøring forskjell innenfor støyen. Regelen er derfor bevisst streng, og et brudd bør kjøres på nytt før det avviser en PR.

## Resultat

Fylles inn etter kjøringen.

## Forbehold

Fylles inn etter kjøringen.
