# fleet-gateway runbook

For the on-call engineer. Cluster `prod-gcp` (dev: `dev-gcp`), namespace `copilot`, app `fleet-gateway`. Commands are read-only unless marked **break-glass**. Never read secrets (`kubectl get secret`, `nais secret`, `printenv`). Post-deploy verification: [t7-prod-test.md](t7-prod-test.md). Design and plans live in issues (#2317 for this page).

Route paths below are written `/mcp/<namespace>/<name>`.

## What it is

OAuth 2.1 authorization server in front of Microsoft Entra ID, plus a reverse proxy that forwards `/mcp/*` calls to team MCP servers with a Texas on-behalf-of token. Two replicas in prod, one in dev (in-memory session store).

| Dependency | Used for | If it is down |
| --- | --- | --- |
| Entra (`login.microsoftonline.com`) | Login, refresh | Login and refresh fail. Existing access tokens keep working until they expire (Entra `expires_in`, capped at `SESSION_MAX_AGE`, 12 h; refresh slides the session up to `SESSION_ABSOLUTE_MAX_AGE`, 7 d from login) |
| Texas (Nais token exchange) | OBO token to the upstream | Every `/mcp/*` call fails |
| Nais Postgres (`fleet-gateway`, prod only) | Sessions, consent, DCR clients, counters (dev uses in-memory store, lost on restart) | `fleet_gateway_store_up` = 0 and alert `FleetGatewayStoreDown`; `/ready` stays 200, see below |
| `RT_KEYS` secret `fleet-gateway-rt-keys` | Seals refresh tokens and every store value; also signs the Entra state cookie | Startup fails on Nais without it |
| `PRIMARY_RESOURCE` (manifest `primary_resource`) | The resource bare PRM advertises; a snapshot that drops it is rejected | Startup fails when missing or not `BASE_URL` + `/mcp/<namespace>/<name>` |
| fleet-control and Texas | The route snapshot | A pod with a snapshot keeps it. In prod a new pod starts from the snapshot stored in Postgres (`fleet_gateway_routes_from_stored_snapshot` = 1); dev has no stored snapshot after a restart. With no valid stored snapshot it serves no routes: `/mcp/*` 503 and `/ready` fails until the first valid snapshot. A route revoked after the stored snapshot was taken comes back if a pod restarts during a fleet-control outage: watch for `fleet_gateway_routes_from_stored_snapshot` = 1 and the warning log `route table loaded from stored snapshot, fleet-control unreachable`, which gives the snapshot's age |
| Upstreams (for example `mcp-onboarding`) | The MCP servers | Only that route fails |
| `github.com`, `opencode.ai`, `ki-utvikling.nav.no` | Serve the CIMD client documents | New logins for that client fail |

## Health and logs

- `GET /health`: liveness, always 200 while the process runs.
- `GET /ready`: pings the store (Postgres in prod; the in-memory store in dev always answers) with a 2 s timeout and sets `fleet_gateway_store_up`, but does not fail on it (#2893). 503 `not_ready` while shutting down, or before the first valid route snapshot, live or stored (`reason: no_route_snapshot`).

```sh
kubectl config use-context prod-gcp
NS=copilot
URL=https://fleet-gateway.intern.nav.no
kubectl -n $NS get pods -l app=fleet-gateway
curl -s -o /dev/null -w '%{http_code}\n' $URL/health $URL/ready
kubectl -n $NS logs -l app=fleet-gateway --prefix --tail=-1 --since=30m | grep '"audit '
```

Audit lines: `audit mcp` in OpenID AuthZEN shape (`subject.id` user key, `resource.id` route, `action.properties.tool`, `decision.decision`, `decision.context.reason`, `context.outcome`; see the README), `audit login`, `audit refresh`, `audit dcr`. A killed route logs `route disabled by kill switch`. Logs are ordinary stdout. Owner decision 2026-11-18: audit lines go to Loki; retention measured at 90 days or more, but the limit is not confirmed by the platform team. The record also carries agentgateway's names (`jwt.sub`, `mcp.method.name`, `gen_ai.tool.name`, `route`, `request.id`, `http.method`) until 2027-01-31, when the AuthZEN duplicates may be removed (README, "agentgateway field names"). Write new queries against the new names. Loki's `json` parser turns dots into underscores:

```logql
# Calls by one user
{service_name="fleet-gateway"} |= "audit mcp" | json | jwt_sub="<user key>"
# Denied tool calls per tool
sum by (gen_ai_tool_name) (count_over_time({service_name="fleet-gateway"} |= "audit mcp" | json | mcp_method_name="tools/call" | decision_decision="false" [1h]))
```

The stream selector (`service_name`) is not yet verified against the Nais Loki labels: check it after the drill and correct it here.

## Find the person behind a user key

The logs hold a user key, never a NAVident (#3681). To get the key of one or more people, send their NAVidents on stdin; the command prints `<user key> <NAVident>` per line:

```sh
echo <NAVident> | kubectl exec -i -n copilot deploy/fleet-gateway -- /app/main user-key
```

A key cannot be turned back into a NAVident. To find who a key belongs to, send the people it could be and look for the key in the output. Do not put NAVidents on the command line: `kubectl exec` arguments are logged. Lines from before the change hold the NAVident itself.

## Usage statistics

`hack/fleet-gateway-stats.sh [hours]` (default 24) prints prod counts from Loki and Mimir: HTTP 4xx/5xx by status, method and path; `audit refresh` and `audit login` by outcome and `client_id`; total requests by code. It prints counts only, never NAVident. Needs naisdevice. Metrics in Mimir (verified 2026-11-20): `fleet_gateway_http_requests_total`, `fleet_gateway_mcp_requests_total`, `fleet_gateway_mcp_request_duration_seconds` (histogram), `fleet_gateway_rate_limited_total`, `fleet_gateway_routes_loaded`. Loki returns at most 5000 lines per query, so the Loki counts are a floor on busy days.

## Kill switches

Both return `503` with `Retry-After: 300` for `/mcp/*`. The check runs before the bearer token is read, so unauthenticated and authenticated callers alike see 503. Login, `/token` and metadata stay up.

### Close one route

**Fast path:** `GATEWAY_DISABLED_ROUTES` takes comma-separated route paths, `/mcp/<namespace>/<name>`. A listed route answers `503` (`temporarily_unavailable`, `Retry-After: 300`), logs `route disabled by GATEWAY_DISABLED_ROUTES` and counts as `fleet_gateway_http_requests_total{code="503",reason="route_disabled"}` and `outcome="route_disabled"` on `fleet_gateway_mcp_requests_total`. The check runs per request on the path, so it holds across fleet-control snapshot updates and does not need fleet-control to be up. Other routes are not affected.

Break-glass without a merge (rollout, about 30 to 60 s, overwritten by the next deploy like `GATEWAY_DISABLED`):

```sh
# break-glass: changes the cluster you name. Starts a rolling restart.
nais app set env fleet-gateway GATEWAY_DISABLED_ROUTES=/mcp/copilot/kodeverk -t copilot -e <env>
```

To make it stick across deploys, set `disabled_routes: "/mcp/copilot/kodeverk"` in `.nais/<env>.yaml` and deploy. Undo: empty the value and deploy (or `GATEWAY_DISABLED_ROUTES-` for the break-glass path).

A malformed entry (not `/mcp/<namespace>/<name>`) is logged as a WARN at startup and skipped; valid entries in the same list still apply. Startup does not fail, so a typo cannot block the deploy that disables a route. Check the startup log line `routes disabled by GATEWAY_DISABLED_ROUTES` lists what you meant, then confirm:

```sh
curl -s -o /dev/null -w '%{http_code}\n' -X POST $URL/mcp/<namespace>/<name>   # prints 503
```

**Normal path, fleet-control (dev and prod):** the owner team or team copilot clicks «Avpubliser» on the server's page in `/fleet`. The route stays in the next routes snapshot with `enabled: false`, which pods poll every 30 s, and the gateway answers `503` on it; only the registry snapshot drops it. While fleet-control is down a revoked route keeps serving; use the fast path.

The fast path took 26 s from command to rollout complete in the dev rehearsal of 2026-11-26, and 22 s to undo.

### Close everything

`GATEWAY_DISABLED` is read in `config.go` and is **not** in `.nais/app.yaml`. Break-glass without a merge, through the Nais API with team rights:

```sh
# break-glass: changes the cluster you name. Starts a rolling restart.
nais app set env fleet-gateway GATEWAY_DISABLED=true -t copilot -e <env>
nais app status fleet-gateway -t copilot -e <env>
```

Undo: `nais app set env fleet-gateway GATEWAY_DISABLED- -t copilot -e <env>`.

With RBAC on the deployment, kubectl does the same:

```sh
kubectl -n copilot set env deploy/fleet-gateway GATEWAY_DISABLED=true
kubectl -n copilot rollout status deploy/fleet-gateway --timeout=120s
kubectl -n copilot set env deploy/fleet-gateway GATEWAY_DISABLED-
```

Developer accounts have no `patch` on deployments in dev-gcp: `kubectl set env` fails with `requires container.deployments.update`. Use the Nais CLI.

A normal deploy overwrites the switch silently (measured in dev 2026-11-18: the switch was gone after the deploy job reran). Say in the incident channel that it is on and re-check after every deploy.

Time to 503 for the break-glass path, dev 2026-11-18: rollout complete in 28 s, every current pod returned `503` on `/mcp/*` at 34 s, with `/health`, `/ready` and PRM metadata still 200. It is a rollout, not an instant switch: the old pod serves until the new one is ready. Undo: rollout complete in 27 s, pod back to 401 at 30 s. The Nais CLI says the change is temporary and is overwritten on the next deploy; the rerun confirmed it.

## Refresh token too large

A gateway refresh token is at most 4 KiB (`MaxRefreshTokenLen`). An unusually large Entra refresh token can push it over. Two symptoms, both ending in a normal login:

- Login succeeds but `/token` returns no `refresh_token`, and the log has `refresh token not issued: sealed size over limit`. The client logs in again when the access token expires.
- `audit refresh` with outcome `rt_too_large`: the gateway ended the token family and answered `invalid_grant`. The user logs in again.

## Rotate `RT_KEYS`

Format: `kid:base64key,...`, 32-byte keys. The first entry encrypts; all entries decrypt (`store_seal.go`, `parseKeyRing`). The Entra state cookie is signed with the first key's HKDF subkey and verified against every entry's. Only session lookup treats an unknown kid as missing (`store_gateway.go`, `getSessionFromStore`; the row is kept). A refresh token with an unknown kid returns `invalid_grant`. Consent, DCR client and MCP session reads with an unknown kid return an error, so callers see 503 until the record expires or is deleted.

A single deploy that prepends a new key is not safe: during the rollout a new pod seals with the new key while an old pod does not know it, so users are logged out. Use two deploys:

1. Create the new key and append it **last** (decrypt only): `old,new`. Update the secret `fleet-gateway-rt-keys` (human-created, owner action), then restart: `kubectl -n copilot rollout restart deploy/fleet-gateway`. Wait for rollout.
2. Promote: `new,old`. Update the secret, restart, wait for rollout.
3. Keep `old` until the longest-lived record sealed with it has expired: consent 30 days (`CONSENT_TTL`), DCR clients 30 to 180 days (reads do not re-seal). Only then remove it: `new`. Sessions (12 h) are not the limit.

Dropping `old` earlier has these effects: sessions and refresh tokens sealed with it fail (users log in again); consent records fail with 503 until they expire or are deleted from the `items` table; DCR clients fail with 503 and must re-register after their rows are deleted; old MCP sessions must be re-initialised. DCR is internal only and off on the future public host.

Whether the pods pick up a changed secret without a restart is unverified; restart explicitly.

## Log everyone out

Remove the current key from `RT_KEYS` (replace it with a fresh key, no old entry) and restart. All sealed values become unreadable. Sessions and refresh tokens fail and users log in again. Consent, DCR client and MCP session reads fail with 503 (see Rotate `RT_KEYS`) until those rows expire or are deleted from the `items` table; DCR clients must re-register. For a single user, see [Lock out one user](#lock-out-one-user) instead.

## Lock out one user

Use alongside blocking the user in Entra when one account must be cut off immediately without waiting for Entra expiry or refresh. Lock-out compares against the original login time, so it kills a session that refresh has kept alive; the `audit refresh` outcome is `user_revoked`. Without it a refreshing client lives up to 7 d (`SESSION_ABSOLUTE_MAX_AGE`) from login, idle sessions end after 12 h (`SESSION_IDLE_TIMEOUT`).

### Prerequisite: `LOCKOUT_KEY`

The gateway reads `LOCKOUT_KEY` (at least 32 random bytes, for example `openssl rand -base64 32`) from a Nais secret, created by the owner in Nais Console for `dev-gcp` and `prod-gcp` as secret `fleet-gateway-lockout-key`; after that, add `- secret: fleet-gateway-lockout-key` under `envFrom` in `.nais/app.yaml` (not done yet, because a missing secret stops the pod from starting). Never rotate or delete `LOCKOUT_KEY`: lockout records are keyed by it, and starting the gateway without it fails by design once any lockout record exists. It is separate from `RT_KEYS` so a global logout or `RT_KEYS` change does not lift lockouts. Without `LOCKOUT_KEY`, the `lockout` command refuses to run. Lockout records written before `LOCKOUT_KEY` existed (keyed from `RT_KEYS`) are not migrated; none exist in prod.

### Run and undo

Prod only: the command refuses to run with the in-memory store (dev), where there is no shared state to write the lockout to. In dev, block the user in Entra and restart the pod (`kubectl --context dev-gcp -n copilot rollout restart deploy/fleet-gateway`), which ends every session.

```sh
kubectl exec -n copilot deploy/fleet-gateway -- /app/main lockout --operator <your-ident> <NAVident>
```

Effect:

- `/mcp/*` rejects the user's sessions with `401` and deletes the session row on lookup.
- `/token` rejects authorization codes (including new logins) and refresh tokens with `invalid_grant` (`session revoked`).
- Remembered consent is deleted lazily on the next login.
- Other users are unaffected.

The command writes the record and queues an audit entry in Postgres. Within about 30 s, the running gateway writes the `audit lockout` line (`outcome=ok`, `action=lock`, `user_key`, `operator` as a user key, `at`) to stdout / Loki, where you can grep for it as in [Health and logs](#health-and-logs); plaintext `NAVident` is never logged. The lockout lasts until undone (no expiry); also block the user in Entra if they should not regain access later.

To undo a lockout:

```sh
kubectl exec -n copilot deploy/fleet-gateway -- /app/main lockout --undo --operator <your-ident> <NAVident>
```

This lifts the block for new logins only and queues an `audit lockout` line with `action=undo`, logged by the gateway within about 30 s. Sessions, authorization codes, refresh tokens and remembered consent issued before the lockout stay invalid permanently. `kubectl exec` is the v1 mechanism; an operator API behind internal ingress is tracked in #2435.

## Block one client

Remove the `client_id` from `ALLOWED_CLIENT_IDS` in `.nais/<env>-gcp.yaml` and deploy. Access tokens already issued stay valid until they expire (up to 12 h); the proxy does not recheck the client. Pending authorizations for the removed ID can still issue tokens. DCR re-registration bypasses a client block: `/register` issues a fresh `client_id` without the allowlist. DCR is internal only (off on the future public host, owner decision); to stop it, set `DCR_ENABLED=false` or use the global switch. A DCR client can additionally be deleted from the `items` table by its plain key.

## Postgres outage or loss

- Outage: `/ready` stays 200 (#2893), so pods stay in the ingress and route from the in-memory snapshot. Anything that reads or writes the store (login, token refresh, sessions) fails until the database is back. `FleetGatewayStoreDown` fires after 2 min. The pods are not restarted by liveness. No HA is configured (`.nais/postgres.yaml`).
- Loss or corruption: recreate empty. **Warning:** this drops the `revoked` denylist while client-held refresh tokens stay decryptable with the unchanged `RT_KEYS`, so revoked or already-used tokens can pass replay checks again if Entra still accepts them. Rotate `RT_KEYS` (drop the old key, see above) whenever the database is lost. Everything in it is short-lived (sessions 12 h, consent 30 days, DCR clients up to 180 days). Users log in again; migrations run at startup. OpenCode users may need `opencode mcp logout <name>` first (unverified).
- Backups: Nais Postgres defaults (automated backups, retention) are **unverified**; none are required for this design.

## Hashed store keys rollout

The deploy that hashes the store keys for authorization codes, consent ids and Entra `state` (#2454) can fail one login per user during the rolling update: the login starts on a new pod and finishes on an old one, which cannot find the hashed row. The user logs in again. Nothing to do after the rollout. Remove the plaintext-key fallback in `store_gateway.go` (`shortcut:` comment) once a pending/code TTL has passed.

## Receivers must be closed by default

The gateway may reach any pod in a team namespace (namespaces with a `team` label; NetworkPolicy `fleet-gateway-egress` in `.nais/app.yaml`, owner decision 2026-11-25, #2985). Adding an MCP server needs no change to the gateway manifest. The network no longer limits what the gateway can call, so each receiver must close itself. Before a route goes live, check the receiver:

1. `accessPolicy.inbound.rules` lists `fleet-gateway` in namespace `copilot`, and no `application: "*"` or other broad rule.
2. It validates the Entra token on every request: signature, issuer, audience is the receiver's own client ID, and expiry. Today's receivers rely on Texas for `aud`; an explicit check is tracked in #2995.
3. On non-decision endpoints exposed through the gateway, it checks that `azp` is the fleet-gateway client ID and rejects app-only tokens (no `NAVident`).
4. Group restriction is optional. A receiver open to every Nav employee sets `allowAllUsers: true` (all four receivers today do, on purpose); that choice must be recorded in the ROS.
5. Decision endpoints (operations that decide a case) reject tokens whose `azp` equals the gateway's Entra client ID in every gateway mode. Resolve `<cluster>:copilot:fleet-gateway` to its `clientId` in `AZURE_APP_PRE_AUTHORIZED_APPS`, as [mcp-onboarding](../../mcp-onboarding/entra.go) does, and fail closed if the ID cannot be resolved. Ordinary non-decision writes are outside this rule. The gateway risk check is defence in depth (#3127).

Known gaps: #2995. A receiver that fails a check stays out of fleet-control until fixed.

## Post-deploy smoke (three steps)

1. `curl -s -o /dev/null -w '%{http_code}\n' $URL/.well-known/oauth-protected-resource/mcp/<namespace>/<name>` prints `200`.
2. One login with your own user through a real client.
3. One tool call (`whoami`); an `audit mcp` line with `context.outcome` `ok` and `decision.decision` `true` appears. Full version: [t7-prod-test.md](t7-prod-test.md).

## Route sync failing

`FleetGatewayRouteSyncFailing` fires when route snapshot fetches fail for 15 minutes. `FleetGatewayRouteNeverSynced` fires when a pod has run 15 minutes without one successful sync. `FleetGatewayRouteSnapshotStale` cannot catch that case: its age series only appears after the first sync (#2637). Routing fails closed either way.

Search the pod logs for `fleet-control routes not updated`. A refused snapshot (for example `snapshot has no checked_at`) means a contract mismatch, not an outage.

Snapshot contract rule: for one release the gateway accepts the snapshot both with and without a changed field. fleet-control ships the new field first; the gateway requires it only in a later release. See "Snapshot versions" in `apps/fleet-control/README.md`. Incident: #2861 required `checked_at` before dev fleet-control served it, and dev route sync failed from 24 Nov 18:54 to 25 Nov 08:38 (1679 failures, no alert) until #2910.

## Tool risk: report before enforce (#2964)

The gateway runs with `RISK_ENFORCEMENT=report`: it forwards calls that would otherwise be refused on risk, counts risk decisions in `fleet_gateway_risk_decisions_total`, and writes `risk` and `risk_decision` in the `audit mcp` line. Writes on routes with any class other than `Aapen` and `Intern`, or whose `data_class` from fleet-control is missing, empty or unreadable (#3685), are `would_deny` for every caller, including calls with unknown risk and batches containing a tool call. An empty classification on a Git-file route adds no restriction. `routes without a known data_class` in the logs names the routes that need a class.

- What would be refused: `sum by (route, tool, risk, caller_kind) (increase(fleet_gateway_risk_decisions_total{decision="would_deny"}[1d]))`
- Search the logs for `risk_decision=would_deny`.

Before setting `RISK_ENFORCEMENT=enforce`, the would-deny count must be zero or every hit understood. Tools without `tool_risk` in the snapshot count as write. Roll back by setting `report` and redeploying.

## When fleet-control is down

From `fleet_control.go` and `main.go`; tests in `fleet_control_test.go` and `route_snapshot_store_test.go`.

Two replicas can race between `Get` and `Put` and store the older snapshot, so a restarting pod can authorize requests using stale `data_class` until it accepts the next live snapshot.

- **At startup, fleet-control down:** in prod the pod loads the last snapshot it stored in Postgres (in dev the in-memory store is empty after a restart, so the pod serves no routes until fleet-control answers), with the full live validation except the age bound, so it may be old. `fleet_gateway_routes_from_stored_snapshot` is 1 and the age gauge counts from the snapshot's `checked_at`, so `FleetGatewayRouteSnapshotStale` fires. No valid stored snapshot (none, corrupt, hash mismatch): no routes, `/mcp/*` 503 `temporarily_unavailable`, `/ready` 503 `no_route_snapshot`. No Git routes are served (`TestStoredSnapshotServesWhenFleetControlDown`, `TestNoLiveNoStoredFailsClosed`, `TestRouteSyncNoSnapshotAtStartupFailsClosed`).
- **At runtime, fleet-control down:** each failed poll keeps the current table and logs `fleet-control routes not updated, keeping current table`. There is no expiry: the last good snapshot serves until a new one is accepted. Staleness only alerts (`FleetGatewayRouteSyncFailing` after 15 min, `FleetGatewayRouteSnapshotStale`). A route revoked in fleet-control meanwhile keeps serving; close it with `GATEWAY_DISABLED_ROUTES` (manifest `disabled_routes` or `nais app set env`, see "Close one route during an outage"). `GATEWAY_DISABLED` is only for stop-everything.
- **Rejected snapshot** (over `maxSnapshotBytes`, bad JSON, `schema_version` not 1, `checked_at` missing or more than 10 min from now, invalid route, primary resource dropped): treated like an outage, the current table stays and nothing is stored.
- **A new route:** served once it is in an accepted snapshot. The gate is fleet-control's approval and publish step, not the gateway.

### Close one route during an outage

Use `GATEWAY_DISABLED_ROUTES` (see "Close one route" above): it stops a single route and holds across snapshot updates. Break-glass: `nais app set env fleet-gateway GATEWAY_DISABLED_ROUTES=/mcp/<namespace>/<name> -t copilot -e prod-gcp`. To keep it across deploys, set `disabled_routes` in `.nais/prod-gcp.yaml`. `GATEWAY_DISABLED=true` stays the stop-everything option.

## SLO

Proposed defaults (#2893), pending owner approval of the targets. Window: one calendar month.

| SLO | Target | Error budget |
| --- | --- | --- |
| Availability per route | 99.5 % | 0.5 % of requests, about 3.6 h of full outage per month |
| Latency per route, p95 | below 1 s | 5 % of requests may be slower |
| Gateway 5xx rate | below 1 % | 1 % of responses |

**Availability** reads `fleet_gateway_mcp_requests_total{route,outcome}`; it is the only request counter with a route label. Only the gateway's own faults count as bad.

- Bad: `store_error` (Postgres), `upstream_token_error` (token exchange), and the global capacity outcomes `over_capacity` and `sse_over_capacity`. Global capacity counts because we set it (decided 2026-11-25). Mimir has only seen `upstream_token_error` so far; the others are in the code (`proxy.go`) and have not occurred.
- In the total but not bad: the per-user caps `user_cap` and `user_sse_cap`. They answer `429` with `Retry-After: 1`, so one busy user cannot burn the route's budget (decided 2026-11-26, after 8 `user_cap` answers fired FleetGatewayAvailabilityBurnFast). FleetGatewayUserCapsHit watches them instead.
- Left out of the total: `unauthorized` (the OAuth handshake 401, by far the largest outcome), `disabled` (kill switch) and `tool_denied` (policy).
- In the total but not bad: `ok`, `upstream_<code>` (the MCP server's own HTTP status, 4xx and 5xx), `upstream_error`, `upstream_unexpected_sse`, `stream_error` (200 already sent), and client errors (`bad_request`, `payload_too_large`, `response_too_large`, `upstream_access_missing` and the rest).

Recording rules in `.nais/app.yaml` hold the one definition that the alerts and the dashboards (#2916) share, per `namespace` and `route`:

- `fleet_gateway:slo_availability_errors:ratio_rate5m`, `..._rate1h`, `..._rate6h`, `..._rate1d`: share of counted requests that were bad.
- `fleet_gateway:slo_availability_requests:increase6h` and `..._increase1d`: counted requests, for volume checks.

```promql
# fleet_gateway:slo_availability_errors:ratio_rate1h
(sum by (namespace, route) (increase(fleet_gateway_mcp_requests_total{outcome=~"store_error|upstream_token_error|over_capacity|sse_over_capacity"}[1h]))
  or sum by (namespace, route) (increase(fleet_gateway_mcp_requests_total{outcome!~"unauthorized|disabled|tool_denied"}[1h])) * 0)
  / sum by (namespace, route) (increase(fleet_gateway_mcp_requests_total{outcome!~"unauthorized|disabled|tool_denied"}[1h]))
```

Monthly availability for a route is `1 - avg_over_time(fleet_gateway:slo_availability_errors:ratio_rate1d[30d])`, an approximation that weights days equally.

Traffic is sparse: the median route sees 0 to 1 requests an hour. A window with no requests gives no value (0/0), and that means unknown, not failing. Duration series appear only after a route's first request.

**Latency**: end-to-end p95 under 1 s for normal tool calls, SSE streams excluded (decided 2026-11-25). Filter on `kind="json"` to exclude streams. This measures all non-streaming MCP responses, including fast 401s. The fleet ops dashboard shows this latency; there is no latency alert.

```promql
histogram_quantile(0.95, sum by (route, le) (rate(fleet_gateway_mcp_request_duration_seconds_bucket{namespace="copilot", kind="json"}[30d])))
```

Before rollout, the dashboard has no matching gateway latency series: the old, unlabeled samples combine JSON and SSE. During rollout, only upgraded pods contribute. The 30-day query covers less than 30 days of traffic until the new series has a full window.

If MCP latency rises, compare [Texas and Postgres latency](../README.md#metrics-and-alerts) in Grafana before investigating the upstream server.

**5xx rate** reads `fleet_gateway_http_requests_total{code,reason}`. It has no route label, so it is gateway-wide. `reason` is set only on deliberate 503s (kill switch, caps, store quota, concurrent refresh) and the per-user 429s (`user_cap`, `user_sse_cap`), and those do not count. Recorded as `fleet_gateway:slo_5xx:ratio_rate1d`, only when the day has at least 20 responses. Upstream 502s cannot be told apart in this counter and do count.

```promql
sum(increase(fleet_gateway_http_requests_total{namespace="copilot", code=~"5..", reason=""}[30d]))
  / sum(increase(fleet_gateway_http_requests_total{namespace="copilot"}[30d]))
```

### Availability burn rate

Two alerts on the availability SLO, per route. The long window carries the volume check (at least 20 counted requests), so a route with a handful of calls cannot page on one failure. Either window without requests gives no value and the alert stays silent.

- `FleetGatewayAvailabilityBurnFast` (critical): error ratio above 7.2 % (14.4 times budget) over both 1 h and 5 min, with at least 20 requests in 6 h. At that rate 2 % of the month's budget is gone in an hour.
- `FleetGatewayAvailabilityBurnSlow` (warning): error ratio above 3 % (6 times budget) over both 1 d and 6 h, with at least 20 requests in 1 d.

What to do: break `fleet_gateway_mcp_requests_total` down by `outcome` for the route in the alert. `store_error` means Postgres (see "Postgres outage or loss"). `upstream_token_error` means token exchange with Entra ID fails; search pod logs for `audit mcp` lines with that outcome. `over_capacity` or `sse_over_capacity` means the global in-flight cap is hit; look for a slow upstream holding requests. `user_cap` and `user_sse_cap` (429) are not bad outcomes here and do not burn the budget; FleetGatewayUserCapsHit tracks them.

## Alerts

Every alert in `.nais/app.yaml` links here through `runbook_url`. Each section says where to start; the alert's `action` annotation has the first step.

### FleetGatewayRouteSnapshotStale

A pod has not fetched a route snapshot from fleet-control for 10 minutes. It keeps serving its last route table. Check fleet-control first (its README, section Alerts), then see "Route sync failing".

### FleetGatewayRouteSyncFailing

Route snapshot fetches or validation fail. See "Route sync failing".

### FleetGatewayRouteNeverSynced

A pod has never synced with fleet-control and serves no routes, so MCP calls fail closed. See "Route sync failing".

### FleetGatewayNoReadyPods

No pod is ready, so every call fails. Run `kubectl -n copilot get pods -l app=fleet-gateway` and read the logs. Usual causes: a bad route file or `RT_KEYS` (see "Rotate `RT_KEYS`").

### FleetGatewayStoreDown

A pod cannot reach Postgres. Logins, refresh and sessions fail. See "Postgres outage or loss".

### FleetGatewayPodRestarts

Run `kubectl -n copilot describe pod -l app=fleet-gateway` and read Last State. `OOMKilled` means the memory limit is too low; see the README, section Memory and limits.

### FleetGatewayHigh5xxRate

Break `fleet_gateway_mcp_requests_total` down by route and outcome, then read the `audit mcp` log lines for that route. See "SLO" for which outcomes are the gateway's own fault.

### FleetGatewaySustainedShedding

`store_full`: count rows per kind in the session store and look for a client registering in a loop (see "Block one client"). `cap`: look for a slow upstream holding requests.

### FleetGatewayUserCapsHit

More than 20 `user_cap` or `user_sse_cap` answers in 15 minutes on one route. Users get `429` with `Retry-After: 1` when they hold more than `MCP_MAX_IN_FLIGHT_PER_USER` (default 8) requests or `MCP_MAX_SSE_PER_USER` (default 4) streams at once on one pod. Warning only: the client retries and the SLO does not count it.

1. Find who: search the `audit mcp` lines for the route with outcome `user_cap` or `user_sse_cap`. One user or many? See [Find the person behind a user key](#find-the-person-behind-a-user-key).
2. One user: usually a client or agent firing calls in parallel. Ask them to lower the parallelism; if it is abuse, see "Lock out one user".
3. Many users, or a slow upstream: requests hold slots longer. Check the route's latency. If normal use needs more, raise `MCP_MAX_IN_FLIGHT_PER_USER` (or `MCP_MAX_SSE_PER_USER`) in the manifest; it stays capped by `MCP_MAX_IN_FLIGHT`.

### FleetGatewaySustainedRateLimiting

Check `fleet_gateway_rate_limited_total` by endpoint and search the logs for `rate limited`. One IP in a loop: see "Block one client".

### FleetGatewayUpstreamTokenErrors

Team token exchange with Entra ID fails. Find `team token failed` in the logs; the reason carries the AADSTS code. Check Entra ID status and the team's app registration.

### FleetGatewayIdPErrors

Login fails at Entra ID or Texas. `fleet_gateway_idp_errors_total` counts only failures on their side, by `step`:

- `metadata`: the Entra well-known lookup failed. Search the logs for `Entra well-known metadata lookup failed`.
- `code_redeem`: the code exchange at Entra failed with a network error or 5xx. Search for `audit login` with `outcome=code_redeem_failed`.
- `introspection`: Texas could not validate the Entra access token. Search for `outcome=introspection_failed`.

401 responses from the OAuth handshake are normal and not counted. Check Entra ID status, then Texas (Nais platform support, see "Contacts").

### FleetGatewayAvailabilityBurnFast and FleetGatewayAvailabilityBurnSlow

See "Availability burn rate".

## Contacts

- Owner: team copilot (placeholder: on-call rota and phone, to be filled in).
- Slack: #ki-produktutvikling-diskusjon.
- Entra and Texas: Nais platform support (placeholder: channel).
- CIMD documents: `github.com` and `opencode.ai` are third parties; no contact.

## Kill-switch drill

Run in dev first (`kubectl config use-context dev-gcp`, `URL=https://fleet-gateway.intern.dev.nav.no`), then prod in a quiet window with the pilot team told. Use a stopwatch; write each time below and in #2317.

- [x] Baseline (prod, 2026-11-24, 15:51:24Z): kodeverk 401, `/ready` 200.
- [ ] Route (next drill): close one dev route with `GATEWAY_DISABLED_ROUTES` (see «Close one route») or «Avpubliser» in `/fleet`. Start the clock at the decision, stop when the rollout is complete and each current pod returns `503` when probed directly (`kubectl port-forward`). Earlier prod run with the route file, which is gone (kodeverk, #2844): decision 15:52:26Z, merged 16:03:31Z, first 503 at 16:10:35Z, decision-to-503 18 min 9 s.
- [x] Re-enable via PR (prod, #2845 revert merged 16:10:48Z): first 401 at 16:42:33Z, 31 min 45 s. Slow because the fleet-gateway build-deploy failed at the Docker build step and needed a re-run. Expect about 7 min when the deploy succeeds. Lesson: watch the deploy job and re-run it if it fails, because a failed deploy extends the outage.
- [x] Global (dev, 2026-11-18, `nais app set env`): 34 s to every pod 503. Start at the command, stop only after the rollout completes and each current pod returns `503` when probed directly; repeated ingress requests do not show which replica answered. Time: 34 s. Prod (2026-11-24, `nais app set env ... GATEWAY_DISABLED=true -e prod-gcp` at 16:45:08Z): prod: 56 s to first 503 seen at the ingress on all 4 routes, rollout complete at 56 s (`kubectl rollout status`), per-pod direct probe not measured in prod, `/ready` and metadata stayed 200.
- [x] Confirm `/health`, `/ready`, metadata and login still respond.
- [x] Deploy with the switch set (dev rerun of the deploy job only): the switch did not survive; the pod came back serving 401.
- [x] Undo with `GATEWAY_DISABLED-`: 30 s to recovery. Prod (undo at 16:46:11Z): 52 s to first 401 seen at the ingress, env var confirmed removed.
- [ ] Record whether a changed `RT_KEYS` secret needs a restart.
- [ ] Copy the numbers into this page and close the measurement half of #2294.

## Alert drill

Run in dev only. `nais app stop` and `nais app set replicas` ask for interactive confirmation and refuse without a terminal, so the owner runs them. Developer accounts cannot scale with kubectl, and the Alertmanager is not reachable with developer rights (no `pods/portforward` in `nais-system`).

Alerts go to `#github-copilot-alerts`. Nais Console sets the channel per environment; for team copilot it is `#github-copilot-alerts` in both dev and prod (confirmed 2026-11-18). If alerts stop arriving, check the Console setting first.

- [x] `nais app stop fleet-gateway -t copilot -e dev-gcp` (dev-gcp, 2026-11-18, 19:43:39 UTC).
- [x] `FleetGatewayNoReadyPods` reached Slack at 19:47 UTC, about 3.5 min after the stop. The team's dev alert channel was changed in Nais Console during the drill, so treat 3.5 min as an upper bound.
- [x] `nais app set replicas fleet-gateway --min 1 --max 2 -t copilot -e dev-gcp`; `/ready` returned 200 at 19:48:18 UTC.
- [x] Alert resolve time: RESOLVED reached Slack at 19:52 UTC (2026-11-18), about 4 min after restore (`/ready` 200 at 19:48:18 UTC).
