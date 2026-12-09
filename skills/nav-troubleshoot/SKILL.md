---
name: nav-troubleshoot
description: 'Strukturerte feilsøkingstrær for vanlige problemer på Nais, som pod-krasj, autentiseringsfeil, Kafka-lag og databaseproblemer. Bruk når en app på Nais feiler og du ikke vet hvor du skal begynne (troubleshooting, CrashLoopBackOff).'
license: MIT
compatibility: Applikasjon på Nais
metadata:
  domain: platform
  tags: troubleshooting diagnostics nais kubernetes
---

# Troubleshoot applications on Nais

Identify the symptom, follow the diagnostic tree, and fix the cause with the smallest change. See [diagnostic-trees.md](./references/diagnostic-trees.md) for more commands.

| Symptom | Start here |
|---------|------------|
| Pod does not start or crashes | [Pod problems](#pod-problems) |
| 401 Unauthorized / 403 Forbidden | [Authentication failures](#authentication-failures) |
| Kafka consumer lag or unprocessed messages | [Kafka problems](#kafka-problems) |
| Database connection failure or stuck restore | [Database problems](#database-problems) |
| Slow responses | [Performance problems](#performance-problems) |
| Deployment fails | [Deployment problems](#deployment-problems) |

## Pod problems

### CrashLoopBackOff

```bash
kubectl get pods -n {namespace} -l app={app-name}
kubectl logs -n {namespace} -l app={app-name} --previous --tail=50
kubectl get events -n {namespace} --field-selector involvedObject.kind=Pod,involvedObject.name={pod-name}
```

| Symptom | Cause | Check or fix |
|---------|-------|--------------|
| `OOMKilled` | Pod ran out of memory | Increase `resources.limits.memory` |
| `java.lang.OutOfMemoryError` | Java heap is too small | Set `-Xmx` or increase the memory limit |
| Database connection refused | Database unavailable | Check the Cloud SQL instance and Flyway migrations |
| `AZURE_APP_CLIENT_ID not set` | Missing environment variable | Check `azure.application.enabled: true` in Nais |
| `No such file or directory` | Wrong Dockerfile `COPY` | Verify the image contains the build artifact |
| Port mismatch | App listens on the wrong port | Match `spec.port` to the app's port |

### ImagePullBackOff

```bash
kubectl get pod -n {namespace} {pod-name} -o jsonpath='{.spec.containers[*].image}'
```

Check the image tag, whether the build published the image, and GAR authentication.

### Pending

```bash
kubectl get pod -n {namespace} {pod-name} -o jsonpath='{.status.conditions}'
```

Check for insufficient cluster resources, an unbound PersistentVolumeClaim or a node selector with no match.

## Authentication failures

### 401 Unauthorized

1. Check whether the caller or login proxy sent a bearer credential. Record presence only.
2. Use the app's [Texas introspection](https://github.com/nais/doc/blob/main/docs/auth/partials/validate.md) result or Oasis result. Oasis validates locally against the configured issuer's JWKS. With Texas, send the app's expected `identity_provider` and the request token from inside the app. HTTP success alone does not establish validity: require `active: true` before authorization. `active: false` gives 401; an unavailable endpoint or a malformed response gives 5xx and denies access.
3. Check the [sanitized failure category](./references/diagnostic-trees.md#sanitized-auth-failure-categories) against the configured issuer and audience. Keep bearer tokens, claim dumps, `fnr`/`pid` and environment values out of shell history, logs, traces and agent context.

### 403 Forbidden

Identify which component returned 403. For an application denial, check the route owner's policy for caller type, required claims and resource ownership. For direct service-discovery traffic, check `accessPolicy.inbound` against the callers the owner has approved. This policy does not restrict ingress traffic, including internal domains.

## Kafka problems

### Consumer lag

Check the consumer group with the Kafka CLI or use the Prometheus metric `kafka_consumer_group_lag`.

```bash
kubectl logs -n {namespace} -l app={app-name} --tail=100 | grep -Ei 'error|exception|failed'
kubectl logs -n {namespace} -l app={app-name} --tail=20 | grep -Ei 'processed|consumed'
```

```text
Kafka consumer lag
├── Lag keeps growing → Check processing time and messages that repeatedly fail.
│   Consider increasing partitions and replicas. Intermittent lag may be normal.
├── Consumer not running → Check pod status for CrashLoopBackOff.
├── Deserialization errors → Check for a schema mismatch with the producer.
├── Database errors → See the database section.
├── No errors → Check whether the consumer reads the correct topic.
└── Rapids & Rivers → Check validate() rules and @event_name; try interestedIn().
```

## Database problems

### Cloud SQL connection refused or timeout

Check the Cloud SQL instance in Nais Console or GCP Console.

```bash
# List names only. A name being present does not prove a usable value was injected.
kubectl get pod {pod} -n {namespace} -o jsonpath='{range .spec.containers[0].env[*]}{.name}{"\n"}{end}' | grep '^DB_'
kubectl logs -n {namespace} -l app={app-name} | grep -Ei 'hikari|connection|pool'
```

```text
Database connection failure
├── Expected environment variable names missing → Check gcp.sqlInstances.
├── Flyway migration failed → Check startup logs for SQL errors.
├── Pool exhausted → Check for leaked connections and review pool size.
├── Many active connections → Start with plain EXPLAIN on slow queries.
├── Reached max_connections → Ensure replicas × maxPool < max_connections.
└── Otherwise → Check network access and Cloud SQL Proxy.
```

### Nais Postgres `psql` relay timeout

If `nais postgres psql` times out at the relay before the count completes, record the environment, time and error. The row count is **unknown**. Keep the source and retry the count once authorized read access works.

### CNPG restore stuck `In progress`

1. Run `nais postgres get <restore-target> --team <team> --environment <environment>` and check **Restore status**. Look for `PostgresRecoveryTooLong` in Alertmanager. The alert can take hours to fire.
2. If you have platform log access, check the pgrator manager and Kubernetes events in Loki around the time the restore started. Use the `observability-debugging` Loki wrapper with `--org nais`. At Nav, the Loki label `k8s_cluster_name` is `dev` or `prod`. The environment passed to `nais postgres get` is a separate value (for example, `dev-gcp`). Set the label for the target cluster, replace `<restore-target>` with the target instance name, and set `<start>` and `<end>` to timestamps around the restore:

   ```bash
   bash "$NAV_PILOT_SKILLS_DIR/observability-debugging/obs-query.sh" loki \
     '{k8s_cluster_name="dev",service_name=~"pgrator|pgrator-manager|kube-events"} |= "<restore-target>"' \
     --org nais --range '<start>' '<end>'
   ```

3. Keep the source while recovery is unresolved. If the API reports a missing deletion finalizer, ask Nais for help. Do not force deletion.

## Performance problems

```text
Slow responses
├── Locate the bottleneck → Check http_request_duration_seconds in Prometheus,
│   distributed traces in Tempo and log timings in Grafana Loki.
├── Database → Start with plain EXPLAIN for suspected missing indexes.
│   Use JOIN or batching for N+1 queries and pagination for large result sets.
├── External service → Measure response time and consider caching or a circuit breaker.
└── Resources → Check CPU requests for throttling. Avoid CPU limits.
    Increase the memory limit if the app is under memory pressure.
```

## Deployment problems

```text
Deployment fails
├── GitHub Actions failure?
│   ├── Build failed → Check the workflow log for compiler errors.
│   ├── Docker build failed → Check the Dockerfile.
│   └── Push failed → Check GAR access.
├── Nais deployment failure?
│   ├── invalid manifest → Validate the YAML.
│   ├── unauthorized → Check the deploy key or workload identity.
│   └── resource quota exceeded → Check the team quota.
└── Deployment succeeds but the app fails → Check pod status and run
    kubectl rollout status deployment/{app}.
```

## Boundaries

### Always

- Check logs and events before changing configuration. Only collect logs known to omit secrets and personal data.
- Suggest the least invasive fix first.

### Ask first

- Changing production configuration
- Restarting production pods
- Changing database configuration

### Never

- Edit secrets directly in the cluster.
- Run `kubectl delete pod` in production before you know the cause.
- Ignore an `OOMKilled` status. The pod can hit the same limit again.
