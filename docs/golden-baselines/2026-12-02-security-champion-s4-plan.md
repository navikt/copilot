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
