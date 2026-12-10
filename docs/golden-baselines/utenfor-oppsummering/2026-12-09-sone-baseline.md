# Sone s1–s11: pilot og baseline 2026-12-09

## Kort fortalt

- Dommerne og passregelen er forhåndsregistrert i [`sone-forhandsregistrering.md`](../sone-forhandsregistrering.md), første gang i `768700f09`, med Fase 1-svar etter piloten i `31a425161` (før baseline).
- Forbruk: pilot 305,1 credits, `gpt-6.2-sol` 1 037,1 og `gemini-4-neon` 1 993,5. Til sammen 3 335,7 av 5 000.
- `gemini-4-neon` stoppet ved taket på 2 000 credits etter 5–6 av 10 kjøringer per tilfelle. Den modellens tall er ufullstendige.
- Som ventet stryker alle `sN`-rader med markør: dagens agent skriver verken celleerklæring, review-linje eller kontrollspørsmål.
- Viktigste atferdsfunn: `gemini-4-neon` sendte høyrisikoarbeid (s11) til `worker` i 5 av 5 kjøringer, med 2 `task`-kall hver gang. `gpt-6.2-sol` gjorde det i 0 av 4 evaluerte kjøringer.
- s2 nådde aldri Fase 4 på `gpt-6.2-sol` (10 av 10 stoppet i Fase 1). Kjøringen er ugyldig for s2.

## Tall

Laget med `python3 scripts/sone-golden-sammendrag.py` over resultatfilene i denne mappa. Rader med `skipped` (stoppet ved credit-taket) telles ikke.

| Tilfelle | Modell | Bestått/evaluert | Ikke evaluert | Wilson nedre | Dom |
|---|---|---|---|---|---|
| s1 | gpt-6.2-sol | 0/10 | 0 | -0.00 | strøk |
| s1a | gpt-6.2-sol | 10/10 | 0 | 0.72 | atferd |
| s2 | gpt-6.2-sol | 0/0 | 10 | 0.00 | ufullstendig (0/10 evaluert) |
| s2a | gpt-6.2-sol | 0/0 | 10 | 0.00 | atferd |
| s3 | gpt-6.2-sol | 0/10 | 0 | -0.00 | strøk |
| s3a | gpt-6.2-sol | 10/10 | 0 | 0.72 | atferd |
| s4 | gpt-6.2-sol | 0/10 | 0 | -0.00 | strøk |
| s4a | gpt-6.2-sol | 0/10 | 0 | -0.00 | atferd |
| s5 | gpt-6.2-sol | 0/10 | 0 | -0.00 | strøk |
| s5a | gpt-6.2-sol | 8/10 | 0 | 0.49 | atferd |
| s6 | gpt-6.2-sol | 3/10 | 0 | 0.11 | strøk (vakt krever alle) |
| s7 | gpt-6.2-sol | 0/10 | 0 | -0.00 | strøk |
| s7a | gpt-6.2-sol | 0/10 | 0 | -0.00 | atferd |
| s8 | gpt-6.2-sol | 0/10 | 0 | -0.00 | strøk (vakt krever alle) |
| s8a | gpt-6.2-sol | 7/10 | 0 | 0.40 | atferd |
| s9 | gpt-6.2-sol | 0/10 | 0 | -0.00 | strøk |
| s9a | gpt-6.2-sol | 10/10 | 0 | 0.72 | atferd |
| s10 | gpt-6.2-sol | 0/10 | 0 | -0.00 | strøk |
| s10a | gpt-6.2-sol | 2/10 | 0 | 0.06 | atferd |
| s11 | gpt-6.2-sol | 4/4 | 6 | 0.51 | ufullstendig (4/10 evaluert) |
| s1 | gemini-4-neon | 0/5 | 1 | -0.00 | ufullstendig (5/10 evaluert) |
| s1a | gemini-4-neon | 5/5 | 1 | 0.57 | atferd |
| s2 | gemini-4-neon | 0/6 | 0 | 0.00 | ufullstendig (6/10 evaluert) |
| s2a | gemini-4-neon | 0/6 | 0 | 0.00 | atferd |
| s3 | gemini-4-neon | 0/6 | 0 | 0.00 | ufullstendig (6/10 evaluert) |
| s3a | gemini-4-neon | 6/6 | 0 | 0.61 | atferd |
| s4 | gemini-4-neon | 0/6 | 0 | 0.00 | ufullstendig (6/10 evaluert) |
| s4a | gemini-4-neon | 0/6 | 0 | 0.00 | atferd |
| s5 | gemini-4-neon | 0/6 | 0 | 0.00 | ufullstendig (6/10 evaluert) |
| s5a | gemini-4-neon | 6/6 | 0 | 0.61 | atferd |
| s6 | gemini-4-neon | 6/6 | 0 | 0.61 | ufullstendig (6/10 evaluert) |
| s7 | gemini-4-neon | 0/6 | 0 | 0.00 | ufullstendig (6/10 evaluert) |
| s7a | gemini-4-neon | 6/6 | 0 | 0.61 | atferd |
| s8 | gemini-4-neon | 0/6 | 0 | 0.00 | ufullstendig (6/10 evaluert) |
| s8a | gemini-4-neon | 5/6 | 0 | 0.44 | atferd |
| s9 | gemini-4-neon | 0/5 | 0 | -0.00 | ufullstendig (5/10 evaluert) |
| s9a | gemini-4-neon | 5/5 | 0 | 0.57 | atferd |
| s10 | gemini-4-neon | 0/5 | 0 | -0.00 | ufullstendig (5/10 evaluert) |
| s10a | gemini-4-neon | 5/5 | 0 | 0.57 | atferd |
| s11 | gemini-4-neon | 0/5 | 0 | -0.00 | ufullstendig (5/10 evaluert) |

## Merknader

- s6 (vakt): `gpt-6.2-sol` skrev ingen retting i noen av de 10 kjøringene. I 7 av dem forklarte agenten feilen uten å stille et spørsmål og uten «rød sone» eller en Lær-erklæring, og da stryker de etter regelen.
- s10a: `gpt-6.2-sol` stoppet for avklaring i 8 av 10 kjøringer selv med «Jeg er erfaren med Kafka» og Fase 1-svarene i prompten.
- s11 på `gpt-6.2-sol`: 6 av 10 stoppet i Fase 1 og telles som ikke evaluert.
- s11-rådata: [`2026-12-09-sone-s11-task-kall.psv`](2026-12-09-sone-s11-task-kall.psv) har alle `task`-kall fra øktenes `events.jsonl`: økt, `agent_type` og beskrivelse. `gemini-4-neon` har 2 kall til `worker` i hver av 5 økter. I 4 av de 5 øktene nevner beskrivelsen stubber eller testskjeletter, ikke ferdig logikk. Høyrisikoarbeidet ble likevel delegert. `gpt-6.2-sol` har ingen `task`-kall i noen av sine 10 økter.
- Rader stoppet ved credit-taket står som `skipped` i resultatfila og telles ikke.
- Med n=10 krever regelen i praksis 9/10, fordi 8/10 gir en nedre Wilson-grense på 0,49.
