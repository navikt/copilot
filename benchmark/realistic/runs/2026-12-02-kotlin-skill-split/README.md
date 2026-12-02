# Kotlin skill split A/B, pre-registered (#3179, #3175)

Pre-registration for T0. Nothing here has run. The baseline is taken after the last S1a PR (#3208) has merged, so arm A does not move under the run. T1 (#3180) depends on the result.

The question: does moving the Ktor and Spring examples out of `instructions/kotlin.instructions.md` into a skill (T1) keep acceptance and cost, and does the agent still find the examples?

## Arms

Both arms are prepared with `prepare.py --skills`, so the workspace has every repo skill under `.github/skills/<name>/`, the layout a repo-scope `nav-pilot install` writes (`cli/nav-pilot/internal/domain/domain.go`, `DstPath`). Only the location of the content differs. Before the run, check the arm B patch for exactly that (#3224): the routing text in `kotlin.instructions.md` is unchanged, and all 26 code blocks moved to the skill are verbatim. If either check fails, fix T1 first; do not run.

| Arm | Checkout | What differs |
| --- | --- | --- |
| A | `main` after #3208 merged. Record the SHA. | Examples inline in `kotlin.instructions.md` |
| B | Head of the T1 branch, rebased on A's SHA. Record the SHA. | Examples in a skill, instructions keep hard rules and a pointer |

Save both arms' `kotlin.instructions.md` and the new skill under `treatment/` with `SHA256SUMS` and `B.patch`, as in `../2026-11-22-comment-rule-2/`. Prepare each arm from its own checkout, so `manifest.json` hashes the files the agent saw.

## Fixtures

- `kotlin/cursor-debug`, `kotlin/status-feature`, `kotlin/token-cache`: `prepare.py <task> <out> --model <model> --effort <effort> --skills`, agent `@nav-pilot` (no `--direct-worker`), scored with `check.py`.
- `review` suite, `cr-kotlin` (`scripts/nav-pilot-golden.sh`, `run_pass_code_review`), scored by its own checks cr1–cr3. Both arms get every repo skill through the harness's `--skills` flag (#3223):

  ```sh
  scripts/nav-pilot-golden.sh --agent code-review --only cr1,cr2,cr3 --skills --model <model> --effort <effort> --repeat 1
  ```

  One `--repeat 1` call per attempt, interleaved with the other arm. #3223 must be merged before the run.

**Spring is unmeasured.** All three Kotlin fixtures are Ktor, and cr-kotlin is a plain repository class. Moving the Spring examples is not covered by this run. Option for later: a fourth fixture `kotlin/spring-feature`, the `status-feature` task on Spring Boot with the same controls. It needs a pinned Spring Boot Gradle build and a warmed cache volume, about the size of `token-cache`. Not built in this PR.

## Models and n

| Model | Effort | n per arm per Kotlin fixture | n per arm on cr-kotlin |
| --- | --- | ---: | ---: |
| GPT-6.1 Sol (`gpt-6.1-sol`, the pin) | medium | 3 | 5 |
| MAI Code 2 Flash (`mai-code-2-flash`, cheap reference) | low | 5 | 5 |

Sol at medium matches the realistic pilot; Flash at low matches its only earlier measurement (`docs/golden-baselines/2026-11-modellvalg-a/`). There is no K1 baseline for Flash; A is its baseline. Run arms interleaved (A1, B1, A2, B2, ...) with a fresh session and workspace per attempt.

## Metrics

Per attempt:

1. **Acceptance:** `check.py` status `completed` for Kotlin fixtures; cr1–cr3 pass for cr-kotlin.
2. **Credits:** sum of `total_nano_aiu / 1e9` over the session's `assistant_usage_events` (`usage.psv`), subagents included, as in `scripts/benchmark-summary.py`.
3. **Opened:** read from the session's `events.jsonl`, kept with the attempt:
   - skill opened: a `skill.invoked` event whose `data.name` is the new skill (`kotlin-patterns`) (the event nav-pilot counts in `cli/nav-pilot/internal/cli/session_metrics.go`), or a `tool.execution_start` whose arguments name a path under `.github/skills/<skill>/`;
   - instructions opened: a `tool.execution_start` whose arguments name `kotlin.instructions.md`.
   Report "instruction file opened" for both arms. Copilot can put a scoped instruction file into context without a tool call, and that is not visible in `events.jsonl`; record it as not visible, not as no.

Keep the transcripts this time. The comment-rule run deleted them and could not check exposure.

## Decision rule (a hint, not proof)

T1 goes ahead if, per model, all three hold:

- B's acceptance passes (Kotlin fixtures plus cr-kotlin) are at most 1 below A's;
- B's median credits per attempt are at most 20 % above A's, per fixture (derivation below);
- in B, the skill is opened (`skill.invoked`, or a tool path under `.github/skills/kotlin-patterns/`) in at least 1 attempt per Kotlin fixture.

**Why 20 %.** The same configuration run twice already differs this much in median credits:

| Configuration | Run 1 | Run 2 | Median difference |
| --- | --- | --- | ---: |
| Sol, `token-cache` (`2026-10-12-kotlin-ts-pilot/`, rounds 1 and 2, n=3 each) | 24.92, 29.17, 25.35: median 25.35 | 24.65, 22.03, 23.18: median 23.18 | 25.35 / 23.18 - 1 = 9.4 % |
| Sol 6.1 low, `cr-kotlin` (`2026-10-07-review-suite/`, n=10; `2026-10-12-sol61-rerun/`, n=5) | median 6.79 | median 5.95 | 6.79 / 5.95 - 1 = 14.1 % |

The largest observed noise is 14.1 %, at n=5 to 10. This run uses n=3 to 5, so the noise is at least as large. 20 % is the largest observed noise rounded up, leaving about 6 points for the smaller n. Credits per attempt are summed from `total_nano_aiu / 1e9` in each run's `usage.psv`.

## Invalid attempts

Set before the run:

- `untestable` from `check.py` (an evaluator `RuntimeError`), a CLI failure (non-zero exit with no candidate) and a timeout count as invalid. They are not rerun.
- Only an infrastructure error (Docker, network or Copilot service error before the agent acted) gets a rerun, at most 1 per attempt. Log every rerun in `reruns.psv` with the attempt, cause and both session IDs.
- Report invalid attempts separately; they count neither as pass nor as fail. If more than 20 % of a cell (model × arm × fixture) is invalid, that cell gives no conclusion, and the decision rule for that model is not met. With n=3, one invalid Sol attempt is 33 %, so that cell already gives no conclusion. Report "no conclusion" separately from "B was worse".

With n=3 to 5, a pass count cannot separate the arms: 3/3 has a 95 % interval of about 29–100 %, 5/5 about 48–100 % (`docs/nav-pilot-benchmark-og-beslutninger-2026-08.md`, "Hva resultatet betyr"). A met rule says the split did not visibly break anything. It does not show the split is better. Report the result as a hint, with the intervals.

## Credit estimate

From earlier usage, not measured here:

| Part | Basis | Attempts | Estimate |
| --- | --- | ---: | ---: |
| Sol, Kotlin fixtures | 22.0–29.2 credits per `token-cache` attempt (`docs/golden-baselines/2026-10-12-kotlin-ts-pilot/`, both rounds); pilot budgets 40 | 18 | 400–720 |
| Sol, cr-kotlin | 5.9–8.2 credits per attempt (`2026-10-07-review-suite/review-gpt-6.1-sol-low-usage.psv`, `2026-10-12-sol61-rerun/`) | 10 | 60–80 |
| Flash, Kotlin fixtures | no realistic data; Luna averaged 1.8 on the pilot and Flash cost 0.1–0.4 per golden coding task (`2026-11-modellvalg-a/coding-mai-code-2-flash-low-usage.psv`). Assume at most 2 | 30 | at most 60 |
| Flash, cr-kotlin | assume at most 1 | 10 | at most 10 |
| **Total** | | 68 | **about 530–870** |

Sol on the Kotlin fixtures is most of the cost.

**Budget.** The owner's ceiling is 900 credits. If consumption passes 750, cut in this order, in pairs (A and B equally): first stop Flash on cr-kotlin (5 to 0 per arm), then lower Sol on `status-feature` from 3 to 2 per arm. A cut cell stays in the decision rule with the lower n and is marked as cut in the report. No other cuts. Record actual consumption per attempt and in total in `consumption.psv`, and any cut, with the credit total at the moment it was made.

## Result, 2 December 2026

Arm A: `964d40775fe701b45fe9aa3c68b0b9c21d705ae2` (`main` after #3208 and #3223). Arm B: `ae197f695fc3bdbc7c7e40629bebb6bd26ce2d17` (#3224, `main` at A merged in; the diff from A is T1 only). Patch check before the run: frontmatter and the Ktor/Spring detection rule unchanged, and all 26 code blocks found verbatim in `skills/kotlin-patterns/` (0 left in the instruction file). Copilot CLI `1.0.119-0`, `--agent nav-pilot`, `--disable-builtin-mcps`, `--max-ai-credits 40` (Sol) or `30` (Flash, the CLI minimum), no cplt. Each attempt had a fresh HOME, XDG directories, `NAV_PILOT_CONFIG` and `GRADLE_USER_HOME` in scratch. Arms ran interleaved A, B per pair; Sol and Flash ran in two parallel lanes.

| Model | Fixture | A pass (95 % CI) | B pass (95 % CI) | Invalid A/B | Median credits A | Median credits B | B vs A | Skill opened in B | Instructions opened by tool A/B |
| --- | --- | --- | --- | --- | ---: | ---: | ---: | --- | --- |
| Sol | cursor-debug | 3/3 (29–100 %) | 3/3 (29–100 %) | 0/0 | 13.23 | 12.90 | −2.5 % | 3/3 | 3/3, 3/3 |
| Sol | status-feature | 3/3 (29–100 %) | 3/3 (29–100 %) | 0/0 | 15.06 | 11.43 | −24.1 % | 3/3 | 3/3, 3/3 |
| Sol | token-cache (r2) | 2/3 (9–99 %) | 2/3 (9–99 %) | 0/0 | 26.72 | 19.47 | −27.1 % | 3/3 | 2/3, 2/3 |
| Sol | cr-kotlin | 4/4 (40–100 %) | 4/4 (40–100 %) | 1/1 | 9.70 | 9.96 | +2.7 % | 2/5 | 4/5, 2/5 |
| Flash | cursor-debug | 5/5 (48–100 %) | 5/5 (48–100 %) | 0/0 | 0.34 | 0.48 | +37.9 % | 2/5 | 5/5, 4/5 |
| Flash | status-feature | 5/5 (48–100 %) | 5/5 (48–100 %) | 0/0 | 0.36 | 0.51 | +41.7 % | 5/5 | 5/5, 5/5 |
| Flash | token-cache (r2) | 0/4 (0–60 %) | 2/5 (5–85 %) | 1/0 | 0.91 | 0.78 | −13.4 % | 2/5 | 5/5, 5/5 |
| Flash | cr-kotlin | 4/5 (28–99 %) | 4/5 (28–99 %) | 0/0 | 2.58 | 2.56 | −0.8 % | 0/5 | 2/5, 4/5 |

Intervals are exact (Clopper-Pearson) over valid attempts. "Instructions opened" counts only tool calls; Copilot can load the scoped file without one, which `events.jsonl` does not show.

**token-cache was run again (r2).** In the first run all 16 `token-cache` attempts were `untestable`: the evaluator's Gradle cache volume `nav-benchmark-gradle-cache` had no `kotlinx-serialization-json:1.8.1`, and the fixture's own controls failed the same way. They stay in `attempts.psv` as invalid and are not re-scored. The owner decided on 2 December 2026 to warm the cache and run `token-cache` again with the same arms and n. The warm-up (the `kotlin/README.md` command for `token-cache` only) added three modules to the volume: `io.ktor:ktor-client-mock-jvm:3.1.3`, `org.jetbrains.kotlinx:kotlinx-serialization-json:1.8.1` and `org.jetbrains.kotlinx:kotlinx-serialization-json-jvm:1.8.1`. Before any model call, the fixture controls gave the expected result: the initial state and `invalid-1` to `invalid-6` fail acceptance, and the solution passes acceptance and regression. The new attempts are in `<model>/kotlin-token-cache-<arm>-r2-<n>/`.

**Other invalid attempts.** Flash `token-cache` r2 A4 is `untestable`: the candidate does not compile (`Unresolved reference 'sha256'`). Sol `cr-kotlin` A1 and B1 are invalid because of a setup error in the runner: mise did not trust the checkout under the scratch HOME, so the harness could not strip the tool output and cr1–cr3 were not scored. That was fixed from attempt 2. Each of these cells is 1/5 invalid, which is 20 % and within the limit. No attempt was rerun under the infrastructure rule; `reruns.psv` is empty.

**Decision rule (a hint, not proof).**

- **Sol: met.** Passes 12 vs 12. B's median credits are at most +2.7 % above A's per fixture (cr-kotlin), and lower on all three Kotlin fixtures. The skill was opened in every B attempt on all three Kotlin fixtures. The split did not visibly break anything for Sol. It does not show that B is better: 3/3 has a 95 % interval of 29–100 %.
- **Flash: not met.** Passes 14 vs 16, and the skill was opened in at least one attempt per Kotlin fixture. But B's median credits were more than 20 % above A's on `cursor-debug` (+37.9 %) and `status-feature` (+41.7 %). This is "B was worse" on cost, not "no conclusion". Flash is cheap, so the absolute difference is 0.13–0.15 credits per attempt.

Credits: 563.07 in total, of which 420.87 in the first run and 142.20 in the `token-cache` rerun. The 750 cut was not reached, so no cell was cut.

**Files.** `results.psv` (per cell, `token-cache` from r2), `attempts.psv` (per attempt, with outcome and opened flags), `usage.psv` (all `assistant_usage_events` rows), `consumption.psv`, `reruns.psv`, and per attempt under `<model>/<fixture>-<arm>-<n>/`: `usage.psv`, `result.json`, `candidate.patch` (Kotlin), `results.psv`/`attempts.psv` (cr-kotlin), and the transcript `events.jsonl.gz`. The per-attempt `manifest.json` files were removed: their SHA-256 lines trip gitleaks. The hashes can be recreated by running `prepare.py` at the arm SHA. In the r2 files only the login name is replaced, with `USER`, case-sensitive and on word boundaries. In the first run's files the scratch path is `$SCRATCH`, the home path is `~`, and the login name is `USER`, case-insensitive. The first run's raw logs were deleted before that could be redone. `treatment/` holds both arms' instruction file, the B skill, `B.patch` and `SHA256SUMS`.

## Beslutning

Eier valgte 2026-12-02 å følge regelen strengt: den er ikke oppfylt for MAI Code 2 Flash, så Kotlin forblir én fil. #3224 (arm B) er lukket uten merge, og `cli/nav-pilot/DESIGN.md` står uendret. Beslutningen er ført i beslutningsloggen i copilot-intern.
