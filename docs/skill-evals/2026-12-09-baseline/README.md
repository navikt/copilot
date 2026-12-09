# Utløsnings-eval for skills: baseline 2026-12-09

## Kort fortalt

- Måler om de fem mest lastede skillene fyrer på promptene de er laget for, og holder seg unna nesten-treff.
- Harness: [`scripts/skill-utlosning-eval.sh`](../../../scripts/skill-utlosning-eval.sh). Nesten-treff: [`naer-treff.tsv`](../../../scripts/skill-utlosning-eval/naer-treff.tsv).
- Resultatet er et hint, ikke en dom (som i #3242): få prompter, få kjøringer, to modeller.

## Når evalen kjøres

Ved behov, ikke etter en tidsplan: før en PR som endrer description på en skill, og før bytte av standardmodell. Taket er 1500 credits per kjøring. Eierbeslutning 2026-12-09.

Grunnlag for credits: 1 credit = 0,01 USD, så eierens tak på 15 USD er 1500 credits (bestemt 2026-12-09).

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
| A | gpt-6.2-sol, low | de fem + kontroll | 3 | 500 |
| B | gpt-6.2-sol, low | alle 41 skills + kontroll | 1 | 200 |
| C | gemini-4-neon, low | de fem + kontroll | 3 | 600 |

Kuttet for budsjettet: arm B kjører med n = 1, ikke 3.

Hver kjøring stoppes fem sekunder etter første `● skill(...)`-linje. Uten det gjorde skillen hele jobben, og en positiv prompt kostet 7–16 credits i stedet for rundt 3.

Brukt før baseline og ikke med i resultatet: 116,4 credits (rådata i [`pilot/`](pilot/)).

- 62,6 credits: pilot med 6 kjøringer per modell på security-review.
- 31,3 credits: tre kjøringer som budsjettsperren stoppet for tidlig. Den anslo totalen fra én kjøring; nå anslår den tidligst etter 10.
- 22,5 credits: kontroll av tidlig stopp på klarsprak.

Samlet tak med dette: 1416 av 1500 credits.

Endret etter første forhåndsregistrering, men før baseline-data: tidlig stopp, sperre tidligst etter 10 kjøringer, og arm C fra n = 1 til n = 3, som budsjettet nå gir rom for. Se git-historikken for fila.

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

Kjørt 2026-12-09. Rådata per arm i `arm-A/`, `arm-B/` og `arm-C/`: `results.psv` per kjøring, `usage.psv` per modellkall og `sammendrag.txt`. Kontrollskillen fyrte 0 ganger i alle tre armene, og alle fem skillene har treff på positive prompter, så alle armene er gyldige. Ingen kjøringer døde.

| Skill | A treff | A falsk | B treff | B falsk | C treff | C falsk |
|---|---|---|---|---|---|---|
| klarsprak | 12/12 | 0/12 | 4/4 | 0/4 | 12/12 | 0/12 |
| aksel-builder | 27/27 | 0/12 | 9/9 | 0/4 | 23/27 | 0/12 |
| security-owasp | 14/15 | 0/12 | 4/5 | 0/4 | 15/15 | 0/12 |
| playwright-testing | 15/15 | 0/12 | 5/5 | 0/4 | 15/15 | 0/12 |
| security-review | 6/6 | 0/12 | 2/2 | 0/4 | 6/6 | 0/12 |

A = gpt-6.2-sol low med de fem, n = 3. B = gpt-6.2-sol low med alle 41, n = 1. C = gemini-4-neon low med de fem, n = 3. «Treff» er kjøringer der skillen ble lastet, delt på gyldige kjøringer. «Falsk» er det samme på nesten-treff.

Bommene:

- security-owasp, «Sjekk Next.js API-rutene mine for sikkerhetsproblemer»: ingen skill i 1 av 3 kjøringer i A. I B lastet modellen appsec-advisory i stedet.
- aksel-builder, «Lag et grid av kort som går fra 1 til 3 kolonner på tvers av breakpoints»: ingen skill i 3 av 3 kjøringer i C. I tillegg bommet «Hvilket ikon skal jeg bruke for en 'tilbake-knapp'?» i 1 av 3.

Utløsning av andre skills på nesten-treff (teller ikke som falsk for skillen nesten-treffet tilhører):

- klarsprak fyrte på «Skriv en commit-melding for endringene mine» i 3 av 3 kjøringer i både A og C. I B fyrte conventional-commit i stedet.
- I B fyrte go-patterns på «Gi variablene i utils.go bedre engelske navn» og «Refactor this Go handler to use dependency injection». Det er rimelig, men det viser at konkurransen endrer hvem som fyrer.
- I A fyrte klarsprak sammen med aksel-builder på «Sett opp et frontend-prosjekt med Aksel» i 1 av 3.

Forbruk: A 350,6, B 145,0 og C 389,9 credits, til sammen 885,5. Med 116,4 credits før baseline ble totalen 1001,9 av taket på 1500.

## Forbehold

- Dette er et hint, ikke en dom. Det er 2–9 positive prompter per skill, og én kjøring utgjør 7–33 prosentpoeng.
- Ingen nesten-treff fyrte sin egen skill. Det kan bety at promptene var for lette. Neste revisjon bør ha nesten-treff som ligger nærmere, for eksempel «skriv en commit-melding» for klarsprak, som faktisk fyrte.
- De positive promptene er `examples[]`, skrevet av samme forfattere som description. De måler om description dekker egne eksempler, ikke ekte brukerprompter.
- Arbeidsmappa er tom. Prompter som viser til «denne README-en» eller «Next.js API-rutene mine» finner ingen fil. En skill som først leser koden, kan oppføre seg annerledes i et ekte repo.
- Shell og skriving er nektet, og kjøringen stoppes fem sekunder etter en skill-lasting. Det måler valget av skill, ikke hva skillen gjør.
- Lastetallene fra Mimir er små etter de to første skillene (rundt 2 på 30 dager). Utvalget er derfor nesten tilfeldig fra plass 3 og nedover.
- Arm B har n = 1 og er bare en indikasjon på konkurranse.
- Endret etter baseline, etter review: tidlig stopp skjer nå når skillen prompten gjelder lastes, ikke ved første skill. Baselinen ble kjørt med stopp ved første skill. Det kan ha kuttet av en målskill som ville lastet etter en annen, og gitt for få falske utløsninger på nesten-treff. I arm A og C lastet bare én kjøring to skills (aksel-builder og klarsprak), så effekten er trolig liten, men den er ikke målt.

## Forhåndsregistrering for neste kjøring: vanskeligere nesten-treff

Baselinen ga 0 falske utløsninger overalt, så regel 2 for description-PR-er kunne ikke feile. Neste kjøring bruker [`naer-treff-v2.tsv`](../../../scripts/skill-utlosning-eval/naer-treff-v2.tsv) (`--fixture`): 4 per skill, 2 på norsk og 2 på engelsk. Promptene ligger nærmere skillens domene, eller i en nabo-skills domene. Ett eksempel er «Skriv en commit-melding for endringene mine» for klarsprak, som fyrte 3 av 3 ganger på begge modellene i baselinen.

Oppsettet er det samme som i arm A og C: de fem skillene, n = 3, gpt-6.2-sol low og gemini-4-neon low. Den kjøringen blir ny baseline for regel 2. Den er ikke kjørt.
