---
name: nais-cost-rightsizing
description: 'Finn ut hva Nais-ressursene koster, og bruk målt bruk til å justere størrelsen på apper, NaisJobs og databaser eller fjerne ubrukte GCP-ressurser. Bruk når brukeren vil kutte kostnader (cost, rightsizing) eller lurer på om ressursene er for store.'
license: MIT
compatibility: Applikasjon på Nais
metadata:
  domain: platform
  tags: nais cost rightsizing mimir kubectl postgres gcp
---

# Right-size Nais resources from measured use

Right-size Nais apps, NaisJobs and databases, and find leftover GCP resources. This is the baseline for later cost work.

## Mental model

| Resource | What drives the bill |
|---|---|
| Apps and NaisJobs | CPU and memory requests, the number of pods and how long they run. Sidecars are platform-managed. |
| Nais Postgres (CNPG) | Even with `highAvailability: false`, a cluster runs two Postgres instances and two PgBouncer pooler pods, with one disk per Postgres instance. EUR 0.30/day for a 2 × 5 GiB baseline is an indicative estimate for `europe-north1`; verify it against current cost data for the storage class in use. |
| Cloud SQL | When comparing a `db-f1-micro` with Nais Postgres, include compute, storage and backup costs for both. The biggest database savings usually come from removing databases dev does not need. Use an in-memory alternative in dev where persistence is unnecessary. |
| GCP forwarding rules | An internal forwarding rule can cost about USD 0.025/hour even with no backend. Check the current SKU price. |

## Right-sizing workflow

1. **Inventory.** Match `kubectl get deploy -o json` and live NaisJobs against the `.nais` manifests. Record requests, limits and replicas for each app, and the schedule or frequency for each job. Inventory the team's GCP project directly: list forwarding rules, instances, instance groups, addresses, Cloud Run services and Cloud SQL instances. Terraform proofs of concept and other experiments created outside Nais can be missing from Nais cost views.
2. **Measure.** In Mimir, take seven days of p95 CPU from `rate(container_cpu_usage_seconds_total[5m])` and max memory from `container_memory_working_set_bytes`, per container. Use `k8s_cluster_name="dev"` or `k8s_cluster_name="prod"` and `X-Scope-OrgID: tenant`. Check that the window covers startup, busy periods and relevant job runs. Missing data does not mean zero usage.
3. **Check databases.** Reconcile `nais postgres list` and `gcloud sql instances list` with the workloads that use them. Count rows in each candidate database before calling it empty.
4. **Read costs.** The `nais` CLI has no cost command. Start `nais api proxy` and use `nais api schema` to find `CostMonthlySummary`, `ServiceCostSeries`, `PostgresCost`, `SqlInstanceCost` and `WorkloadUtilization` or the equivalents in the running schema. Query GraphQL at `http://localhost:4242/graphql`. Fall back to Nais Console if the API lacks the data you need.
5. **Explain jumps.** Line up the first increase in daily cost with resource creation dates and deployment history. Check GCP billing for costs that do not appear in Nais Console.
6. **Recommend.** Start with CPU request ≈ p95 × 1.5, with a floor that supports startup and the workload's latency needs. Start with memory request ≈ observed max × 1.3. Keep each configured limit at or above its request and never below the observed max. Do not introduce a CPU limit just to right-size a request. Undersizing risks throttling, OOM kills and missed job deadlines.
7. **Apply.** Change the `.nais` manifests in one PR per app or job. Include the measurement window, current and proposed settings, and expected cost effect. After deployment, check restarts, throttling, latency or job completion before moving on.

## Quick access

Reuse the Mimir wrapper from `observability-debugging` when it is installed. It targets Nav's Mimir endpoint and sends the org header for you:

```bash
bash "$NAV_PILOT_SKILLS_DIR/observability-debugging/obs-query.sh" mimir "$QUERY" --org tenant
```

See [references/queries.md](./references/queries.md) for inventory commands, PromQL, the direct Mimir fallback, row counts and GraphQL schema lookup.

## Database removal checklist

### Nais Postgres

1. Stop writes, then [count rows](./references/queries.md#exact-postgres-row-counts) with authorized read access that can see all application data. A failed count leaves the row count unknown. Zero rows do not rule out required schema objects, including those managed by Flyway or Liquibase, or grants. For an empty database, record the owner's decision: **accept loss** (backup only) or **must be restorable**.
2. Take a standalone backup with `nais postgres backup create <postgres> --team <team> --environment <environment>`. Standalone backups survive deletion of the source; the point-in-time recovery window does not.
3. On the primary, have an authorized role run `select pg_switch_wal();` so the current WAL segment can be archived. A switch does not prove archiving succeeded and does nothing if no WAL was generated since the last switch. Verify that the backup reaches `completed` and that its retention meets the owner's needs. If recovery is required, confirm that the required WAL was archived. For a database with data, restore the standalone backup to a separate instance and compare exact row counts with the source at the backup point. Never test-restore an empty database. A stuck pgrator restore was reported, but the link to an empty database is unverified. If the owner requires an empty database to be restorable, keep the source until Nais helps you verify a supported recovery path that preserves the required schema and grants. A `completed` backup alone is insufficient.
4. Remove workload references, deploy those changes, and wait for bindings and unfinished clones to clear. Remove the Git-managed Postgres manifest, if present, to prevent recreation. After explicit human approval for the named instance, team and environment, run `nais postgres delete <postgres> --team <team> --environment <environment> -y`.

### Cloud SQL

Check `cascadingDelete` on the deployed instance configuration before the first rollout that removes its entry from `gcp.sqlInstances`. With `cascadingDelete: true`, that rollout can delete the instance. Deploy and verify the code change that lets the app run without the database while keeping the instance in the manifest. In a separate change, remove the instance entry. Before approving that rollout, verify that the backup survives instance deletion. For a database with data, restore the backup to a separate instance and compare exact row counts with the source at the backup point. Never test-restore an empty database. Obtain explicit approval naming the instance, GCP project and environment before deploying the change. If cascading deletion is disabled, verify the rollout before requesting separate approval to delete the instance in Google Cloud Console.

### Terraform-managed resources

- [ ] **Review a targeted destroy for Terraform-managed resources.** Save the plan with `tofu plan -destroy -target=ADDRESS -out=destroy.plan` and review every proposed deletion with `tofu show destroy.plan`. After approval, apply exactly that plan with `tofu apply destroy.plan`. If using Terraform, substitute `terraform` for `tofu` in all three commands. Never destroy a whole environment as a cleanup shortcut: it can remove buckets, the network and project APIs. A targeted destroy leaves the resources in the configuration; update it so the next apply does not recreate them.

## Later cost techniques

- HPA and autoscaling
- Scale-to-zero in dev
- BigQuery cost
- Log volume
- Image size

## Boundaries

### ✅ Always

- Start with read-only analysis and verify the cluster, namespace and GCP project.

### ⚠️ Ask First

- Get explicit human approval for each deletion of data or resources. Name the resource, environment and project or namespace. A PR approval does not authorize a separate delete command.

### 🚫 Never

- Print secrets, credentials or raw configuration that could contain them.
