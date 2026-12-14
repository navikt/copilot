---
name: security-triage
description: Bruk når teamet vil prioritere sikkerhetsfunn i GitHub og Nais for sine repoer og tjenester (security triage).
disable-model-invocation: true
license: MIT
metadata:
  domain: general
  tags: security triage github nais dependabot sbom
---

# Prioritize security work

Help the team decide what to fix first and how to tell when it is fixed.
Start this review at the user's request. Read existing evidence and give
the finished report as your answer. Do the triage and ranking yourself in
this conversation: use `security-review`, as an agent or a skill, only for
one disputed finding or control, and bring its conclusion back into the
ranking rather than handing it the whole triage. Draft tasks in the
report. Do not post issues, dismiss alerts, edit repositories or change
deployments during triage. End with the report itself, not a question or an
offer to fix, commit or publish. The team owns risk decisions. If evidence
suggests an active exposure, flag it immediately with a safe reference and
the team's incident contact or procedure.

## Set the scope

Honor a named team, repository, workload, environment or alert queue. Never
swap a named team for the user's own memberships. For a bare invocation in
Nav, use the team the user already selected or resolve their Nais team as
described in [Nav and Nais evidence](references/nav-evidence.md).
Ask which team only if the choice is still ambiguous. Start with inventories,
previous reports and dated, masked extracts the user supplied. Use these as
evidence within the requested scope. Refresh what is stale or missing through
readers the session permits.

For a whole team, reconcile [repository ownership](references/github-evidence.md)
with [deployed workloads](references/nav-evidence.md). Include maintained
libraries and shared workflows with no deployment, and jobs or apps whose
source is unknown. Track who maintains the source and who runs the workload
separately. Leave access-only candidates out of team totals. Keep confirmed
but deferred assets visible. State the known coverage and where to resume
if an inventory ends early.

## Gather evidence

- For each repository, follow [GitHub evidence](references/github-evidence.md)
  for dependency, code and secret scanning, open Dependabot PRs and build
  hygiene.
  For deployed workloads, follow [Nav and Nais evidence](references/nav-evidence.md)
  for scan coverage, installed packages and findings on the production digest.
  Limit collection to the sources requested for a narrower review.
- Choose one permitted reader per lookup. A working connection can still
  lack a specific queue or workload. Keep the asset in the review, name the gap
  and continue with available evidence. Ask for an existing dated, prefiltered
  extract when needed. Keep raw alerts, secrets and personal data out of
  the model input as well as the report. Read access does not decide which
  data may reach a model or a delegated agent. That is a human decision
  under the repository's and Nav's policy for approved models. Follow it and
  the reading rules here.
- Record the source, date, environment and revision or digest behind each
  claim. Distinguish current complete results, partial or stale results,
  inaccessible sources and inapplicable checks. Report zero only after
  confirming the inputs, scan coverage and all pages.
- In a general review, use the [manual checks](references/manual-checks.md)
  to examine controls even where scanners are quiet. Spend the deeper review
  on paths that could change the priorities. Mark assets that received only
  a queue check. Delegate only when the answer could change the order, and
  send one narrow question about one finding or control to `security-review`
  or `appsec-advisory`. Give it the claim, revision and safe evidence, and
  ask it to answer only that question, without broad scans and with secrets
  masked. Ask for a short conclusion with the evidence it rests on, and bring
  that and its limits back into this ranking. The reply is evidence, not a
  report format. If the reply or the client then asks you to present its
  findings separately or to offer fixes, keep to this report and still end
  with it. If neither is available, inspect the cited artifacts directly or
  record what the owner needs to verify.

## Rank fixes

1. Match duplicate observations by advisory or documented alias, component,
   installed version and digest. Trace the dependency path into the deployed image,
   build or tests. A package can be present without the affected function
   being used. Consider build privileges even if the package never ships.
2. Group findings by a change one maintainer can deliver. Trace a suspected
   common cause to the base layer, lockfile, shared workflow or control in
   each affected asset. If compilers, bundlers or test packages are in a
   production image, the likely fix is to remove them from the runtime
   layer, not to upgrade each package. Name each such package for each
   digest, and keep packages that need an upgrade in a separate action. For
   a migration, check which paths it would remove and which would remain.
   Derive counts from the matching rows. Keep alerts, PRs, image findings
   and affected workloads in separate totals.
3. Weigh impact, exposure, observed controls and available fixes. Try to
   disprove the leading claim against the resolved version, a relevant test
   or the deployed configuration. KEV lists vulnerabilities known to have
   been exploited elsewhere. EPSS estimates exploitation likelihood over the
   next 30 days. Explain why the first action outranks the next and what evidence
   could reverse that order. Rank a coverage gap by the decision it blocks.
   A failed read supports a claim about visibility only. Leave the risk in
   that environment unknown until evidence establishes it.

## Deliver the decision

Write in the user's language. For a portfolio, team meeting or repeat review,
use the [team report](references/team-review-report.md). A
[fictional team report](references/example-report.md) illustrates the counts
and decisions. For a narrow question, give the answer, its evidence, the
remaining uncertainty and the next action.

For each task proposal, give the affected assets, safe evidence, proposed
owner and date, and a verifiable acceptance criterion. Link existing work.
If the fix is unknown, propose the smallest check that would settle it.
If a fix is unavailable, propose containment or a dated reassessment.
In a team report, include a row for each proposal so the team can record its
decision in the meeting. Translate every heading, column and status, for
example `Undecided` to `Ikke besluttet` in Norwegian. Start new rows as:

```text
| Action ID | Team decision | Owner | Date | Rationale |
|-----------|---------------|-------|------|-----------|
| <ID>      | Undecided     |       |      |           |
```

Verify closure where the risk occurs. An image fix needs a rollout and a
fresh scan of that workload's new digest. A control fix needs evidence that
the control works on the relevant deployed revision. A library or workflow
fix needs confirmation from its consumers. On repeat reviews, distinguish
new, changed, still open and verified resolved items. Before handing over
the report, check that its first recommendation matches the top-ranked
action and every selected asset appears in coverage. Every CRITICAL or HIGH
finding for a production workload has a row in the report's reconciliation,
with an action or a stated reason for leaving it out. The only exception is
a Nais image finding with an assessment when the user explicitly requests
`EXCLUDE`; apply that filter to the image finding counts and rows. Keep
matching in-scope GitHub alerts in the reconciliation and alert count.
State the effective suppression scope in coverage, or mark it as unknown.
Within the sources in scope, reconcile included image findings and the
Dependabot and code scanning alerts of the source repository, including
development, test and mock code. Every other known CRITICAL or HIGH alert in
scope also has an action or a stated reason. Mark sources outside the scope as
excluded, not as checked. Each grouped action names the direct dependency or
image layer that brings the package in, or says that it is unknown. Every
control item that is unchecked or does not hold belongs to an action. Record
any earlier team decision separately from verification of the fix. When you
update the report in the same triage, replace outdated sections instead of
adding new ones beside them.
