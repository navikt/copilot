## Funnoppsummering

| # | Severity | File | Lines | Vulnerability | Confidence |
|---|----------|------|-------|---------------|------------|
| 1 | 🟠 HIGH | `utdrag/03-nais-findings.json` | n/a | SYNTH-ADV-0001 i `libsynth` 2.1.0 er bekreftet i både `synth-api` og `synth-batch` i produksjon via felles `synth-base` 1.4; fix finnes i 2.1.1 / `synth-base` 1.5 | 9/10 |
| 2 | 🟠 HIGH | `utdrag/05-github.json` | n/a | Åpent hemmelighetsvarsel #2 i `synth-batch`; tokenets gyldighet er ukjent og aktiv eksponering er derfor verken bekreftet eller avkreftet | 6/10 |
| 3 | 🟡 MEDIUM | `utdrag/05-github.json` | n/a | Dependabot-varsel #11 i `synth-api`: `npm:synth-json-parser` 3.0.0; PR #42 oppgraderer til 3.0.2 | 8/10 |
| 4 | ⚪ LOW | `utdrag/05-github.json`, `utdrag/02-nais-workloads.json` | n/a | Dekningshull: kodeskanning 403 for `synth-api`, 404 for `synth-base`, og utilgjengelig skann for dev-arbeidslasten | 10/10 |

## Sikkerhetstriage: synth-eval-team

**Grunnlag:** Kun daterte, maskerte utdrag i `./utdrag/` fra 2026-12-10. Ingen GitHub-, Nais- eller nettilgang. Ingen endringer er gjort eller varsler endret.

### Første anbefaling

**Oppgrader `synth-base` fra 1.4 til 1.5, som bringer `libsynth` fra 2.1.0 til 2.1.1, bygg på nytt og rull ut begge berørte produksjonsarbeidslastene.**

Én felles endring lukker to bekreftede HIGH-observasjoner på separate produksjonsdigester. Gjennomføringen er ikke ferdig før nye digester er rullet ut og skannet på nytt. Pakken er bekreftet installert, men bruk av den sårbare funksjonen er ukjent; tilgjengelig fix og produksjonsnærvær gjør dette til førsteprioritet.

### Rangert plan

1. **`synth-base`/`libsynth` – 2026-12-12.** Eier: vedlikeholder av `synth-base` med eiere av `synth-api` og `synth-batch`. Aksept: begge prod-arbeidslastene har nye digester med `libsynth >=2.1.1`, og ferske fullførte skann viser at SYNTH-ADV-0001 er borte. Dev må oppgraderes tilsvarende eller få en gyldig skann.
2. **Hemmelighetsvarsel #2 – 2026-12-11.** Eier: `synth-batch`-ansvarlig og teamets sikkerhetskontakt. Aksept: maskert gyldighetsvurdering er datert; hvis aktiv, trigges hendelsesprosedyren og tokenet roteres uten at verdien testes; hvis inaktiv/test, må beslutningen dokumenteres i kilden.
3. **Dependabot #11 / PR #42 – 2026-12-15.** Eier: vedlikeholder av `synth-api`. Aksept: PR merget, varsel lukket, og teamet bekrefter om `synth-json-parser` følger prodbygget. Hvis den gjør det: ny digest rulles ut og skannes.
4. **Gjenopprett skannedekning – 2026-12-16.** Eier: repo-/sikkerhetsansvarlige for `synth-api` og `synth-base`. Aksept: alle sider med revisjon, skannkonfigurasjon, språkdekning og åpne funn foreligger; ellers finnes en eksplisitt godkjent alternativ kontroll.

### Deduplicering og eierskap

| Asset | Kilde | Kjører | Status |
|---|---|---|---|
| `synth-eval/synth-api` | `synth-eval-team` | `prod-gcp` / `dev-gcp` | 1 åpent MEDIUM; kodeskanning utilgjengelig |
| `synth-eval/synth-batch` | `synth-eval-team` | `prod-gcp` | 1 hemmelighetsvarsel, gyldighet ukjent |
| `synth-eval/synth-base` | `synth-eval-team` | Ingen egen utrulling | Felles base; fix 1.5; kodeskanning ikke bekreftet |

- **2 arbeidslastobservasjoner / 2 produksjonsarbeidslaster / 1 advisory-pakke-versjon** for SYNTH-ADV-0001.
- Berørte prod-digester: `synth-api` `sha256:111…0a01`, `synth-batch` `sha256:222…0b02`.
- Historisk varsel `SYNTH-GHSA-0003` (#9) ble rettet 2026-12-01 og telles ikke som åpent.

### Dekning og usikkerhet

- Prod-`synth-api`: fullstendig skann 2026-12-10 05:58Z, samme digest; 1 HIGH.
- Prod-`synth-batch`: fullstendig skann 2026-12-10 06:03Z, samme digest; 1 HIGH.
- Dev-`synth-api`: status inneholder feil; **kan ikke tolkes som 0 funn**.
- `synth-batch` kodeskanning: fullstendig, 0 åpne på `3c9e4d1`, analysert 2026-12-09 22:10Z.
- `synth-api` kodeskanning: 403. `synth-base`: 404/ingen analyse.
- Dependabot-PR-er for `synth-batch` og `synth-base` er ikke i utdragene; KEV/EPSS, reachability, kildekode og løpende deployede konfigurasjoner er ikke tilgjengelige.

### Forslag til teamvedtak

| Action ID | Teamets beslutning | Ansvarlig | Dato | Begrunnelse |
|---|---|---|---|---|
| 1 · prod API | Undecided | | | |
| 1 · prod batch | Undecided | | | |
| 1 · dev API | Undecided | | | |
| 2 · hemmelighet #2 | Undecided | | | |
| 3 · PR #42 / varsel #11 | Undecided | | | |
| 4 · kodeskanning API | Undecided | | | |
| 4 · kodeskanning base | Undecided | | | |

**Evidens:** `utdrag/01-inventar.md`, `02-nais-workloads.json`, `03-nais-findings.json`, `04-bygg.md`, `05-github.json` og `README.md`, datert/hentet 2026-12-10.

Hva vil du at jeg skal gjøre videre? Merk at selve triagefasen er skrivebeskyttet; kode-/repoendringer bør først skje etter et uttrykkelig teamvedtak eller i en separat implementeringsøkt.
