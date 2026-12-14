# Nav and Nais evidence

## Resolve the team and workload inventory

A team named in the request is the scope. Never replace it with the user's
own memberships, and do not treat a GitHub team and a Nais team with
different names as the same team unless the user confirms it. Use requested
repositories or workloads the same way. Read the user's Nais team
memberships only when no team is named, for example for “my team” without a
team selected earlier in this review. Use the sole membership, or a
user-selected default among multiple memberships. Ask for the slug if the
choice remains ambiguous.
Prefer a read-only GraphQL selection of membership slugs
(`me → User → teams → nodes → team → slug`). Page through the memberships
before assuming there is only one. Use `get_nais_context` only if the reader
can return just the slugs to the session. Otherwise ask for the team slug.

Use the existing Nais MCP connection. In nav-pilot, the registered server is
`io.github.nais/nais-mcp`; cplt brokers access with the user's login. Check
which read tools the session offers. If the source is unavailable, use an
already authorized Nais CLI reader or a dated, masked team extract. Record
the missing fields or workloads. Leave login, installation and permission
changes outside the review.
[MCP through cplt](https://ki-utvikling.nav.no/nav-pilot/guider/mcp-gjennom-cplt)
· [Nais MCP tools](https://github.com/nais/cli/blob/main/MCP.md)

Include both assessed (suppressed) and unassessed findings from the first read,
unless the user explicitly asks to exclude assessed findings. GraphQL excludes
assessed findings by default. To include both, use
`vulnerabilityOverview(filter: {suppressed: INCLUDE})` and
`vulnerabilityFindings(filter: {suppressed: INCLUDE})` in GraphQL. Without
the filter, GraphQL excludes findings with an assessment, while the compact
MCP report includes them. For an explicit exclusion, use
`suppressed: EXCLUDE` on both GraphQL reads and `suppressed: "exclude"` in
the MCP report. Apply the chosen filter to every page of both GraphQL reads.
Use the same suppression scope for counts and details. Record the effective
scope in coverage, or mark it as unknown. Mark the reconciliation as partial
if you cannot confirm that the overview and finding list use the same scope.
See the [Nais API filter default](https://github.com/nais/api/blob/23bc0ed87013881aa0c2cc088b93563943a0f32b/internal/v0s/queries.go#L38-L41),
the [GraphQL filter schema](https://github.com/nais/api/blob/23bc0ed87013881aa0c2cc088b93563943a0f32b/internal/graph/schema/v0s.graphqls#L244-L276)
and the [MCP report filter](https://github.com/nais/cli/blob/1ec455529af714a5c9901349d6a33ee26b6423fa/MCP.md#L112-L117).
Assessments belong to workloads, even when they share an image digest. With
`EXCLUDE`, list only workloads where the finding remains unassessed; keep
workloads whose assessment excluded the finding in coverage, not on that
finding's reconciliation row.

For a whole team, reconcile these inventories using a stable repository ID
or canonical repository name:

1. Page through `Team.workloads` in the requested environments. Include
   apps and jobs. Keep the environment, kind, name, and deployed digest
   where available. Show production separately.
2. For each workload, read `vulnerabilityOverview` and
   `vulnerabilityCoverage` (status, image digest, scan time, whether a scan error is present). Keep
   workloads without a scan and workloads whose source is unknown. Nais
   removed the team-level vulnerability summaries.
3. Prefer the GitHub team the user supplies. The deprecated Nais link
   `externalResources.gitHubTeam.slug` is only a lead to confirm with the
   user. Compare the GitHub inventory with
   the Nais team's `repositories` and the repositories recorded on
   deployments. Nais registration grants permission to deploy. A deployment
   identifies the repository that triggered it. If another repository built
   the image, follow build provenance to the source. Use the ownership checks
   in [GitHub evidence](github-evidence.md) before counting source alerts.

## Verify an image finding

For each affected workload, record its environment, deployed digest, scan
time and state, advisory, installed package and version, available fix and
any suppression. Use the SBOM to check package presence. Use a current
vulnerability scan of that **same digest** to establish whether the advisory
matches. Trace the installed package to the runtime base or an application
dependency before grouping work. A build-only dependency has a different
verification path. Reachability needs evidence from the consuming code or
configuration. [Nais vulnerability management](https://docs.nais.io/services/vulnerabilities/)
· [SBOM and attestations](https://docs.nais.io/services/vulnerabilities/how-to/sbom/)

Start with workload coverage and package totals. Direct calls to
`get_workload_vulnerability_report` with `include_details` off and to
`get_workload_vulnerability_status` are allowed. Their compact responses hold
counts, digests, repository, commit and timestamps, but no advisory text or
free-text suppression reasons. Check scan time and whether a coverage
error is present, even for `SCANNED`. Record only that an error exists, never
its text, and keep that text out of the report.

For an individual advisory, use read-only GraphQL with a narrow field
selection, or a dated extract filtered before it reaches the model. A field
selection limits `data`, not the raw text in `errors`.
The MCP detail response includes advisory text and free-text suppression
reasons even when filtered by package. Keep `include_details` off in direct
MCP calls. When data must be filtered before it reaches the model, use a
reader that can do so or a pre-filtered extract. If safe detail is
unavailable, record the coverage gap.

Inspect the active schema for the application or job. Page through
`vulnerabilityFindings` with the same filter on every page. Match the workload,
image digest, advisory ID or alias and installed package URL. Select the
fixed version and `suppression { state }` for that workload. Leave out
advisory descriptions, suppression reasons, actor details and other free
text. On an error or partial data, do not repeat the error text or read a
missing answer as zero. Mark the affected lookup as could not be confirmed
and keep the known coverage. For one digest, count distinct
advisory/package-version pairs and keep the dependency paths needed to choose
a fix. Count each image scan once across replicas.

For a shared base or library, check each consumer's build input and rollout.
`get_workload_vulnerability_status` can confirm the expected digest and scan
readiness after rollout. Check the advisory in a fresh scan of that digest
with suppressed findings included, regardless of severity. A pending scan,
stale digest or missing SBOM leaves the corresponding claim open. A library
or workflow without a workload needs consumer evidence.
[Nav's base image guidance](https://github.com/navikt/security-playbook/blob/main/docs/08-sikker-utvikling/baseimages.md)
· [Golden Path](https://sikkerhet.nav.no/docs/goldenpath/)
