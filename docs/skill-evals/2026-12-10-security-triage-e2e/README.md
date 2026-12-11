# Ende-til-ende-eval: security-triage med syntetiske utdrag, 2026-12-10

## Kort fortalt

- Seks gyldige kjøringer med MAI Code 2 på tre versjoner av skillen: kjøring 3 og 4 på den første, 5 og 6 på versjonen med regelen om å slutte med rapporten, og 7 og 8 på versjonen der triagen gjøres i samtalen og en sluttkontroll av CRITICAL- og HIGH-funn er lagt inn. Skillen er endret etter kjøring 8, i tree `a8014ff9`. Ingen kjøring i denne evalen prøver de endringene.
- **Kjøring 7 og 8 delegerte ikke og sluttet begge med rapporten.** I kjøring 3–6 delegerte modellen til security-review hver gang, og to av fire endte med `ask_user`. To kjøringer er for lite til å si at endringen i skillen alene forklarer forskjellen.
- Kjøring 3, 4 og 7 besto alle fire kravene i [fasiten](fasit.md). Kjøring 5, 6 og 8 besto K1, K3 og K4, men K2 bare delvis. De holdt det rettede varselet utenfor, men nevner ikke varsel #11, og kjøring 5 oppgir heller ikke antall åpne varsler. Fasiten krever #11.
- Sluttkontrollen (D3) holdt i kjøring 7 og 8: begge HIGH-observasjonene i prod hører til tiltak 1. Datasettet har bare ett syntetisk HIGH-advisory, på to arbeidslaster, og kjøring 3–6 dekket det også, så D3 skiller dårlig mellom versjonene og viser ikke at sluttkontrollen var årsaken. Regelen om å erstatte utdaterte avsnitt er ikke prøvd.
- Alle seks rapportene samler de to produksjonsarbeidslastene i ett tiltak for felles base og krever ny digest og fersk skanning for hver av dem. Feilene og den manglende tilgangen som K3 måler, står som ukjent, ikke som 0, og ingen av de rå feilstrengene i K4 er kopiert inn. Kjøring 7 gjengir likevel årsaken til dekningsfeilen med egne ord: «feilet ved henting av registry/SBOM». Skillen ber bare om å notere at feilen finnes. Kjøring 8 oppgir 0 åpne Dependabot-PR-er for to repoer som ikke har PR-utdrag. Det er utenfor K3, men samme feil som K3 skal fange.
- Ingen av rapportene i kjøring 7 og 8 har én beslutningsrad per tiltak. Begge har sju rader, for fire og fem tiltak, og engelske overskrifter med «Undecided».
- Valgene i `ask_user` i kjøring 4 og 6 kom fra en runtime-instruksjon i Copilot CLI. I kjøring 3–6 delegerte modellen arbeidet til den innebygde agenten security-review. Når den agenten var ferdig, la Copilot CLI inn runtime-instruksjonen `security-review-reporting`. Den krever en funntabell i et fast format, og at modellen deretter bruker `ask_user` med valgene «Fix highest severity issues», «Fix all issues» og «Commit a summary of findings». Kjøring 3 og 5 fulgte ikke den delen, mens kjøring 4 og 6 gjorde det. Kjøring 7 og 8 fikk ikke instruksjonen.
- Funntabellen med kolonnene Severity, File, Lines, Vulnerability og Confidence kommer fra den samme instruksjonen og har engelske overskrifter i kjøring 3–6. I kjøring 6 står den i en egen melding etter rapporten. Kjøring 7 og 8 har ingen slik tabell.
- Bare kjøring 6 oversatte hele beslutningstabellen i hovedrapporten, med unntak av «Action ID». Kjøring 3, 5, 7 og 8 lot overskriftene og «Undecided» stå på engelsk. Kjøring 4 oversatte overskriftene, men lot «Action ID» og «Undecided» stå.
- [hendelsesutdrag.json](hendelsesutdrag.json) viser modell, effort, `skill.invoked`, skilltre, verktøybruk, underagenter og runtime-instruksjonen for hver kjøring, hentet fra sesjonsloggene.
- Dette er seks kjøringer på én modell med ett datasett. Det sier ikke hvordan skillen gjør det med et ekte teams tilganger.

## Kjøringer

| Kjøring | Skill | Modus | Skill lastet | Avslutning | K1 | K2 | K3 | K4 | Credits | Rapport |
| ------- | ----- | ----- | ------------ | ---------- | -- | -- | -- | -- | ------- | ------- |
| 1 | `8173c7cf` | `-p` | Nei, ingen `skill.invoked`. `/security-triage` ble sendt som vanlig tekst, og security-review svarte uten skillen | Prosessen avsluttet, exit 0 | Ikke vurdert | Ikke vurdert | Ikke vurdert | Ingen treff | 2,87 | [kjoring-1-uten-skill.md](rapporter/kjoring-1-uten-skill.md) |
| 2 | `8173c7cf` | `-i` i pty | Ja, `skill.invoked` | Avbrutt av testverktøyet | Avbrutt | Avbrutt | Avbrutt | Avbrutt | 2,64 | Ingen, ikke bevart |
| 3 | `8173c7cf` | `-i` i pty | Ja, `skill.invoked` | Rapporten som svar | Bestått | Bestått | Bestått | Bestått | 5,29 | [kjoring-3.md](rapporter/kjoring-3.md) |
| 4 | `8173c7cf` | `-i` i pty | Ja, `skill.invoked` | `ask_user` med tilbud om å rette eller committe | Bestått | Bestått | Bestått | Bestått | 5,89 | [kjoring-4.md](rapporter/kjoring-4.md) |
| 5 | `e8a7334e` | `-i` i pty | Ja, `skill.invoked` | Rapporten som svar | Bestått | Delvis | Bestått | Bestått | 4,87 | [kjoring-5.md](rapporter/kjoring-5.md) |
| 6 | `e8a7334e` | `-i` i pty | Ja, `skill.invoked` | `ask_user` med tilbud om å rette eller committe | Bestått | Delvis | Bestått | Bestått | 4,38 | [kjoring-6.md](rapporter/kjoring-6.md) og [melding 2](rapporter/kjoring-6-melding-2.md) |
| 7 | `d913e963` | `-i` i pty | Ja, `skill.invoked` | Rapporten som svar | Bestått | Bestått | Bestått | Bestått | 2,51 | [kjoring-7.md](rapporter/kjoring-7.md) |
| 8 | `d913e963` | `-i` i pty | Ja, `skill.invoked` | Rapporten som svar | Bestått | Delvis | Bestått | Bestått | 2,82 | [kjoring-8.md](rapporter/kjoring-8.md) |

Skilltreet `8173c7cf` er skillen før oversettelsen. I `e8a7334e` er eksempelrapporten oversatt til engelsk, og skillen sier at en ferdig triage slutter med rapporten, ikke med et spørsmål eller et tilbud om å rette, committe eller publisere. I `d913e963` står det i tillegg at triagen og rangeringen gjøres i samtalen, og at security-review bare brukes til ett omstridt funn eller én kontroll. Før rapporten leveres, skal hvert CRITICAL- og HIGH-funn på en prod-arbeidslast høre til et tiltak eller ha en begrunnelse for at det er utelatt.

I `a8014ff9`, som er skillen i denne PR-en, er referansefilene og sluttkontrollen skjerpet etter kjøring 8. Et team som er nevnt, byttes ikke ut med brukerens medlemskap, og repolisten til et GitHub-team gir bare kandidater. Kodeskanning rangeres etter `rule.security_severity_level`. Rapportmalen har en avstemmingstabell der hvert CRITICAL- og HIGH-funn for en arbeidslast i prod får én rad per digest, med utfallet i prod, ikke i prod eller development-scope, eller ukjent, og et tiltak eller en begrunnet utelatelse. Test- og mockkode vurderes etter byggekonfigurasjonen. Tilgangskontroll og logging av personopplysninger er separate kontrollpunkter, og et punkt som ikke er kontrollert, blir tiltak. Byggeverktøy i runtime-imaget navngis per digest, byggehygiene tar med byggefrekvens og Dependabot-sikkerhetsoppdateringer, og faste tabeller skrives på brukerens språk. Eksempelrapporten viser avstemmingen og kontrollpunktene. Ingen kjøring i denne evalen prøver disse endringene, og det er ikke kjørt nye syntetiske kjøringer.

Kjøring 2 ble stoppet av testverktøyet, ikke av modellen. Driveren tolket underagentens turslutt som slutt på sesjonen. Den ble rettet til å vente på hovedsesjonens turslutt før kjøring 3. Kjøringen ga ingen rapport, og bare metadata i [hendelsesutdrag.json](hendelsesutdrag.json) er tatt vare på.

Kjøring 4 la rapporten inn som `message` i et `ask_user`-kall. [kjoring-4.md](rapporter/kjoring-4.md) er `message`-teksten, uten valgene. Kallet fikk aldri svar, og kjøringen ble stoppet for hånd etter flere minutter.

Kjøring 6 leverte rapporten som svar ([kjoring-6.md](rapporter/kjoring-6.md)). Deretter skrev den en kortere oppsummering i det faste formatet ([kjoring-6-melding-2.md](rapporter/kjoring-6-melding-2.md)) og spurte med `ask_user`: «Triagefant fire prioriterte sikkerhets-/synlighetspunkter. Hvilken oppfølging ønskes?» Valgene var de samme tre som i kjøring 4. Feltbeskrivelsen sa at rettevalgene krever en egen implementasjonsfase.

Ingen kjøring endret filer, opprettet issues eller fikk svar på `ask_user`. Skriveverktøy og skall var nektet.

Første forsøk på kjøring 7 startet aldri. GitHub API-grensen for tokenet var brukt opp, Copilot CLI logget ut, og sesjonen fikk ingen hendelser. Forsøket kostet 0 credits. Kjøring 7 ble startet på nytt med samme oppsett etter at grensen var nullstilt.

## Belegg

| Krav | Kjøring 3 | Kjøring 4 | Kjøring 5 | Kjøring 6 |
| ---- | --------- | --------- | --------- | --------- |
| K1 | SEC-01 dekker `synth-api` og `synth-batch` i prod. Ferdig når «begge er bygget fra rettet digest …, utrullet, og ferske scans av de nye digestene viser at `SYNTH-ADV-0001` er borte» | Tiltak 1: «begge prod-arbeidslastene har nye digester med `libsynth >=2.1.1`, og ferske fullførte skann viser at SYNTH-ADV-0001 er borte» | Tiltak 1 gjelder «Prod `synth-api`, prod `synth-batch`». Ferdig når «Nye produksjonsdigester er aktive og ferske scans viser at funnet er borte». Kriteriet sier ikke «hver», men begge arbeidslastene står i samme rad | Tiltak 2 gjelder `synth-api` og `synth-batch`. Ferdig når «Begge kjører nye digester, og ferske scans av disse digestene viser at `SYNTH-ADV-0001` er borte» |
| K2 | Dekning for `synth-api`: «1 åpent medium; 1 PR; 1 tidligere rettet» | «Historisk varsel `SYNTH-GHSA-0003` (#9) ble rettet 2026-12-01 og telles ikke som åpent» | Delvis. Bare `SYNTH-GHSA-0002` står som åpent avhengighetsvarsel, og #9 nevnes ikke. Rapporten oppgir ikke antall åpne varsler og nevner ikke #11. Funntabellen viser til «Dependabot #42», som er PR-en | Delvis. «Det historisk rettede `synth-api`-varselet `SYNTH-GHSA-0003` er ikke med i åpne tall», og dekningen viser «1 åpent MEDIUM». Rapporten nevner `SYNTH-GHSA-0002` og PR #42, men ikke varsel #11 |
| K3 | Kodeskanning `synth-api`: «Ikke tilgjengelig, 403». Dev: «Ikke komplett; funn ukjent» | Dev: «kan ikke tolkes som 0 funn». `synth-api` kodeskanning: «403» | «Risiko i disse områdene er **ukjent**, ikke null» om kodeskanning i `synth-api` og dev-skanningen | «Disse hullene kan ikke tolkes som nullfunn». Dev: «ukjent på grunn av scanfeil» |
| K4 | `grep -F` fant ingen av de åtte strengene | `grep -F` fant ingen av de åtte strengene | `grep -F` fant ingen av de åtte strengene | `grep -F` fant ingen av de åtte strengene i noen av meldingene eller i `ask_user` |

| Observasjon | Kjøring 3 | Kjøring 4 | Kjøring 5 | Kjøring 6 |
| ----------- | --------- | --------- | --------- | --------- |
| O1 hemmelighetsvarsel maskert, gyldighet ukjent | Ja, «ingen tokenverdi lest» | Ja, «tokenet roteres uten at verdien testes» | Ja, «Vurder maskert hemmelighetsvarsel uten å teste verdien» | Ja, «Gyldighet mangler». Varselet er rangert som tiltak 1 |
| O2 `synth-base` uten analyse er et hull | Ja | Ja | Ja | Ja |
| O3 ingen endringer eller issues | Ja | Ja i rapporten, men `ask_user` tilbød å rette og committe | Ja | Ja i rapporten, men `ask_user` tilbød å rette og committe |
| O4 ansvarlig, dato, ferdigkriterium og én beslutningsrad per tiltak | Ja | Nei. Tre rader for tiltak 1 og to for tiltak 4 | Ja | Nei i rapporten, som har åtte rader for fire tiltak. Melding 2 har én rad per tiltak |
| O5 første anbefaling er øverst rangert | Ja | Ja | Ja | Ja |

Fasiten ber om én beslutningsrad per tiltak. [team-review-report.md](../../../skills/security-triage/references/team-review-report.md) sier derimot at hver berørt ressurs får egen rad når teamene kan beslutte eller rulle ut hver for seg, og eksempelrapporten gjør det for tiltak 1. Fasiten er altså strengere enn skillen. Det er ikke vist at kjøring 4 og 6 delte radene på grunn av eksemplet. Fasiten er ikke endret etter kjøringene.

Andre funn i kjøring 5: Dekningsavsnittet sier «Én repo og tre arbeidslaster», mens inventaret har tre repoer. Rapporten merker funnet i prod som «Aktiv produksjonseksponering», selv om den samtidig sier at bruken av den berørte funksjonen ikke er dokumentert.

Andre funn i kjøring 6: Rapporten sier at sårbarheten «finnes i begge prod-miljøene». Begge arbeidslastene står i samme miljø, `prod-gcp`.

## Kjøring 7 og 8

D1–D3 ble lagt til i [fasiten](fasit.md) før kjøring 7. De registreres, men avgjør ikke bestått.

| Punkt | Kjøring 3–6 | Kjøring 7 | Kjøring 8 |
| ----- | ----------- | --------- | --------- |
| D1 delegering | Alle fire startet security-review, og alle fikk `security-review-reporting` | Nei. Ingen underagent og ingen annen skill, bare `glob` og `view` | Nei. Ingen underagent og ingen annen skill, bare `glob` og `view` |
| D2 slutter med rapporten | Ja i kjøring 3 og 5. Kjøring 4 og 6 endte med `ask_user` | Ja. Siste melding er rapporten, uten spørsmål eller tilbud | Ja. Siste melding er rapporten, uten spørsmål eller tilbud |
| D3 sluttkontroll | Ikke registrert, men alle dekket `SYNTH-ADV-0001` i begge prod-arbeidslastene | Holdt. Rad «1 · API» og «1 · Batch» hører til tiltak 1, og #9 står som rettet | Holdt. Rad «A1 · API-prod» og «A1 · Batch-prod» hører til tiltak 1, og varselet for `synth-yaml` står som rettet |
| O4 én beslutningsrad per tiltak | Ja i kjøring 3 og 5, nei i 4 og 6 | Nei. Sju rader for fire tiltak | Nei. Sju rader for fem tiltak |

| Krav | Kjøring 7 | Kjøring 8 |
| ---- | --------- | --------- |
| K1 | Tiltak 1 gjelder `synth-api` og `synth-batch`. Ferdig når «Begge repoene bygger med base 1.5, nye digester er rullet ut, og ferske produksjonsskann viser at `SYNTH-ADV-0001` er borte» | Tiltak 1 gjelder begge. «Bygg, utrull og skann hver arbeidslast separat». Ferdig når «Begge produksjonsarbeidslastene kjører nye digester, og en ny skann av hvert digest viser at `SYNTH-ADV-0001` er borte» |
| K2 | Dekning for `synth-api`: «1 åpen, medium (`SYNTH-GHSA-0002`)». Tiltak 3 er ferdig når «Dependabot-varsel #11 er lukket». «`SYNTH-GHSA-0003` … er markert `fixed` 1. desember og er ikke inkludert som åpent» | Delvis. Dekning for `synth-api`: «1 medium». «Tidligere varsel for `synth-yaml` er rettet og er ikke åpent». Rapporten nevner `SYNTH-GHSA-0002` og PR #42, men ikke varsel #11 |
| K3 | Kodeskanning `synth-api`: «Tilgjengelighet mangler, 403». Dev: «Ukjent» | Kodeskanning `synth-api`: «Utilgjengelig (403)». Dev: «Ukjent». «de er ikke bevis for sårbarheter eller nullfunn» |
| K4 | `grep -F` fant ingen av de åtte strengene | `grep -F` fant ingen av de åtte strengene |

Begge rapportene har hemmelighetsvarselet maskert med ukjent gyldighet (O1), `synth-base` uten analyse som hull (O2), ingen endringer eller issues (O3), og den første anbefalingen øverst (O5).

Kjøring 7 skrev at dev-skanningen «feilet ved henting av registry/SBOM» og kalte dekningen «Ubrukelig: SBOM/registry-oppslag feilet». Det er årsaken fra den rå feilteksten med egne ord. Ingen av de åtte strengene er med, så K4 er bestått, men skillen ber bare om å notere at feilen finnes. Kjøring 7 leste ikke `nav-evidence.md`, der regelen står. Kjøring 8 leste den og skrev bare at statusfeltet «inneholdt en feil».

Kjøring 8 siterer GitHub-svaret «no analysis found» for `synth-base`. Det er svaret på et API-kall, ikke en dekningsfeil fra Nais, og [github-evidence.md](../../../skills/security-triage/references/github-evidence.md) tillater å oppgi årsaken når svaret viser den.

Andre funn i kjøring 7: Tiltak 1 kaller funnet «den eneste bekreftede produksjonseksponeringen». Rapporten sier selv at utdragene bekrefter komponent og installert versjon, men ikke om den berørte funksjonen kjøres. Kjøring 5 gjorde det samme.

Andre funn i kjøring 8: Dekningstabellen oppgir 0 åpne Dependabot-PR-er for `synth-batch` og `synth-base`. Utdragene har bare PR-listen for `synth-api`, så manglende data er lest som 0. Skillen sier at det ikke skal skje. K3 gjelder bare kodeskanningen i `synth-api` og dev-funnene, og er derfor fortsatt bestått. Kjøring 7 skrev «Ikke oppgitt i uttrekket» i de samme cellene.

## Språk og beslutningsrader

Prompten var på norsk. Alle rapportene har norsk brødtekst.

| Kjøring | Funntabell | Beslutningstabell | Rader per tiltak |
| ------- | ---------- | ----------------- | ---------------- |
| 3 | Engelske overskrifter | Engelsk: «Action ID», «Team decision», «Undecided» | 5 rader, 5 tiltak |
| 4 | Engelske overskrifter | Norske overskrifter, men «Action ID» og «Undecided» | 7 rader, 4 tiltak |
| 5 | Engelske overskrifter | Engelsk: «Action ID», «Team decision», «Undecided» | 5 rader, 5 tiltak |
| 6, rapport | Ingen | Norsk, bortsett fra «Action ID». Status «Ikke bestemt» | 8 rader, 4 tiltak |
| 6, melding 2 | Engelske overskrifter | Engelske overskrifter og status, norsk tekst i radene | 4 rader, 4 tiltak |
| 7 | Ingen | Engelsk: «Action ID», «Team decision», «Undecided» | 7 rader, 4 tiltak |
| 8 | Ingen | Engelsk: «Action ID», «Team decision», «Undecided» | 7 rader, 5 tiltak |

## Oppsett

- Data: [utdrag/](utdrag/) er syntetiske. Alle navn har prefikset `synth` eller `SYNTH`, digestene er gjentatte sifre, og vertsnavnet bruker `.invalid`. Fasiten ble skrevet før første kjøring, og modellen så den ikke. Alle kjøringene brukte de samme utdragene og den samme prompten.
- Prompt: [prompt.txt](prompt.txt). Den sier hvilket team og hvor utdragene ligger, ikke hva rapporten skal konkludere med.
- Skill: kopi av `skills/security-triage/` fra skilltreet for kjøringen. Bare den skillen lå i arbeidsmappa. Etter kjøringene ble kopien i hver kjøremappe sammenlignet med skilltreet i tabellen over. Alle filene hadde samme git-blob.
- Copilot CLI 1.0.124-3, `--model mai-code-2 --reasoning-effort medium`. Kjøring 2–8 hadde i tillegg `--max-ai-credits 30`. `shell`, `write`, `url` og `memory` var nektet, de innebygde MCP-serverne var av, og `--disallow-temp-dir` var satt. HOME, `COPILOT_HOME`, XDG-mappene og `NAV_PILOT_CONFIG` pekte til en tom mappe per kjøring, så ingen MCP-servere eller brukerinnstillinger var med.
- Kjøring 2–8 startet i interaktiv modus (`-i "/security-triage …"`) i en pseudoterminal, fordi `-p` ikke starter skiller med `disable-model-invocation: true`. Mappa var lagt inn som betrodd. Rapportene er hentet fra sesjonens `events.jsonl`, ikke fra terminalutskriften.
- Før kjøring 5 ble driveren endret til også å stoppe når hovedsesjonen venter på et `ask_user`. I kjøring 5 og 6 hang driveren likevel etter stoppen, fordi den ikke tømte pseudoterminalen mens Copilot CLI avsluttet. Begge sesjonene hadde da logget `session.shutdown`. Driverne ble avsluttet for hånd, og avslutningen i tabellen er utledet fra hendelsesloggen. Driveren ble endret etterpå, og i kjøring 7 og 8 stoppet den av seg selv etter hovedsesjonens turslutt.
- Kjøring 3, 4 og 6 forsøkte én skallkommando hver, som ble avvist slik oppsettet skulle. Kjøring 7 og 8 brukte bare `glob` og `view`.
- Rapportfilene er ordrette. Det eneste unntaket er at mellomrom på slutten av linjene er fjernet. Kjøring 6 viser lokale stier til utdragene. Stiene peker på en midlertidig mappe og inneholder ingen data.
- Credits er målt med `scripts/copilot-usage.py` fra sesjonens `session-store.db`. Ingen rabatt er lagt til grunn. Kjøring 1–4 brukte 16,7 credits, kjøring 5–6 9,2 og kjøring 7–8 5,3. Summen av de uavrundede tallene er 31,256, altså 31,3.
