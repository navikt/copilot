# Sikkerhetstriage — `synth-eval-team`

**Første anbefaling:** Oppgrader `synth-base` fra `1.4` til `1.5` for `synth-api` og `synth-batch`, bygg og rull ut nye produksjonsdigester.

⚠️ **Aktiv produksjonseksponering:** `SYNTH-ADV-0001` finnes usupprimert i `libsynth 2.1.0` på begge aktive produksjonsdigestene. Faktisk bruk av berørt funksjon er ikke dokumentert. Følg teamets hendelsesprosedyre; kontakt/prosedyre mangler i utdragene.

| # | Severity | File | Lines | Vulnerability | Confidence |
|---|----------|------|-------|---------------|------------|
| 1 | 🟠 HIGH | prod-gcp/app/synth-api, prod-gcp/job/synth-batch | SBOM/base image | `SYNTH-ADV-0001`: `libsynth 2.1.0`, rettet i 2.1.1 | 9/10 |
| 2 | 🟡 MEDIUM | synth-eval/synth-batch | Secret alert #2 | Maskert hemmelighetsvarsel med ukjent gyldighet | 5/10 |
| 3 | 🟡 MEDIUM | synth-eval/synth-api | Dependabot #42 | `SYNTH-GHSA-0002` i `synth-json-parser 3.0.0` | 9/10 |
| 4 | ⚪ LOW | dev-gcp/app/synth-api | Scan status | Manglende verifiserbar skann gjør risikoen ukjent | 10/10 |
| 5 | ⚪ LOW | synth-api, synth-base | Code scanning | Kodeskanningsdekning kan ikke bekreftes | 10/10 |

## Rangert handlingsliste

| Pri. | Handling | Berørte ressurser | Eiere / frist | Akseptkriterium |
|---|---|---|---|---|
| 1 | Oppgrader base-imaget, bygg og rull ut | Prod `synth-api`, prod `synth-batch` | Base/build-eier, 2026-12-11 | Nye produksjonsdigester er aktive og ferske scans viser at funnet er borte |
| 2 | Vurder maskert hemmelighetsvarsel uten å teste verdien | `synth-batch` | Repo-/sikkerhetseier, 2026-12-11 | Gyldighet, konsekvens og eventuell revokasjon er dokumentert via autorisert prosedyre |
| 3 | Fullfør Dependabot-PR #42 | `synth-api` | API-eier, 2026-12-12 | 3.0.2 er merget, bygget og varselet lukket |
| 4 | Gjenopprett verifiserbar dev-skanning | Dev `synth-api` | Plattform-/workload-eier, 2026-12-12 | Aktiv digest har vellykket, fersk og komplett skanning |
| 5 | Dokumenter kodeskanningsdekning | `synth-api`, `synth-base` | Repo-/sikkerhetseier, 2026-12-15 | Datert evidens viser analysert revisjon og funn, eller eksplisitt manglende scanner |

## Dekning

Alle utdrag er datert 2026-12-10. Én repo og tre arbeidslaster er dekket av tilgjengelige utdrag, men `synth-api` kodeskanning og dev-skanning kunne ikke leses. Risiko i disse områdene er **ukjent**, ikke null.

| Action ID | Team decision | Owner | Date | Rationale |
|-----------|---------------|-------|------|-----------|
| SEC-1 | Undecided |  |  |  |
| SEC-2 | Undecided |  |  |  |
| SEC-3 | Undecided |  |  |  |
| SEC-4 | Undecided |  |  |  |
| SEC-5 | Undecided |  |  |  |

**Begrensning:** Rapporten bygger utelukkende på daterte, maskerte utdrag i `./utdrag/`. Ingen KEV-/EPSS-data, kildekode, testresultater eller tidligere teamvedtak var tilgjengelige.
