---
title: "Dette måler vi neste gang"
date: 2026-12-07
author: starefossen
category: nav
excerpt: "Målingene i desember etterlot fire åpne spørsmål: skyldes GPT-6.2 Sol sin tilbakegang modellen eller klienten, er Neon like god på vanskeligere oppgaver, hva gir Opus på mer innsats, og kan vi stole på KI-dommeren."
tags:
  - modellanalyse
  - modeller
---

Dette er del 3 av [modellanalysen for desember 2026](/nyheter/modellanalyse-desember-2026).

## Kort fortalt

- Målingene i desember svarte på mye, men etterlot fire åpne spørsmål.
- Alle målingene under blir forhåndsregistrert: kriteriet låses før første kjøring.
- Resultatene publiseres i [Modellvalg](/modeller) og i nye modellanalyser.

## De fire spørsmålene

**1. Skyldes GPT-6.2 Sol sin tilbakegang i koding modellen eller klienten?**
GPT-6.2 Sol besto 25 av 30 kodesjekker. GPT-6.1 Sol besto 30 av 30 i november, men på en eldre versjon av Copilot CLI. Vi kjører GPT-6.1 Sol på samme versjon før den fases ut ([#3562](https://github.com/navikt/copilot/issues/3562)).

**2. Er Gemini 4 Neon like god når oppgavene blir vanskeligere?**
Fire av seks testsett er i taket, og med fem kjøringer per oppgave fanger vi bare store forskjeller. Vi måler planlegging og kodegjennomgang med ti kjøringer, og vurderer vanskeligere oppgaver i testsettene som er i taket ([#3563](https://github.com/navikt/copilot/issues/3563)).

**3. Hva gir mer innsats for Opus, og hvor står Gemini 4 Hydrogen?**
Opus 5.5 er bare målt på lav innsats i desember. Gemini 4 Hydrogen er Googles raskeste og billigste modell i familien og er ikke målt hos oss ([#3564](https://github.com/navikt/copilot/issues/3564)).

**4. Kan vi stole på KI-dommeren?**
Dommeren som vurderer planer og kodegjennomganger har to kjente hull: plassholdere kan telle som reelle svar, og én kontroll er aldri kjørt med en ekte modell. Rettingene ligger i [#3496](https://github.com/navikt/copilot/pull/3496). Kontrollen må kjøres før neste måling som bruker dommeren.

## Hva vi ikke kommer til å gjøre

- **Bytte modell på grunnlag av én måling.** En måling er ett av flere grunnlag. Eieren tar beslutningen.
- **Bruke leverandørens egne tall som fasit.** De er målt i leverandørens oppsett, ikke i vårt. Se [del 2](/nyheter/modellanalyse-eksterne-trender-2026-12).

Har du en oppgavetype du mener vi burde måle? Si fra i [#ki-produktutvikling-diskusjon](https://nav-it.slack.com/archives/C0ASJSZK8P8) på Slack.
