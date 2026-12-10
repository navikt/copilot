---
title: "Dette måler vi neste gang"
date: 2026-12-09
author: starefossen
category: nav
excerpt: "Etter målingene i desember har vi fire spørsmål: Skyldes tilbakegangen for GPT-6.2 Sol modellen eller klienten? Er Neon like god på vanskeligere oppgaver? Gir høyere innsats bedre resultater for Opus? Kan vi stole på KI-dommeren?"
tags:
  - modellanalyse
  - modeller
---

Dette er del 3 av [modellanalysen for desember 2026](/nyheter/modellanalyse-desember-2026).

## Kort fortalt

- Målingene i desember svarte på mye, men etterlot fire åpne spørsmål.
- Vi forhåndsregistrerer hver måling og låser kriteriet før første kjøring.
- Resultatene publiseres i [Modellvalg](/modeller) og i nye modellanalyser.

## De fire spørsmålene

**1. Skyldes tilbakegangen i koding for GPT-6.2 Sol modellen eller klienten?**
GPT-6.2 Sol besto 25 av 30 kodesjekker. GPT-6.1 Sol besto 30 av 30 i november, men på en eldre versjon av Copilot CLI. Før GPT-6.1 Sol fases ut, tester vi den med samme versjon av Copilot CLI som vi brukte for GPT-6.2 Sol ([#3562](https://github.com/navikt/copilot/issues/3562)).

**2. Er Gemini 4 Neon like god når oppgavene blir vanskeligere?**
I fire av seks testsett består nesten alle modellene alle sjekkene. Med fem kjøringer per oppgave ser vi bare store forskjeller. Vi øker til ti kjøringer per oppgave i planlegging og kodegjennomgang. Vi vurderer også vanskeligere oppgaver i de fire testsettene ([#3563](https://github.com/navikt/copilot/issues/3563)).

**3. Gjør Opus det bedre med høyere innsats? Hvordan gjør Gemini 4 Hydrogen det på testsettene våre?**
Opus 5.5 er bare målt på lav innsats i desember. Gemini 4 Hydrogen er Googles raskeste og billigste modell i familien og er ikke målt hos oss ([#3564](https://github.com/navikt/copilot/issues/3564)).

**4. Kan vi stole på KI-dommeren?**
Vi kjenner til to svakheter ved KI-dommeren som vurderer planer og kodegjennomganger. Den kan godta en plassholder som svar. Vi har heller aldri kjørt én av kontrollene med en ekte modell. Rettingene ligger i [#3496](https://github.com/navikt/copilot/pull/3496). Kontrollen må kjøres før neste måling som bruker dommeren.

## Hva vi ikke kommer til å gjøre

- **Bytte modell på grunnlag av én måling.** En måling er ett av flere grunnlag. Eieren tar beslutningen.
- **Bruke leverandørens egne tall som fasit.** De er målt i leverandørens oppsett, ikke i vårt. Se [del 2](/nyheter/modellanalyse-eksterne-trender-2026-12).

Har du en oppgavetype du mener vi burde måle? Si fra i [#ki-produktutvikling-diskusjon](https://nav-it.slack.com/archives/C0ASJSZK8P8) på Slack.
