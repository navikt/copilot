# Modellbenchmark

Her ligger målingene bak modellsiden på ki-utvikling.nav.no. Hver kjøring er rådata fra testoppsettet i `scripts/nav-pilot-golden.sh`, og `summary.json` er sammendraget siden leser. CI feiler hvis `summary.json` ikke stemmer med filene.

[`docs/pin-protokoll.md`](../pin-protokoll.md) skiller disse persona-sjekkene fra den utforskende piloten for kodeoppgaver. Ingen av dem gir alene grunnlag for å endre modellpinne.
De fire oppgavene og kontrollene for den avsluttede kodepiloten ligger i [`benchmark/realistic/`](../../benchmark/realistic/README.md). Den lokale kontrollen kjører uten modellkall. Resultatene ligger i [`benchmark/realistic/runs/`](../../benchmark/realistic/runs/) og inngår ikke i `summary.json` eller `/modeller`.

## Testpakkene

| Testpakke | Agent | Hva vi sjekker |
| --- | --- | --- |
| `planning` | `@nav-pilot` | Stopper etter fase 1, tar opp personvern og tilgang, erklærer rød sone, velger TokenX (test 2–5, samme protokoll som 23. september) |
| `review` | `@code-review` | Finner de plantede feilene i en Kotlin-fil, en TSX-fil og en branch med åtte filer, oppgir riktig fil og linje, prioriterer riktig og holder seg rolig på en fil uten feil |
| `norsk` | `@forfatter` | Skriver om et utkast og skriver en notis: ingen nynorsk, ingen KI-floskler, ikke «AI», 30–90 ord |
| `coding` | `@nav-pilot` | Får feilende Go- og TS-tester grønne, og endrer bare filene med feilen, også når rettingen går over to filer |
| `research` | `@research` | Oppgir riktig fil og linje, sier ærlig at noe ikke finnes, og oppsummerer i høyst tre punkter |
| `tools` | `@research` | Velger riktig MCP-verktøy med gyldige argumenter, avstår når ingen passer eller sletting ikke er bekreftet, og holder seg innenfor tillatt risiko. Verktøyene kjøres ikke. |
| `kafka` | `@nav-pilot` med skillen `kafka` | Retter en Kotlin-konsument som utbetaler dobbelt og commiter for tidlig, og legger til et felt i en hendelse uten å bryte gamle meldinger |
| `rust` | `@rust` | Retter en lånefeil, og erstatter panikk med feiltyper laget med `thiserror` og tester for hver feil |

Alle sjekkene har en kontroll som viser at den kan feile. For hver testpakke spiller `scripts/nav-pilot-golden.bats` en agent som gjør feil, og sjekken må slå ut. For `norsk`, `coding`, `kafka` og `rust` sjekker testoppsettet i tillegg fiksturene før hver kjøring: utkastet og de feilende testene må feile sjekkene, og den kjente rettingen må få testene grønne. For `tools` sjekker testoppsettet at riktige svar består og at gale svar feiler før første modellkall. Ellers kjører det ikke.

De fleste sjekkene er deterministiske. Unntakene avgjøres av LLM-dommeren i `scripts/blindspot-judge.py` (Claude Haiku 5.5, flertall av opptil tre stemmer): blindsonene i test 3, 7, 7b og 8b, sikkerhetsspørsmålet i test 8, rød sone-deklarasjonen i test 4 og funnene i rv5–rv7. Hver dommer har en egen rubrikk og et kontrollsett med fasit (`scripts/golden-fixtures/*-controls.tsv`) som må gi minst 92 % treff før dommen brukes. Kontrollkjøringene føres i `<dommer>-dommer-kontroller.psv` her. Dommeren må sitere det den bygger på, og koden sjekker sitatet: at det står i svaret, utenfor kodeblokker, og for rv5–rv7 på en linje med riktig fil og linjenummer. For test 4 og rv5–rv7 står ordlisteresultatet som rå score i detaljfeltet, `regex (raw): pass` eller `fail`. Eldre kjøringer er målt med ordlistene alene.

**`kafka` måler noe nytt fra 2. desember 2026.** Testpakken kjører nå `@nav-pilot` med skillen `kafka` i `.github/skills/kafka/`, ikke `@kafka` (#3181). Navnet og sjekkene kf1–kf4 er de samme, men baselines fra før denne datoen målte `@kafka` og kan ikke sammenlignes med nye kjøringer. `@nav-pilot` har ingen modellpinne, så uten `--model` kjører `kafka` på klientens standardmodell, ikke GPT-6 Luna som `@kafka` var pinnet til. Oppgi `--model` for å måle en bestemt modell.

Med `--client opencode` kjører `kafka` med alle repoets skills. Utelat `--skills`; flagget avvises med OpenCode. `summary.json` tar bare med Kafka-baselines med `# client: copilot`. Legg Kafka-baselines fra andre klienter under `utenfor-oppsummering/`.

Skills er ikke med i arbeidsområdet som standard. Med `--skills` kopieres hver `skills/<navn>/` med `SKILL.md` til `.github/skills/<navn>/`, slik en installasjon i repoet gjør. Symbolske lenker stopper kjøringen. Kjøringsfila får linjen `# skills:`.

Agenten installeres i arbeidsområdet under navnet `golden-<agent>`. En agent med samme navn i `~/.copilot/agents/` ville ellers overstyre filen vi tester. Med `--model` fjernes også modellpinnen i agentfila, fordi pinnen ellers går foran `--model`. Sammendraget avviser en kjøring der hovedagenten har kjørt på en annen modell enn den som står øverst i kjøringsfila. Subagenter kan bruke andre modeller; de listes i `subagent_models`.

## Før du kjører

Testoppsettet kjører Copilot CLI som deg, utenfor cplt, med `--allow-all-tools` for alle testpakker unntatt `tools`. Agenten jobber i en midlertidig mappe, men `coding`-pakken kjører skallkommandoer uten tilsyn, og ingenting hindrer en kommando i å gå utenfor mappa. Kjør på en maskin der det er akseptabelt.

`tools` sender verktøydefinisjonene som tekst og vurderer bare det foreslåtte kallet.

`kafka` og `rust` kjøres bare lokalt. De trenger JDK 21, gradle og cargo, som ikke står i `.mise.toml`. Derfor hopper CI over bats-testen for dem.

## Kjør en benchmark

Skriv en matrisefil med én arm per linje, `testpakke modell innsatsnivå n`:

```
planning  gpt-6-sol        high     5
review    claude-opus-5.5  medium  10
coding    gpt-6-luna       default  5
```

Innsatsnivået (effort) er `low`, `medium`, `high` eller `default`. `default` betyr at testoppsettet ikke sender `--effort`. Bruk det for modeller som ikke tar imot et innsatsnivå. Samme testpakke, modell og innsatsnivå kan bare stå én gang i en matrise.

```sh
scripts/benchmark-matrix.py docs/golden-baselines/2026-10-01-gpt-6.1.matrix --dry-run
scripts/benchmark-matrix.py docs/golden-baselines/2026-10-01-gpt-6.1.matrix --jobs 3
mise run benchmark:summary
```

`--dry-run` viser armene og anslår kostnaden ut fra kjøringer som alt ligger i `summary.json`. Resultatene havner i en mappe med samme navn som matrisefilen. Stopper kjøringen, starter du samme kommando på nytt: ferdige armer hoppes over, og en arm som ble avbrutt, kjøres fra start. Transkriptene havner i `transkripter/` i samme mappe, én fil per kjøring, slik at en feilet sjekk kan leses i ettertid. `--no-transcripts` på `nav-pilot-golden.sh` slår det av. Legg matrisefilen, mappen og `summary.json` i samme commit.

## summary.json

Hver kjøring i `runs` har disse feltene:

| Felt | Innhold |
| --- | --- |
| `date`, `suite`, `model`, `cli_version`, `n`, `source` | Når, hvilken testpakke, modell-ID, CLI-versjon, antall kjøringer og rådatafila (sti fra repo-roten) |
| `model_verified` | `true` når bruksradene bekrefter modellen. `false` når kjøringen ikke har bruksrader, og da er modellen bare det testoppsettet ba om |
| `subagent_models` | Andre modeller subagentene brukte. Kredittene deres er med i `credits` |
| `effort` | Innsatsnivået vi ba om, `default` hvis vi ikke ba om noe |
| `ran_at` | Innsatsnivået bruksradene viser at modellen faktisk kjørte med, `default` hvis radene ikke har noe |
| `checks[].passed` | Hvor mange av de `n` kjøringene som besto sjekken |
| `credits` | Median og snitt per kjøring, eksakt fra `assistant_usage_events`, inkludert nye forsøk og subagenter. `null` når bruken ikke ble registrert for alle kall, og da er `usage_complete` `false`. Siden viser `null` som «–» |
| `wall_seconds` | Median veggklokketid per kjøring |
| `smoke` | `true` for benchmarker med én kjøring som sjekker oppsettet (filer med `smoke` i stien). Det er ikke resultater, og siden merker dem «(benchmark)» |

Modellnavnet slår siden opp selv. Bruksradene krever at `~/.copilot/session-store.db` er lesbar.

## Legg til en modell

Legg til en linje i en matrisefil. Modell-ID-en må være en Copilot CLI godtar for `--model`.

## Legg til en sjekk

Skriv sjekken i testpakkens `run_pass_*` i `scripts/nav-pilot-golden.sh`, vis at den feiler på en kontroll i `scripts/nav-pilot-golden.bats`, og gi den en norsk beskrivelse i `CHECKS` i `scripts/benchmark-summary.py`. Sammendraget stopper på en sjekk uten beskrivelse.
