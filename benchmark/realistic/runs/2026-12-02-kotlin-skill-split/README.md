# Kotlin skill split A/B, pre-registered (#3179, #3175)

Pre-registration for T0. Nothing here has run. The baseline is taken after the last S1a PR (#3208) has merged, so arm A does not move under the run. T1 (#3180) depends on the result.

The question: does moving the Ktor and Spring examples out of `instructions/kotlin.instructions.md` into a skill (T1) keep acceptance and cost, and does the agent still find the examples?

## Arms

Both arms are prepared with `prepare.py --skills`, so the workspace has every repo skill under `.github/skills/<name>/`, the layout a repo-scope `nav-pilot install` writes (`cli/nav-pilot/internal/domain/domain.go`, `DstPath`). Only the location of the content differs.

| Arm | Checkout | What differs |
| --- | --- | --- |
| A | `main` after #3208 merged. Record the SHA. | Examples inline in `kotlin.instructions.md` |
| B | Head of the T1 branch, rebased on A's SHA. Record the SHA. | Examples in a skill, instructions keep hard rules and a pointer |

Save both arms' `kotlin.instructions.md` and the new skill under `treatment/` with `SHA256SUMS` and `B.patch`, as in `../2026-11-22-comment-rule-2/`. Prepare each arm from its own checkout, so `manifest.json` hashes the files the agent saw.

## Fixtures

- `kotlin/cursor-debug`, `kotlin/status-feature`, `kotlin/token-cache`: `prepare.py <task> <out> --model <model> --effort <effort> --skills`, agent `@nav-pilot` (no `--direct-worker`), scored with `check.py`.
- `review` suite, `cr-kotlin` (`scripts/nav-pilot-golden.sh`, `run_pass_code_review`), scored by its own checks cr1–cr3.

**cr-kotlin runs without skills.** The golden harness installs one agent and every instruction, no skills (`scripts/nav-pilot-golden.sh`, "WHAT THE SCRATCH WORKSPACE CONTAINS"). Arm B on cr-kotlin therefore measures the thinned file on its own, the case where a user has not installed the skill (#3175, principle 5). This is deliberate: it is the fallback the split must not break. Adding skills to the golden harness is a separate change.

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
   - skill opened: a `skill.invoked` event whose `data.name` is the new skill (the event nav-pilot counts in `cli/nav-pilot/internal/cli/session_metrics.go`), or a `tool.execution_start` whose arguments name a path under `.github/skills/<skill>/`;
   - instructions opened: a `tool.execution_start` whose arguments name `kotlin.instructions.md`.
   Copilot can also inject a scoped instruction file without a tool call. That is not visible as "opened"; record it as unknown, not as no.

Keep the transcripts this time. The comment-rule run deleted them and could not check exposure.

## Decision rule (a hint, not proof)

T1 goes ahead if, per model, all three hold:

- B's acceptance passes (Kotlin fixtures plus cr-kotlin) are at most 1 below A's;
- B's median credits per attempt are at most 10 % above A's, per fixture;
- in B, the skill or its examples are opened in at least one Kotlin attempt per fixture where A opened the instruction file.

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

Sol on the Kotlin fixtures is most of the cost. Halving it means dropping Sol to 2 per arm or to `token-cache` and `status-feature` only; decide before the run, not after.
