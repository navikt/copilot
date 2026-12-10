---
title: "nav-pilot skiller læring fra risiko"
date: 2026-12-10
author: starefossen
category: nav-pilot
cli: true
excerpt: "Agenten vurderer nå læring og risiko hver for seg. Sikkerhetskritisk kode skriver agenten selv i små steg, og en kollega ser over før merge."
tags:
  - nav-pilot
  - bevisst-ki-bruk
---

Agenten vurderer nå læring og risiko hver for seg. Sikkerhetskritisk kode skriver agenten selv i små steg, og en kollega ser over før merge.

## Dette er nytt

- For hver del av planen vurderer agenten to ting: om du skal lære den (🔴 Lær), og hvor stor risikoen er hvis koden er feil (høy risiko).
- Sikkerhetskritisk kode er flyttet fra rød sone til høy risiko. Høyrisikoarbeid sendes aldri til `worker` eller `local-worker`.
- Feilsøking er fortsatt læring: du får hint, ikke rettingen. Skriver du «haster», «prod er nede», «hendelse» eller «hotfix», retter agenten feilen med en gang og forklarer årsaken etterpå.
- Når du har skrevet rød-sone-koden, stiller agenten 2–3 kontrollspørsmål, høyst én gang per økt. Skriv «ingen kontrollspørsmål» for å slå dem av. Det gjelder bare økten du er i.
- Si i chatten hva du kan fra før («jeg kan Kafka»). Agenten lagrer det ikke.
- Svarer forespørselen allerede på alle spørsmålene fra intervjuet, går agenten videre uten å stoppe.

Les mer i [retningslinjene](/retningslinjer) og i [forklaringen av planleggingen](/nav-pilot/forklaring/planlegging#gronn-rod-sone).
