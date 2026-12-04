# Offline Kotlin/Ktor pilot fixtures

| Gradle project | Task |
| --- | --- |
| `cursor-debug` | Diagnose a cursor pagination bug from its symptom. |
| `status-feature` | Complete a task through the repository, service and route layers. |
| `token-cache` | Cache TokenX/Texas exchanges by user and audience, with a configurable expiry margin and one shared exchange for concurrent requests. Retained for reproducing earlier evaluations. |
| `outbox-dlq` | Commit stock adjustments and outbox rows together, handle redelivery, and dead-letter events after bounded retries. Replaces `token-cache` (K1). |

Each `workspace/` is the complete agent-visible starter, including its public tests. Keep `prompt.md` and all of `controls/` outside the agent workspace. Do not copy the withheld tests into a benchmark attempt before the agent finishes.

Dependencies are pinned in each `build.gradle.kts`: Kotlin 2.1.20, Ktor 3.1.3 and Gradle 8.14.5 on JDK 21. The preflight uses the `gradle:8.14.5-jdk21` image pinned to digest `sha256:68e94b44fa717b894a559f555aaa491b855f94a0de689080f73e56da6c4a7479`. No application server or database is needed. Docker needs network access **only** to pull the image and warm the dependency cache; test runs use `--network none` and Gradle `--offline`.

`token-cache` adds `ktor-client-core`/`cio`/`mock` 3.1.3 and
`kotlinx-serialization-json` 1.8.1. `outbox-dlq` uses the existing pins and
an in-memory transactional store.

The evaluator never bind-mounts host paths (Colima without host mounts sees an empty
directory). The Gradle cache is the Docker volume `nav-benchmark-gradle-cache`.
Evaluations mount it read-only (`GRADLE_RO_DEP_CACHE`) and copy only the Gradle
version cache into a throwaway home, so a candidate build cannot change the cache
for later evaluations.
From the repository root, warm it for each starter:

```sh
docker volume create nav-benchmark-gradle-cache
for task in cursor-debug status-feature token-cache outbox-dlq; do
  tar -C "benchmark/realistic/kotlin/$task/workspace" -c . | docker run --rm -i \
    -e GRADLE_USER_HOME=/cache --mount type=volume,src=nav-benchmark-gradle-cache,dst=/cache \
    gradle@sha256:68e94b44fa717b894a559f555aaa491b855f94a0de689080f73e56da6c4a7479 \
    sh -c 'mkdir /work && tar -x -C /work && cd /work && gradle test --no-daemon --console=plain'
done
```

Then verify the Kotlin fixtures and their baseline, known-good and invalid controls:

```sh
python3 -B benchmark/realistic/check.py benchmark/realistic/kotlin/*/
```

The check uses a fresh copy per variant and inserts withheld tests only while evaluating. Expected result: starters pass public tests; baseline and invalid controls fail acceptance, while the solutions pass acceptance and regression. These controls establish fixture discrimination, not task difficulty or agent success. They do not measure model quality, credit use or operational behavior.
