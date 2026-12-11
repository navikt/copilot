# nav-pilot – design og beslutningsgrunnlag

## Formål og omfang

`nav-pilot` er et navigasjons- og beslutningslag rundt Copilot CLI som skal gjøre det enklere å bruke riktige arbeidsformer for riktig type oppgave. Systemet finnes for å redusere støy, bevare kontekst og holde arbeidsflyten konsistent når oppgaver varierer i risiko, kompleksitet og behov for spesialisering.

Denne dokumentasjonen beskriver:

- hvorfor `nav-pilot` finnes
- hvilke prinsipper som styrer designet
- hvilke beslutninger som er låst
- hva som ikke skal drive videre utvikling
- hvordan docs, changelog og agent-prompter henger sammen

Målet er å bevare den opprinnelige intensjonen og hindre at senere endringer glir bort fra researchen og erfaringene som formet systemet.

## Bakgrunn: hvorfor `nav-pilot` eksisterer

`nav-pilot` ble laget fordi generiske Copilot-arbeidsflyter ofte er for brede for NAVs behov. Mange oppgaver krever:

- tydelig faseinndeling
- bevisst skille mellom trygg og risikofylt aktivitet
- styring til riktig spesialist ved behov
- forutsigbar start- og synkatferd
- dokumentasjon som bevarer både struktur og intensjon

Uten en fast modell blir det lett:

- for tidlig implementering
- uklare ansvarslinjer
- blanding av utforskning og endring
- dokumentasjon som beskriver hva, men ikke hvorfor

`nav-pilot` er derfor en koordinerende ramme, ikke bare en samling tips.

## Designprinsipper

| Prinsipp              | Betydning                                                                         |
| --------------------- | --------------------------------------------------------------------------------- |
| Fasedisiplin          | Arbeid skal deles i tydelige faser med ulike mål og risikonivå.                   |
| Rød/grønn-sone        | Sonene sier om utvikleren skal lære dette selv; rød sone får stubber som standard. |
| Spesialistruting      | Oppgaver skal styres mot riktig rolle, ikke presses gjennom én generell flyt.     |
| Lav overraskelse      | Samme type oppgave skal gi samme type håndtering så langt som mulig.              |
| Dokumentert intensjon | Beslutninger skal forklares kort og klart, ikke bare implementeres.               |
| Bevarende endring     | Endringer skal bygge videre på eksisterende modell, ikke erstatte den uten grunn. |

### Fasedisiplin

Faser skal være eksplisitte. Det skal være lett å se om man er i kartlegging, vurdering, planlegging, endring eller verifisering. Dette er en sentral mekanisme for å unngå at utforskning glir over i handling for tidlig.

#### Fasegaten virker, checkpoint-blokka gjorde det aldri

Stopp-og-vent er mekanismen du kan stole på. Golden-test 2 er grønn 7 av 7 i dag og 18 av 18 historisk: på full tier stopper svaret etter Fase 1, med spørsmålene utestående, og venter på bekreftelse.

Formatet er en annen sak. Designet krevde i tillegg en checkpoint-blokk ved hver fasegrense. Den ble aldri sendt: 25 transkripter, fire modeller, tre persona-revisjoner, null blokker. Blokka er fjernet.

Fire forsøk på å få personaen til å sende den feilet:

1. `Output ONLY the checkpoint block`-klausulen ble fjernet (0 av 5).
2. Utgangskriteriet for Fase 1 ble rettet, så det ikke lenger motsa blokka (0 av 5).
3. Blokka ble lagt inn i fasemaskinas tillatte arbeid, i `✅ Always`, og som et utfylt eksempel der den skulle brukes (0 av 3).
4. En kjøring med `--no-instructions` tok de alltid-på skrivereglene helt ut av kontekst (0 av 3).

Punkt 4 avgjorde saken. Med ingenting som konkurrerte om plassen sendte modellen den fortsatt ikke, så instruksjonsfilene var aldri årsaken. Modellen sender hvert eneste felt blokka ville båret, som prosa og tidlig i svaret: tier-dommen, arketypen, blindsonene som nummererte spørsmål, rød sone merket, og en omskrevet bekreftelseslinje. Den utelater beholderen, ikke informasjonen.

Ett felt reproduseres ikke av prosa: blindsone-tellinga `Blindsoner reist: N/11`. Personaen ber om den som én linje, og golden-test 2b rapporterer når den mangler. Den er myk og flytter ikke exit-koden, fordi en permanent rød test er en test folk slutter å lese. Første måling etter at blokka ble fjernet var 0 av 3. Holder det seg der etter en bredere kjøring, er det kravet som skal bort, ikke testen som skal skjerpes.

Historikk: [issue #484](https://github.com/navikt/copilot/issues/484), `badb737c` (#273) innførte blokka, `161c849` (#491) rettet selvmotsigelsene og delte test 2 i en hard oppførselssjekk og en myk formatsjekk.

### Rød/grønn-sone

Sonene svarer på om utvikleren skal lære dette. Risiko er en egen akse: høy risiko gir små steg og menneskelig review, og sendes aldri til `worker` eller `local-worker`. Definisjonen står i `instructions/deliberate-ai-use.instructions.md` og er den eneste kilden. Rød sone er feilsøking, nye konsepter, kjernelogikk og arkitekturbeslutninger; sikkerhetskritisk kode er høy risiko. Grønn sone er boilerplate, teknologi utvikleren kan fra før, konfigurasjon, refaktorering med kjent mål og testdata. For rød sone lager agenten testskjeletter og stubber, med mindre utvikleren eksplisitt ber om implementasjon. Da får utvikleren en sjekkliste for gjennomgang per punkt.

### Spesialistruting

Når en oppgave krever særskilt kompetanse eller høyere presisjon, skal den routes til riktig spesialist i stedet for å behandles som en generell oppgave. Dette er en del av arkitekturen, ikke en ettertanke.

## Beslutningshistorikk og milepæler

### 1. Fasedisiplin som grunnmur

Den første viktige beslutningen var å gjøre faseinndeling til en eksplisitt del av arbeidsformen. Dette ga bedre kontroll over risiko og reduserte blanding av analyse og endring.

### 2. Rød/grønn-sone som operativ modell

Deretter ble rød/grønn-sone etablert for å skille usikkerhet fra gjennomføring. Dette gjorde det enklere å kommunisere status og begrense utilsiktet drift inn i feil arbeidsmodus.

### 3. Spesialistruting

For å unngå at alt ble behandlet likt, ble ruting til spesialister en del av modellen. Det ga bedre presisjon for sikkerhet, migrering, arkitektur og andre høy-risiko områder.

### 4. Launch/sync-atferd

Arbeidsflyten rundt start og synk ble strammere definert for å unngå uforutsigbar atferd og sikre at riktig kontekst er tilgjengelig før videre arbeid.

### 5. Dokumentstruktur

Docs-strukturen ble viktig for å holde beslutninger, retningslinjer og praksis samlet uten å duplisere innhold. Design, changelog og prompts fikk ulike roller.

### 6. OpenCode-export optimalisering

Eksport til OpenCode ble optimalisert for å gjøre innhold mer nyttig i praksis, uten å endre den underliggende modellen. Fokus var representasjon og brukbarhet, ikke ny logikk.

### 7. Spesialister kan være skills, ikke bare agenter

I august 2026 ble `auth`, `nais` og `observability` utfaset som agenter og erstattet av skills (#481). Hver av dem bar et Deprecated-banner som navnga erstatningen, og innholdet ble migrert før filene ble slettet, ikke etterpå.

Beslutningen endrer ikke spesialistruting som prinsipp. Den endrer hvilken form en spesialist kan ha: der behovet er kunnskap og mønstre framfor en egen rolle med eget kontekstvindu, er en skill riktig form.

### 8. Modellvalg per agent

Modell er en egenskap ved hva en agent er til for, ikke ved sesjonen den kjører i. Derfor pinnes modellen per agent framfor per sesjon.

`BuildAgentFrontmatter` skriver nå en `model:`-linje, slik at en materialisert opencode-agent bærer modellen sin til klienten i stedet for å falle tilbake på sesjonens (#490). Samme endring ga copilot Tier 1 en pakke-erklæring. Agentpakken bruker GPT-6 Sol når brukeren ikke har valgt en modell.

Hvordan den linja rangeres mot et `--model` ved oppstart er klientens avgjørelse, ikke nav-pilots, og klientene svarer ulikt. Det er målt og registrert i `docs/nav-pilot-benchmark-og-beslutninger-2026-08.md` §4.3. Ikke skriv en felles presedensrekkefølge inn i dette dokumentet; det finnes ingen.

Konkrete pinner står i `docs/modellvalg.md` og gjentas ikke her, fordi de flytter seg. Prinsippet er det som hører hjemme i dette dokumentet.

Forbehold: per-agent-modell er en kvalitets- og kostnadspreferanse, ikke en sikkerhetskontroll. Målingene i august 2026 fant ingen signifikant forskjell i sikkerhetsatferd mellom modellene som ble testet.

### 9. Målinger skilles ut i eget dokument

Benchmark-tall, konfidensintervaller og beslutningene de bærer ligger i `docs/nav-pilot-benchmark-og-beslutninger-2026-08.md`. Dette dokumentet beskriver designet; det andre registrerer hva som ble målt og hvor usikkert det er. De to skal ikke duplisere hverandre.

## Låste beslutninger / invariants

1. **Fasedisiplin skal bestå**
   - Det er ikke valgfritt eller kosmetisk.

2. **Rød/grønn-sone skal være en del av modellen**
   - Sonene styrer hva utvikleren skriver selv, og listene har én kilde: `instructions/deliberate-ai-use.instructions.md`.

3. **Spesialistruting skal beholdes**
   - Ikke alt skal presses inn i én generell flyt.

4. **Dokumentasjon skal speile intensjon**
   - Ikke bare resultater, men også hvorfor beslutningene ble tatt.

5. **Start- og synkatferd skal være bevisst**
   - For å bevare forutsigbarhet og riktig kontekst.

6. **OpenCode-export kan optimaliseres, men ikke endre mening**
   - Form kan forbedres uten at innholdets rolle glir.

## Hva som ikke skal drive

Følgende skal ikke være primær drivkraft for videre utvikling:

- tilfeldig feature creep
- generiske Copilot-tips som ikke passer arbeidsmodellen
- forenkling som fjerner fasedisiplin
- dokumentasjon som blir mer omfattende, men mindre presis
- ruting som erstatter spesialistvurdering med standardflyt
- endringer som gir kortsiktig enkelhet, men svekker sporbarhet eller trygghet

### Viktig presisering

Noen generiske Copilot CLI-tips gjelder **ikke direkte** for `nav-pilot`. `nav-pilot` er ikke bare en CLI-bruksguide; det er en strukturert beslutningsmodell med egne soner, faser og rutingsregler. Tips som er nyttige i en generell Copilot-kontekst må derfor vurderes mot denne modellen før de tas inn.

## Rolle- og rutingsmodell

`nav-pilot` organiserer arbeid etter type og risiko:

- **Generell koordinering**  
  For oppgaver som handler om retning, struktur og arbeidsflyt.

- **Fag-/domene-spesialister**  
  For sikkerhet, migrering, arkitektur og andre høy-risiko områder.

- **Utforskning vs. gjennomføring**  
  Utforskning hører hjemme i rød sone; verifisert endring hører hjemme i grønn sone.

- **Dokumentasjonsarbeid**  
  Skal støtte beslutninger og gjenbruk, ikke erstatte dem.

Ruting skal alltid ha en grunn: hva er oppgaven, hva er risikoen, og hvilken kompetanse trengs?

## Agentroller og delegasjon

Nav-pilot trenger ikke flere brede hovedroller enn det som allerede finnes. Dagens modell dekker behovet:

- `@nav-pilot` er planner/orchestrator og faseeier.
- `@nav-pilot-opus` er smal, høyrisiko leaf-spesialist.
- `code-review` dekker kode- og PR-review.
- `security-champion` dekker sikkerhetsarkitektur og threat modeling.

### Delegasjonsregel

Spesialistagenter skal være **leaf-only**: de skal løse sitt smale delproblem og ikke delegere videre. Det hindrer rolle-glidning, matcher det faktiske behovet og unngår nested delegation-problemer som `Tool 'task' does not exist`.

### Hva som ikke mangler

- **Ny planner-agent:** ikke nødvendig, fordi `@nav-pilot` allerede er koordinator.
- **Ny bred implementer-agent:** ikke nødvendig. Den smale `worker` er beskrevet under.
- **Ny review-agent:** ikke nødvendig. Review-behovet er allerede delt mellom fase 3, `code-review` og `security-champion`.

### `worker`

`worker` ble lagt til 8. oktober 2026. Den er smal: den utfører én avgrenset oppgave fra en brief og kan ikke delegere videre. Den er en agent og ikke en skill på grunn av modellvalget. Bare en agentfil kan pinne modell; en skill kan ikke. Da kan billige oppgaver gå til GPT-6 Luna mens koordinatoren kjører på en dyrere modell.

### Hva `@nav-pilot` sender videre

Fra 8. oktober 2026 er `@nav-pilot` koordinator i komprimerte og fulle oppgaver. Den klassifiserer, intervjuer, planlegger, sender arbeid videre, kontrollerer og setter sammen. Den skriver ikke applikasjonskode selv.

- Kode, tester og skjelett i grønn sone i fase 4 går til `worker`, eller til `local-worker` når policyen for den finnes og sier at oppgaven skal sendes. Briefen har fem deler: Oppgave, Filer, Endring, Sjekk og Stopp. Koordinatoren leser diffen, kjører sjekken selv, prøver én gang til med smalere brief og tar over hvis det heller ikke går.
- Sikkerhetsperspektivet i fase 3 går til `@security-champion-agent` i fulle oppgaver. De andre perspektivene kan koordinatoren vurdere selv.
- Utforsking av repoet og innhenting av fakta går til `@research-agent`.
- Ikke sendt videre: trivielle oppgaver, forklaringer, feilsøking, vurderinger av enkeltfiler og sikkerhetskritisk kode før stoppet i fase 1. Er agenten ikke installert, sier koordinatoren det og gjør jobben selv.

Fasestoppene, nivåreglene og modellporten til `@nav-pilot-opus` er de samme som før.

### Utfasede spesialistagenter

`auth`, `nais` og `observability` er fjernet (#481, august 2026) og erstattet av skills. Ruting som tidligere gikk til disse agentene går nå til `nav-auth` og `tokenx-auth`, `nais`, `observability-setup` og `observability-debugging`.

Konsekvensen for rutingsmodellen er at «spesialist» ikke er det samme som «agent». Vurderingen står: hva er oppgaven, hva er risikoen, hvilken kompetanse trengs. Svaret kan være en skill.

## Forholdet mellom docs, changelog og prompts

### Docs

Dokumentasjonen er stedet for varige prinsipper, struktur og forklaringer. Den skal gjøre det mulig å forstå systemet uten å lese historikk i etterkant.

### Changelog

Changelog brukes for endringslogg og milepæler. Den skal vise hva som endret seg, når, og gjerne kort hvorfor.

### Prompts

Prompts skal uttrykke ønsket atferd og arbeidsform. De er operative, men skal være i samsvar med designet. Når prompts endres, må de fortsatt respektere fasedisiplin, soner og ruting.

### Samspill

- Docs forklarer **hvorfor**
- Changelog viser **hva som skjedde**
- Prompts styrer **hvordan systemet oppfører seg**

Hvis disse tre divergerer, mister systemet koherens.

## Copilot-CLI-tips kontra nav-pilot-praksis

Noen tips fra den opprinnelige Copilot-bruksanalysen skal brukes som inspirasjon, men ikke kopieres direkte inn i nav-pilot.

| Tips                                  | Vurdering       | Hvordan det skal brukes i nav-pilot                                                         |
| ------------------------------------- | --------------- | ------------------------------------------------------------------------------------------- |
| `/tasks` for å følge agenter          | Ikke relevant   | Nav-pilot bruker fase- og rutingsmodell, ikke task-monitoring som prinsipp.                 |
| `/fleet` for automatisk parallellitet | Ikke relevant   | Parallelitet skal være eksplisitt orkestrering mellom spesialister, ikke en generell modus. |
| `/research` for raskere feilsøking    | Delvis relevant | Oversettes til “research først” før plan eller beslutning.                                  |
| `/plan` for multi-phase roadmaps      | Relevant        | Matcher fase 2 og `$nav-plan` direkte.                                                      |
| `/review` + `security-review`         | Delvis relevant | Oversettes til fase 3 review + `security-champion`/`$security-review` ved høy risiko.       |

## Aktuelle referanser

Behold disse som aktive referanser når nav-pilot videreutvikles:

- `agents/nav-pilot.agent.md` – styrende agentpolicy, fase-maskin og routing
- `agents/nav-pilot-opus.agent.md` – smal, høyrisiko spesialist
- `docs/README.nav-pilot.md` – operativ inngangsside for brukere og bidragsytere
- Endringslogger for [agenter og skills](nav-pilot-changelog/agenter-og-skills.md) og [CLI](nav-pilot-changelog/cli.md)
- `docs/modellvalg.md` – gjeldende modellpinner per agent og prompt
- `docs/nav-pilot-benchmark-og-beslutninger-2026-08.md` – målinger og beslutningsgrunnlag fra august 2026
- `cli/nav-pilot/internal/artifacts/export.go` – OpenCode-export og instruksjonssplitting
- `cli/nav-pilot/internal/artifacts/export_test.go` – regresjonsdekning for eksporten
- `scripts/nav-pilot-golden.sh` – golden-prompt-harness mot levende modeller
- `https://ki-utvikling.nav.no/nav-pilot` – primær dokumentasjon for brukere

Merk at customization-artefaktene ble flyttet fra `.github/` til rotmappa i juni 2026 (#330). Eldre referanser til `.github/agents/` i changeloggen gjelder den gamle plasseringen, ikke dagens.

## Praktisk veiledning for framtidige endringer

Når noe skal endres, bruk denne sjekken:

1. Bryter endringen fasedisiplin eller rød/grønn-sone?
2. Svekkes spesialistruting eller tydelig ansvar?
3. Blir dokumentasjonen mer generell, men mindre sann?
4. Endres launch/sync-atferd på en måte som skaper overraskelse?
5. Er dette en forbedring av form, eller en reell endring av modell?

### Anbefalt praksis

- Behold begrepsapparatet stabilt
- Legg til nye regler bare når de løser et reelt behov
- Dokumenter begrunnelse samtidig med endringen
- Oppdater docs, changelog og prompts samlet når de påvirkes
- Unngå å “rydde” bort begreper som fortsatt bærer designets logikk

## Kort oppsummering

`nav-pilot` er bygget for å gjøre arbeidsflyt mer presis, trygg og sammenhengende gjennom fasedisiplin, rød/grønn-sone og spesialistruting. Designet skal være stabilt nok til å bevare læring, men fleksibelt nok til å forbedres uten å miste retning. Hovedregelen er enkel: endre gjerne formen, men ikke det som gjør systemet begripelig og styrbart.
