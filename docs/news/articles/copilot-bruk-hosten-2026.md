---
title: "Copilot i Nav høsten 2026: mer agent, nyere modeller, høyere kostnad"
date: 2026-12-02
author: starefossen
category: nav
excerpt: "I november brukte rundt 750 personer Copilot i Nav. Agentmodus vokser, gamle chatmoduser forsvinner, og kostnaden økte til rundt 82 000 dollar i november."
tags:
  - copilot
  - bruk
  - kostnad
  - modeller
---

## Kort fortalt

- Rundt 750 personer brukte Copilot i november, 6 % flere enn i september. De bruker det også på flere dager i måneden.
- Agentmodus i chat økte fra rundt 210 til rundt 300 brukere, og interaksjonene ble omtrent tredoblet. Kodefullføring og de gamle chatmodusene går tilbake.
- Folk bytter til nye modellversjoner innen en måned, og de gamle går til null. Nå slår vi av gamle modeller to til tre uker etter at en ny versjon kommer.
- Copilot-sesjoner startet gjennom nav-pilot ble mer enn doblet fra oktober til november.
- Kostnaden etter rabatt økte 26 %, til rundt 82 000 dollar i november. Det er rundt 110 dollar per aktiv bruker, opp fra rundt 90 i september.

## Hva som endret seg

**Mer bruk per person.** Antall brukere økte lite, men hver bruker gjør mer. Fra oktober til november økte interaksjonene 44 %, mens antall brukere økte 3 %. Andelen av månedens brukere som er innom på en vanlig hverdag, økte også.

**Agentmodus vokser.** Agentmodus i chat gikk fra rundt 210 brukere i september og oktober til rundt 300 i november. Kodefullføring falt fra rundt 320 til rundt 250 brukere. Ask og egendefinerte chatmoduser forsvinner.

**Flest bruker Copilot i en editor.** I november brukte rundt 500 personer Copilot i en editor og rundt 410 i terminalen. Copilot CLI er likevel den mest brukte enkeltklienten, foran VS Code og JetBrains-editorene. Antall CLI-brukere gikk litt ned fra september.

**Folk tar i bruk nye modeller raskt.** Claude Sonnet 5 og Claude Opus 5 gikk fra flere hundre brukere til null da nyere versjoner kom. GPT-6.1 Sol gikk fra under ti til rundt 600 brukere.

**Gamle modeller slås av etter to til tre uker.** Siden nesten alle bytter raskt, holder vi ikke lenger gamle versjoner åpne. Når en ny modellversjon er tilgjengelig, slår vi av den gamle etter to til tre uker. nav-pilot bytter standardmodell samtidig.

**Kostnaden vokser raskere enn antall brukere.** Kostnaden økte fra rundt 65 000 dollar i september til rundt 82 000 i november.

## nav-pilot

nav-pilot sender telemetri om sesjonene den starter. Tallene gjelder bare sesjoner startet gjennom nav-pilot, ikke all Copilot-bruk i Nav.

- Antall Copilot-sesjoner gjennom nav-pilot ble mer enn doblet, fra 766 i oktober til 1 609 i november. OpenCode-sesjonene falt fra 401 til 293.
- En typisk Copilot-sesjon står åpen i rundt en time og brukeren sender rundt 20 meldinger til agenten.
- Agenten leser mer enn den skriver: over halvparten av verktøykallene er lesing og søk i koden.
- Oppstart feiler sjeldnere enn før, men fortsatt i rundt 9 % av forsøkene. Vi ser på årsakene.
- De fleste installerer Navs agenter, skills og instrukser for seg selv, ikke i repoet. Av rundt 310 maskiner med nav-pilot i november hadde over 9 av 10 en installasjon for brukeren og rundt 1 av 3 en installasjon i et repo.
- Agenten laster skills selv i 9 av 10 tilfeller. `klarsprak` er skillen den laster oftest.

## Copilot-oppsett i repoene

Vi skanner repoene i navikt hver dag etter filer som tilpasser Copilot. Skanningen ser bare filer som ligger i repoet, ikke det nav-pilot installerer for hver bruker. Tallene gjelder repoer som ikke er arkivert og har fått endringer de siste 30 dagene.

- Andelen aktive repoer med Copilot-oppsett økte fra 26 % i september til 29 % nå (fra 487 til 630 repoer).
- `AGENTS.md` er blitt vanligere: fra 169 til 291 repoer.
- `.github/copilot-instructions.md` er fortsatt vanligst, med 310 repoer.
- 154 repoer har egne skills, og 55 har egne instrukser for Copilot Code Review.

## Hva det betyr for deg som utvikler

- Flere jobber i agentmodus. Er du ny, start med [nav-pilot](/nav-pilot), som setter opp Copilot CLI for Nav.
- Les [god praksis](/praksis) for hvordan du gir agenten nok kontekst og holder kontroll på endringene.
- Når en ny modellversjon kommer, har du to til tre uker før den gamle slås av. nav-pilot bytter standardmodell for deg.
- Velg modell etter oppgaven. [Modelloversikten](/modeller) viser hva som finnes, og [prisene](/priser) hva de koster.
- Fra 2. desember er standardbudsjettet 150 dollar per person i måneden. Trenger du mer, øker du selv på [budsjettsiden](/min-side/budsjett). Les mer i [saken om budsjettet](/nyheter/budsjett-for-premium-foresporsler-fra-1-desember).

## Slik måler vi

Tallene kommer fra GitHubs bruks- og faktureringsdata for Copilot i Nav, fra nav-pilots telemetri og fra en daglig skanning av repoene i navikt. Denne saken viser bare summer for hele Nav, ikke tall for enkeltpersoner eller team. nav-pilot-tallene teller sesjoner, ikke personer. Beløpene er i amerikanske dollar, etter rabatt og avrundet. En aktiv bruker er en person med målt Copilot-aktivitet i måneden.
