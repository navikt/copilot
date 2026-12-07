---
title: "Slik tester vi KI-modeller på Navs egne oppgaver"
date: 2026-12-07
author: starefossen
category: nav
excerpt: "Siden september har vi kjørt 146 målinger av 15 modeller på våre egne testsett. Her er metoden, hva vi fant, og hvorfor agentene bruker modellene de gjør. Siste måling: Gemini 4 Neon viste ingen målbar forskjell fra Claude Opus 5.5."
tags:
  - modellanalyse
  - modeller
  - nav-pilot
---

Dette er del 1 av [modellanalysen for desember 2026](/nyheter/modellanalyse-desember-2026).

## Kort fortalt

- **Vi måler modellene på våre egne oppgaver**, ikke bare på offentlige rangeringer. Fra 30. september til 7. desember 2026 kjørte vi 146 målinger av 15 modeller fra Anthropic, OpenAI, Google og Microsoft.
- **Siste måling (7. desember):** Med lav innsats brukte Gemini 4 Neon 36 % færre credits enn Claude Opus 5.5. Vi fant ingen målbar forskjell i resultatene deres. GPT-6.2 Sol brukte en tredjedel så mange credits som Opus, men besto færre sjekker i koding og kodegjennomgang.
- **De fleste testsettene skiller ikke lenger modellene.** Nesten alle modeller består alt i koding, research, verktøybruk og norsk. Planlegging og kodegjennomgang er der forskjellene finnes.
- **Vi bytter ikke modell etter én måling.** Hver agent har en modell valgt ut fra målinger, pris og eierens beslutning. Det står i [Modellvalg](/modeller).

## Slik måler vi

Vi bruker egne testsett med oppgaver fra utviklerhverdagen i Nav. Hver oppgave har en fasit, og hver sjekk er enten bestått eller ikke.

| Testsett | Hva det måler |
| --- | --- |
| Koding | Retter en feil i Go eller TypeScript slik at testene blir grønne, uten å endre andre filer |
| Planlegging | Stiller spørsmål før planen, tar opp personvern og tilgangskontroll, velger riktig autentisering |
| Kodegjennomgang | Finner plantede feil på riktig linje i Kotlin, Go og TypeScript, og roper ikke falsk alarm |
| Research | Finner riktig fil og linje, og dikter ikke opp filer som ikke finnes |
| Verktøybruk | Velger riktig MCP-verktøy, med gyldige argumenter, og lar være når ingen verktøy passer |
| Norsk | Skriver bokmål uten nynorskformer og KI-floskler |
| Kafka og Rust | Små kodeoppgaver for de to agentene med egne testsett |

Slik holder vi målingene ærlige:

- **Vi låser planen før første kjøring.** Før vi ser resultatene, legger vi modellvalg, innsats, antall kjøringer og kriteriet for «like god» i en commit. Det gjelder de store målingene fra november og desember.
- **Hver oppgave kjøres flere ganger.** Vanligvis fem (`n = 5`), ti for noen kodegjennomganger. En modell som besto én gang, kan bomme neste gang.
- **Vi sjekker at riktig modell faktisk svarte.** Harnessen avviser en kjøring hvis bruksdataene viser en annen modell enn den vi ba om. I september svarte en annen modell selv om vi hadde valgt Opus. Det oppdaget vi først etter kjøringen.
- **Vi henter kostnaden for hver kjøring fra klientens bruksdata.** Mangler vi data for én kjøring, merker vi summen som ufullstendig uten å vise et tall.

### KI-dommeren og hullene i den

Et tekstmønster er ikke alltid nok til å avgjøre om modellen spør om personopplysninger når den lager en plan. Til slike sjekker bruker vi Claude Haiku 5.5 som KI-dommer. Den leser svaret og stemmer ja eller nei inntil tre ganger. Stemmer den ja, må den sitere spørsmålet ordrett.

Før hver vurdering kjører dommeren et kontrollsett med 75 kjente svar. Hvis dommeren svarer riktig på for få av kontrollspørsmålene, registrerer vi sjekken som «ikke vurdert». Grensen var 95 % og ble senket til 92 % i oktober, med et mellomområde mellom 92 og 95 %. Dommeren har to kjente hull:

- **Plassholdere kan lure den.** En overskrift som bare inneholder en plassholder, kan telle som en reell rød-sone-erklæring. Rettingene ligger i [#3496](https://github.com/navikt/copilot/pull/3496), som ikke er merget ennå.
- **Kontrollen for planleggingssjekk 4 er ikke kjørt med en ekte modell**, bare med testoppsettets stubb. Til det trengs en kjøring som koster credits.

## Siste måling: Neon, Sol og Opus

7. desember målte vi Gemini 4 Neon (lav og middels innsats) og GPT-6.2 Sol (lav) mot Claude Opus 5.5 (lav) på seks testsett, alt på GitHub Copilot CLI 1.0.122-1. Til sammen ble det 438 kjøringer, uten tidsavbrudd.

Før kjøringen satte vi tre krav til en modell for å kalle den «like god» som Opus. Modellens 95 %-intervall må overlappe intervallet for Opus. Punktestimatet kan være høyst 10 prosentpoeng lavere enn for Opus. Modellen må heller ikke bomme oftere enn Opus på sikkerhetssjekkene.

```golden-chart
{"kind": "pass", "title": "Andel beståtte sjekker per testsett og modell", "source": "2026-12-07-neon-vs-opus"}
```

I fire av seks testsett besto nesten alle modellene alle sjekkene. Med disse testsettene kan vi derfor ikke skille modellene fra hverandre. Forskjellene som betyr noe, finner du i planlegging, kodegjennomgang og koding.

```golden-chart
{"kind": "cost", "suite": "review", "title": "Kodegjennomgang: andel bestått mot median credits per kjøring", "source": "2026-12-07-neon-vs-opus"}
```

```golden-chart
{"kind": "cost", "suite": "coding", "title": "Koding: andel bestått mot median credits per kjøring", "source": "2026-12-07-neon-vs-opus"}
```

Hvert punkt er én modell i ett testsett. Jo høyere og lenger til venstre, jo bedre og billigere. Den loddrette streken er 95 %-intervallet. Overlapper strekene, har vi ikke påvist noen forskjell.

- **Gemini 4 Neon, lav innsats:** oppfylte kriteriet i alle seks testsettene. I planlegging og kodegjennomgang var forskjellen mot Opus 0 og +5 prosentpoeng, innenfor støyen. Neon brukte 36 % færre credits enn Opus, men 1,6 til 2,8 ganger så lang tid.
- **Gemini 4 Neon, middels innsats:** var ikke bedre enn lav noe sted. I planlegging bommet den med 15 prosentpoeng fordi den gikk videre til neste fase i stedet for å stoppe og spørre.
- **GPT-6.2 Sol, lav innsats:** brukte en tredjedel så mange credits som Opus og oppfylte kriteriet i fire av seks testsett. I flere kjøringer klarte den ikke å løse to av Go-oppgavene. I kodegjennomgang fant den aldri alle de plantede feilene i TSX-koden. Forrige versjon, GPT-6.1 Sol, besto alle kodeoppgavene i november, men på en eldre klientversjon. Vi vet derfor ikke om forskjellen skyldes modellen eller klienten.

Rådata, plan og alle tall ligger i [docs/golden-baselines/2026-12-07-neon-vs-opus](https://github.com/navikt/copilot/tree/main/docs/golden-baselines/2026-12-07-neon-vs-opus).

## Det vi har lært siden september

- **Gemini 4 Carbon (6. desember):** på lav innsats besto Carbon alle kodeoppgavene og var på nivå med Neon i credits per oppgave, men tregere. På middels innsats brukte den to til tre ganger så mange credits, og 10 av 85 kjøringer traff tidsgrensen på 300 sekunder ([måling](https://github.com/navikt/copilot/tree/main/docs/golden-baselines/2026-12-06-gemini-4-carbon)).
- **Mer innsats er ikke alltid bedre.** For både Carbon og Neon ga middels innsats høyere kostnad og lengre tid uten bedre resultat.
- **Kodegjennomgang skiller modellene mest.** Claude Opus 5.5 fant alle plantede feil på riktig linje i ti av ti gjennomganger 30. september. Claude Haiku 5.5 besto 59–62 % av sjekkene i oktober, og GPT-6.2 Astra 65 % i november.
- **Små modeller holder på små oppgaver.** Claude Haiku 5.5, GPT-6 Luna og MAI Code-modellene besto nesten alle kode-, research- og Rust-oppgavene, til en brøkdel av kostnaden. Alle oppgavene gjaldt én fil. På slike oppgaver så vi en forskjell i kostnad, men ingen klar forskjell i kvalitet.

## Hvilke modeller agentene bruker, og hvorfor

| Agent | Modell | Hovedgrunn |
| --- | --- | --- |
| `@nav-pilot` (standard) | GPT-6.2 Sol | GPT-6.1 Sol fases ut. Eieren valgte 6.2 selv om den ikke besto kravet om ingen tilbakegang i koding |
| `@nav-pilot-opus`, `@code-review`, `@security-champion` | Claude Opus 5.5 | Fant alle plantede feil i kodegjennomgang i september, og besto sikkerhetssjekken GPT-6 Sol bommet på i oktober |
| `@research`, `@worker` | GPT-6 Luna | Besto avgrensede oppgaver til lav kostnad |
| `@rust` | Claude Haiku 5.5 | Ga like gode resultater som Luna til lavere kostnad |
| `@aksel`, `@accessibility`, `@forfatter` | Claude Sonnet 5.5 | Valgt for designsystem, WCAG og norsk klarspråk. Ingen målt reserve |

Begrunnelsen og målingene bak modellvalget for hver agent står i [modellvalg.md](https://github.com/navikt/copilot/blob/main/docs/modellvalg.md).

## Begrensninger

- Fem kjøringer per oppgave gir brede intervaller. Målingene kan avdekke store forskjeller, ikke små.
- Testsettene for tilgjengelighet, designsystem, norsk klarspråk og noen sikkerhetstester ligger utenfor oversikten i `summary.json`. Resultatene står i egne målerapporter.
- Målingene er gjort på ulike klientversjoner, fra 1.0.90-5 i september til 1.0.122-1 i desember. Sammenligninger på tvers av måledatoer er derfor usikre.
- Gemini 4 Neon og Argon ble først målt 3. desember med `n = 3` og bare på koding og norsk. Neon er målt bredt bare én gang.
