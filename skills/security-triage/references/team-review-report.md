# Team review report

Write in the user's language. Put the recommended decision on the first screen. A short report can use the same table for evidence and coverage. The [worked example](example-report.md) shows one way to do this.

## Scope and priorities

Name the team, how it was selected, the review date, environments and exclusions. Cite the inventories, alert sources, scans and references used, with their dates. For each priority, explain why it comes before the next one and which missing fact could change that order.

Show the connections behind a shared fix. Identify the affected package and version, the direct dependency or image layer that brings it in, the repositories or workloads that use it, and the evidence for each match. If the direct dependency or layer is unknown, say so in the action. Keep source alerts, pull requests and observations on deployed images in separate counts. Give an exact count only when the underlying rows support it. If several causes overlap, count each affected workload once in the combined total.

When a repository that builds a production workload has CRITICAL or HIGH alerts in GitHub, list them in their own table with the alert, repository, workload, severity, a production image mark and the evidence for the mark. Mark each deployed digest separately. For a dependency, **in production image** needs the affected version in the digest's SBOM or package list. **Not in production image** needs a complete package list for that digest without the package or with a fixed version. For code, judge the vulnerable code, not the file name. **In production image** needs evidence that the deployed revision contains the vulnerable code and that it is built into the digest's runtime artifact. A build input alone is not enough. **Not in production image** needs evidence that the deployed revision contains the fix, or that the vulnerable code is not built into the runtime artifact. Mark anything else **unknown**.

## Actions and decisions

Give each proposal a short title, affected assets, safe evidence references, a proposed owner and date, and a closure check. Link existing work when it covers the action. For a shared change, say what gets fixed once and what each consumer must verify. When evidence is missing, propose obtaining the missing fact and name the decision it will inform. For a service that handles personal data, unchecked access control or unchecked logging of personal data becomes an action of its own, with the smallest check that can settle it.

Give the team a separate place to record its decision, actual owner, date and reason. Leave new proposals **Undecided**. Carry forward an earlier decision only with a dated team source. If teams can decide or roll out independently, keep a row for each affected asset.

| Team decision | Record |
|---|---|
| Do | Owner, due date and closure evidence when available |
| Defer | Reason and next review date |
| Accept risk | Decision owner, rationale and next review date |
| Dismiss | Evidence that the finding does not apply and the matching decision at its source, if recorded |

## Coverage and follow-up

Account for every confirmed repository and each workload in scope, including libraries and shared workflows with no deployment. Use one row per repository for GitHub queues and one per workload for production images, or link an accessible table with equivalent detail. Show which sources returned complete results, which were unavailable, stale or partial, and which were inapplicable. Include unresolved ownership candidates separately, with the evidence and who can settle ownership. Exclude them from the totals.

Record the independent controls checked, the code, config or test that supports each conclusion, and its limits. Identify assets that received queue checks only. On a repeat review, compare the same assets and sources. Call out expanded scope and lost visibility before classifying items as new, changed, still open or verified resolved. Preserve the previous decision reference. A merged change can still be awaiting deployment, a fresh scan or consumer adoption.
