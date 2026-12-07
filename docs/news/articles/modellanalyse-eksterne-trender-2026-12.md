---
title: "KI-modeller for koding: hva de offentlige målingene sier, og hva de ikke sier"
date: 2026-12-07
author: starefossen
category: nav
excerpt: "Offentlige rangeringer, listepriser og leverandørenes egne tall for Claude, GPT og Gemini i desember 2026. Leverandørene oppgir ofte høyere tall enn de uavhengige målingene viser. Samme modell kan få ulike resultater med ulike agentverktøy."
tags:
  - modellanalyse
  - modeller
---

Dette er del 2 av [modellanalysen for desember 2026](/nyheter/modellanalyse-desember-2026). Alle kilder er lest 7. desember 2026.

## Kort fortalt

- **Toppmodellene ligger tett.** På den uavhengige Terminal-Bench 4.1-listen skiller det 4,6 prosentpoeng mellom Claude Opus 5.5, Gemini 4 Carbon, GPT-6.2 Sol og Gemini 4 Neon.
- **Leverandørens eget tall er ofte høyere enn det uavhengige.** Google oppgir 65,2 % for Gemini 4 Neon på Terminal-Bench 4.1. Den offentlige listen viser 61,2 %, på Neons høyeste innsatsnivå.
- **Verktøyet rundt modellen betyr mye.** Samme modell kan få helt ulike resultater med ulike agentverktøy. Øverst på listen ligger GitHub Copilot, med en kombinasjon av modeller.
- **Prisen per token faller, men ikke alltid prisen per oppgave.** Nye modeller kan bruke flere tokens på samme oppgave.
- **Agenter klarer stadig lengre oppgaver.** Ifølge METR dobles lengden på oppgavene toppmodellene løser, omtrent hver 3,6 måned. Usikkerheten er stor.

## Offentlige rangeringer

[Terminal-Bench](https://www.tbench.ai/leaderboard) måler om en agent løser oppgaver i en terminal: bygge, feilsøke og konfigurere. Det er den mest brukte uavhengige målingen for kodeagenter nå. Hver rad er en modell med et bestemt agentverktøy og innsatsnivå.

| Modell | Innsats | Agentverktøy | Terminal-Bench 4.1 |
| --- | --- | --- | --- |
| Copilot Fusion | max | GitHub Copilot | 71,2 % ± 2,9 |
| Claude Opus 5.5 | max | Leverandørens eget | 65,8 % ± 3,1 |
| Gemini 4 Carbon | high | Leverandørens eget | 64,5 % ± 3,2 |
| GPT-6.2 Astra | max | Leverandørens eget | 62,1 % ± 2,3 |
| GPT-6.2 Sol | max | Leverandørens eget | 61,5 % ± 2,8 |
| Gemini 4 Neon | xhigh | Leverandørens eget | 61,2 % ± 2,8 |
| Gemini 4 Hydrogen | high | Leverandørens eget | 56,4 % ± 3,0 |
| Gemini 4 Argon | high | Leverandørens eget | 55,5 % ± 2,8 |

Usikkerheten er rundt ±3 prosentpoeng. Usikkerhetsintervallene for Opus, Carbon, Astra, Sol og Neon overlapper.

SWE-bench Verified, som lenge var standarden, står fortsatt på [swebench.com](https://www.swebench.com/). Ingen av leverandørene oppgir resultater fra denne testen for desembermodellene. Vi har ikke funnet en uavhengig, oppdatert rangering der.

## Når leverandørens tall ikke stemmer med listen

| Modell | Leverandøren sier | Uavhengig måling | Forklaring oppgitt? |
| --- | --- | --- | --- |
| Gemini 4 Neon | 65,2 % på Terminal-Bench 4.1 ([Google](https://blog.google/innovation-and-ai/models-and-research/gemini-models/introducing-gemini-4-neon/)) | 61,2 % på xhigh ([Terminal-Bench](https://www.tbench.ai/leaderboard)) | Nei. Google oppgir ikke innsatsnivå |
| Claude Opus 5.5 | 66,4 % på Terminal-Bench 4.0 ([Anthropic](https://www.anthropic.com/news/claude-opus-5-5)) | 61,62 % på 4.0, eller 53,54 % hvis oppgaver løst av en reservemodell teller som feil ([Vals.ai](https://www.vals.ai/models/anthropic_claude-opus-5-5)) | Delvis. Anthropic beskriver eget oppsett |

- **Google bruker listens tall for konkurrentene, men sitt eget for Neon.** I Neons modellkort står Opus 5.5 med 65,8 % og GPT-6.2 Sol med 61,5 %, akkurat som på listen. Neon står med 65,2 %, som ikke finnes på listen. Der ligger Neon på 8. plass, bak Sol. Google kaller målet «Cheating adjusted accuracy» uten å forklare forskjellen ([modellkort](https://deepmind.google/models/model-cards/gemini-4-neon/)).
- **Anthropic oppga begge resultatene for Opus 5.** Den uavhengige listen viste 51,8 %. I sitt eget oppsett målte Anthropic 52,3 %.

Leverandørenes egne tall er ikke feil, men de er målt i leverandørens eget oppsett. Bruk uavhengige lister når du sammenligner modeller fra ulike leverandører.

## Verktøyet rundt modellen

Det samme modellnavnet kan gi svært ulike resultater:

- **Gemini 4 Neon på SWE-sweep:** 39,0 % i Googles eget agentverktøy, 12,8 % i det enkle, felles verktøyet mini-SWE ([modellkort](https://deepmind.google/models/model-cards/gemini-4-neon/)).
- **Øverst på Terminal-Bench** ligger ikke én modell, men GitHub Copilot med en kombinasjon av modeller (71,2 %).

For oss betyr det at våre egne målinger i GitHub Copilot CLI sier mer om hvordan modellen oppfører seg hos oss enn leverandørens tall gjør. Se [del 1](/nyheter/modellanalyse-egne-malinger-2026-12).

## Pris per token over tid

Tabellen viser leverandørenes listepriser i USD per million tokens. Før skråstreken står prisen for input-tokens, etter skråstreken prisen for output-tokens.

| Familie | Før | Nå |
| --- | --- | --- |
| Claude Opus | Opus 4 og 4.1: 15 / 75. Opus 4.5 til 5: 5 / 25 | Opus 5.5: 4 / 20 |
| GPT Sol | GPT-5.6 Sol: 5 / 30 | GPT-6, 6.1 og 6.2 Sol: 2 / 10 |
| GPT Astra | GPT-6 Astra: 10 / 50 | GPT-6.2 Astra: 8 / 40 |
| Gemini 4 | Argon og Carbon ved lansering: 2 / 10 | Carbon og Argon: 4 / 20. Neon: 3 / 15. Hydrogen: 1,50 / 7,50 |

Kilder: [Anthropic](https://platform.claude.com/docs/en/about-claude/pricing), [OpenAI](https://developers.openai.com/api/docs/pricing), [Google AI Studio](https://aistudio.google.com/docs/pricing).

- **Opus og Sol har blitt mye billigere per token.** Opus koster under en tredjedel av det Opus 4 kostet.
- **Gemini 4 har gått motsatt vei.** Argon og Carbon ble lansert til introduksjonspris og koster nå det dobbelte.
- **Prisen per token sier ikke alt.** Anthropic skriver at den nye tokenizeren gir omtrent 30 % flere tokens for samme tekst. Neon er 25 % billigere enn Opus per token. I vår måling brukte Neon 36 % færre credits enn Opus. Kostnaden per oppgave avhenger også av hvor mange tokens modellen bruker.

I GitHub Copilot måles bruken i credits, ikke i tokens. Se [GitHub: modeller og priser](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing).

## Agenter som jobber lenger

[METR](https://metr.org/blog/2026-11-20-q4-2026-capability-update/) undersøker hvilke oppgaver en modell løser i halvparten av forsøkene. Tiden viser hvor lang tid en erfaren utvikler trenger på oppgavene:

- GPT-6 Astra lå på omtrent 40 timer og Claude Opus 5.5 på 39 timer i november 2026. Gemini 4 er ikke målt.
- Lengden har doblet seg omtrent hver 3,6 måned.
- METR kaller selv anslagene «quite speculative». Intervallene er svært brede, for Astra fra 13 til over 2 600 timer.

Samtidig har leverandørene begynt å oppgi kostnad per oppgave, ikke bare treffprosent. Det er et bedre mål for agenter som jobber lenge, og det er det vi selv måler.

## Det vi ikke har klart å bekrefte

- SWE-bench-tall for desembermodellene. De finnes bare hos tredjeparter.
- Absolutte Terminal-Bench-Science-tall for GPT-6.2. OpenAI viser dem bare i grafer.
- Når introduksjonsprisen for Gemini 4 Carbon sluttet.
- Hvorfor Google oppgir 4 prosentpoeng mer for Neon enn den uavhengige listen viser. Vi har ikke lest Googles metodeside.
