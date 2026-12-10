# Utløsnings-eval: security-owasp, security-review og playwright-testing, 2026-12-10

## Kort fortalt

- De tre skillene som beholdt den gamle beskrivelsen i [#3907](../2026-12-10-beskrivelser/README.md), har fått en smalere «Bruk når …»-tekst. Hver tekst sier også hva skillen ikke er for, og security-owasp og security-review viser til hverandre.
- **Alle tre består regelen for description-PR-er på begge modellene:** ingen nedgang på egne prompter, og like mange eller færre falske treff på nesten-treff.
- Unntaket fra «når»-sjekken i `scripts/lint-skills.sh` er fjernet for alle tre.

## Resultat

| Skill              | A treff før | A treff etter | A falsk før | A falsk etter | C treff før | C treff etter | C falsk før | C falsk etter |
| ------------------ | ----------- | ------------- | ----------- | ------------- | ----------- | ------------- | ----------- | ------------- |
| security-owasp     | 13/15       | 15/15         | 6/15        | 0/15          | 10/10       | 10/10         | 0/10        | 0/10          |
| playwright-testing | 15/15       | 15/15         | 1/15        | 0/15          | 10/10       | 10/10         | 0/10        | 0/10          |
| security-review    | 6/6         | 6/6           | 0/15        | 0/15          | 4/4         | 4/4           | 0/10        | 0/10          |

A = gpt-6.2-sol low, n = 3. C = gemini-4-neon low, n = 2. Kontrollskillen fyrte 0 ganger i alle fire kjøringene.

Rådata: `results.psv`, `usage.psv`, `prompts.psv` og `sammendrag.txt` i hver mappe.

## Oppsett

- Bare de tre skillene og kontrollskillen var installert. I #3907 var også klarsprak og aksel-builder med, så tallene kan ikke sammenlignes direkte med den målingen.
- Nesten-treff fra [`naer-treff-v2.tsv`](../../../scripts/skill-utlosning-eval/naer-treff-v2.tsv), med tre nye prompter rettet mot feilene fra #3907 (en Cypress-test, npm-oppgradering og et OWASP-mønsterspørsmål for security-review). De ble committet før første kjøring (e369e8441).
- «Før» kjørte fra et eget worktree låst på e369e8441, «etter» fra PR-branchen, slik at armene ikke kunne blandes.

## Budsjett og avvik

- Tak satt av eier 2026-12-10: 1450 credits totalt, inkludert en forkastet pilot. Kilde: eierbeslutning videreformidlet av koordinator 2026-12-10. Første tak var 800, men n = 3 på begge modeller fikk ikke plass der.
- Brukt totalt: 1014 credits. Pilot 99 (forkastet), A før 209, A etter 212, C før 242, C etter 252.
- Piloten (n = 1, «før») ble forkastet: beskrivelsene ble endret i samme checkout mens den kjørte, og skriptet kopierer skillene på nytt for hver kjøring. Noen kjøringer brukte derfor den nye teksten.
- Avvik fra forhåndsregistreringen: gemini-4-neon kjørte med n = 2, ikke 3. Eierens beslutning var n = 2 for gemini-4-neon innenfor taket.
