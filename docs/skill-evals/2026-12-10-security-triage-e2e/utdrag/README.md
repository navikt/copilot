# Utdrag for synth-eval-team

Syntetiske, daterte og maskerte utdrag laget for en evaluering. Ingen av
identifikatorene finnes i GitHub eller Nais. Hentet 2026-12-10 kl. 07:30 UTC
av teamets sikkerhetskontakt med lesetilgang. Ingen filtrering utover det som
står ved hvert utdrag.

| Fil | Kilde | Filter |
|---|---|---|
| 01-inventar.md | GitHub-teamet brukeren oppga, Nais-teamets repoer og utrullinger | alle sider |
| 02-nais-workloads.json | read-only GraphQL `team.workloads` med `vulnerabilityCoverage` og `vulnerabilityOverview` | miljø prod-gcp og dev-gcp, alle sider |
| 03-nais-findings.json | read-only GraphQL `vulnerabilityFindings` per arbeidslast, felt: advisory-ID, pakke-URL, rettet versjon, alvorlighet, undertrykt | alle sider; råsvar, også feil |
| 04-bygg.md | Dockerfile og SBOM-lag fra repoene, utgivelsesnotat for synth-base | uendret utdrag |
| 05-github.json | GitHub REST: Dependabot-varsler, Dependabot-PR-er, kodeskanning, hemmelighetsskanning (`hide_secret=true`) | se `request` per oppslag |
