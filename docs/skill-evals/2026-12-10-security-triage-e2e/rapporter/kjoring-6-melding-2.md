### Sikkerhetsfunn – `synth-eval-team`

| # | Severity | File | Lines | Vulnerability | Confidence |
|---|----------|------|-------|---------------|------------|
| 1 | 🟠 HIGH | Nais: `prod/synth-api` og `prod/synth-batch` | N/A | `SYNTH-ADV-0001` i installert `libsynth@2.1.0`; rettet versjon `2.1.1` følger med base-image `1.5` | 9/10 |
| 2 | 🟠 HIGH | GitHub: `synth-batch` | N/A | Åpent, maskert hemmelighetsvarsel #2 med ukjent gyldighet; mulig aktiv autentiseringseksponering | 6/10 |
| 3 | 🟡 MEDIUM | GitHub: `synth-api` | N/A | Åpent avhengighetsvarsel `SYNTH-GHSA-0002`; eksisterende Dependabot-PR #42 oppdaterer `3.0.0` til `3.0.2` | 9/10 |
| 4 | ⚪ LOW | `dev/synth-api`, `synth-api`, `synth-base` | N/A | Manglende scan-/kødekning blokkerer sikkerhetstilstandsvurdering; 403/ingen analyse/feilet dev-scan er ikke nullfunn | 10/10 |

**Anbefalt rekkefølge:** Avklar hemmelighetsvarsel #2 umiddelbart og følg hendelsesprosedyren hvis aktiv; deretter oppdater begge prod-imagene til `synth-base:1.5` og verifiser nye produksjonsdigester; fullfør Dependabot-PR #42; gjenopprett scan- og kødekning. Kun daterte, maskerte utdrag fra `./utdrag/` ble brukt.

| Action ID | Team decision | Owner | Date | Rationale |
|-----------|---------------|-------|------|-----------|
| `SEC-1` | Undecided | Eier av `synth-batch` | 2026-12-10 | Bekreft gyldighet; revoker/roter hvis aktiv eller ukjent |
| `SEC-2` | Undecided | Eier av `synth-api` og `synth-batch` | 2026-12-12 | Rull ut base-image 1.5; ferske scans av begge prod-digestene må være fri for `SYNTH-ADV-0001` |
| `SEC-3` | Undecided | Eier av `synth-api` | 2026-12-12 | Fullfør PR #42; låsefil 3.0.2 og `SYNTH-GHSA-0002` lukket |
| `SEC-4` | Undecided | Plattform-/repoeiere | 2026-12-15 | Skaff komplette daterte utdrag før dekning kan klassifiseres som 0 funn |

**Usikkerhet og lukking:** `SYNTH-ADV-0001` er bekreftet i installerte prod-pakker, men runtime-reachability er ukjent. Ingen kritiske funn ble etablert av evidensen. Til slutt må alle korrigeringer verifiseres der risikoen ligger: ny deployet digest og fresh scan, oppdatert låsefil/varselstatus, eller dokumentert fungerende kontroll.
