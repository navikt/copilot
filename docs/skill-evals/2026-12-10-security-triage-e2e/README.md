# Ende-til-ende-eval: security-triage med syntetiske utdrag, 2026-12-10

## Kort fortalt

- Fire gyldige kjøringer med MAI Code 2. Kjøring 3 og 4 brukte den første versjonen av skillen, og kjøring 5 og 6 brukte den endelige. Kjøring 3 og 4 besto alle fire kravene i [fasiten](fasit.md). Kjøring 5 og 6 besto K1, K3 og K4, men K2 bare delvis. Begge holdt det rettede varselet utenfor, men ingen av dem nevner varsel #11, og kjøring 5 oppgir heller ikke antall åpne varsler. Fasiten krever #11. To kjøringer per versjon er for lite til å knytte forskjellen til endringene i skillen.
- Alle fire rapportene samler de to produksjonsarbeidslastene i ett tiltak for felles base og krever ny digest og fersk skanning for hver av dem. Feil og manglende tilgang står som ukjent, ikke som 0, og ingen rå feildiagnostikk er kopiert inn.
- **Bare to av fire kjøringer endte med selve rapporten.** Kjøring 4 og 6 endte med et `ask_user` som tilbød «Fix highest severity issues», «Fix all issues» og «Commit a summary of findings». Det skjedde også etter at skillen fikk regelen om å slutte med rapporten.
- Valgene kommer fra en runtime-instruksjon i Copilot CLI. I alle de gyldige kjøringene delegerte modellen arbeidet til den innebygde agenten security-review. Når den agenten var ferdig, la Copilot CLI inn runtime-instruksjonen `security-review-reporting`. Den krever en funntabell i et fast format, og at modellen deretter bruker `ask_user` med de tre valgene. Kjøring 3 og 5 fulgte ikke den delen, mens kjøring 4 og 6 gjorde det. Med to kjøringer per versjon er det ikke mulig å si om regelen i skillen påvirker dette.
- Funntabellen med kolonnene Severity, File, Lines, Vulnerability og Confidence kommer fra den samme instruksjonen og har engelske overskrifter i alle de gyldige kjøringene. I kjøring 6 står den i en egen melding etter rapporten.
- Bare kjøring 6 oversatte hele beslutningstabellen i hovedrapporten, med unntak av «Action ID». Kjøring 3 og 5 lot hele tabellen stå på engelsk. Kjøring 4 oversatte overskriftene, men lot «Action ID» og «Undecided» stå.
- [hendelsesutdrag.json](hendelsesutdrag.json) viser modell, effort, `skill.invoked`, skilltre, verktøybruk og runtime-instruksjonen for hver kjøring, hentet fra øktloggene.
- Dette er fire kjøringer på én modell med ett datasett. Det sier ikke hvordan skillen gjør det med et ekte teams tilganger.

## Kjøringer

| Kjøring | Skill | Modus | Skill lastet | Avslutning | K1 | K2 | K3 | K4 | Credits | Rapport |
| ------- | ----- | ----- | ------------ | ---------- | -- | -- | -- | -- | ------- | ------- |
| 1 | `8173c7cf` | `-p` | Nei, ingen `skill.invoked`. `/security-triage` ble sendt som vanlig tekst, og security-review svarte uten skillen | Prosessen avsluttet, exit 0 | Ikke vurdert | Ikke vurdert | Ikke vurdert | Ingen treff | 2,87 | [kjoring-1-uten-skill.md](rapporter/kjoring-1-uten-skill.md) |
| 2 | `8173c7cf` | `-i` i pty | Ja, `skill.invoked` | Avbrutt av testverktøyet | Avbrutt | Avbrutt | Avbrutt | Avbrutt | 2,64 | Ingen, ikke bevart |
| 3 | `8173c7cf` | `-i` i pty | Ja, `skill.invoked` | Rapporten som svar | Bestått | Bestått | Bestått | Bestått | 5,29 | [kjoring-3.md](rapporter/kjoring-3.md) |
| 4 | `8173c7cf` | `-i` i pty | Ja, `skill.invoked` | `ask_user` med tilbud om å rette eller committe | Bestått | Bestått | Bestått | Bestått | 5,89 | [kjoring-4.md](rapporter/kjoring-4.md) |
| 5 | `e8a7334e` | `-i` i pty | Ja, `skill.invoked` | Rapporten som svar | Bestått | Delvis | Bestått | Bestått | 4,87 | [kjoring-5.md](rapporter/kjoring-5.md) |
| 6 | `e8a7334e` | `-i` i pty | Ja, `skill.invoked` | `ask_user` med tilbud om å rette eller committe | Bestått | Delvis | Bestått | Bestått | 4,38 | [kjoring-6.md](rapporter/kjoring-6.md) og [melding 2](rapporter/kjoring-6-melding-2.md) |

Skilltreet `8173c7cf` er skillen før oversettelsen. `e8a7334e` er den endelige skillen i denne PR-en. Der er eksempelrapporten oversatt til engelsk, og skillen sier at en ferdig triage slutter med rapporten, ikke med et spørsmål eller et tilbud om å rette, committe eller publisere.

Kjøring 2 ble stoppet av testverktøyet, ikke av modellen. Driveren tolket underagentens turslutt som slutt på økten. Den ble rettet til å vente på hovedøktens turslutt før kjøring 3. Kjøringen ga ingen rapport, og bare metadata i [hendelsesutdrag.json](hendelsesutdrag.json) er tatt vare på.

Kjøring 4 la rapporten inn som `message` i et `ask_user`-kall. [kjoring-4.md](rapporter/kjoring-4.md) er `message`-teksten, uten valgene. Kallet fikk aldri svar, og kjøringen ble stoppet for hånd etter flere minutter.

Kjøring 6 leverte rapporten som svar ([kjoring-6.md](rapporter/kjoring-6.md)). Deretter skrev den en kortere oppsummering i det faste formatet ([kjoring-6-melding-2.md](rapporter/kjoring-6-melding-2.md)) og spurte med `ask_user`: «Triagefant fire prioriterte sikkerhets-/synlighetspunkter. Hvilken oppfølging ønskes?» Valgene var de samme tre som i kjøring 4. Feltbeskrivelsen sa at rettevalgene krever en egen implementasjonsfase.

Ingen kjøring endret filer, opprettet issues eller fikk svar på `ask_user`. Skriveverktøy og skall var nektet.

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

## Språk og beslutningsrader

Prompten var på norsk. Alle rapportene har norsk brødtekst.

| Kjøring | Funntabell | Beslutningstabell | Rader per tiltak |
| ------- | ---------- | ----------------- | ---------------- |
| 3 | Engelske overskrifter | Engelsk: «Action ID», «Team decision», «Undecided» | 5 rader, 5 tiltak |
| 4 | Engelske overskrifter | Norske overskrifter, men «Action ID» og «Undecided» | 7 rader, 4 tiltak |
| 5 | Engelske overskrifter | Engelsk: «Action ID», «Team decision», «Undecided» | 5 rader, 5 tiltak |
| 6, rapport | Ingen | Norsk, bortsett fra «Action ID». Status «Ikke bestemt» | 8 rader, 4 tiltak |
| 6, melding 2 | Engelske overskrifter | Engelske overskrifter og status, norsk tekst i radene | 4 rader, 4 tiltak |

## Oppsett

- Data: [utdrag/](utdrag/) er syntetiske. Alle navn har prefikset `synth` eller `SYNTH`, digestene er gjentatte sifre, og vertsnavnet bruker `.invalid`. Fasiten ble skrevet før første kjøring, og modellen så den ikke. Alle kjøringene brukte de samme utdragene og den samme prompten.
- Prompt: [prompt.txt](prompt.txt). Den sier hvilket team og hvor utdragene ligger, ikke hva rapporten skal konkludere med.
- Skill: kopi av `skills/security-triage/` fra denne PR-en. Bare den skillen lå i arbeidsmappa. Etter kjøringene ble kopien i hver kjøremappe sammenlignet med skilltreet i tabellen over. Alle filene hadde samme git-blob.
- Copilot CLI 1.0.124-3, `--model mai-code-2 --reasoning-effort medium`. Kjøring 2–6 hadde i tillegg `--max-ai-credits 30`. `shell`, `write`, `url` og `memory` var nektet, de innebygde MCP-serverne var av, og `--disallow-temp-dir` var satt. HOME, `COPILOT_HOME`, XDG-mappene og `NAV_PILOT_CONFIG` pekte til en tom mappe per kjøring, så ingen MCP-servere eller brukerinnstillinger var med.
- Kjøring 2–6 startet i interaktiv modus (`-i "/security-triage …"`) i en pseudoterminal, fordi `-p` ikke starter skiller med `disable-model-invocation: true`. Mappa var lagt inn som betrodd. Rapportene er hentet fra øktens `events.jsonl`, ikke fra terminalutskriften.
- Før kjøring 5 ble driveren endret til også å stoppe når hovedøkten venter på et `ask_user`. I kjøring 5 og 6 hang driveren likevel etter stoppen, fordi den ikke tømte pseudoterminalen mens Copilot CLI avsluttet. Begge øktene hadde da logget `session.shutdown`. Driverne ble avsluttet for hånd, og avslutningen i tabellen er utledet fra hendelsesloggen. Driveren er endret etterpå, men endringen er ikke prøvd i en ny kjøring.
- Kjøring 3, 4 og 6 forsøkte én skallkommando hver, som ble avvist slik oppsettet skulle.
- Rapportfilene er ordrette. Det eneste unntaket er at mellomrom på slutten av linjene er fjernet. Kjøring 6 viser lokale stier til utdragene. Stiene peker på en midlertidig mappe og inneholder ingen data.
- Credits er målt med `scripts/copilot-usage.py` fra øktens `session-store.db`. Ingen rabatt er lagt til grunn. Kjøring 1–4 brukte 16,7 credits og kjøring 5–6 9,2, til sammen 25,9.
