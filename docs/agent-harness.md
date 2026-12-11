# Navs agent-harness

> Oversikt over hvordan navikt/copilot styrer AI-kodingsagenter med guides (feedforward) og sensors (feedback). Basert på [Martin Fowlers Harness Engineering](https://martinfowler.com/articles/harness-engineering.html).

## Hva er en harness?

En *harness* er summen av mekanismer som styrer en kodingsagent mot ønsket atferd. Fowler deler dem langs to akser. Computational betyr deterministisk og regelbasert, med samme resultat uansett kontekst. Inferential betyr AI-basert, der modellen tolker intensjon og gir kontekstavhengig veiledning.

| | Computational | Inferential |
|---|---|---|
| **Guide** (feedforward, styrer *før* handling) | Lintere, typesjekk, codemods, CLI-verktøy | Instruksjonsfiler, agenter, skills |
| **Sensor** (feedback, korrigerer *etter* handling) | Tester, CI-sjekker, helsesjekk | Code review-agenter, arkitekturreview |

En moden harness dekker alle fire kvadranter og kobler dem sammen i automatiserte feedback-løkker.

### Scope og telleprinsipp

Denne inventaren teller konkrete artefakter, altså filer, verktøy og endpoints. Når vi skriver «16 instruksjoner» mener vi 16 `.instructions.md`-filer. Orkestrering (nav-pilot, CI-workflows) er lista separat, siden det er infrastruktur som *binder* kvadrantene sammen.

## Relasjon til bevisst KI-bruk (#187)

Grønn/rød sone-rammeverket (skillen `deliberate-ai-use`, med reglene som alltid gjelder i `deliberate-ai-use.instructions.md`) styrer *utviklerens kompetanse*, ikke koden direkte. Det er et governance-lag som ligger over Fowlers harness-modell.

- Grønn sone er en feedforward guide for når utvikleren kan delegere til KI. Det betyr ikke at koden er trygg: les gjennom før merge.
- Rød sone er en feedforward guide for når manuell koding bygger kritisk kompetanse.
- Risiko er en egen akse: høyrisikokode skriver agenten selv i små steg, og et menneske ser over før merge (se `deliberate-ai-use.instructions.md`).
- Generer-så-forstå er en menneskelig refleksjonspraksis. Ikke en teknisk sensor, men en organisatorisk feedback-mekanisme.

Dette faller utenfor Fowlers scope, som handler om å styre agenter. Det er likevel forutsetningen for at harnessen gir kompetanseverdi og ikke bare kodekvalitet.

## Inventar: Navs harness-komponenter

### Computational guides (5 kategorier)

Deterministiske verktøy og konfigurasjoner som begrenser agentens handlingsrom *før* den handler, uavhengig av LLM-tolkning.

| Komponent | Hva den gjør | Livssyklus | Automatisert? |
|-----------|-------------|------------|---------------|
| `.mise.toml` + `hack/`-skript | Orkestrerer `mise check` (fmt, lint, typecheck), `mise test`, `mise build` | Pre-commit, CI | Automatisert |
| `.nais/`-manifester | Kubernetes-konfigurasjon: ressursgrenser, helsesjekk, auth, tilgangspolicyer | Pre-deploy | Halvautomatisk (via CI) |
| Dockerfile-standarder | Chainguard-baseimages, multi-stage builds | Pre-build | Manuell |
| `ratchet:pin` / `ratchet:lint` | Pinner GitHub Actions til SHA (supply chain-sikkerhet) | Pre-commit | Manuell |
| EditorConfig / Prettier / ESLint-konfig | Formatering og stilregler som håndheves deterministisk | In-session + CI | Automatisert |

### Inferential guides (70 artefakter)

AI-basert veiledning som former LLM-ens atferd gjennom naturlig språk. De er inferential fordi modellen *tolker* dem framfor å håndheve dem mekanisk.

| Komponent | Antall | Livssyklus | Automatisert? |
|-----------|--------|------------|---------------|
| `.github/copilot-instructions.md` | 1 global | Pre-session (Copilot leser automatisk) | Automatisk |
| `instructions/*.instructions.md` | 16 filer | In-session (pattern-matchet til filtype) | Automatisk |
| `AGENTS.md` | 1 global | Pre-session (Copilot leser automatisk) | Automatisk |
| `agents/*.agent.md` | 13 agenter | In-session (bruker nevner `@agent`) | Manuell |
| `skills/*/SKILL.md` | 32 skills | In-session (agent delegerer) | Halvautomatisk |

**Totalt:** 1 + 16 + 7 + 1 + 13 + 32 = **70 inferential guide-artefakter**

**Styrke:** Agentene forklarer *hvorfor*, ikke bare *hva*.

### Computational sensors (8 artefakter)

Deterministiske sjekker som gir feedback *etter* handling. De signaliserer pass eller fail uten AI-tolkning.

| Sensor | Hva den fanger | Livssyklus | Automatisert? |
|--------|---------------|------------|---------------|
| `mise check` (per app) | Formatering, lint, typesjekk, tester | Post-code / CI | Automatisert i CI, manuell in-session |
| CI-workflows (5 app-spesifikke) | Build-feil, testfeil, formatavvik som PR-blokkering | Post-commit (PR) | Automatisert |
| `mise:skills:lint` | Token-budsjett og strukturvalidering av skills | Pre-publish | Manuell |
| `docs:check` | Generert dokumentasjon matcher kilde | Pre-commit | Manuell |
| Trivy / zizmor | CVE-skanning og GitHub Actions-sikkerhet | Pre-commit | Manuell |
| Nais-helsesjekker | `.isalive`, `.isready`, `/metrics` | Post-deploy | Automatisert (plattformen) |
| `copilot-customization-sync.yml` | Driftdeteksjon i downstream-repoer, lager PR | Ukentlig (schedule) | Automatisert |

### Inferential sensors (8 artefakter)

AI-baserte feedback-mekanismer som vurderer kvalitet kontekstuelt.

| Sensor | Domene | Livssyklus | Automatisert? |
|--------|--------|------------|---------------|
| `@code-review-agent` | Feil, sikkerhet, Nav-konvensjoner | In-session | Manuell (bruker ber) |
| `@security-champion-agent` | Trusselmodellering, GDPR, hemmeligheter | In-session | Manuell (delegert fra code-review) |
| `@accessibility-agent` | WCAG 2.1/2.2, Aksel-mønstre, tastaturnavigasjon | In-session | Manuell (delegert) |
| `$observability-setup` | Metrikk-instrumentering, tracing, varsling | In-session | Manuell (delegert) |
| threat-model skill | STRIDE-A trusselanalyse | In-session (on-demand) | Manuell |
| nav-deep-interview skill | Avdekker blindsoner i prosjekter | In-session (on-demand) | Manuell |
| nav-architecture-review skill | Arkitektur-ADR med flerperspektiv | In-session (on-demand) | Manuell |
| security-review skill | Kodesjekk før commit/push/PR | In-session (on-demand) | Manuell |

**Merk:** Menneskelig code review i PR-prosessen er også en feedback-mekanisme, men ligger utenfor denne tekniske inventaren.

### Orkestrering (6 komponenter)

Infrastrukturen som binder kvadrantene sammen. Den telles for seg, siden den ikke er en guide eller sensor i seg selv.

| Komponent | Funksjon |
|-----------|----------|
| `nav-pilot` CLI | Installerer og oppdaterer customization-filer i downstream-repoer |
| `copilot-customization-sync.yml` | Ukentlig workflow som oppdager drift og lager PR-er |
| `publish-skills.yaml` | Publiserer skills til GitHub Copilot Marketplace ved push |
| `copilot-metrics` (Naisjob) | Daglig innsamling av Copilot-bruksmetrikk til BigQuery |
| `copilot-adoption` (Naisjob) | Ukentlig skanning av 700+ repoer for customization-adopsjon |
| `my-copilot` (portal) | Selvbetjening, oppdagelse, statistikk, abonnement |

## Livssyklusposisjon

Hvor i utviklerflyten harnessen griper inn:

| Stadium | Computational | Inferential |
|---------|--------------|-------------|
| **Pre-session** | `mise.toml`-orkestrering, nav-pilot-installer, EditorConfig | AGENTS.md, `copilot-instructions.md` (automatisk lest av Copilot) |
| **In-session** | Prettier/ESLint auto-fix | 16 instructions (pattern-matchet), 13 agenter + 32 skills on-demand |
| **Pre-commit** | `ratchet:pin`, `docs:check`, `skills:lint` (manuelt) | `@code-review-agent` / `@security-champion-agent` (manuelt) |
| **CI (post-commit)** | `mise check` + per-app workflows (format, lint, test, build) → PR-blokkering | Ingen agentbaserte sensors; menneskelig review er utenfor teknisk harness |
| **Post-deploy** | Nais helsesjekker, readiness-prober | Ingen agentbasert feedback |
| **Asynkront** | Copilot-metrikkinnsamling (daglig), adopsjonsskanning (ukentlig), sync-driftdeteksjon | Ingen automatisk agentdrevet analyse |

Bare den computational siden er dekket etter commit.

## Koblingsstatus

### Tett koblet (aktive feedback-løkker)

- ✅ `mise check` → CI → PR-blokkering → utvikler fikser (computational guide → computational sensor → handling)
- ✅ Instructions + agents → Copilot genererer med constraints (inferential guide → kode)
- ✅ Nais helsesjekk → auto-restart ved feil (computational sensor → plattformhandling)
- ✅ `publish-skills.yaml` → Marketplace (inferential guide-distribusjon)
- ✅ `copilot-customization-sync` → PR ved drift (computational sensor → oppdatering)

### Løst koblet (manuell aktivering)

- ⚠️ `@code-review` + spesialistagenter: Bruker må eksplisitt nevne agenten
- ⚠️ Trivy/zizmor-skanninger: Utvikler må kjøre manuelt
- ⚠️ Skills (nav-plan, threat-model, nav-deep-interview): On-demand, aldri automatisk utløst
- ⚠️ `mise check` in-session: Agenter *refererer* til den, men kjører den ikke alltid selv

Det som ikke er koblet i det hele tatt, står som gap under.

## Identifiserte gap

### Gap 1: Ingen inferential sensors i CI, PR eller etter deploy

**Status quo:** `@code-review-agent` og `@security-champion-agent` finnes, men kjører bare når en utvikler ber om det i en session. Ingen automatisk AI-basert review på PR-er, og ingen AI-analyse av produksjonslogger eller hendelser etter deploy.

**Konsekvens:** Kodekvalitetssjekker som krever kontekstuell vurdering (arkitekturbrudd, sikkerhetsimplikasjoner, aksessibilitetsproblemer) fanges bare opp hvis utvikleren husker å spørre.

**Mulig tiltak:** En CI-workflow som trigger `@code-review-agent` på PR-diffen. Det krever at agenten kan kjøre headless, uten VS Code.

### Gap 2: `mise check` kjører ikke *inne i* agent-sessions

**Status quo:** Alle agenter og instruksjoner *refererer* til `mise check` («kjør etter endringer»), men agenten gjør det ikke alltid selv som selvkorrigering. Det er post-hoc feedback, ikke in-loop.

**Konsekvens:** Agenter kan generere kode med lint-feil som først fanges i CI, sent i løkken.

**Mulig tiltak:** Copilot CLI kjører allerede `mise check` via tool-loopen sin. Problemet er at instructions *oppfordrer* framfor å *kreve*. Fowlers anbefaling er å gjøre computational sensors til obligatoriske gates i agentens tool-execution.

### Gap 3: Ingen drift-sensorer

**Status quo:** Ingenting overvåker kontinuerlig:

- Dead code-akkumulering
- Test mutation quality (er testene meningsfulle?)
- Arkitektur-fitness (overholder koden definerte arkitekturregler over tid?)
- Runtime SLO-brudd som grunnlag for agentforslag

**Konsekvens:** Harnessen fanger problemer ved *endring*, gjennom CI-sensorene, men ikke problemer som *akkumuleres* over tid.

**Mulig tiltak:** Periodiske Naisjobs som kjører statisk analyse og rapporterer drift. Lav prioritet, dette er avansert harness-modenhet.

### Gap 4: Ingen lukket feedback-løkke mellom metrikk og guide-tuning

**Status quo:** BigQuery samler inn bruksdata (DAU, språk, funksjoner), og adopsjonsskanneren kartlegger customization-bruk. Ingen mekanisme bruker dataen til å *justere* guides eller sensors.

**Konsekvens:** Vi vet *at* ting brukes, men ikke *om de hjelper*. Fowler stiller spørsmålet slik: «If sensors never fire, is that high quality or inadequate detection?»

**Mulig tiltak:** Kvartalsvis manuell gjennomgang av metrikkdataen, med justering av instruksjoner og skills. Automatisering her er prematur.

## Modenhetsvurdering

| Kvadrant | Modenhet | Kommentar |
|----------|----------|-----------|
| Computational guides | ⭐⭐⭐⭐ | Sterk dekning, lint, typesjekk og CI-pipeline på plass |
| Inferential guides | ⭐⭐⭐⭐⭐ | Svært sterk, 70 artefakter, bredt domenedekning |
| Computational sensors | ⭐⭐⭐⭐ | God CI, men mange manuelle steg som kunne automatiseres |
| Inferential sensors | ⭐⭐ | Finnes, men alle er manuelt aktiverte, ingen i CI eller etter deploy |

Harnessen er altså sterk på feedforward og svak på automatisert feedback. Neste steg ifølge Fowler er å koble inferential sensors tettere til CI og post-deploy.

## Referanser

- [Martin Fowler: Harness Engineering](https://martinfowler.com/articles/harness-engineering.html)
- [Anthropic: Effective Harnesses for Long-Running Agents](https://www.anthropic.com/engineering/effective-harnesses-for-long-running-agents)
- [OpenAI: Harness Engineering](https://openai.com/index/harness-engineering/)
- [Stripe: Minions, one-shot end-to-end coding agents](https://stripe.dev/blog/minions-stripes-one-shot-end-to-end-coding-agents)
- [navikt/copilot#213](https://github.com/navikt/copilot/issues/213), tracking issue
- [navikt/copilot#209](https://github.com/navikt/copilot/issues/209), effektdokumentasjon
