# Right-sizing query library

Set `$NAMESPACE`, `$PROJECT`, `$TEAM` and `$ENVIRONMENT` to the targets you have verified. Nais CLI environment names such as `dev-gcp` are separate from the Mimir label values `dev` and `prod`.

## Kubernetes and GCP inventory

Select only resource fields. Deployment JSON can include environment values.

```bash
kubectl get deploy -n "$NAMESPACE" -o json | jq '.items[] | {
  name: .metadata.name,
  created: .metadata.creationTimestamp,
  replicas: .spec.replicas,
  containers: [.spec.template.spec.containers[] | {name, resources}]
}'
kubectl get naisjobs -n "$NAMESPACE"
kubectl get jobs,cronjobs -n "$NAMESPACE"

gcloud compute forwarding-rules list --project "$PROJECT" --format='table(name,region,loadBalancingScheme,creationTimestamp)'
gcloud compute instances list --project "$PROJECT" --format='table(name,zone,status,creationTimestamp)'
gcloud compute instance-groups list --project "$PROJECT" --format='table(name,zone,region,creationTimestamp)'
gcloud compute addresses list --project "$PROJECT" --format='table(name,region,status,creationTimestamp)'
gcloud run services list --project "$PROJECT" --format='table(metadata.name,metadata.creationTimestamp)'
gcloud sql instances list --project "$PROJECT" --format='table(name,region,settings.tier,createTime)'
nais postgres list -t "$TEAM" -e "$ENVIRONMENT"
```

Compare live settings with `.nais` manifests. If a list omits the creation timestamp, look it up for the named resource with `describe` and a field filter, or check Cloud Audit Logs for the creation event.

## PromQL in Mimir

Replace `$CLUSTER`, `$NAMESPACE` and `$POD_REGEX` with the cluster label, namespace and a pod-name regex for one workload. Verify the regex against the workload's pods or job history so it matches previous replicas and job runs without matching other workloads. Requests are per container in each pod, so use the highest per-pod p95 for a given container name rather than summing CPU across replicas. CPU is in cores; memory is in bytes. Use an instant query for each expression.

```promql
max by (container) (
  quantile_over_time(0.95,
    rate(container_cpu_usage_seconds_total{k8s_cluster_name="$CLUSTER", namespace="$NAMESPACE", pod=~"$POD_REGEX", container!="", container!="POD"}[5m])[7d:1m]
  )
)
```

For the observed CPU peak, use `max_over_time` on the same subquery in place of `quantile_over_time(0.95, ...)`. Short jobs may not produce enough samples for a five-minute rate; check sample coverage before using the p95.

```promql
max by (container) (
  max_over_time(container_memory_working_set_bytes{k8s_cluster_name="$CLUSTER", namespace="$NAMESPACE", pod=~"$POD_REGEX", container!="", container!="POD"}[7d])
)
```

If `obs-query.sh` is unavailable or points to a different tenant, set `$MIMIR_HOST` to the Mimir host for the connected tenant and `$QUERY` to the PromQL expression with the placeholders replaced:

```bash
curl --silent --show-error --fail --get \
  -H 'X-Scope-OrgID: tenant' \
  --data-urlencode "query=$QUERY" \
  "https://$MIMIR_HOST/prometheus/api/v1/query"
```

## Exact Postgres row counts

Connect with `psql` to each application database using an authorized role that can see all rows in the selected tables, including those covered by row-level security. Replace `public` with the complete list of application schemas. This counts ordinary tables and partition leaves once each and returns counts only. Check foreign tables separately if the app uses them. If a count fails or any application data is unaccounted for, do not classify the database as empty.

```sql
\set ON_ERROR_STOP on
BEGIN ISOLATION LEVEL REPEATABLE READ READ ONLY;
SELECT format('SELECT %L AS table_name, count(*) AS rows FROM ONLY %I.%I;',
              n.nspname || '.' || c.relname, n.nspname, c.relname)
FROM pg_catalog.pg_class AS c
JOIN pg_catalog.pg_namespace AS n ON n.oid = c.relnamespace
WHERE c.relkind = 'r' AND n.nspname IN ('public')
ORDER BY n.nspname, c.relname
\gexec
select count(*) from pg_largeobject_metadata;
COMMIT;
```

## Nais API cost and utilization

Start `nais api proxy` in one terminal. In another, inspect the schema for the available fields and their parents:

```bash
nais api schema | grep -nE 'CostMonthlySummary|ServiceCostSeries|PostgresCost|SqlInstanceCost|WorkloadUtilization'
```

Open the GraphQL playground at `http://localhost:4242` or send a read-only query to `http://localhost:4242/graphql`. Follow the team and environment fields to get team and workload costs. Use daily series to locate a jump and a monthly summary to compare months. Check for GraphQL errors even if the HTTP status is 200. If a field is missing or inaccessible, use Nais Console for the same scope and time window.
