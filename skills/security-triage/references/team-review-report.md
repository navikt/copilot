# Team review report

Write in the user's language, including every heading, column and status in the tables. Put the recommended decision on the first screen. A short report can use the same table for evidence and coverage. The [worked example](example-report.md) shows one way to do this.

## Scope and priorities

Name the team, how it was selected, the review date, environments and exclusions. Cite the inventories, alert sources, scans and references used, with their dates. For each priority, explain why it comes before the next one and which missing fact could change that order.

Show the connections behind a shared fix. Identify the affected package and version, the direct dependency or image layer that brings it in, the repositories or workloads that use it, and the evidence for each match. If the direct dependency or layer is unknown, say so in the action. When an action removes build tools from a runtime image, name each package and version for each digest. Keep packages that need an upgrade in a separate action. Keep source alerts, pull requests and observations on deployed images in separate counts. Give an exact count only when the underlying rows support it. If several causes overlap, count each affected workload once in the combined total.

## Actions and decisions

Give each proposal a short title, affected assets, safe evidence references, a proposed owner and date, and a closure check. Link existing work when it covers the action. For a shared change, say what gets fixed once and what each consumer must verify. When evidence is missing, propose obtaining the missing fact and name the decision it will inform. For a service that handles personal data, record access control and logging of personal data as separate check items. Give each its result (held, does not hold or unchecked), the evidence and the smallest check that would settle it. An item that is unchecked or does not hold belongs to an action. Report a weakness only with evidence that the control fails.

Give the team a separate place to record its decision, actual owner, date and reason. Leave new proposals **Undecided**, written in the user's language, such as **Ikke besluttet** in Norwegian. Carry forward an earlier decision only with a dated team source. If teams can decide or roll out independently, keep a row for each affected asset.

| Team decision | Record |
|---|---|
| Do | Owner, due date and closure evidence when available |
| Defer | Reason and next review date |
| Accept risk | Decision owner, rationale and next review date |
| Dismiss | Evidence that the finding does not apply and the matching decision at its source, if recorded |

## CRITICAL and HIGH reconciliation

Within the sources in scope, give each CRITICAL or HIGH finding for a production workload a row: findings in its deployed images, and Dependabot and code scanning alerts in the repositories that build it, including development, test and mock code. Use one row per finding and deployed digest. List only workloads where that image finding is within the selected assessment scope; keep other workloads in coverage. Match an image finding and a GitHub alert by advisory or alias, affected component, version and digest. When both observations are in scope, use one row and cite both sources. Give the finding, source, repository, workload, digest, severity, bucket, evidence, and the action or reason for omission.

Record the effective suppression scope in coverage, including default
`INCLUDE` or unknown scope. By default, list both assessed and unassessed
workloads on the image-finding row. If the user explicitly requests `EXCLUDE`,
use it for counts and details. On a shared digest, leave out only the
assessed workload observations; count the image finding if at least one
observation remains in scope. Do not drop a matching GitHub alert. If its matching
image observation is excluded for that workload, give the alert its own
GitHub-source row and count it as a GitHub alert.
Record each included workload's assessment separately from evidence for an
action or omission. An assessment does not verify a fix.

Put each row in one bucket:

- **In production**: for an image finding, a current scan of that digest. For a dependency, the affected version in the digest's SBOM or package list. For code, evidence that the deployed revision contains the vulnerable code and that the build puts it into the digest's runtime artifact. A build input alone is not enough. Evidence of the affected version in the digest outweighs the Dependabot scope.
- **Not in production or development scope**: a complete package list for the digest without the package or with a fixed version, a deployed revision that contains the fix, a build that leaves the code out of the runtime artifact, or Dependabot `development` scope when no evidence places the affected version in the digest. Say which basis applies, and call a development scope declared, not verified. Judge test, mock and fixture code by the build configuration, not the file name. Test or mock code that the build puts into the runtime artifact follows the rule for code above.
- **Unknown**: anything else, including runtime or missing scope without a package list.

Below the table, give the number of rows and the number in each bucket. The buckets add up to the rows. Count the GitHub alerts and image findings behind the rows separately, each once, even when it spans several rows. Below that, list each known CRITICAL or HIGH alert in scope that lacks a row for a workload, because its repository builds no production workload or that workload's digest is unknown. Give the alert, the workload if any, the bucket (unknown, or not applicable without a production workload), and an action or a reason for omission. Keep these out of the row counts, and refer to an alert that already has rows by its ID without counting it again. Report sources you could not read as gaps, not as rows. Each row names the action whose closure check covers it, or a reason for omission with its evidence and the fact that would reopen it. A finding outside production can still need an action, such as a build tool with publishing rights.

## Coverage and follow-up

Account for every confirmed repository and each workload in scope, including libraries and shared workflows with no deployment. Use one row per repository for GitHub queues and one per workload for production images, or link an accessible table with equivalent detail. Show which sources returned complete results, which were unavailable, stale or partial, and which were inapplicable. For a repository that builds a production workload, add the build hygiene from [GitHub evidence](github-evidence.md): planned and observed rebuild cadence, latest rollout, whether Dependabot security updates are enabled, and the oldest open Dependabot PR. Write unknown for a fact you could not read. Include unresolved ownership candidates separately, with the evidence and who can settle ownership. Exclude them from the totals.

Record the independent controls checked, the code, config or test that supports each conclusion, and its limits. Use the same check items as the actions. Identify assets that received queue checks only. On a repeat review, compare the same assets and sources. Call out expanded scope and lost visibility before classifying items as new, changed, still open or verified resolved. Preserve the previous decision reference. A merged change can still be awaiting deployment, a fresh scan or consumer adoption.
