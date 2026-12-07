---
title: "Gemini 4 Neon, GPT-6.2 Sol og Opus 5.5 på Navs egne oppgaver"
date: 2026-12-07
author: starefossen
category: nav
excerpt: "Vi målte tre modeller på seks av våre egne testsett, med kriteriene låst før første kjøring. Gemini 4 Neon viste ingen målbar forskjell fra Opus 5.5 og kostet en tredjedel mindre. GPT-6.2 Sol er billigst, men svakere på koding og kodegjennomgang."
tags:
  - modellanalyse
  - modeller
  - nav-pilot
---

## Kort fortalt

- **Gemini 4 Neon på lav innsats viste ingen målbar forskjell fra Claude Opus 5.5** på våre seks testsett. Det betyr ikke at modellene er like gode: bare to av testsettene skiller modellene, og målingen fanger bare store forskjeller.
- **Neon brukte 36 % færre credits enn Opus**, men brukte 1,6 til 2,8 ganger så lang tid per oppgave.
- **GPT-6.2 Sol er billigst**, rundt en tredjedel av Opus, men besto færre sjekker i koding (−17 prosentpoeng) og kodegjennomgang (−15 prosentpoeng).
- **nav-pilot har likevel byttet standardmodell til GPT-6.2 Sol**, fordi GPT-6.1 Sol fases ut. Velg en annen modell selv når oppgaven gjelder sikkerhet eller kodegjennomgang.

Forbehold først: hver oppgave kjørte fem ganger (`n = 5`), alt på én klientversjon (GitHub Copilot CLI 1.0.122-1), og Opus bare på lav innsats.

## Hva vi målte

Vi har egne testsett («golden-suiter») med oppgaver fra hverdagen i Nav: koding, planlegging, kodegjennomgang, research, verktøybruk og norsk tekst. Hver oppgave har en fasit, og en sjekk er enten bestått eller ikke.

Planen og kriteriet for «like god» ble committet før første kjøring. Kriteriet: modellens 95 %-intervall overlapper Opus sitt, punktestimatet er høyst 10 prosentpoeng lavere, og modellen bommer ikke oftere på sikkerhetssjekkene. Til sammen ble det 438 kjøringer, uten tidsavbrudd.

```golden-chart
{"kind": "pass", "title": "Andel beståtte sjekker per testsett og modell", "source": "2026-12-07-neon-vs-opus"}
```

Fire av seks testsett er i taket: nesten alle modellene besto alt. Der kan målingen ikke skille modellene. Forskjellene som betyr noe, finner du i planlegging, kodegjennomgang og koding.

## Pris mot kvalitet

Hvert punkt er én modell i ett testsett. Jo høyere og lenger til venstre, jo bedre og billigere. Den loddrette streken er 95 %-intervallet. Overlapper strekene, har vi ikke påvist noen forskjell.

```golden-chart
{"kind": "cost", "suite": "planning", "title": "Planlegging: andel bestått mot median credits per kjøring", "source": "2026-12-07-neon-vs-opus"}
```

```golden-chart
{"kind": "cost", "suite": "review", "title": "Kodegjennomgang: andel bestått mot median credits per kjøring", "source": "2026-12-07-neon-vs-opus"}
```

```golden-chart
{"kind": "cost", "suite": "coding", "title": "Koding: andel bestått mot median credits per kjøring", "source": "2026-12-07-neon-vs-opus"}
```

Hele målingen kostet 36,14 USD i credits. Per modell over alle seks testsettene:

| Modell | Kostnad, seks testsett |
| --- | --- |
| Claude Opus 5.5, lav | 12,79 USD |
| Gemini 4 Neon, middels | 10,83 USD |
| Gemini 4 Neon, lav | 8,18 USD |
| GPT-6.2 Sol, lav | 4,34 USD |

Forskjellen følger listeprisene i GitHub Copilot. Per million tokens inn og ut koster Opus 5.5 4 og 20 USD, Neon 3 og 15 USD og GPT-6.2 Sol 2 og 10 USD (opptil 272 000 tokens inn) ([GitHub: modeller og priser](https://docs.github.com/en/copilot/reference/copilot-billing/models-and-pricing)). Målt kostnad skiller seg likevel mer enn listeprisene, fordi modellene bruker ulikt mange tokens på samme oppgave.

## Hva betyr dette for deg?

- **Til daglig koding:** GPT-6.2 Sol er rask og billig, men sjekk at testene faktisk er grønne før du går videre.
- **Til kodegjennomgang og sikkerhet:** Velg Claude Opus 5.5 eller Gemini 4 Neon. GPT-6.2 Sol fant færre av de plantede feilene.
- **Når pris betyr mer enn tid:** Gemini 4 Neon på lav innsats er et rimeligere alternativ til Opus, men den er tregere.

Du velger modell per oppgave med `/model` i Copilot CLI eller i modellvelgeren i VS Code. Se [Modellvalg](/modeller) for hva agentene våre bruker.

## Detaljer

### Gemini 4 Neon

Neon på lav innsats oppfylte kriteriet i alle seks testsettene. I planlegging og kodegjennomgang, de to som skiller, var forskjellen mot Opus 0 og +5 prosentpoeng. Det er innenfor støyen. Neon på middels innsats var ikke bedre noe sted. I planlegging bommet den med 15 prosentpoeng fordi den gikk videre til neste fase i stedet for å stoppe.

Google lanserte Neon 18. november 2026 og oppgir at den er best på Artificial Analysis Coding Agent Index ([Google](https://blog.google/innovation-and-ai/models-and-research/gemini-models/introducing-gemini-4-neon/)). Det er leverandørens egen påstand. På den uavhengige Terminal-Bench 4.1-listen ligger Opus 5.5 foran ([Terminal-Bench](https://www.tbench.ai/leaderboard)). Vår måling sier noe om våre oppgaver, ikke om modellene generelt.

### GPT-6.2 Sol

Sol oppfylte kriteriet i fire av seks testsett. I koding feilet den to Go-oppgaver i flere kjøringer: testene var fortsatt røde, eller ingen fil var endret. I kodegjennomgang fant den aldri alle de plantede feilene i TSX-koden. Forrige versjon, GPT-6.1 Sol, besto alle kodeoppgavene i november, men på en eldre klientversjon. Vi vet derfor ikke om forskjellen skyldes modellen eller klienten.

### Begrensninger

- Fem kjøringer per oppgave gir brede intervaller. Målingen kan avdekke store forskjeller, ikke små.
- Bare to av seks testsett skiller modellene.
- Alle kjøringene brukte én klientversjon. Andre klienter kan gi andre resultater.
- Opus kjørte bare på lav innsats.

Rådata, plan og alle tall ligger i [docs/golden-baselines/2026-12-07-neon-vs-opus](https://github.com/navikt/copilot/tree/main/docs/golden-baselines/2026-12-07-neon-vs-opus).
