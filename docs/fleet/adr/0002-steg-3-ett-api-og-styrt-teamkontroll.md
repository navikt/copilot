# 0002: Steg 3, ett API og styrt teamkontroll

## Status

Forslag 4. desember 2026, oppdatert samme dag med Carbon i stedet for Argon og 6. desember 2026 ved at Carbon avventer pris- og EU-sjekk. Bygger på [0001](0001-ett-grensesnitt-to-kontrollplan.md) og eierbeslutningene i [#3315](https://github.com/navikt/copilot/issues/3315), [#3322](https://github.com/navikt/copilot/issues/3322), [#3324](https://github.com/navikt/copilot/issues/3324) og [#3369](https://github.com/navikt/copilot/issues/3369).

Jobb-API-et (agentjobs) er erstattet av agentøkter og kjøringer ([#3830](https://github.com/navikt/copilot/pull/3830), F171). Det som står om agentjobber under, gjelder nå agentøkter og kjøringer.

## Kontekst

Steg 3 skal la team lese og endre MCP-servere i dev og prod gjennom `/api/fleet/v1`, med `environment` som felt. Prod-my-copilot kaller dev-fleet-control. Eier bestemte 4. desember at steg 3 starter nå, bak en bryter som er av i prod, uten ventetid. Eier ønsker også mest mulig styrt kontroll for team over agentprofiler og modellvalg i stedet for sentral policy. Kontrakten er i [fleet-v1-contract.md](../../../apps/my-copilot/docs/fleet-v1-contract.md).

## Beslutning

### 1. Omfang for steg 3

- Servere kan leses og endres (`GET`, `POST`, `PUT`) gjennom `/api/fleet/v1` og siden, i valgt miljø. Godkjenning, tilbakekalling, tilbakerulling, «Hent verktøy», og agentprofiler hører til steg 4 og 5.
- **Ruter fra prod til dev**, hver som egen oppføring hos mottakeren (metode og sti, aldri jokertegn):
  `GET whoami`, `GET mcpservers`, `GET namespaces/{ns}/mcpservers`, `POST namespaces/{ns}/mcpservers`, `GET namespaces/{ns}/mcpservers/{name}`, `PUT namespaces/{ns}/mcpservers/{name}`, `GET .../{name}/history`, `GET .../{name}/generations/{n}`, `GET namespaces/{ns}/mcpservercatalogentries/{name}` (bare publiserte felt) og `GET namespaces/{ns}/apps` (app-velgeren: skrivebeskyttet, bare teamets apper i navnerommet).
  - `GET mcpservers` godtar bare `limit` (maks 200) og `cursor` (mottakerens markør, sendt videre uendret). Alt annet, også `?all=true`, gir 400 `invalid_request` (venter på #3289). Ruter utenfor listen gir 403.
  - Ruter utenfor listen gir 403 `forbidden` (som i dag), aldri 404, så de ikke kan forveksles med «finnes ikke i dev». my-copilot tolker dem som `unavailable`.
  - Mottakeren starter ikke uten klient-ID for prod-my-copilot, og `delegated`-grenen (agentjobs) kan aldri nås med den klienten.
- **Bryter, to ledd.** (a) Mottaker: dev-fleet-control åpner de nye rutene for prod-klienten bare når `FLEET_PROD_CALLER_ROUTES` er `v1-servers` (standard: bare `whoami`, som i dag). Rulles ut med steg 3-koden i dev og er egen enkel tilbakerulling av autoriteten. (b) Kaller: `fleet_dev_api` i `apps/my-copilot/.nais/prod-gcp.yaml`, standard `false`, mappet til `FLEET_DEV_API_ENABLED`. Kall fra prod til dev krever `true` og at brukerens `sub` er tillatt i `FLEET_DEV_API_SUBS` (fra `fleet_dev_api_subs`, tom som standard). Bruk kommaseparerte SHA-256-hasher av `oid` med 64 små heksadesimale tegn, eller den eksakte verdien `all` for generell tilgang. Ident og `oid` i klartekst skal ikke ligge i `.nais`-filene. Hvis bryteren eller listen mangler eller er ugyldig, eller brukeren ikke er tillatt, viser serversiden bare Prod og gjør ingen nye kall til dev (dagens dev-probe i prod er uendret). Mottakerleddet hører til dev, kallerleddet til prod. Etter [#3426](https://github.com/navikt/copilot/issues/3426) og gjennomgang av steg 3-koden slår en eierstyrt, begrenset aktivering (bare røyktest-konto) på begge, og røyktesten kjøres (#3322) før generell tilgang. Tilbakerulling lukker mottakerrutene og stopper kallertrafikken. PR-en som slår på gjør ingen annen endring.
- **Grenser:** 50 elementer standard og 200 maks per side per miljø, 1 MiB per svar per miljø. Ett element over taket gjør miljøet `unavailable` med `item_too_large`; for stor forespørsel gir 413 `request_too_large`. Aldri stille kutting. Mottakeren får sidedeling og markør (i dag returnerer listen alt).
- **Idempotency-Key** på `POST` og `PUT`; valgfri i API-et, alltid sendt av grensesnittet. Mottakeren lagrer nøkkelen per `(miljø, bruker-oid, metode, sti, nøkkel)` med hash av kanonisk forespørsel, i samme transaksjon som skriving og revisjon. Bare fullførte svar (2xx og deterministiske 409/422) lagres, aldri 401, 403 eller 5xx. Treff gir lagret svar i 24 timer, etter ny sjekk av token og teamtilgang og uten gyldig håndtak. Samtidige kall venter på låsen og får samme svar. Samme nøkkel med annen hash gir 400 `invalid_request` (årsak `idempotency-key`). Bare et eksakt treff på lagret nøkkel går forbi utløpt håndtak. Etter tapt svar avstemmer klienten fortsatt med `GET` i samme miljø før nytt forsøk, også med nøkkel; uten nøkkel eller etter 24 timer gjelder `write_outcome_unknown`.
- **Tidsfrister:** lesing mot dev 2 s totalt per seksjon. Skriving 10 s. Tapt skrivesvar gir `write_outcome_unknown`.
- **Synlighet:** `GET`-rutene for ledelse (utkast, historikk, generasjoner) er begrenset til eierteam og `copilot`, og svarer 404 på det brukeren ikke kan lese. Andre innloggede ser bare publiserte felt gjennom katalogruten. `PUT` bevarer etiketter, annotasjoner og registerfelt under samme revisjonssjekk.

### 2. Styrt teamkontroll over agentprofiler og modeller

Fleet-control gir trygge standarder og anbefalinger. Teamet velger selv innenfor harde grenser. Bygges i steg 5 og #3369, ikke i steg 3.

- **Tillatte modeller:** Gemini 4 Neon (standard) og GPT-6.x Sol og Astra der agenten kan bruke Copilot-API-et. Gemini 4 Carbon er ikke tillatt ennå; den venter til Vertex-pris og EU-tilgjengelighet er sjekket ([spiken](../spikes/vertex-eu-endepunkt.md) sjekket bare Neon). Argon utgår 15. desember 2026, og verken Argon eller Hydrogen er med. Endring av listen er en eierbeslutning. Hver modell godkjennes for team, prosjekt og EU-lokasjon.
- **Veiledning:** hva hver modell er god til, pris per oppgave og tydelig advarsel ved dyre valg. Pris bare fra vår egen ledger; uten måling «ikke målt ennå». Det er visningstekst, ikke tillatelse til å bruke penger.
- **Harde grenser:** datareglene (aldri innbygger- eller saksdata, prod-data eller hemmeligheter; håndhevet med policy og tillatte verktøy), modelllisten og månedlig kostnadstak per team fra 50 USD, for alle modeller også Copilot. Taket håndheves med reservasjon før hvert kall, delt av samtidige jobber, nye forsøk og reservekall. Kan et kall ikke prises eller reservasjonen ikke lagres, starter det ikke. Teamet hever taket selv; hver heving krever en kort begrunnelse og logges (hvem, når, gammelt og nytt tak), uten forhåndsgodkjenning. Eierteamet autoriseres, plattformteamet får varsel.
- **Vertex-vilkår fra #3369 gjelder:** bare syntetiske data i `copilot-dev-e17a` til vilkårslesing, ROS #288 og DPIA er avklart; prod-prosjektet krever egen eierbeslutning (pilotjusteringen av ROS gir den ikke). Leverandørens datacache og forespørsel- og svarlogging er av, og begge må bevises ferskt før et prosjekt slippes inn; «kontekstbuffer» under betyr lokal håndtering. Revisjon og ledger har bare metadata per kall (tid, jobb, team, modell, tokentall), aldri innhold eller tanketekst. Ingen reserve til annen region eller leverandør; ved kvotefeil, regionutfall eller sperret tjenestekonto stopper jobben, selv om en annen tillatt modell finnes. Google-token og nøkler er aldri i sandkassen. En felles proxy for flere team, også med egne kontoer, krever eksplisitt godkjent risiko.
- **Standarder for agentjobber** (anbefalinger, ikke målt av oss): `thinkingLevel: LOW` med `includeThoughts: true`, ellers tenker modellen lenge i stillhet; `maxOutputTokens` rundt 16 000, siden tenking teller med; egne reservekjeder for raske og sterke modeller innen tillatte EU-modeller, sist en billig; tomgangsgrense minst 180 s; lokal kontekstbuffer; forbruk (tokens, buffertreff, modellen som faktisk svarte) logget per kall fra første dag.
- **Autentisering er utskiftbar:** nå Nais-appens egen GCP-tjenestekonto med `roles/aiplatform.user`, valgt av konfigurasjon, ikke hardkodet. Konfigurasjonen skal tåle eget fleet-runtime-prosjekt med egen GKE og tjenestekonto, og senere per team, uten endring i API-et eller profilene. Endepunkt `aiplatform.eu.rep.googleapis.com`, lokasjon `eu`.

### 3. Tillitsgrense

Alt feiler lukket.

| Inndata | Hvem styrer | Slik feiler det lukket |
|---|---|---|
| Nettleserøkt og skriving | bruker | Krever innlogget økt og same-origin på felles skrivevei, før token-veksling. Ingen redirect på backendkall. |
| `environment` | bruker | Lukket enum, 400 `invalid_environment`. Dev-hosten avviser `prod-gcp` med 400 uten kontakt med prod. Velger aldri URL, audience eller sti. |
| Sti, håndtak, markør | bruker | Kanonisk navneregex; AEAD, utløp, `sub`, felt lik forespørselen. Mangler nøkkelsettet, nektes utstedelse og verifisering. |
| `Idempotency-Key` | bruker | Maks 128 tegn, begrenset tegnsett, bundet som over. Ugyldig gir 400. |
| `spec`, `reason` | bruker | 413 for størrelse, 422 for form. |
| `fleet_dev_api`, `FLEET_PROD_CALLER_ROUTES` | plattform | Mangler eller ugyldig: av. Ingen nye kall, ingen nye ruter. |
| Person-token (OBO) | bruker via Entra | Mottakeren sjekker utsteder, audience, utløp, `azp` og person. Appbare token og feil miljø avvises. |
| Klient-ID i dev | Nais | Nøyaktig liste. Mangler forventet ID, starter mottakeren ikke. |
| Rute fra prod | kode og mottaker | Per-rute-liste og spørringsparametere. Ukjent: 403. |
| Svar fra dev | dev-kontrolleren (ikke betrodd) | Merket med utsendt mål, størrelsesbegrenset. Element fra feil miljø gjør dette miljøet `unavailable`. Tekst er visningsdata. |
| Feiltekst | kontrolleren | Videresendes aldri, mappes til offentlig kode. |
| Dev treg, nede eller annen versjon | nettverk og utrulling | Seksjonen er `unavailable`; ukjent årsak gir 503. Prod påvirkes ikke, ingen reserve mot annet miljø. |
| Teammedlemskap | hver kontroller | Per miljø, aldri slått sammen. `/me` åpner ikke handlinger. |
| Modell, tak, begrunnelse | team | Modell utenfor listen avvises. Heving uten begrunnelse avvises. Ledger utilgjengelig: kallet starter ikke. |
| Modelltilgang | plattform (config) | Ingen konfig gir ingen modellkall. |

## Eierbeslutninger 4. desember 2026

- App-velgeren (`GET namespaces/{ns}/apps`) er med i steg 3, som egen oppføring i kallerregelen, skrivebeskyttet og begrenset til teamets apper.
- Begge brytere er godkjent: `fleet_dev_api` (prod-my-copilot) og `FLEET_PROD_CALLER_ROUTES` (dev-fleet-control). Begge er av som standard, og begge må være på.
- `fleet-v1-contract.md` oppdateres om idempotensnøkkelen i bygge-PR 1.

## Konsekvenser

- Bryteren kan slås av uten kodeutrulling, og mottakerleddet fjerner autoriteten også etter tilbakerulling.
- Mottakeren må selv håndheve ruter og spørringer, siden ingress bare filtrerer på stien `/apis/fleet.nav.no/v1alpha1` (spike [3317](../spikes/3317-dev-ingress.md)).
- Idempotency, miljø og korrelasjons-ID på første sentrale skriving, og sidedeling krever endringer i kontrolleren.
- Pris og tak er bare så gode som ledgeren.
- Team får ansvar for modellvalg; plattformen beholder logg, varsel og harde grenser.
- ROS [#288](https://github.com/navikt/copilot/issues/288) er ikke hard blokker i pilot, men må være på plass før pilotslutt.

## Alternativer

- **Vente en uke med grønn `whoami`.** Erstattet 4. desember av bryteren.
- **Jokertegn for `v1alpha1`-ruter fra prod.** Forkastet: godkjenning, kill switch og jobber blir nåbare.
- **Bare kaller-bryter.** Forkastet: mottakeren ville fortsatt gi autoritet etter at bryteren er av.
- **Sentral modellpolicy med forhåndsgodkjent tak.** Erstattet av styrt teamkontroll.
- **Idempotency bare i my-copilot.** Forkastet: kan ikke stoppe dobbel skriving i kontrolleren.
- **Hardkodet tjenestekonto.** Forkastet: flytting til fleet-runtime-prosjektet ville kreve kode.

## Rekkefølge for bygging

Alle bak bryterne (av i prod).

1. Kontrolleren: per-rute-liste (inkl. `apps`), oppdatering av `fleet-v1-contract.md` om idempotensnøkkelen, spørringsvalg, fail-closed oppstart, `FLEET_PROD_CALLER_ROUTES`, mottakerbevis for feil `aud` (#3426). Black-box-tester for avviste ruter.
2. Kontrolleren: miljø og korrelasjons-ID på første skriving, atomiske additive forutsetninger, sidedeling, `Idempotency-Key`.
3. my-copilot: felles tjeneste for `/api/fleet/v1` (servere), skjemaadaptere og UI-regler styrt av målmiljø, `fleet_dev_api`, miljøvelgende testbackend med samme tester mot to kontrollere (blandede versjoner, treg backend, én eller begge nede, tapt skrivesvar, samme navn, revisjon og nøkkel i begge miljøer). ROS-regel velges fra målmiljøet.
4. my-copilot: serversiden med stablet Dev og Prod, delvis svar og 2 s-budsjett per seksjon. Test: prod rendres uten å vente på dev, og bare den feilede seksjonens handlinger slås av.
5. Test på dev-host. Etter #3426 og gjennomgang settes `FLEET_DEV_API_SUBS` til bare røyktestkontoens SHA-256-hash av `oid`, før begge bryterne slås på. Kjør så røyktesten i prod. Først deretter åpnes generell tilgang med `FLEET_DEV_API_SUBS=all`.
6. Etter steg 3: modellveiledning, tak og loggført heving (med steg 5 og #3369).
