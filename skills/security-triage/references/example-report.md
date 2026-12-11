# Security triage for team Merkeverk, 3 November 2026

Fictional example. All names, findings, source IDs and dates are invented to show the [report format](team-review-report.md). Write a real report in the user's language.

**Update the base image used by both `merkeverk-api` and `merkeverk-jobb`.** In production, both have version 2.1 of `eksempel-lib`, affected by advisory EX-1. One change in the shared build file can fix both. Rollout and a fresh scan must be confirmed for each of them.

The team asked for a review of its two repositories and the production environment. The team's maintenance list and Nais overview agreed on the repositories and the two workloads. Both workloads process personal data. All sources below were read on 3 November. This is the first review.

## Proposals for the team meeting

| Priority | Proposed action and basis | Proposed owner and deadline | Done when |
|---|---|---|---|
| 1 | Replace the base image in `merkeverk-tjenester`. The build attestations for both production images point to the same base from the build file at R1. The package lists show 2.1 in the base and in both final images. The new base has the fixed version 2.2. | Build owner, 6 November | Both run new digests, and a fresh scan of each shows that EX-1 is gone. |
| 2 | Check the controls this review did not cover: logging of personal data in `merkeverk-api`, and access control and logging of personal data in `merkeverk-jobb`. | API and job owners, 12 November | For the deployed revisions, the owners point to a test or configuration showing that the job denies access to another owner's record and that neither service writes personal data fields to its logs. |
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

## Coverage

GitHub extract G1 covers all pages of open alerts in the accessible queues. A previously fixed dependency alert in `merkeverk-format` is left out of the count. The dependency graph and secret scanning were up to date for both repositories. The latest code analysis of `merkeverk-tjenester` completed at R1 and covered both workloads. The PR column counts open Dependabot PRs.

| Repository | Dependency alerts | Code scanning | Masked secret alerts | PRs |
|---|---:|---|---:|---:|
| `merkeverk-tjenester` | 0 | 0 | 0 | 0 |
| `merkeverk-format` | 1 (EX-2) | No read access | 0 | 1 (#8) |

Nais extract N1 shows completed scans of the two digests running in production. The digests have short names in the example.

| Repository | Workload | Digest | Open findings |
|---|---|---|---|
| `merkeverk-tjenester` | `merkeverk-api` | IMG-A | 1 (EX-1) |
| `merkeverk-tjenester` | `merkeverk-jobb` | IMG-B | 1 (EX-1) |
| `merkeverk-format` | Library without its own deployment | – | Not applicable |

**Independent check.** In the API at R1, the read operation checks ownership. The test for that revision shows a denial for a different owner. For the job, the review covered build and scan only. Action 2 covers the controls not checked in the API and the job. The rest of the library code awaits review.

**Ownership to clarify.** The team has GitHub access to `merkeverk-lab`. The repository is outside the numbers above. The maintainer can clarify who is responsible.
