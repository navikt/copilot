# Nav and Nais evidence

## Resolve the team and workload inventory

Use the requested team, repositories or workloads. For “my team”, reuse a
team the user selected for this review. Otherwise read only the user's Nais
team memberships. Use the sole membership, or a user-selected default among
multiple memberships. Ask for the slug if the choice remains ambiguous.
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

For a whole team, reconcile these inventories using a stable repository ID
or canonical repository name:

1. Page through `Team.workloads` in the requested environments. Include
   apps and jobs. Keep the environment, kind, name, and deployed digest
   where available. Show production separately.
2. For each workload, read `vulnerabilityOverview` and
   `vulnerabilityCoverage` (status, image digest, scan time, error). Keep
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

Use `get_workload_vulnerability_report` where available. Check the scan time
and any coverage error, even when the status says `SCANNED`. Start with
package totals. Request filtered details when matching a specific advisory.
With read-only GraphQL, inspect the active schema for the application or job.
Use the workload's `vulnerabilityCoverage` and paginated `vulnerabilityFindings`
where offered. Match the workload, digest, advisory and installed package URL.
Check the scan time, coverage errors and that workload's suppression state.
An image-level summary alone cannot establish which workload suppressed a
finding. Check for GraphQL field errors even on a successful request. For a single
digest, count distinct advisory/package-version pairs, preserving dependency
paths for the proposed fix. Never sum the same image scan once per replica.

For a shared base or library, check each consumer's build input and rollout.
`get_workload_vulnerability_status` can confirm the expected digest and scan
readiness after rollout. It does not fetch findings. Check the advisory in
a fresh report for that digest with suppressed findings included. The Nais
CLI normally excludes them. A pending scan, stale digest or missing SBOM
leaves the corresponding claim open. A library or workflow without a workload needs
consumer evidence. [Nav's base image guidance](https://github.com/navikt/security-playbook/blob/main/docs/08-sikker-utvikling/baseimages.md)
· [Golden Path](https://sikkerhet.nav.no/docs/goldenpath/)
