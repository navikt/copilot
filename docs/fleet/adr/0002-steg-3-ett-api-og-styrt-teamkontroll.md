# 0002: Steg 3, ett API og styrt teamkontroll

## Status

Forslag 4. desember 2026. Bygger på [0001](0001-ett-grensesnitt-to-kontrollplan.md) og eierbeslutningene i [#3315](https://github.com/navikt/copilot/issues/3315), [#3322](https://github.com/navikt/copilot/issues/3322), [#3324](https://github.com/navikt/copilot/issues/3324) og [#3369](https://github.com/navikt/copilot/issues/3369).

## Kontekst

Steg 3 skal la team lese og endre MCP-servere i dev og prod gjennom `/api/fleet/v1`, med `environment` som felt. Prod-my-copilot kaller dev-fleet-control. Eier bestemte 4. desember at steg 3 starter nå, bak en bryter som er av i prod, uten ventetid. Eier ønsker også mest mulig styrt kontroll for team over agentprofiler og modellvalg i stedet for sentral policy. Kontrakten er i [fleet-v1-contract.md](../../../apps/fleet-control/docs/fleet-v1-contract.md).

## Beslutning

### 1. Omfang for steg 3

- Servere kan leses og endres (`GET`, `POST`, `PUT`) gjennom `/api/fleet/v1` og siden, i valgt miljø. Godkjenning, tilbakekalling, tilbakerulling, katalog, «Hent verktøy» og agentprofiler er ikke med (steg 4 og 5).
- **Ruter fra prod til dev**, hver som egen oppføring i mottakerens regel for kalleren (metode og sti, aldri jokertegn, aldri hele `/apis/fleet.nav.no/v1alpha1`):
  `GET whoami`, `GET mcpservers`, `GET namespaces/{ns}/mcpservers`, `POST namespaces/{ns}/mcpservers`, `GET namespaces/{ns}/mcpservers/{name}`, `PUT namespaces/{ns}/mcpservers/{name}`, `GET namespaces/{ns}/mcpservers/{name}/history` og `GET .../generations/{n}`. De to siste er lesing og trengs for historikk og utkast på serversiden. Alt annet gir 404 hos mottakeren, også med gyldig token.
- **Bryter:** `fleet_dev_api` i `apps/my-copilot/.nais/prod-gcp.yaml`, standard `false`, mappet til miljøvariabelen `FLEET_DEV_API_ENABLED`. Når den er av, sender prod-my-copilot ingen kall til dev, og dev-seksjonen viser «ikke aktivert». Dev-hosten (`dev-gcp.yaml`) har den på. Den slås på i prod når [#3426](https://github.com/navikt/copilot/issues/3426) er merget og koden for steg 3 er gjennomgått. Eier bekrefter slå-på i PR-en som endrer verdien; den PR-en gjør ingen annen endring.
- **Grenser:** 50 elementer som standard og 200 som maks per side per miljø, 1 MiB per svar. Overskridelse gir `nextCursor` eller `request_too_large`, aldri stille kutting.
- **Idempotency-Key** (valgfri) på `POST` og `PUT`: samme nøkkel, samme bruker og samme innhold innen 24 timer gir det lagrede svaret på nytt. Samme nøkkel med annet innhold gir 409 `invalid_request`. Nøkkelen lagres hos mottakeren per miljø, ikke i my-copilot. Uten nøkkel gjelder dagens regel: tapt svar er `write_outcome_unknown`, avstem med `GET`.
- **404 for det du ikke ser.** En ressurs brukeren ikke kan lese, svarer likt som en som ikke finnes. Publiserte ressurser er synlige for alle innloggede.
- `PUT` bevarer etiketter, annotasjoner og registerfelt, og miljø og korrelasjons-ID skrives første gang (#3322).

### 2. Styrt teamkontroll over agentprofiler og modeller

Fleet-control gir trygge standarder og anbefalinger. Teamet velger selv innenfor harde grenser.

- **Tillatte modeller:** Gemini 4 Neon (standard), Gemini 4 Argon, og GPT-6.x Sol og Astra der agenten kan bruke Copilot-API-et. Hydrogen og Carbon er ikke med. Endring av listen er en eierbeslutning.
- **Veiledning i grensesnittet:** hva hver modell er god til, pris per oppgave og en tydelig advarsel ved dyre valg. Pris vises bare fra vår egen ledger (forbruk logget per kall). Uten måling står det «ikke målt ennå». Anbefalinger fra andres erfaringer merkes som anbefalinger, ikke som våre tall.
- **Harde grenser** (kan ikke velges bort): datareglene (aldri innbygger- eller saksdata, prod-data eller hemmeligheter, håndhevet med policy og lister over tillatte verktøy), listen over tillatte modeller og månedlig kostnadstak per team, fra 50 USD. Teamet hever taket selv med en kort begrunnelse som logges (hvem, når, gammelt og nytt tak). Ingen forhåndsgodkjenning. Plattformteamet får varsel og kan se loggen.
- **Standarder for agentjobber** (anbefalinger, ikke målt av oss): `thinkingLevel: LOW` med `includeThoughts: true`, ellers tenker modellen lenge i stillhet; `maxOutputTokens` rundt 16 000, siden tenking teller med; egne reservekjeder for raske og sterke modeller, avsluttet med en billig modell; tomgangsgrense på minst 180 s; kontekstbuffer, og forbruk (tokens, buffertreff, faktisk modell som svarte) logget per kall fra første dag.
- **Autentisering er utskiftbar:** nå Nais-appens egen GCP-tjenestekonto med `roles/aiplatform.user`, valgt av konfigurasjon og ikke hardkodet. Når fleet-runtime får eget GCP-prosjekt med egen GKE og tjenestekonto, byttes konfigurasjonen. Verken API-et eller teamenes profiler endres. Endepunkt er `aiplatform.eu.rep.googleapis.com` med lokasjon `eu`.
- Dette gjelder profiler i steg 5 og kostnadstaket i #3369. Steg 3 bygger bare dataene og grensesnittet for serverne. Modellveiledning og tak kommer som egne PR-er etter steg 3 (se rekkefølge).

### 3. Tillitsgrense

Alt feiler lukket: avvis, ikke gjett.

| Inndata | Hvem styrer | Slik feiler det lukket |
|---|---|---|
| `environment` | bruker | Lukket enum, 400 `invalid_environment`. Velger aldri URL, audience eller sti. |
| Sti `team`, `name` | bruker | Kanonisk navneregex. Avvik mot håndtaket gir 409. |
| Håndtak og markør | bruker (ugjennomsiktig) | AEAD, utløp, `sub`, felt lik forespørselen. Ukjent nøkkel avviser. |
| `Idempotency-Key` | bruker | Maks 128 tegn, tegnsett begrenset. Bundet til bruker, miljø, metode og sti. Ugyldig gir 400. |
| `spec`, `reason` | bruker | Størrelsesgrense 413, form 422. |
| Bryter `fleet_dev_api` | plattform (Nais-config) | Mangler eller ugyldig verdi tolkes som av. Ingen kall til dev. |
| Person-token (OBO) | bruker via Entra | Mottakeren sjekker utsteder, audience, utløp, godkjent `azp` og personkrav. Appbare token og feil miljø avvises. |
| Kallerens klient-ID i dev | Nais (`AZURE_APP_PRE_AUTHORIZED_APPS`) | Nøyaktig liste. Mangler en forventet ID, avvises alt. |
| Rute fra prod | kode og mottaker | Per-rute-liste hos mottakeren. Ukjent rute gir 404. |
| Svar fra dev | dev-kontrolleren (ikke betrodd) | Merket med utsendt mål, begrenset i størrelse. Elementer fra feil miljø kastes. Tekst er visningsdata. |
| Feiltekst fra backend | kontrolleren | Videresendes aldri, mappes til offentlig kode. |
| Dev treg eller nede | nettverk | Dev-seksjonen er `unavailable` etter 2 s. Prod upåvirket. Ingen reserve mot et annet miljø. |
| Ulik versjon i dev og prod | utrulling | Ukjent årsak gir 503. Ukjente felt ignoreres ved lesing. |
| Teammedlemskap | hver kontroller | Per miljø, aldri slått sammen. `/me` åpner ikke handlinger. |
| Modell, tak, begrunnelse | team | Modell utenfor listen avvises. Tak under 50 USD eller over øvre grense uten begrunnelse avvises. Manglende ledger gir «ikke målt ennå», aldri 0. |
| Modelltilgang (tjenestekonto) | plattform (config) | Ingen konfig gir ingen modellkall. Agenten ser aldri nøkkelen. |

## Konsekvenser

- Prod-my-copilot sin avhengighet av dev er bak en bryter som kan slås av uten utrulling av kode, og som gir en kjent nedgradering (dev-seksjonen skjult).
- Mottakeren må håndheve rutelisten selv, siden ingress bare filtrerer på stien `/apis/fleet.nav.no/v1alpha1` (spike [3317](../spikes/3317-dev-ingress.md)).
- Idempotency krever lagring og opprydding i begge kontrollere.
- Modellpriser og tak er bare så gode som ledgeren. Før den finnes, viser grensesnittet «ikke målt ennå».
- Team får selv ansvar for modellvalg og tak. Plattformteamet mister forhåndskontroll og beholder logg, varsel og harde grenser.
- ROS [#288](https://github.com/navikt/copilot/issues/288) følger eierens justering (ikke hard blokker i pilot), og må være på plass før piloten avsluttes.

## Alternativer

- **Vente en uke med grønn `whoami` før steg 3** (eierens opprinnelige vilkår). Erstattet 4. desember med bryteren.
- **Jokertegn for alle `v1alpha1`-ruter fra prod.** Forkastet: flater som godkjenning, kill switch og jobber blir nåbare.
- **Sentral modellpolicy med forhåndsgodkjent tak.** Erstattet av styrt teamkontroll med logget selvbetjent heving.
- **Idempotency bare i my-copilot.** Forkastet: mister svar ved omstart og kan ikke stoppe en dobbel skriving i kontrolleren.
- **Hardkodet tjenestekonto for Vertex.** Forkastet: flytting til eget fleet-runtime-prosjekt ville kreve kodeendring.

## Rekkefølge for bygging

Alle bak `fleet_dev_api` (av i prod). Hver PR er liten og testes mot to kontrollere.

1. Kontrolleren: rute-for-rute-liste for den prod-klienten, to-klient-sjekk, mottakerbevis for feil `aud` ([#3426](https://github.com/navikt/copilot/issues/3426)).
2. Kontrolleren: `Idempotency-Key` med 24 timers svar, og opprydding.
3. my-copilot: `/api/fleet/v1` for servere (`GET`, `POST`, `PUT`) over én tjeneste, bryteren og miljøvelgende testbackend.
4. my-copilot: serversiden med stablet Dev og Prod, delvis svar, 2 s-budsjett per seksjon.
5. Dev-host: testing. Deretter PR som slår på `fleet_dev_api` i prod, etter #3426 og gjennomgang.
6. Etter steg 3: modellveiledning, tak per team og loggført heving (egne PR-er, med steg 5 og #3369).
