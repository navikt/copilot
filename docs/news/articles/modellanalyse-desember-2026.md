---
title: "Modellanalyse desember 2026: hvilken KI-modell til hvilken oppgave"
date: 2026-12-09
author: starefossen
category: nav
excerpt: "Status for alt vi har målt av KI-modeller siden september, hva de offentlige målingene sier, og hvilken modell du bør velge til hvilken oppgave. Gemini 4 Neon viste ingen målbar forskjell fra Claude Opus 5.5 hos oss, og GPT-6.2 Sol er ny standard i nav-pilot."
tags:
  - modellanalyse
  - modeller
  - nav-pilot
---

## Kort fortalt

- **Velg modell etter oppgaven.** GPT-6.2 Sol holder til daglig koding. Til planlegging, sikkerhet og kodegjennomgang bør du bruke en sterkere modell, som Claude Opus 5.5 eller Gemini 4 Neon.
- **På våre seks testsett fant vi ingen målbar forskjell i resultatene til Gemini 4 Neon og Claude Opus 5.5.** Neon brukte 36 % færre credits enn Opus, men tok 1,6 til 2,8 ganger så lang tid.
- **GPT-6.2 Sol er ny standard i nav-pilot** fordi GPT-6.1 Sol fases ut. Den er billigst, men besto færre sjekker i koding og kodegjennomgang enn Opus.
- **GitHub Copilot fjerner Gemini 4 Argon 14. desember 2026.** nav-pilot flytter Argon-brukere til `gemini-4-carbon`.
- **Leverandørenes egne tall ligger ofte over de uavhengige.** Google oppgir 65,2 % for Neon på Terminal-Bench 4.1. Den uavhengige listen viser 61,2 %.
- **Toppmodellene ligger tett på Terminal-Bench.** Samme modell kan få ulike resultater med ulike agentverktøy. Derfor tester vi modellene med verktøyene vi bruker i Nav.

## Hvilken modell til hvilken oppgave

| Oppgave | Bruk | Hvorfor |
| --- | --- | --- |
| Daglig koding, små endringer | GPT-6.2 Sol (standard i `@nav-pilot`) | Rask og billig. Sjekk at testene faktisk er grønne før du går videre |
| Planlegging og arkitektur | `@nav-pilot-opus` (Claude Opus 5.5) | Besto 19 av 20 planleggingssjekker 7. desember, som Neon på lav innsats |
| Kodegjennomgang | `@code-review` (Claude Opus 5.5) | Opus og Neon besto 78–82 % av sjekkene i kodegjennomgang 7. desember, GPT-6.2 Sol 62 % |
| Sikkerhet | `@security-champion` (Claude Opus 5.5) | Agenten byttet til Opus i oktober etter at GPT-6 Sol bommet på en sikkerhetssjekk i 7 av 10 kjøringer |
| Når pris betyr mer enn tid | Gemini 4 Neon, lav innsats | Ingen målbar forskjell i resultatene. Neon kostet mindre enn Opus, men tok lengre tid |
| Norsk tekst, designsystem og universell utforming | `@forfatter`, `@aksel`, `@accessibility` (Claude Sonnet 5.5) | Valgt for klarspråk, Aksel og WCAG. Ingen annen modell er godkjent som reserve |

Du velger modell med `/model` i Copilot CLI eller i modellvelgeren i VS Code. Hver agent har en forhåndsvalgt modell. Se [Modellvalg](/modeller).

## Les mer

1. **[Slik tester vi KI-modeller på Navs egne oppgaver](/nyheter/modellanalyse-egne-malinger-2026-12).** Metoden, de 146 målingene siden september, siste måling av Neon, Sol og Opus, og hvorfor agentene bruker modellene de gjør.
2. **[KI-modeller for koding: hva de offentlige målingene sier, og hva de ikke sier](/nyheter/modellanalyse-eksterne-trender-2026-12).** Offentlige rangeringer, leverandørenes egne tall, prisutvikling og agenter som jobber lenger.
3. **[Dette måler vi neste gang](/nyheter/modellanalyse-neste-malinger-2026-12).** Fire åpne spørsmål og målingene som skal svare på dem.

## Forbehold

- Våre målinger bruker fem kjøringer per oppgave. De fanger store forskjeller, ikke små.
- Fire av seks testsett skiller ikke lenger modellene. Anbefalingene bygger mest på planlegging og kodegjennomgang.
- Modellene endrer seg raskt. Denne analysen gjelder desember 2026.
