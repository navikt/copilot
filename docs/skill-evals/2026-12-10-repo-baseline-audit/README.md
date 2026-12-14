# Utløsnings-eval: repo-baseline-audit, 2026-12-10

## Kort fortalt

- Beskrivelsen til `repo-baseline-audit` er kortet slik at alle skillbeskrivelsene til sammen holder seg under 8 000 tegn etter at `security-triage` kom til (#3915). Den nye teksten skiller krav i navikt/offentlig fra anbefalinger i Golden Path og sikkerhetsplaybooken, og viser fortsatt til `appsec-advisory` og `security-review`.
- **Ingen nedgang på egne prompter på noen av modellene.** MAI Code 2 traff 6/6 før og etter. Claude Haiku 5.5 traff 3/6 før og 4/6 etter.
- **Falske treff: oppfylt for Haiku, ikke vist for MAI Code 2.** Haiku hadde 0/10 i begge armer. Etterarmen på MAI Code 2 fyrte én gang på Golden Path-spørsmålet (0/10 før, 1/10 etter). Regelen fra [#3909-evalen](../2026-12-10-beskrivelser-3909/README.md) krever like mange eller færre falske treff, så den er ikke oppfylt i hovedmålingen.
- En oppfølging med bare Golden Path-spørsmålet, bestemt etter at hovedresultatet var kjent, ga 1/5 før og 0/5 etter. Det viser at treffet ikke er stabilt i noen av armene, men n er for lite til å si at det er støy. Spørsmålet er uavklart og må avgjøres av en person, eller med en større måling.
- Haiku fyrte ikke på positivt eksempel 2 («Vi skal gjøre repoet offentlig. Hva mangler før vi kan åpne det?») i noen av armene. Hullet fantes før endringen.

## Resultat

| Modell | Treff før | Treff etter | Falske før | Falske etter |
| ------ | --------- | ----------- | ---------- | ------------ |
| `mai-code-2` low, n = 2 | 6/6 | 6/6 | 0/10 | 1/10 |
| `claude-haiku-5.5` low, n = 2 | 3/6 | 4/6 | 0/10 | 0/10 |
| `mai-code-2` low, n = 5, bare nesten-treff 5 | 15/15 | 15/15 | 1/5 | 0/5 |

Kontrollskillen fyrte 0 ganger i alle kjøringene. Rådata: `prompts.psv`, `results.psv`, `usage.psv` og `sammendrag.txt` i hver mappe.

Når nesten-treffene ikke utløste `repo-baseline-audit`, valgte modellene ofte naboskillen: `security-review` på nesten-treff 1 og 2, og `appsec-advisory` på nesten-treff 3.

## Oppsett

- Alle 42 skillene og kontrollskillen lå i arbeidsmappa (`--alle-skills`), så beskrivelsene konkurrerte som hos en bruker.
- Fem nye nesten-treff for `repo-baseline-audit` i [`naer-treff-v2.tsv`](../../../scripts/skill-utlosning-eval/naer-treff-v2.tsv) ble lagt til før første kjøring. De ligner på oppgavene til `appsec-advisory`, `security-review` og `security-triage`, en enkel `.gitignore`-endring og et Golden Path-spørsmål.
- «Før» kjørte fra en frosset kopi av PR-treet der `skills/repo-baseline-audit/SKILL.md` og `metadata.json` var hentet fra main 4fe84bd0. «Etter» kjørte fra en frosset kopi av PR-treet. Bare beskrivelsen skilte armene.
- Copilot CLI 1.0.124-3. Hovedmålingen kjørte fra roten av hver frosne kopi, én gang per arm og modell:

  ```sh
  scripts/skill-utlosning-eval.sh --skills repo-baseline-audit --alle-skills \
    --model <mai-code-2|claude-haiku-5.5> --effort low --repeat 2 --max-credits 70 \
    --fixture scripts/skill-utlosning-eval/naer-treff-v2.tsv --out <mappe>
  ```

- Oppfølgingen brukte samme kommando med `--model mai-code-2 --repeat 5 --max-credits 40` og en fixture med bare nesten-treff 5. De tre positive promptene kjørte også. Promptene står i `prompts.psv` i hver oppfølgingsmappe.

## Budsjett og avvik

- Ingen eiergitt ramme. Taket var 70 credits per arm og 40 per oppfølgingsarm.
- Brukt: pilot 22,5 (MAI Code 2, etter, n = 1: 3/3 treff, 0/5 falske), MAI før 31,0, MAI etter 28,8, Haiku før 9,3, Haiku etter 8,4, oppfølging 11,4 og 13,9. Til sammen 125,3 credits, målt med `scripts/copilot-usage.py`. Ingen rabatt er lagt til grunn.
- Oppfølgingen ble bestemt etter at hovedresultatet var kjent, og er rapportert for seg.
