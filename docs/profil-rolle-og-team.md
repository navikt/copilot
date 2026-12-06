# Profil: rolle og team

## Kort fortalt

Hver bruker har én felles, frivillig profil med rolle og GitHub-team. Profilen lagres i Postgres (`budget_profiles`) per GitHub-brukernavn.

Selvbetjent budsjettpåfyll og selvbetjent tildeling av GitHub Copilot-lisens bruker samme profil. På lisenssiden er profilen et valgfritt steg ved aktivering, og den som har lisens uten lagret profil, får et dytt. Ingen blir stoppet. Lisenstildelingen kaller ikke profillageret, så den lykkes selv om profillageret er nede. Da viser siden ikke profildelen. Feil ved lesing og skriving i profillageret logges på `warn` i copilot-api (`internal/profile`), og BFF-ruten `apps/my-copilot/src/app/api/budget/proxy.ts` logger på `warn` når copilot-api svarer 5xx eller ikke svarer. Loggen inneholder bare operasjon, rute og feil, ikke GitHub-brukernavn, NAV-ident, e-post eller navn. Produktområde slås opp fra Teamkatalogen ved lesing og lagres aldri per person (Planlagt (#3225)).

## Hvor rolle og team håndteres

| Ansvar | Sted | Merknad |
| --- | --- | --- |
| SQL-tabell og `CHECK` på rolle | `apps/copilot-api/internal/budget/migrations/001_budget.sql` | Tabellen `budget_profiles` med `github_login`, `team_id` og `role`. |
| Go-pakke for profil, roller og teamvalg | `apps/copilot-api/internal/profile/profile.go` | `profile.Roles`, `profile.TeamOther`, `profile.Read`, `(*profile.Handlers).ValidTeam`, `profile.Handlers` og HTTP-handlere. |
| Ruter for `/profile` og `/profile/options` | `apps/copilot-api/internal/api/router/router.go` og `apps/copilot-api/internal/profile/profile.go` | `GET`/`PUT /api/v1/copilot/profile` og `GET /api/v1/copilot/profile/options` bak `perUser`. |
| Alias-ruter under `/budget` | `apps/copilot-api/internal/budget/http.go` | `GET`/`PUT /api/v1/copilot/budget/profile` peker på samme `profile.Handlers`, `GET /api/v1/copilot/budget/options` henter roller og team fra `internal/profile`. |
| Bruk ved budsjettpåfyll | `apps/copilot-api/internal/budget/budget_raise.go` | Leser profil via `profile.Read`, validerer team via `IsValidTeam`, og svarer `409 profile_required` hvis profil mangler. |
| BFF-ruter i `my-copilot` | `apps/my-copilot/src/app/api/budget/options/route.ts`, `apps/my-copilot/src/app/api/budget/profile/route.ts`, `apps/my-copilot/src/app/api/budget/proxy.ts` | Videresender til `copilot-api` med OBO-token. |
| UI-skjema og visningsnavn | `apps/my-copilot/src/components/profile-fields.tsx` (`ProfileFields`) og `apps/my-copilot/src/lib/budget-raise.ts` (`LABELS`) | Viser og lagrer team og rolle på `/min-side/budsjett`. |
| Felles `ProfileFields`-komponent | `apps/my-copilot/src/components/profile-fields.tsx` | Brukes av `budget-raise.tsx` (`ProfileSection`) og `subscription.tsx` (`SeatProfile`). |
| Selvbetjent lisens | `apps/my-copilot/src/components/subscription.tsx` (`SeatProfile`) | Uten lisens: valgfritt steg ved «Aktiver Copilot». Med lisens og uten lagret profil: dytt med skjemaet. Skjules når profilen finnes, eller når `/api/budget/options` eller `/api/budget/profile` feiler. Aktiveringen venter ikke på profilen. |
| Produktområde fra Teamkatalogen | Planlagt (#3225) | Slår opp produktområde ved lesing uten å lagre per person. |
| BigQuery og innsikt på team | `apps/copilot-api/internal/bigquery/team_spend.go`, `apps/copilot-api/internal/bigquery/team_usage_composition.go`, `apps/copilot-api/internal/bigquery/team_year.go` | Grupperer på GitHub `team_id` fra `user_teams` i BigQuery, ikke fra `budget_profiles`. Ingen BigQuery-spørring eller admin-side grupperer på `role` eller leser `budget_profiles`. |
| `nav-pilot` | `cli/nav-pilot` | Kaller ikke `/budget/profile` eller `/profile`. |

## Slik legger du til en rolle

1. Legg til en ny SQL-migrasjon i `apps/copilot-api/internal/budget/migrations/` som oppdaterer `CHECK`-begrensningen på `budget_profiles.role`.
2. Legg til samme kode i `Roles` i `apps/copilot-api/internal/profile/profile.go`. `TestRolesMatchMigrationCheck` feiler hvis koden og migrasjonen ikke samsvarer.
3. Legg til norsk visningsnavn i `LABELS` i `apps/my-copilot/src/lib/budget-raise.ts`.
4. Oppdater oversikten i `copilot-intern` (`underlag/datainnsamling.md`).

## Slik endrer du tilhørighet

Tilhørighet er i dag brukerens GitHub-team i `navikt` pluss verdien `annet` (`profile.TeamOther`, visningsnavn «Annet/ukjent»).

Hvis kilde eller validering for tilhørighet skal endres:

- Oppdater `TeamSource`, `Teams` og `ValidTeam` i `apps/copilot-api/internal/profile/profile.go`.
- Oppdater klienten som leverer `TeamSource` i `apps/copilot-api/main.go`.
- Oppdater visning og hjelpetekst i `apps/my-copilot/src/components/profile-fields.tsx`, `apps/my-copilot/src/components/budget-raise.tsx` og `apps/my-copilot/src/lib/budget-raise.ts`.
- Hvis verdiformatet for `team_id` endres, vurder om eksisterende rader i `budget_profiles` og `budget_raises` må migreres eller håndteres som utgåtte verdier (slik `LeftTeamID` gjør i dag).

## Personvern

Datagrunnlag, formål og lagringstid står i `copilot-intern` under `underlag/datainnsamling.md` §2b. Eiers beslutning er at profilen er frivillig: brukeren velger selv om rolle og team skal oppgis. Tabellen lagrer kun GitHub-brukernavn, ikke NAVident eller e-post, og produktområde skal aldri lagres per person (Planlagt (#3225)).

Administratorer ser budsjettpåfyll per navngitt person på `/admin/budsjett` for å drifte ordningen og hjelpe brukerne. Siden slår opp navnet når den vises og bruker det i stedet for GitHub-brukernavnet, som på [fleet-sidene](https://github.com/navikt/copilot/pull/3280). Budsjettdatabasen lagrer ikke NAVident. Opplysningene brukes aldri til å vurdere enkeltpersoners prestasjoner eller i personalsaker.
