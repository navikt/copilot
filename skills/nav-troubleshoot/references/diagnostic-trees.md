# Diagnostic commands

## Pod diagnostics

### Status

```bash
# List pods for the app
kubectl get pods -n {namespace} -l app={app-name} -o wide

# Show phase, reason and exit code. Termination messages can contain app output.
kubectl get pod -n {namespace} {pod-name} \
  -o jsonpath='{.status.phase}{"\t"}{.status.reason}{"\n"}{range .status.containerStatuses[*]}{.name}{"\t"}{.state.terminated.reason}{"\t"}{.state.terminated.exitCode}{"\t"}{.lastState.terminated.reason}{"\t"}{.lastState.terminated.exitCode}{"\n"}{end}'

# Show Nais application status
kubectl get app -n {namespace} {app-name} -o jsonpath='{.status}'
```

### Logs

Only collect logs known to omit secrets and personal data.

```bash
# Recent logs
kubectl logs -n {namespace} -l app={app-name} --tail=100

# Logs from the previous crash (CrashLoopBackOff)
kubectl logs -n {namespace} {pod-name} --previous --tail=100

# Follow logs
kubectl logs -n {namespace} -l app={app-name} -f --tail=10

# Filter for errors
kubectl logs -n {namespace} -l app={app-name} --tail=500 | grep -i "error\|exception\|fatal\|panic"
```

### Events

```bash
# Pod events (scheduling, pulling, started, failed)
kubectl get events -n {namespace} --sort-by='.lastTimestamp' | grep {app-name}

# Events for the whole namespace
kubectl get events -n {namespace} --sort-by='.lastTimestamp' | tail -20
```

### Resources

```bash
# Current resource usage
kubectl top pod -n {namespace} -l app={app-name}

# Resource requests and limits
kubectl get pod -n {namespace} {pod-name} -o jsonpath='{.spec.containers[0].resources}'
```

## Authentication diagnostics

Use the app's validation result. Oasis validates locally against JWKS. For Texas, the app sends the token with the expected `identity_provider`. HTTP 200 is insufficient: require `active: true` before authorization. `active: false` gives 401. Deny access with 5xx if introspection is unavailable or malformed.

Report only the sanitized category and the configured issuer and audience. Use a generic `invalid credential` category when the validator cannot classify the failure safely. Keep bearer tokens, claim dumps, `fnr`/`pid`, raw errors and environment values out of shell history, logs, traces and agent context.

### Check auth configuration in the pod

```bash
# List auth-related environment variable names only
kubectl get pod {pod} -n {namespace} \
  -o jsonpath='{range .spec.containers[0].env[*]}{.name}{"\n"}{end}' \
  | grep -E '^(AZURE_|TOKEN_X_|IDPORTEN_|MASKINPORTEN_|NAIS_TOKEN_)'

# Check reachability of the public Entra JWKS endpoint from your machine
curl -sS --max-time 5 -o /dev/null -w '%{http_code}\n' 'https://login.microsoftonline.com/{tenant}/discovery/v2.0/keys'
```

### Check access policy for service discovery

```bash
# Show only the access policy
kubectl get app -n {namespace} {app-name} -o jsonpath='{.spec.accessPolicy}'

# List network policies
kubectl get networkpolicy -n {namespace} -l app={app-name}
```

### Sanitized auth failure categories

| Category | Check |
|----------|-------|
| `missing credential` | Does the frontend or login proxy send a bearer credential? |
| `issuer mismatch` | Does the caller use the identity provider configured for this route? |
| `audience mismatch` | Does the caller request a token for the configured audience? |
| `expired credential` | Check refresh and clock synchronization. |
| `invalid credential` | Check the caller's auth flow and token acquisition without collecting the token. |
| `validation unavailable` | Check connectivity to Texas or the configured JWKS endpoint. |
| `malformed introspection response` | Check the configured Texas endpoint and its response contract. |
| `access denied` | Check the route's authorization policy after successful validation. |

## Kafka diagnostics

### Check the consumer

```bash
# Check logs for Kafka messages
kubectl logs -n {namespace} -l app={app-name} --tail=200 \
  | grep -i "kafka\|consumer\|producer\|topic\|offset\|partition"

# Check Prometheus metrics via port forwarding
kubectl port-forward -n {namespace} svc/{app-name} 8080:8080
curl -s localhost:8080/metrics | grep kafka
```

### Troubleshoot Rapids & Rivers

```bash
# Check that River validation matches the message:
# - precondition { it.requireValue("@event_name", "wrong_name") } → silently skips messages
# - validate { it.requireKey("missing_field") } → calls onError()
# - Missing interestedIn() → field is null

# Check rejection categories if the app logs them
kubectl logs -n {namespace} -l app={app-name} --tail=500 \
  | grep -i "rejected\|invalid\|validation"
```

## Database diagnostics

### Check the connection

```bash
# List database environment variable names only
kubectl get pod {pod} -n {namespace} \
  -o jsonpath='{range .spec.containers[0].env[*]}{.name}{"\n"}{end}' \
  | grep '^DB_'

# Check HikariCP status in logs
kubectl logs -n {namespace} -l app={app-name} --tail=200 \
  | grep -i "hikari\|connection pool\|datasource"
```

### Common database errors

| Error | Cause | Check or fix |
|-------|-------|--------------|
| `Connection is not available, request timed out` | Pool exhausted | Check for leaked connections and review `maximumPoolSize` |
| `FATAL: too many connections for role` | Connections in use | Check whether `replicas × maxPool` exceeds `max_connections` |
| `FATAL: password authentication failed` | Wrong credentials | Check that Nais generated the expected Secret |
| `Flyway migration failed` | SQL error in a migration | Check the migration, fix the SQL and assess whether Flyway needs repair |
| `relation "table" does not exist` | Flyway did not run | Check that Flyway runs at app startup |
