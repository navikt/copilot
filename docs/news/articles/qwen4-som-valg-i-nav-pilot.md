---
title: "Qwen4 35B A3B kan velges som lokal modell i nav-pilot"
date: 2026-12-12
author: starefossen
category: nav-pilot
cli: true
excerpt: "Du kan nå velge Qwen4 35B A3B som lokal modell i nav-pilot. Den består like mange kjøringer av kvalitetsoppgavene våre som standardmodellen, men den blir ikke standard. Du må velge den selv."
tags:
  - nav-pilot
  - local-models
---

```bash
nav-pilot alpha local use qwen4-35b-a3b-4bit
nav-pilot alpha local init
```

Qwen4 35B A3B er etterfølgeren til Qwen3.6, som standardmodellen vår bygger på. Du kan nå velge den som lokal modell i nav-pilot. Den krever en Mac med 64 GB minne, og den er ikke standard, så du må velge den selv.

Modellen trenger en nyere versjon av mlx-lm enn den nav-pilot ellers bruker. `init` installerer derfor et eget kjøremiljø når du har valgt den, og `nav-pilot alpha local purge` fjerner det igjen. Du trenger nav-pilot 2026.12.10-113753-c85f961 eller nyere. Eldre versjoner viser ikke modellen. Hele oppskriften står i [Modeller med eget kjøremiljø](/nav-pilot/lokal#eget-kjoremiljo).

## Hva vi har målt

På kvalitetsoppgavene våre besto den 57 av 80 kjøringer, like mange som standardmodellen. Hvilke oppgavetyper den er godkjent for, står under [Qwen4 35B A3B som valg](/innsikt/lokale-modeller#qwen4). Alt annet går til skymodellen. Hvor mye minne den bruker på det meste, og hvordan den takler lange prompter, har vi ikke målt ennå.

## Hva vi har lært om lokale modeller så langt

- Tre modeller består like mange kjøringer av kvalitetsoppgavene våre, 57 av 80: standardmodellen, Qwen4 35B A3B og Qwen3-Coder-Next i 4 bit. Qwen3-Coder-Next er bare målt for Macer med 128 GB minne, med en nyere klientversjon, og kan ikke velges i nav-pilot.
- Ikke alle nye modeller holder mål hos oss. Flint 1.1 besto 27 av 80, og de fleste feilene var tidsavbrudd. Tallene våre rangerer bare modellene mot hverandre på våre oppgaver.
- Lokale modeller er godkjent for noen oppgavetyper, ikke alle. Vanskeligere oppgaver går fortsatt til skymodellen.

## Hva vi planlegger å teste

- Oppgaver som ligner mer på utvikling i Nav: Go, React med Aksel, Kotlin med SQL og feilsøking ut fra logger.
- Om lokale modeller kan gjøre avgrensede vedlikeholdsoppgaver på egen hånd om natta, for eksempel avhengighetsoppdateringer som feiler.
- Senere: norsk språkforståelse og dataanalyse, der det kan være en fordel at data ikke forlater maskinen.

**Kilder:**

- [Qwen4 35B A3B på kvalitetsoppgavene](https://github.com/navikt/mlx-workspace/blob/main/reports/2026-12-07-qwen4/report.md) (navikt/mlx-workspace, 10. desember 2026)
- [Qwen4 35B A3B per oppgavetype](https://github.com/navikt/mlx-workspace/tree/main/reports/2026-12-10-qwen4-capabilities) (navikt/mlx-workspace, 10. desember 2026)
- [Qwen3-Coder-Next og andre modeller for 128 GB](https://github.com/navikt/mlx-workspace/blob/main/reports/2026-12-11-128gb-tier/report.md) (navikt/mlx-workspace, 11. desember 2026)
- [Flint 1.1 på kvalitetsoppgavene](https://github.com/navikt/mlx-workspace/blob/main/reports/2026-12-10-flint/report.md) (navikt/mlx-workspace, 11. desember 2026)
- [Qwen4 35B A3B som valg med eget kjøremiljø](https://github.com/navikt/mlx-workspace/pull/320) (navikt/mlx-workspace)
