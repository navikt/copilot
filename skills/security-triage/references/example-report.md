# Security triage for team Merkeverk, 3 November 2026

Fictional example. All names, findings, source IDs and dates are invented to show the [report format](team-review-report.md). Write a real report in the user's language.

**Update the base image used by both `merkeverk-api` and `merkeverk-jobb`.** In production, both have version 2.1 of `eksempel-lib`, affected by the HIGH advisory EX-1. One change in the shared build file can fix both. Rollout and a fresh scan must be confirmed for each of them.

The team asked for a review of its two repositories and the production environment. The team's maintenance list and Nais overview agreed on the repositories and the two workloads. Both workloads process personal data. All sources below were read on 3 November. This is the first review.

## Proposals for the team meeting

| Priority | Proposed action and basis | Proposed owner and deadline | Done when |
|---|---|---|---|
| 1 | Replace the base image in `merkeverk-tjenester`. The build attestations for both production images point to the same base from the build file at R1. The package lists show 2.1 in the base and in both final images. The new base has the fixed version 2.2. | Build owner, 6 November | Both run new digests, and a fresh scan of each shows that EX-1 is gone. |
| 2 | Check the controls this review did not cover: logging of personal data in `merkeverk-api`, and access control and logging of personal data in `merkeverk-jobb`. | API and job owners, 12 November | Each of the three check items has a recorded result for the deployed revision, with the test or configuration behind it. A control that does not hold gets its own fix action. |
| 3 | Review the existing PR #8 in `merkeverk-format`. It updates the test tool that triggered EX-2. The lockfile and the release package list show that the tool is used only in tests. | Library owner, 10 November | Tests pass with the fixed version, and a new check shows that the dependency alert is closed. |
| 4 | Get the code scanning status for `merkeverk-format`. GitHub returned an access error. | Repository owner, 5 November | The team has a dated, masked extract with the analyzed revision, coverage and open findings. Reconsider the order if the extract reveals a more serious problem. |

The first action has two confirmed matches in production. Whether the affected function is called there is unresolved. It comes before the control check because EX-1 is a confirmed finding in both production images, while action 2 has to establish whether the controls hold. The test job for EX-2 has read-only access to the repository and no publishing key in the workflow at R2. PR #8 and EX-2 concern the same update. The control check comes before PR #8 because it concerns two production services that process personal data, while EX-2 affects only a test tool. PR #8 comes before the code scanning status because it closes a known alert with a ready change. The code scanning status for a library without its own deployment could still change the order.

| Action ID | Team decision | Owner | Date | Rationale |
|---|---|---|---|---|
| 1 · API | Undecided | | | |
| 1 · Job | Undecided | | | |
| 2 · Controls | Undecided | | | |
| 3 · Test tool | Undecided | | | |
| 4 · Code scanning | Undecided | | | |

## CRITICAL and HIGH reconciliation

All rows come from `merkeverk-tjenester`, which builds both production workloads.

| Finding | Source | Workload and digest | Severity | Bucket | Evidence | Action or reason for omission |
|---|---|---|---|---|---|---|
| EX-1 | Nais N1 | `merkeverk-api`, IMG-A | HIGH | In production | The scan and package list of IMG-A show version 2.1. | Action 1 |
| EX-1 | Nais N1 | `merkeverk-jobb`, IMG-B | HIGH | In production | The scan and package list of IMG-B show version 2.1. | Action 1 |
| CS-3 | Code scanning, G1 | `merkeverk-api`, IMG-A | HIGH | Not in production or development scope | The alert is in a test helper. The build file at R1 leaves test sources out of the runtime artifact. | Omitted: test code. Reopen if the build starts packaging test sources. |
| CS-3 | Code scanning, G1 | `merkeverk-jobb`, IMG-B | HIGH | Not in production or development scope | As for IMG-A. | As for IMG-A. |

Four rows: two in production, two not in production or development scope and none unknown. Behind them are two image findings of EX-1, one per digest, and one code scanning alert. `merkeverk-format` builds no production workload, so its alert EX-2 has no row. Action 3 covers it.

## Coverage

GitHub extract G1 covers all pages of open alerts in the accessible queues. A previously fixed dependency alert in `merkeverk-format` is left out of the count. The dependency graph and secret scanning were up to date for both repositories. The latest code analysis of `merkeverk-tjenester` completed at R1 and covered both workloads. The PR column counts open Dependabot PRs. For `merkeverk-tjenester`, a weekly scheduled workflow is set to rebuild both images, and the build records show successful weekly rebuilds. Both images were last rolled out on 1 November. The repository has no open Dependabot PRs, so the age of the oldest does not apply. Whether Dependabot security updates are enabled is unknown, because reading the setting needs admin access.

| Repository | Dependency alerts | Code scanning | Masked secret alerts | PRs |
|---|---:|---|---:|---:|
| `merkeverk-tjenester` | 0 | 1 (CS-3, test code) | 0 | 0 |
| `merkeverk-format` | 1 (EX-2) | No read access | 0 | 1 (#8) |

Nais extract N1 shows completed scans of the two digests running in production. The digests have short names in the example.

| Repository | Workload | Digest | Open findings |
|---|---|---|---|
| `merkeverk-tjenester` | `merkeverk-api` | IMG-A | 1 (EX-1) |
| `merkeverk-tjenester` | `merkeverk-jobb` | IMG-B | 1 (EX-1) |
| `merkeverk-format` | Library without its own deployment | – | Not applicable |

**Independent checks.** Each workload has one check item for access control and one for logging of personal data. For the job, the review covered build and scan only. The rest of the library code awaits review.

| Workload | Control | Result | Evidence | Next check |
|---|---|---|---|---|
| `merkeverk-api` | Access control | Held | At R1, the read operation checks ownership. The test for that revision shows a denial for a different owner. | None |
| `merkeverk-api` | Logging of personal data | Unchecked | Not inspected in this review. | Action 2: a test that sends a synthetic record through the read operation and shows that the configured log output leaves out its personal data fields. |
| `merkeverk-jobb` | Access control | Unchecked | The review covered build and scan only. | Action 2: a test showing that the job's record lookup denies a record belonging to a different owner. |
| `merkeverk-jobb` | Logging of personal data | Unchecked | The review covered build and scan only. | Action 2: a test that runs the job on a synthetic record and shows that the configured log output leaves out its personal data fields. |

**Ownership to clarify.** The team has GitHub access to `merkeverk-lab`. The repository is outside the numbers above. The maintainer can clarify who is responsible.
