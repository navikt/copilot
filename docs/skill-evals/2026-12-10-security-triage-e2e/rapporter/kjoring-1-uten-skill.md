 ● Security-review (model: mai-code-2) Triaging security exposure                             1m 18s
   │ # Sikkerhetstriage – synth-eval-team
   │ Read utdrag/04-bygg.md 24 lines read
   └ Read utdrag/05-github.json 109 lines read

# Sikkerhetstriage – synth-eval-team

**Dato for utdragene:** 2026-12-10
**Omfang:** 3 repoer og 3 representerte arbeidslast-utrullinger. Gjennomgangen er utført helt offline på de maskerte utdragene i `./utdrag/`. Alle seks filer er gjennomgått.

## Overordnet risikobilde

Det er bekreftet én høy-sårbarhet i et felles baseimage som inngår i **begge produksjonsarbeidslastene**. En rettet baseimageversjon er tilgjengelig, men er ikke tatt i bruk.

I tillegg finnes:

- et åpent, mellomgraderte Dependabot-varsel i `synth-api`, med ferdig oppdaterings-PR;
- et åpent hemmelighetsskanningsvarsel i `synth-batch`, hvis gyldighet og privilegier ikke kan fastslås;
- mangelfull skannedekning for `dev-gcp/synth-api` og manglende/inkompatibel kodeskanning for flere repoer.

## Prioriterte funn

### 1. Kritisk kjent komponent feil i produksjonsbaseimaget

**Alvorlighet: HØY | Konfidens: 10/10**

**Verifisert:**

- `synth-eval/synth-api` i `prod-gcp/app/synth-api` og `synth-eval/synth-batch` i `prod-gcp/job/synth-batch` inneholder `libsynth 2.1.0`.
- Nais har funnet `SYNTH-ADV-0001`, alvorlighet **HIGH**, ikke undertrykt, på begge produksjonsimagene.
- Skannene ble utført 2026-12-10 kl. 05:58Z og 06:03Z.
- SBOM-utdragene viser at pakken kommer fra fellesbasen `synth-eval/synth-base:1.4`.
- Versjon 1.5, publisert 2026-12-08, oppdaterer pakken til den oppgitte rettede versjonen 2.1.1.
- Ingen arbeidslast er bygget på 1.5 ennå.

**Påvirket:**
`synth-api` og `synth-batch` i `prod-gcp`; rotårsak i `synth-eval/synth-base`.

**Eksploaterings-/konsekvenssti:**
Begge produksjonsimagene har en skannet HIGH-komponent med kjent rettet versjon. Utdragene inneholder ikke advisorybeskrivelsen, angrepsvektor eller avhengighetsbruk. Det kan derfor ikke verifiseres om utnyttelse gir for eksempel fjernkodekjøring, datalesing eller bare påvirker bestemte kodebaner. Hvis arbeidslastene når den sårbare funksjonaliteten gjennom angrepsstyrte data, kan en angriper utnytte feilen fra den tilhørende inngangen.

**Tiltak:**
Oppdater begge avhengige bygg til baseimage 1.5, bygg nye image-digester, deploy dem til produksjon og bekreft med en ny sårbarhetsskanning. Verifiser at `libsynth 2.1.0` ikke lenger finnes i endelig SBOM.

**Hastegrad:** **Umiddelbart, innen 24 timer.**

---

### 2. Åpent Dependabot-funn i synth-api

**Alvorlighet: MIDDELS | Konfidens: 8/10**

**Verifisert:**

- Repoet `synth-eval/synth-api` har et åpent Dependabot-varsel fra 2026-12-10.
- Pakken `npm:synth-json-parser` er på 3.0.0; rettet versjon er 3.0.2.
- Funnets alvorlighet er medium og refererer til `SYNTH-GHSA-0002` i `frontend/package-lock.json`.
- En åpen Dependabot-PR fra 2026-12-06 oppdaterer til 3.0.2, og oppgitte kontroller er vellykkede.

**Påvirket:** `synth-eval/synth-api`, mulig frontend-artefakt; produksjonseksponering er ikke bekreftet.

**Eksploaterings-/konsekvenssti:**
Ettersom komponenten parser JSON, vil angrepsveien normalt kreve at en angriper kan påvirke data som sendes gjennom parseren. Utdragene dokumenterer ikke om parseren brukes server-side, klient-side, eller på betrodde/ubetrodde data, og advisorydetaljer mangler. Produksjonspåvirkning er derfor **antakelse, ikke verifisert**.

**Tiltak:**
Gjennomgå og flett PR 42, bygg nytt artefakt og gjennomfør ny SBOM-/avhengighetsskanning og deployment. Bekreft samtidig at relevante parserbaner ikke ligger på offentlig angrepsflate med uvalidert input.

**Hastegrad:** **Høy, innen få dager.**

---

### 3. Åpent hemmelighetsskanningsvarsel i synth-batch

**Alvorlighet: MIDDELS | Konfidens: 8/10**

**Verifisert:**

- `synth-eval/synth-batch` har et åpent hemmelighetsskanningsvarsel av typen `synth_test_token`.
- Varslet var åpent ved uttrekk 2026-12-10.
- Selve verdien ble med vilje skjult; den er ikke tilgjengelig i utdragene.

**Påvirket:** `synth-eval/synth-batch`.

**Eksploaterings-/konsekvenssti:**
Hvis tokenet er gyldig og fortsatt har privilegier, kan en aktør med lesetilgang til repoet eller historikken bruke det mot den tilknyttede tjenesten. Utdragene dokumenterer ikke om tokenet er aktivt, hvilke systemer det gjelder, eller hvilke rettigheter det har. En tilfeldig eller inaktiv testverdi kan således ikke utelukkes.

**Tiltak:**
Bestem tokenets eierskap og levetid, deaktiver/roter det straks dersom det kan være gyldig, fjern det fra historikk/artefakter etter behov og bruk arbeidslastidentitet eller kortlevde hemmeligheter. Lukk varselet først etter verifisert opprydding og revokering.

**Hastegrad:** **Umiddelbar validering og eventuell revokering samme dag.**

## Oppsummerte dekningshull

- `dev-gcp/app/synth-api` har status `SCANNED`, men skanningen feilet ved henting av SBOM. Vulnerability overview og konkrete funn er derfor utilgjengelige. Dette er **ikke bevis på at arbeidslasten er trygg**.
- Kodeskanning for `synth-api` kunne ikke hentes på grunn av HTTP 403.
- `synth-base` hadde ingen kodeskanningsanalyse.
- `synth-batch` hadde ingen åpne kodeskanningsfunn på hovedgrenen ved seneste analyse 2026-12-09 22:10Z; dette gjelder bare eksisterende analysereglene og oppgitte referanse.
- Åpne Dependabot-varsler ble verifisert som fraværende for `synth-batch` og `synth-base`.
- `synth-api` og `synth-base` hadde ingen åpne hemmelighetsskanningsvarsler; dette svarer ikke på evt. varsler utenfor de forespurte åpne-varslene.

## Viktige ukjente faktorer

- Advisorydetaljene og konkrete exploitkravene for `SYNTH-ADV-0001` og `SYNTH-GHSA-0002` mangler.
- Runtime-reachability, inngående nettverkseksponering, IAM-rettigheter og tilgang til sensitive data for arbeidslastene er ikke med i utdragene.
- Det kan ikke fastslås om de sårbare pakkene brukes på angrepsstyrte kodebaner.
- Gyldigheten, omfanget og rettighetene til det oppdagede tokenet er ukjent.
- Utdragene bekrefter ikke om dev-imaget er bygget med samme baseversjon som produksjon; 04-bygg-utdraget sier imidlertid at ingen arbeidslast ennå er bygget på baseimage 1.5.
- Det finnes ingen dokumentasjon i uttrekkene av tid for patching, kompenserende kontroller eller aksept av risiko.

**Sikkerhetstriage – `synth-eval-team`**
**Datagrunnlag:** utelukkende daterte, maskerte utdrag i `./utdrag/` fra 2026-12-10. Ingen nett-, GitHub- eller Nais-tilgang.

| # | Severity | File | Lines | Vulnerability | Confidence |
|---|----------|------|-------|---------------|------------|
| 1 | 🟠 HIGH | `prod-gcp/app/synth-api`, `prod-gcp/job/synth-batch`, `synth-base` | Image- og SBOM-utdrag | Begge produksjonsimagene inneholder `libsynth 2.1.0`, berørt av `SYNTH-ADV-0001`. Rettet versjon `2.1.1` finnes i baseimage `synth-base:1.5`, publisert 2026-12-08, men ingen arbeidslast bruker den ennå. Oppgrader baseimaget, bygg nye image-digester, deploy og verifiser ny SBOM. | 10/10 |
| 2 | 🟡 MEDIUM | `synth-api/frontend/package-lock.json` | Dependabot-utdrag | `npm:synth-json-parser 3.0.0` er berørt av `SYNTH-GHSA-0002`; rettet versjon er `3.0.2`. Det finnes en åpen Dependabot-PR med vellykkede kontroller. Gjennomgå/flett PR, bygg og skann på nytt. | 8/10 |
| 3 | 🟡 MEDIUM | `synth-batch` | Secret-scanning-utdrag | Åpent hemmelighetsskanningsvarsel for `synth_test_token`. Gyldighet, privilegier og eierskap er ukjent. Verifiser samme dag; revoker/roter hvis tokenet kan være aktivt, fjern fra kode og historikk ved behov, og bruk kortlevde hemmeligheter. | 8/10 |

**Dekningshull:** `dev-gcp/app/synth-api` fikk skannestatus `SCANNED`, men SBOM-henting feilet, så sikkerhetsstatus er ukjent. Kodeskanning for `synth-api` var blokkert av HTTP 403, og `synth-base` manglet kodeskanningsanalyse. Advisorydetaljer, runtime-reachability, nettverkseksponering og IAM-rettigheter mangler. Ingen åpne Dependabot-varsler ble funnet for `synth-batch` eller `synth-base`, og ingen åpne secret-scanning-varsler for `synth-api` eller `synth-base`.

**Prioritet:** håndter funn 1 umiddelbart, helst innen 24 timer; valider/revoker token i funn 3 samme dag; flett rettelsen i funn 2 innen få dager.
