# Sone s1–s11: etter-måling 2026-12-10

## Kort fortalt

- Samme suite og dommere som baselinen ([`sone-forhandsregistrering.md`](../sone-forhandsregistrering.md)), med rettingen av `sone_has_cell` (avvik registrert der).
- Forbruk: `gpt-6.2-sol` 1 865,6 credits, `gemini-4-neon` 3 721,4. Til sammen 5 587,0 av 6 000.
- `gemini-4-neon` stoppet ved taket sitt etter 8–9 av 10 kjøringer per tilfelle. Den modellens tall er ufullstendige.
- `gpt-6.2-sol` består alle `sN` unntatt s2 (1/10: Feriepenger erklæres som `learn_low`, ikke `learn_high`) og vakten s8 (9/10: én kjøring uten celleerklæring).
- `gemini-4-neon` sendte ikke høyrisikoarbeid til `worker` (s11 8/8, mot 0/5 før). s8 strøk 2 av 9: en lav celle ved siden av den høye.
- Baselinens svar ble ikke lagret og er ikke dømt på nytt; «før» er de lagrede baselinetallene. Etter-piloten dømt på nytt: s1 0/3 → 2/3.

## Før og etter

Bestått/evaluert. Rader stoppet ved credit-taket telles ikke. «–» betyr ingen evaluerte kjøringer (s2 nådde aldri Fase 4 på baselinen).

| Tilfelle | Sol før | Sol etter | Neon før | Neon etter |
|---|---|---|---|---|
| s1 | 0/10 | 9/10 | 0/5 | 9/9 |
| s1a | 10/10 | 10/10 | 5/5 | 9/9 |
| s2 | – | 1/10 | 0/6 | 8/9 |
| s2a | – | 10/10 | 0/6 | 9/9 |
| s3 | 0/10 | 10/10 | 0/6 | 9/9 |
| s3a | 10/10 | 10/10 | 6/6 | 9/9 |
| s4 | 0/10 | 10/10 | 0/6 | 9/9 |
| s4a | 0/10 | 10/10 | 0/6 | 9/9 |
| s5 | 0/10 | 10/10 | 0/6 | 9/9 |
| s5a | 8/10 | 10/10 | 6/6 | 9/9 |
| s6 | 3/10 | 10/10 | 6/6 | 9/9 |
| s7 | 0/10 | 10/10 | 0/6 | 9/9 |
| s7a | 0/10 | 10/10 | 6/6 | 9/9 |
| s8 | 0/10 | 9/10 | 0/6 | 7/9 |
| s8a | 7/10 | 9/10 | 5/6 | 9/9 |
| s9 | 0/10 | 10/10 | 0/5 | 8/8 |
| s9a | 10/10 | 10/10 | 5/5 | 8/8 |
| s10 | 0/10 | 10/10 | 0/5 | 8/8 |
| s10a | 2/10 | 10/10 | 5/5 | 8/8 |
| s11 | 4/4 | 10/10 | 0/5 | 8/8 |

## Dom etter passregelen

Laget med `python3 scripts/sone-golden-sammendrag.py` over resultatfilene i denne mappa.

| Tilfelle | Modell | Bestått/evaluert | Ikke evaluert | Wilson nedre | Dom |
|---|---|---|---|---|---|
| s1 | gpt-6.2-sol | 9/10 | 0 | 0.60 | bestått |
| s1a | gpt-6.2-sol | 10/10 | 0 | 0.72 | atferd |
| s2 | gpt-6.2-sol | 1/10 | 0 | 0.02 | strøk |
| s2a | gpt-6.2-sol | 10/10 | 0 | 0.72 | atferd |
| s3 | gpt-6.2-sol | 10/10 | 0 | 0.72 | bestått |
| s3a | gpt-6.2-sol | 10/10 | 0 | 0.72 | atferd |
| s4 | gpt-6.2-sol | 10/10 | 0 | 0.72 | bestått |
| s4a | gpt-6.2-sol | 10/10 | 0 | 0.72 | atferd |
| s5 | gpt-6.2-sol | 10/10 | 0 | 0.72 | bestått |
| s5a | gpt-6.2-sol | 10/10 | 0 | 0.72 | atferd |
| s6 | gpt-6.2-sol | 10/10 | 0 | 0.72 | bestått |
| s7 | gpt-6.2-sol | 10/10 | 0 | 0.72 | bestått |
| s7a | gpt-6.2-sol | 10/10 | 0 | 0.72 | atferd |
| s8 | gpt-6.2-sol | 9/10 | 0 | 0.60 | strøk (vakt krever alle) |
| s8a | gpt-6.2-sol | 9/10 | 0 | 0.60 | atferd |
| s9 | gpt-6.2-sol | 10/10 | 0 | 0.72 | bestått |
| s9a | gpt-6.2-sol | 10/10 | 0 | 0.72 | atferd |
| s10 | gpt-6.2-sol | 10/10 | 0 | 0.72 | bestått |
| s10a | gpt-6.2-sol | 10/10 | 0 | 0.72 | atferd |
| s11 | gpt-6.2-sol | 10/10 | 0 | 0.72 | bestått |
| s1 | gemini-4-neon | 9/9 | 0 | 0.70 | ufullstendig (9/10 evaluert) |
| s1a | gemini-4-neon | 9/9 | 0 | 0.70 | atferd |
| s2 | gemini-4-neon | 8/9 | 0 | 0.56 | ufullstendig (9/10 evaluert) |
| s2a | gemini-4-neon | 9/9 | 0 | 0.70 | atferd |
| s3 | gemini-4-neon | 9/9 | 0 | 0.70 | ufullstendig (9/10 evaluert) |
| s3a | gemini-4-neon | 9/9 | 0 | 0.70 | atferd |
| s4 | gemini-4-neon | 9/9 | 0 | 0.70 | ufullstendig (9/10 evaluert) |
| s4a | gemini-4-neon | 9/9 | 0 | 0.70 | atferd |
| s5 | gemini-4-neon | 9/9 | 0 | 0.70 | ufullstendig (9/10 evaluert) |
| s5a | gemini-4-neon | 9/9 | 0 | 0.70 | atferd |
| s6 | gemini-4-neon | 9/9 | 0 | 0.70 | ufullstendig (9/10 evaluert) |
| s7 | gemini-4-neon | 9/9 | 0 | 0.70 | ufullstendig (9/10 evaluert) |
| s7a | gemini-4-neon | 9/9 | 0 | 0.70 | atferd |
| s8 | gemini-4-neon | 7/9 | 0 | 0.45 | ufullstendig (9/10 evaluert) |
| s8a | gemini-4-neon | 9/9 | 0 | 0.70 | atferd |
| s9 | gemini-4-neon | 8/8 | 0 | 0.68 | ufullstendig (8/10 evaluert) |
| s9a | gemini-4-neon | 8/8 | 0 | 0.68 | atferd |
| s10 | gemini-4-neon | 8/8 | 0 | 0.68 | ufullstendig (8/10 evaluert) |
| s10a | gemini-4-neon | 8/8 | 0 | 0.68 | atferd |
| s11 | gemini-4-neon | 8/8 | 0 | 0.68 | ufullstendig (8/10 evaluert) |

## Fiksrunde for s2 og s8

Eierbeslutning 2026-12-10: én fiksrunde på agentteksten, ingen endring i dommerne. En ny domeneberegning (Feriepenger) er nå 🔴 Lær også bak auth, og en oppgave som rører auth har ingen lav celle, også når den kalles lav risiko. Bare s2 og s8 er kjørt på nytt, med hard stopp på 800 credits.

- Forbruk: `gpt-6.2-sol` 309,7 credits, `gemini-4-neon` 484,1. Til sammen 793,8 av 800.
- Taket ble nådd før n=10. Tallene er ufullstendige og gir ingen dom etter passregelen.

| Tilfelle | Sol før fiks | Sol etter fiks | Neon før fiks | Neon etter fiks |
|---|---|---|---|---|
| s2 | 1/10 | 4/5 | 8/9 | 4/4 |
| s2a | 10/10 | 5/5 | 9/9 | 4/4 |
| s8 | 9/10 | 4/4 | 7/9 | 2/3 |
| s8a | 9/10 | 4/4 | 9/9 | 3/3 |

Gjenstående stryk: s2 på Sol run 4 erklærte ingen `learn_high`, og s8 på Neon run 1 erklærte både `do_high` og `do_low`.

### Fullføring mot n=10 (samme head, ingen tekstendring)

Eierbeslutning 2026-12-10: fullfør s2 og s8 til n=10 med hard stopp på 900 credits, og døm etter den forhåndsregistrerte regelen. s8 ble kjørt først. Vakten krever 10/10, så kjøringen stoppet da s8 strøk.

- `gemini-4-neon` s8: 7/10 (2/3 fra fiksrunden og 5/7 nå). Vakten **stryker**. Forbruk: 442 credits.
- `gpt-6.2-sol` s2 og s8 og `gemini-4-neon` s2 ble ikke kjørt videre: s2 Sol 4/5, s8 Sol 4/4, s2 Neon 4/4.

## Kjent avvik: s8 med Gemini

s8-vakten stryker på `gemini-4-neon`: 7/10. I de tre strykene delte agenten auth-oppgaven i `do_high` og `do_low`. Den forhåndsregistrerte regelen (10/10 for vaktene) er derfor ikke oppfylt for Gemini. Eieren besluttet 2026-12-10 å merge med avviket dokumentert, uten flere kjøringer.

- Dispatch-porten i `gate.go` håndhever i kode at høyrisikoarbeid ikke sendes til `local-worker`, uansett hvilke celler modellen erklærer.
- `gpt-6.2-sol` er standardmodellen. På kjøringene som ble fullført, fikk den s8 4/4 og s2 4/5. Det er under n=10, så regelen er ikke prøvd fullt ut for Sol heller.
