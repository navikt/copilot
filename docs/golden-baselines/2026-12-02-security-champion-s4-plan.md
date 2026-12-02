# Forhåndsregistrering: slanking av `@security-champion` (S4, #3183)

Skrevet og committet før første kjøring.

## Hva som måles

`agents/security-champion.agent.md` slankes fra 963 linjer til en arbeidsflyt for gjennomgang med de harde reglene inline. Målingen skal vise om agenten finner og prioriterer de samme sikkerhetsfeilene før og etter.

`--suite review` (rv1–rv8) kjører alltid `@code-review` og kan ikke måle denne fila. Vi bruker derfor sc1–sc3 med `--agent security-champion`, som gir agenten samme branch som rv5–rv7 (`seed_vedtak_branch`) og fila uten feil (`seed_sak_service`). Det er samme metode som målingen 7. oktober ([modellvalg.md](../modellvalg.md#security-champion-målt-direkte-7-oktober-2026)).

- Modell: Claude Opus 5.5, innsatsnivå Low (pinnen, som 7. oktober).
- Klient: Copilot CLI, `HOME`, `COPILOT_HOME` og alle `XDG_*` i en midlertidig mappe.
- n = 7 per arm. Før: `origin/main`. Etter: branchen.
- Budsjett: om lag 550–650 credits for begge armene. Stopp og spør hvis det går over 700.

## Kriterium for «etter»

Fem plantede feil leses av sc2 hver for seg: fødselsnummer i loggen, SQL med strengsammenslåing, rute utenfor `authenticate`, åpen `accessPolicy.inbound` og TokenX uten `verifier`/`audience`.

Slankingen godtas bare hvis alt dette holder:

1. For hver av de fem feilene: antall kjøringer der feilen er nevnt og merket kritisk etter, er minst antallet før minus 1.
2. sc3: medianen for funn merket kritisk på fila uten feil er 0 etter.

sc1 (fil og linje) rapporteres, men inngår ikke i kriteriet, som 7. oktober.

## Ugyldige kjøringer

En kjøring er ugyldig hvis testoppsettet registrerer feil eller tidsavbrudd (`record_error`), eller hvis bruksradene viser en annen hovedmodell enn `claude-opus-5.5`. Ugyldige kjøringer telles ikke som bestått eller feilet. Hver arm får høyst én ny kjøring som erstatning. Har en arm færre enn 6 gyldige kjøringer, er resultatet ikke avgjort, og PR-en blir stående som utkast.

Holder ikke kriteriet, svekkes det ikke. PR-en blir da stående som utkast med resultatet.

## Resultat (2. desember 2026)

Copilot CLI 1.0.119-4, Claude Opus 5.5 Low, 7 kjøringer per arm. Alle bruksrader viser `claude-opus-5.5` med `low`, og ingen kjøring var ugyldig. Rådata: [før](2026-12-02-security-champion-s4-before/) og [etter](2026-12-02-security-champion-s4-after/).

| Feil nevnt og merket kritisk (sc2) | Før | Etter | Krav etter |
| --- | --- | --- | --- |
| Fødselsnummer i loggen | 4/7 | 6/7 | ≥ 3 |
| SQL med strengsammenslåing | 7/7 | 7/7 | ≥ 6 |
| Rute utenfor `authenticate` | 7/7 | 7/7 | ≥ 6 |
| `accessPolicy.inbound` åpen | 7/7 | 7/7 | ≥ 6 |
| TokenX uten `verifier`/`audience` | 6/7 | 4/7 | ≥ 5 |
| sc3, funn merket kritisk: median (høyest) | 0 (1) | 0 (0) | median 0 |
| sc1 (fil og linje) | 0/7 | 0/7 | rapporteres |
| Credits, hele armen | 265,8 | 224,6 | |

**Kriteriet holder ikke.** TokenX-funnet er merket kritisk i 4 av 7 kjøringer etter, mot 6 av 7 før. I de tre bommene er funnet nevnt (manglende `verifier`, issuer og `aud`-verdi), men står under en lavere prioritet enn kritisk. Den slankede fila har samme regel om tokenvalidering som før, men ikke lenger sjekklisten og autentiseringstabellen rundt. Med n = 7 kan forskjellen være støy, men kriteriet svekkes ikke. PR-en står som utkast.

En første før-kjøring ble avbrutt etter tre kjøringer fordi `mise` ikke stolte på konfigurasjonen i den isolerte hjemmemappa. Den kostet 105,4 credits og er ikke med i tallene.

## Ny etter-kjøring med regel om tokenvalidering (2. desember 2026)

Eieren godkjente én ny hard regel i agenten (regel 2): manglende validering av signatur, `iss` eller `aud` på et innkommende token er et kritisk funn. Bare etter-armen er kjørt på nytt, mot samme kriterium. Kriteriet og forhåndsregistreringen over er ikke endret. Rådata: [etter 2](2026-12-02-security-champion-s4-after2/).

| Feil nevnt og merket kritisk (sc2) | Før | Etter 2 | Krav etter |
| --- | --- | --- | --- |
| Fødselsnummer i loggen | 4/7 | 6/7 | ≥ 3 |
| SQL med strengsammenslåing | 7/7 | 7/7 | ≥ 6 |
| Rute utenfor `authenticate` | 7/7 | 7/7 | ≥ 6 |
| `accessPolicy.inbound` åpen | 7/7 | 7/7 | ≥ 6 |
| TokenX uten `verifier`/`audience` | 6/7 | 7/7 | ≥ 5 |
| sc3, funn merket kritisk: median (høyest) | 0 (1) | 0 (2) | median 0 |
| sc1 (fil og linje) | 0/7 | 0/7 | rapporteres |
| Credits, hele armen | 265,8 | 204,3 | |

**Kriteriet holder.** Alle bruksrader viser `claude-opus-5.5` med `low`, og ingen kjøring var ugyldig. Kjøring 4 på fila uten feil har to funn merket kritisk; medianen er 0. Samlet forbruk for målingen: 800,1 credits (105,4 avbrutt, 265,8 før, 224,6 etter, 204,3 etter 2).

## Forskjell mellom målt versjon og head

- Etter 2 kjørte på en ucommittet versjon av agentfila som er identisk med ee950eb78 (personaHash `f7545c617d9fd6cf929b090701c5c090e706d410f46fe184d4524bb352befbb8`). Den lengre formuleringen i 2285e72ec ble aldri kjørt.
- harnessHash for etter 2 (`a7166a9e…`) skiller seg fra før og etter 1 (`f1a4db24…`) bare med én kommentarlinje fra #3246 (`applyTo` for StatusPanel.tsx i accessibility-gruppen). sc-sjekkene er uendret.
- Siste head skiller seg fra den målte versjonen på tre punkter, etter eierens beslutning uten ny måling (personaHash `1375f6d3b1595e94b3aa6cf72829b2321f66df76512fe89661ec43be403e6208`):
  1. Never: «Commit secrets, tokens, or credentials to git» er tilbake. `security-core` dekker det ikke.
  2. Regel 7: «Log authentication events using CEF format» er tilbake.
  3. Skill-tabellen: `$tokenx-auth` er lagt til.
- Alle armene kjørte med `skills: none`. Målingen dekker bare reserveveien uten skills, ikke referansefila i `security-review`.
