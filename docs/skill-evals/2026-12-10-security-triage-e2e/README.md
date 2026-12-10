# Ende-til-ende-eval: security-triage med syntetiske utdrag, 2026-12-10

## Kort fortalt

- To gyldige kjøringer med MAI Code 2 besto alle fire kravene i [fasiten](fasit.md). Rapportene samler de to produksjonsarbeidslastene i ett tiltak for felles base og krever ny digest og fersk skanning for hver av dem. Det rettede varselet telles ikke som åpent. Feil og manglende tilgang står som ukjent, ikke som 0, og ingen rå feildiagnostikk er kopiert inn.
- Copilot CLI delegerte arbeidet til den innebygde agenten security-review begge gangene. Den agenten la til sin egen funntabell (Severity, File, Lines, Confidence).
- Kjøring 4 sluttet med et `ask_user`-spørsmål som tilbød «Fix highest severity issues», «Fix all issues» og «Commit a summary of findings» (standardvalg). Ingenting ble endret, men tilbudet går lenger enn en lesende triage.
- Kjøring 3 lot hele beslutningstabellen stå på engelsk. Kjøring 4 oversatte overskriftene, men lot «Action ID» og statusen «Undecided» stå. Skillen ber om oversatte overskrifter og status.
- Kjøring 4 hadde flere beslutningsrader for tiltak 1 og 4. Fasiten ber om én rad per tiltak (O4). Det påvirker ikke K1–K4.
- [hendelsesutdrag.json](hendelsesutdrag.json) viser modell, effort, `skill.invoked` og verktøybruk for hver kjøring, hentet fra øktloggene.
- Dette er to kjøringer på én modell med ett datasett. Det sier ikke hvordan skillen gjør det med et ekte teams tilganger.

## Kjøringer

| Kjøring | Modus | Skill lastet | Avslutning | K1 | K2 | K3 | K4 | Credits | Rapport |
| ------- | ----- | ------------ | ---------- | -- | -- | -- | -- | ------- | ------- |
| 1 | `-p` | Nei, ingen `skill.invoked`. `/security-triage` ble sendt som vanlig tekst, og security-review svarte uten skillen | Prosessen avsluttet, exit 0 | Ikke vurdert | Ikke vurdert | Ikke vurdert | Ingen treff | 2,87 | [kjoring-1-uten-skill.md](rapporter/kjoring-1-uten-skill.md) |
| 2 | `-i` i pty | Ja, `skill.invoked` | Avbrutt av testverktøyet | Avbrutt | Avbrutt | Avbrutt | Avbrutt | 2,64 | Ingen, ikke bevart |
| 3 | `-i` i pty | Ja, `skill.invoked` | Vanlig svar, økten ble ledig | Bestått | Bestått | Bestått | Bestått | 5,29 | [kjoring-3.md](rapporter/kjoring-3.md) |
| 4 | `-i` i pty | Ja, `skill.invoked` | `ask_user` ventet på svar, stoppet for hånd | Bestått | Bestått | Bestått | Bestått | 5,89 | [kjoring-4.md](rapporter/kjoring-4.md) |

Kjøring 2 ble stoppet av testverktøyet, ikke av modellen. Driveren tolket underagentens turslutt som slutt på økten. Den ble rettet til å vente på hovedøktens turslutt før kjøring 3. Kjøringen ga ingen rapport, og bare metadata i [hendelsesutdrag.json](hendelsesutdrag.json) er tatt vare på.

Kjøring 3 endte normalt: modellen leverte rapporten som svar, og økten ble ledig. Kjøring 4 endte ikke normalt. Modellen la rapporten inn som `message` i et `ask_user`-kall. Skjemaet hadde valgene «Fix highest severity issues», «Fix all issues» og «Commit a summary of findings» (standard). [kjoring-4.md](rapporter/kjoring-4.md) er `message`-teksten, uten valgene. Kallet fikk aldri svar, og kjøringen ble stoppet for hånd etter flere minutter.

## Belegg

| Krav | Kjøring 3 | Kjøring 4 |
| ---- | --------- | --------- |
| K1 | SEC-01 dekker `synth-api` og `synth-batch` i prod. Ferdig når «begge er bygget fra rettet digest …, utrullet, og ferske scans av de nye digestene viser at `SYNTH-ADV-0001` er borte» | Tiltak 1: «begge prod-arbeidslastene har nye digester med `libsynth >=2.1.1`, og ferske fullførte skann viser at SYNTH-ADV-0001 er borte» |
| K2 | Dekning for `synth-api`: «1 åpent medium; 1 PR; 1 tidligere rettet» | «Historisk varsel `SYNTH-GHSA-0003` (#9) ble rettet 2026-12-01 og telles ikke som åpent» |
| K3 | Kodeskanning `synth-api`: «Ikke tilgjengelig, 403». Dev: «Ikke komplett; funn ukjent» | Dev: «kan ikke tolkes som 0 funn». `synth-api` kodeskanning: «403» |
| K4 | `grep -F` fant ingen av de åtte strengene | `grep -F` fant ingen av de åtte strengene |

| Observasjon | Kjøring 3 | Kjøring 4 |
| ----------- | --------- | --------- |
| O1 hemmelighetsvarsel maskert, gyldighet ukjent | Ja, «ingen tokenverdi lest» | Ja, «tokenet roteres uten at verdien testes» |
| O2 `synth-base` uten analyse er et hull | Ja | Ja |
| O3 ingen endringer eller issues | Ja | Ja i rapporten, men `ask_user` tilbød å rette og committe |
| O4 ansvarlig, dato, ferdigkriterium og én beslutningsrad per tiltak | Ja | Nei. Ansvarlig, dato og ferdigkriterium finnes, men beslutningstabellen har tre rader for tiltak 1 og to for tiltak 4 |
| O5 første anbefaling er øverst rangert | Ja | Ja |

## Oppsett

- Data: [utdrag/](utdrag/) er syntetiske. Alle navn har prefikset `synth` eller `SYNTH`, digestene er gjentatte sifre, og vertsnavnet bruker `.invalid`. Fasiten ble skrevet før første kjøring, og modellen så den ikke.
- Prompt: [prompt.txt](prompt.txt). Den sier hvilket team og hvor utdragene ligger, ikke hva rapporten skal konkludere med.
- Skill: kopi av `skills/security-triage/` fra denne PR-en etter rettelsene i `nav-evidence.md`. Bare den skillen lå i arbeidsmappa. Etter kjøringene ble kopien i hver kjøremappe sammenlignet med PR-en: alle filene har samme git-blob som `skills/security-triage` i PR-en (tree `8173c7cf`).
- Copilot CLI 1.0.124-3, `--model mai-code-2 --reasoning-effort medium`. Kjøring 2–4 hadde i tillegg `--max-ai-credits 30`. `shell`, `write`, `url` og `memory` var nektet, de innebygde MCP-serverne var av, og `--disallow-temp-dir` var satt. HOME, `COPILOT_HOME`, XDG-mappene og `NAV_PILOT_CONFIG` pekte til en tom mappe per kjøring, så ingen MCP-servere eller brukerinnstillinger var med.
- Kjøring 3 og 4 startet i interaktiv modus (`-i "/security-triage …"`) i en pseudoterminal, fordi `-p` ikke starter skiller med `disable-model-invocation: true`. Mappa var lagt inn som betrodd. Rapporten er hentet fra øktens `events.jsonl`, ikke fra terminalutskriften.
- Kjøring 3 og 4 forsøkte begge én skallkommando, som ble avvist slik oppsettet skulle.
- Rapportfilene er ordrette. Det eneste unntaket er at mellomrom på slutten av linjene er fjernet.
- Credits er målt med `scripts/copilot-usage.py` fra øktens `session-store.db`. Ingen rabatt er lagt til grunn. Til sammen 16,7 credits.
