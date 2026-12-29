# fleet-gateway

OAuth 2.1 authorization server fronting Microsoft Entra ID for Nav's internal MCP gateway.

The gateway is live in prod (2026-11-17) for a controlled pilot. It runs the authorization server (protected resource metadata, authorization server metadata, CIMD and DCR client registration, consent, Entra authorization-code redemption and refresh) and routes calls to team MCP servers with Texas OBO. See the [plan and decisions log](https://github.com/navikt/copilot/issues/2351) for phases and status.

## Endpoints

- `GET /.well-known/oauth-protected-resource` — RFC 9728 Protected Resource Metadata
- `GET /.well-known/oauth-protected-resource/{resource}` — Resource-specific PRM (must match a configured pilot route)
- `GET /.well-known/oauth-authorization-server` — RFC 8414 Authorization Server Metadata
- `POST /register` — RFC 7591 dynamic client registration, only when `DCR_ENABLED=true`
- `POST /probe/v1/tools` — `tools/list` of a server that is not yet approved, for the `/fleet` wizard (#2985). Only when `PROBE_ENABLED=true`. Body `{"team","upstream_url"}`, where `upstream_url` must be `http://<app>.<team>` cluster DNS (the team's own app). Takes the user's Entra OBO token with `azp` = `PROBE_ALLOWED_AZP`, requires membership of `team` (Nais Console), and sends only `initialize`, `notifications/initialized` and `tools/list`. Before any call to the target it exchanges the user token at Texas (OBO) for `<cluster>:<team>:<app>` and fetches once, as the user; it never calls the target unauthenticated. 10 s timeout, 512 KiB cap per answer, no redirects, private IPs only, 10 probes per user per minute, logged as `audit probe`. A failure answers `{"error": kind}` with kind `unavailable`, `auth`, `access` or `invalid`; every target failure is `access` (502), and `internal/probe/probe.go` says what each means. Accepted risk (#3078, owner decision 2026-11-26): the target is not pinned to the team's pods, and a dial timeout still takes longer than a fast refusal, so response timing can hint at reachability inside the team's own namespace. No artificial delay is added
- `GET /authorize` — OAuth 2.1 authorization endpoint (CIMD allowlist, exact `redirect_uri` except the port of http loopback IP literals per RFC 8252 §7.3, PKCE `S256`, RFC 8707 `resource`, RFC 9207 `iss`)
- `POST /consent` — Consent submission with CSRF cookie check. The page is shown after the Entra login, and only when the user has no remembered consent for this client and route
- `GET /oauth2/callback` — Entra ID reply URL, verified against signed `__Host-fleet_entra_state` cookie
- `POST /token` — Single-use, 60-second authorization code exchange with PKCE verification
- `POST /token` also accepts `grant_type=refresh_token` when `RT_STORAGE=client-encrypted` (single-use rotation; sliding: each refresh moves the idle deadline, `SESSION_ABSOLUTE_MAX_AGE` from the original login is a hard cap)
- `POST /revoke` — RFC 7009 revocation of an access token or refresh token
- `GET|POST|DELETE /agent/v1/mcp/{namespace}/{name}` — agent jobs, from fleet-gateway-runtime's MCP proxy only (#3768). Mounted only when `AGENT_INGRESS_CLIENT_IDS`, `ACTOR_JWT_ISSUER` and `ACTOR_JWT_AUDIENCE` are all set; see [Agent ingress](#agent-ingress)
- `GET /health` — Liveness probe
- `GET /ready` — Readiness probe

## Configuration

| Variable | Required | Default | Description |
| --- | --- | --- | --- |
| `BASE_URL` | Yes | — | External gateway origin without trailing slash |
| `ALLOWED_CLIENT_IDS` | Yes | — | Comma-separated allowlist of CIMD `client_id` URLs |
| `ALLOWED_REDIRECT_URIS` | Yes | — | Comma-separated allowlist of `redirect_uri` values. Exact match, except that `http://127.0.0.1` and `http://[::1]` entries match on any port (RFC 8252 §7.3); `localhost` never does |
| `PROBE_ENABLED` | No | `false` | Serve `POST /probe/v1/tools`. Needs `NAIS_TOKEN_INTROSPECTION_ENDPOINT`, `NAIS_TOKEN_EXCHANGE_ENDPOINT`, `NAIS_CLUSTER_NAME`, `PROBE_ALLOWED_AZP` (my-copilot's client id) and `NAIS_SERVICE_ACCOUNT_TOKEN_PATH`, or the gateway refuses to start |
| `DCR_ENABLED` | No | `false` | Serve RFC 7591 dynamic client registration at `POST /register` and advertise `registration_endpoint`. Only http loopback redirect URIs and `token_endpoint_auth_method: none`; registered clients are shown as unverified on the consent page |
| `DCR_CLIENT_TTL` | No | `720h` | Lifetime of an unused registered client. Each use extends it, up to `DCR_CLIENT_MAX_AGE` |
| `DCR_CLIENT_MAX_AGE` | No | `4320h` | Maximum lifetime of a registered client, used or not |
| `DCR_CLIENT_CAP` | No | `5000` | Maximum number of live registered clients. When full, a new registration evicts the client with the earliest expiry. Expiry slides forward on each successful token exchange (at most once per `DCR_CLIENT_TTL`/30, never past the max age), so this approximates least recently used |
| `DCR_RATE_LIMIT_REQUESTS` | No | `10` | Registrations per IP per hour, shared by all replicas through the session store |
| `DCR_RATE_LIMIT_GLOBAL_REQUESTS` | No | `100` | Registrations per hour across all IPs and replicas. Requests the per-IP limit rejects do not count |
| `AZURE_APP_CLIENT_ID` | Yes | — | Nais-injected Entra client ID |
| `AZURE_APP_CLIENT_SECRET` | Yes | — | Nais-injected Entra client secret |
| `AZURE_OPENID_CONFIG_TOKEN_ENDPOINT` | Yes | — | Nais-injected Entra token endpoint |
| `AZURE_OPENID_CONFIG_ISSUER` | Yes | — | Nais-injected Entra issuer; the `id_token` `iss` must match it |
| `AZURE_APP_WELL_KNOWN_URL` | Conditional | — | Nais-injected OpenID discovery URL (required unless `AZURE_OPENID_CONFIG_AUTHORIZATION_ENDPOINT` is set) |
| `AZURE_OPENID_CONFIG_AUTHORIZATION_ENDPOINT` | Conditional | — | Direct override for Entra authorization endpoint |
| `ENTRA_SCOPE` | No | `openid api://<own client id>/.default` (plus `offline_access` for `refresh`) | Scope requested from Entra |
| `COOKIE_SIGNING_SECRET` | No | HKDF subkey of the primary `RT_KEYS` key; random only outside Nais | HMAC key (>= 32 bytes) for the `__Host-fleet_entra_state` cookie. On Nais (`NAIS_CLUSTER_NAME` set) startup fails if neither this nor `RT_KEYS` is set |
| `PORT` | No | `8080` | HTTP listen port |
| `UPSTREAM_TIMEOUT` | No | `60s` | Time the MCP server gets to send response headers, and again to finish a non-SSE body. SSE uses `SSE_IDLE_TIMEOUT` and `SSE_MAX_DURATION` instead |
| `MCP_MAX_IN_FLIGHT` | No | `16` | Concurrent buffered `/mcp/*` requests per pod. Over the cap: `503` with `Retry-After: 1` |
| `MCP_MAX_IN_FLIGHT_PER_ROUTE` | No | `8` | Concurrent buffered requests per route, within `MCP_MAX_IN_FLIGHT`, so one slow upstream cannot hold every slot |
| `MCP_MAX_IN_FLIGHT_PER_USER` | No | `8` | Concurrent buffered `/mcp/*` requests per user per pod, within `MCP_MAX_IN_FLIGHT`. Over the cap: `429` with `Retry-After: 1` |
| `MCP_MAX_SSE` | No | `64` | Concurrent SSE response streams per pod, counted apart from `MCP_MAX_IN_FLIGHT` |
| `MCP_MAX_SSE_PER_USER` | No | `4` | Concurrent SSE response streams per user per pod, within `MCP_MAX_SSE`. Over the cap: `429` with `Retry-After: 1` |
| `METRICS_PORT` | No | `9090` | Port for `/metrics`. It has no ingress |
| `LOG_LEVEL` | No | `INFO` | `DEBUG`, `INFO`, `WARN`, or `ERROR` |

| `TEAM_TOKEN_STRATEGY` | No | `obo` | `obo` (Texas OBO) or `refresh` (Entra refresh token held in the session; needs `RT_STORAGE=server`) |
| `SESSION_STORE` | No | `memory` | `memory` (dev, tests/local; lost on restart, not shared across replicas; dev runs 1 replica with `RT_STORAGE=server`) or `postgres` (prod) |
| `DATABASE_URL` | No | — | Postgres URL override. If empty, pgx reads the libpq `PG*` variables that Nais Postgres injects (TLS client certs, PgBouncer transaction mode; simple query protocol, no session state). Migrations run with the unprefixed admin `PG*` credentials; the running store uses the `READWRITE_PG*` runtime credentials |
| `SESSION_MAX_AGE` | No | `12h` | Longest life of one access token session (Entra `expires_in` is capped at it) |
| `SESSION_ABSOLUTE_MAX_AGE` | No | `7d` | Hard cap from the original login (`iat` in the refresh token); refresh never extends it. Must be at least `SESSION_MAX_AGE`. Audit reason `session_max_age_expired`. An external host sets a shorter value (#2363) |
| `SESSION_IDLE_TIMEOUT` | No | `12h` | A refresh token dies this long after it was issued; each successful refresh issues a new one (sliding), never past the hard cap. Audit reason `session_idle_expired`. Only with `RT_STORAGE=client-encrypted`; `RT_STORAGE=server` sessions are capped by `SESSION_ABSOLUTE_MAX_AGE` only |
| `REFRESH_GRACE_WINDOW` | No | `30s` | How long the immediately previous refresh token may be reused. Reuse inside the window returns the same token pair; reuse after it revokes the whole token family |
| `CONSENT_TTL` | No | `720h` | How long a consent is remembered per NAVident, client_id and route. `/revoke` clears it |
| `RT_STORAGE` | No | `client-encrypted` if `RT_KEYS` set, else none | `client-encrypted`: the Entra refresh token is sealed (AES-256-GCM) inside the gateway refresh token returned to the client; nothing is stored. `server`: refresh token stays in the session store, no client refresh token |
| `RT_KEYS` | With `postgres` or `client-encrypted` | — | `kid:base64key,...` (32-byte keys, newest first encrypts, all decrypt). Also seals every value in the session store |
| `GATEWAY_DISABLED` | No | `false` | Set to `true` to disable all `/mcp/*` routes (`503`, `Retry-After: 300`) |

A route path is `/mcp/<namespace>/<name>`, and `<namespace>` must equal the namespace in `target` (for example `/mcp/copilot/onboarding`). The old `/mcp/<name>` paths answer `404` with the new URL in `new_url`; they are not forwarded.

`PRIMARY_RESOURCE` (required) is the resource that bare `/.well-known/oauth-protected-resource` advertises: `BASE_URL` followed by `/mcp/<namespace>/<name>`. The gateway refuses to start without a valid value, and rejects a fleet-control snapshot that drops it. Dev: `https://fleet-gateway.intern.dev.nav.no/mcp/copilot/test`, prod: `https://fleet-gateway.intern.nav.no/mcp/copilot/onboarding`.

Routes come only from fleet-control (#2641). No route file exists; with no snapshot, no routes are served (#2797). `ROUTES_SOURCE`, `ROUTES_SHADOW_SOURCE` and `IDENTITY_SOURCE` are removed; the gateway refuses to start if any of them is set (#3739). `PILOT_ROUTES_FILE` is ignored with a warning (#3843). Login always takes NAVident from Texas introspection (`NAIS_TOKEN_INTROSPECTION_ENDPOINT`, required). Each accepted snapshot is stored in the gateway's own session store (kind `route_snapshot`), body as received (compacted JSON) plus generation, hash and `checked_at` (#2892). A pod that cannot reach fleet-control or Texas at startup loads the stored snapshot, validates it like a live one except for the 10-minute `checked_at` limit (age is alert-only, #2826), logs a warning and sets `fleet_gateway_routes_from_stored_snapshot` to 1 until the next live snapshot replaces it. With neither a live nor a valid stored snapshot, every `/mcp/<namespace>/<name>` answers 503 and `/ready` fails. It polls every 30 seconds with `If-None-Match`, using an M2M token from Texas (`NAIS_TOKEN_ENDPOINT`, audience `FLEET_CONTROL_AUDIENCE`). A snapshot is validated route by route. If it is empty, invalid, from an older generation, has the same generation as the current one with different routes, or has a `checked_at` older than 10 minutes or missing (#2849), or if fleet-control or Texas fails, a pod that already has a snapshot keeps it, and the gateway counts `fleet_gateway_route_sync_failures_total`. The same 10-minute rule applies to the `Fleet-Checked-At` header on a 304.

A route with `enabled: false` answers `503` (`Retry-After: 300`) but stays validated and registered.

`RISK_ENFORCEMENT` is `report` (default) or `enforce` (#2964). The gateway ranks `tools/call` by the snapshot's `tool_risk`: read < propose < write. Unknown or missing risk, and batches containing a tool call count as write. Agent profiles are capped by `max_risk`. The gateway treats callers as human by default; humans have no caller-level cap.

Agent callers fail closed (#3734): an agent without profile, agentøkt, kjøring or `max_risk` is refused; its risk check refuses in `report` mode too; a route without a tool allowlist gives it no tools; it may send only `initialize`, `notifications/initialized`, `ping`, `tools/list` and `tools/call`; a write on a route with no data class counts as confidential; and its MCP sessions are owned by (NAVident, profile, agentøkt, kjøring), apart from the person's. Callers on `/mcp/...` are always human; agent callers come only through the [agent ingress](#agent-ingress).

A person's `Mcp-Session-Id` must be one the gateway bound to them (#3687). An id bound to someone else gets `403`. An unknown or expired one gets `404` (`session_not_found`, outcome `mcp_session_unbound`), and the client starts a new session with `initialize`. If the gateway cannot bind an id the upstream issues, it removes the header from the reply.

The confidential-write rule covers routes with any class other than `Aapen` and `Intern`, and routes from fleet-control whose `data_class` is missing, empty or unreadable (#3127, #3685); the gateway logs `routes without a known data_class` with their names when it loads them. An empty classification on a Git-file route adds no restriction. Read and propose still follow the caller's risk limit. `report` counts and logs `would_deny` and forwards the call. `enforce` refuses the write for every caller with JSON-RPC `-32602` and gives the risk and reason.

Skills and MCP Apps are off on every route, pass-all routes included. The gateway refuses every `skills/` method, `resources/directory/read`, and `resources/read` of a `ui://` URI (method and scheme matched under Unicode case folding, the URI after dropping spaces and control characters) with JSON-RPC `-32602` and reason `extension_not_enabled`. A batch is refused if any member is one of them. A route allows them only when its fleet-control snapshot entry carries `"extensions": ["skills"]` or `["apps"]`; unknown entries enable nothing. A `params.uri` with a duplicate or case-variant key, or one that is not a string, is refused as `ambiguous`.

Runbook: a pod that starts while fleet-control has been unable to confirm its snapshot for more than 10 minutes gets no routes and stays not ready. This is by design: there is no fallback to the Git file. Bring fleet-control back.

In route files (`version: 2`) every route lists the tools it allows in `tools: [...]`; the gateway rejects any other `tools/call`, and any ambiguous JSON-RPC body (case-variant or duplicate keys, trailing data), with a JSON-RPC error and does not forward it. Only the operator sets `passAllTools: true` instead, for a route that forwards every call. `version: 1` files are rejected at startup with an error.

On every route, `passAllTools` included, a `GET` or `DELETE` with a body gets `400` and is logged as `deny`/`ambiguous`: MCP defines no body for them, so a `tools/call` sent that way is never forwarded.

The gateway authenticates the user and checks the tool against the route allowlist. It does not decide which users may use a team's server: the OBO token carries only the groups the team's app lists in `azure.application.claims.groups`, and the team's server checks them (same model as Wonderwall). Emergency stop: `nais app set env` with `GATEWAY_DISABLED=true` stops every route in about 35 s (34 s measured in dev, 2026-11-18); see the [runbook](docs/runbook.md).

Key rotation takes two deploys (append the new key last, then promote it) and keeps the old key for 30+ days. See the [runbook](docs/runbook.md). Unknown or tampered values fail closed.

Empty `ALLOWED_CLIENT_IDS` or `ALLOWED_REDIRECT_URIS` fails closed at startup.

Fetched CIMD documents are cached for 5 minutes; if a refresh fails with a transport, non-200 status, or decode error, the last valid document is served for up to 24 hours.

## Memory and limits

Worst case per buffered MCP call, at the size limits:

| Part | MiB |
|---|---|
| Response body, read in 32 KiB chunks (no `io.ReadAll` growth) | 10.03 |
| Request body (1 MiB) through `io.ReadAll`, which allocates about 2.25x the body (measured: 23.5 MB for 10 MiB), plus JSON parsing for tool policy | 4 |
| Connection and transport buffers | 0.1 |
| **Per call** | **~14.1** |

`MCP_MAX_IN_FLIGHT` = 16 calls: 16 x 14.1 = 226 MiB. `MCP_MAX_SSE` = 64 streams at about 48 KiB each (32 KiB read buffer plus connection buffers): 3 MiB. Go runtime, route config and session caches: about 30 MiB. Total: about 259 MiB.

Both clusters therefore run with a 384 Mi limit and `GOMEMLIMIT=320MiB` (83 % of the limit), with a 128 Mi request in prod and 48 Mi in dev, so the garbage collector works harder before the kernel kills the pod. The figures are arithmetic plus one allocation measurement, not a load test. Raise `MCP_MAX_IN_FLIGHT` or the body limits only together with `memory_limit` and `gomemlimit`; `TestMemoryBudgetFitsManifests` checks the sum against both manifests.

A request takes its in-flight slot after the bearer token is checked and before the body is read, so requests with invalid tokens get `401`, never a slot. A `GET`, or a request whose `Accept` admits `text/event-stream`, also reserves an `MCP_MAX_SSE` slot before the upstream call, so a `503` always means the tool did not run. A JSON reply hands the SSE slot back. An event stream hands back the in-flight slot and may stay open for `SSE_MAX_DURATION`. An event stream the client did not accept gets `502` with outcome `upstream_unexpected_sse`. Over either cap the gateway answers `503` with `Retry-After: 1`, writes an `audit mcp` line with outcome `over_capacity` or `sse_over_capacity`, and counts it in the metrics. A truncated upstream body, shorter than its `Content-Length`, gets `502` with outcome `stream_error`.

`WriteTimeout` is derived in code (`mcpWriteTimeout`): read timeout (10 s) + team-token exchange (10 s) + 2 x `UPSTREAM_TIMEOUT` (headers, then body) + 5 s margin. With the defaults that is 145 s.

## Metrics and alerts

Prometheus scrapes `/metrics` on port 9090. That port has no ingress, so the public host does not serve `/metrics`. No label carries a user identifier.

| Metric | Labels | What it shows |
|---|---|---|
| `fleet_gateway_store_up` | | 1 if the last session-store ping (each `/ready` probe) succeeded, 0 if not. `/ready` does not fail on it (#2893). Alert: `FleetGatewayStoreDown` |
| `fleet_gateway_http_requests_total` | `code`, `reason` | All responses except `/health` and `/ready`. `reason` is empty except on deliberate 503s and 429s: `disabled` (kill switch), `route_disabled` (`GATEWAY_DISABLED_ROUTES`), `cap` (in-flight or SSE limit), `user_cap` (per-user in-flight limit, 429), `user_sse_cap` (per-user SSE limit, 429), `store_full` (store quota reached), `refresh_in_flight` (concurrent refresh of the same token). The 5xx alert counts only `reason=""` |
| `fleet_gateway_risk_decisions_total` | `route`, `tool`, `risk`, `caller_kind`, `decision` | Tool-risk checks at `tools/call`. `decision` is `allow` or `would_deny`; `would_deny` is refused only with `RISK_ENFORCEMENT=enforce`. `tool` as above |
| `fleet_gateway_mcp_requests_total` | `route`, `outcome`, `decision`, `reason`, `tool` | MCP calls. `reason` is set on `deny` only; `tool` is the called tool if on the route list, else `other`. `outcome` matches the `audit mcp` log line, for example `ok`, `upstream_token_error`, `store_error` or `upstream_502` |
| `fleet_gateway_mcp_request_duration_seconds` | `route`, `kind` | End-to-end MCP request time. `sse` counts until the stream ends; `json` covers all other responses, including gateway errors |
| `fleet_gateway_texas_request_duration_seconds` | `outcome` | OBO and M2M token requests to Texas, including reading and decoding the response. `ok` or `error` |
| `fleet_gateway_session_postgres_duration_seconds` | `operation` | Postgres session-store latency by operation, including pool waits and transactions |
| `fleet_gateway_disabled` | none | 1 when `GATEWAY_DISABLED` is on, 0 otherwise |
| `fleet_gateway_route_enabled` | `route` | 1 for an enabled route unless `GATEWAY_DISABLED_ROUTES` disables it, 0 otherwise. Check the global switch separately |
| `fleet_gateway_audit_events_total` | `outcome` | Gateway audit events, regardless of log level. Upstream HTTP status outcomes are grouped as `upstream_status` |
| `fleet_gateway_mcp_session_bind_failures_total` | `reason` | Upstream `Mcp-Session-Id` values the gateway could not bind to the caller and removed from the reply: `store_error`, `owned_by_other`, `user_cap` (`MCP_SESSION_USER_CAP`) or `id_too_long` |
| `fleet_gateway_routes_loaded` | none | Routes in the current table |
| `fleet_gateway_route_sync_failures_total` | none | fleet-control snapshots not applied |
| `fleet_gateway_rate_limited_total` | `oauth_endpoint` | Requests rejected with `429` by the in-memory rate limiter on `authorize`, `token`, `revoke`, or `register` |

Useful panels in Grafana:

- MCP latency per route, excluding streams: `histogram_quantile(0.95, sum by (le, route) (rate(fleet_gateway_mcp_request_duration_seconds_bucket{kind="json"}[5m])))`
- Texas latency by outcome: `histogram_quantile(0.95, sum by (le, outcome) (rate(fleet_gateway_texas_request_duration_seconds_bucket[5m])))`
- Postgres latency by operation: `histogram_quantile(0.95, sum by (le, operation) (rate(fleet_gateway_session_postgres_duration_seconds_bucket[5m])))`
- Failures per route: `sum by (route, outcome) (rate(fleet_gateway_mcp_requests_total{outcome!="ok"}[5m]))`

Alerts are in `.nais/app.yaml` and go to `#github-copilot-alerts`: no ready pods, more than 2 restarts in 15 minutes, more than 10 % 5xx (only with over 20 requests in 5 minutes), and more than 5 `upstream_token_error` in 10 minutes. An idle SSE stream that ends in `stream_error` does not trigger them, since its status 200 has already been sent. The alert series start at zero at startup, so the first burst counts. To test in dev, stop the app with `nais app stop fleet-gateway -t copilot -e dev-gcp` (it asks for confirmation in an interactive terminal) and restore it with `nais app set replicas fleet-gateway --min 1 --max 1 -t copilot -e dev-gcp`. `FleetGatewayNoReadyPods` fires after 2 minutes; in the 2026-11-18 drill it reached Slack after about 3.5 minutes (an upper bound). The team's alert channel in Nais Console is also `#github-copilot-alerts`, in both dev and prod (confirmed 2026-11-18). See the [runbook](docs/runbook.md).

## Audit record

Every request to an MCP route logs one JSON line with `msg` `audit mcp` in the OpenID AuthZEN Access Evaluation shape (owner decision 2026-11-18, #2342):

```json
{"msg":"audit mcp",
 "subject":{"type":"user","id":"<user key>","properties":{"client_id":"<oauth client>","actor":{"type":"oauth_client","id":"<oauth client>"},"issuer":"fleet-gateway","assurance":"session"}},
 "action":{"name":"tools/call","properties":{"tool":"search"}},
 "resource":{"type":"mcp_route","id":"copilot/onboarding","properties":{"backend":"prod-gcp:copilot:mcp-onboarding"}},
 "context":{"request_id":"<26 chars>","http_method":"POST","scan_incomplete":false,"header_mismatch":false,"protocol_version":"2026-07-28","mcp_headers":{"method":true,"name":true},"outcome":"ok","duration_ms":12},
 "decision":{"decision":true,"context":{"reason":"listed"}}}
```

`decision.decision` is `true` only when the gateway's own checks let the request through; `context.outcome` says what happened after that (for example `upstream_error`). `decision.context.reason` is the tool policy reason (`listed`, `pass_all`, `not_tools_call`, `not_listed`, `ambiguous`, `extension_not_enabled`) or, for a request stopped earlier, the outcome (`unauthorized`, `disabled`, `bad_request`, ...). `context.scan_incomplete` is `true` when the body scan stopped before the end. `context.protocol_version` is the `MCP-Protocol-Version` header (capped at 32 bytes, `""` if absent) and `context.mcp_headers` says whether `Mcp-Method` and `Mcp-Name` were sent: evidence of which MCP revision clients use before the gateway enforces 2026-07-28. `subject.id` is the user the call is made for, as a user key: an HMAC of the NAVident under `LOCKOUT_KEY`, since every team can read the logs (#3681). `audit login`, `audit refresh`, `audit probe` and `audit lockout` have the same key in `user_key`. The [runbook](docs/runbook.md#find-the-person-behind-a-user-key) shows how to match a key to a person. Without `LOCKOUT_KEY` the key comes from `RT_KEYS`, or is random per process when neither is set, and `user-key` cannot reproduce it. `subject.properties.actor` is the agent or client acting for them, `issuer` is who vouched for the identity and `assurance` how (#2582). Today the issuer is always the gateway's own session and the actor is always the OAuth client, so `actor.id` equals `client_id`. `client_id` stays for existing queries. Both come from the validated session; the gateway never reads an actor from a request header. A request without a valid token has no `subject`: AuthZEN 1.0 requires `subject.id`, and there is no identity to put there. Tool arguments and tokens are never logged.

### agentgateway field names (transition)

Owner decision 2026-11-24: the record also carries agentgateway's access-log names as flat keys, with the same values. Both sets are written until **2027-01-31**; after that the AuthZEN fields marked below may be removed. Move queries to the new names now.

| AuthZEN field (old) | agentgateway name (new) |
| --- | --- |
| `subject.id` | `jwt.sub` (absent without a session, like `subject`) |
| `action.name` | `mcp.method.name` |
| `action.properties.tool` | `gen_ai.tool.name` (`mcp.tool.name` in agentgateway CEL) |
| `resource.id` | `route` |
| `context.request_id` | `request.id` |
| `context.http_method` | `http.method` |

The names come from agentgateway's access log (`crates/agentgateway/src/telemetry/log.rs`). The other fields have no agentgateway counterpart and stay as they are: `subject.properties.*`, `resource.properties.backend`, `context.outcome`, `context.duration_ms`, `context.scan_incomplete`, `context.header_mismatch`, `context.protocol_version`, `context.mcp_headers` and `decision`. The record has no HTTP status, so there is no `http.status`. Loki's `json` parser turns dots into underscores: query `jwt_sub`, `mcp_method_name`, `gen_ai_tool_name`. See the [runbook](docs/runbook.md) for queries.

The flat fields of earlier versions (`navident`, `route`, `method`, `tool`, `decision_reason`, `outcome`) are gone; no dashboard or alert in this repository read them.

## Agent ingress

The agent path (#3768) is separate from the person path. `/mcp/...` takes no agent call: it drops every `Fleet-Actor-Token`, `Fleet-Actor-Binding`, `Fleet-Agent-Assertion`, `X-Fleet-Run-Id` and `X-Fleet-Lease-Id` header and never reads them. `/agent/v1/mcp/...` takes no person token. Each step fails closed, and every answer is a `metav1.Status` with `Cache-Control: no-store`:

1. `Authorization` is the runtime's Entra app token, sent once. Texas introspects it; the gateway checks `active`, `iss` = `AZURE_OPENID_CONFIG_ISSUER`, `aud` = `AZURE_APP_CLIENT_ID`, `idtyp=app`, `azp` in `AGENT_INGRESS_CLIENT_IDS`, `exp` and `nbf`. Otherwise 401. Texas down: 503.
2. Only then the route: it exists (404; 503 while the route table is not loaded) and is not disabled (`GATEWAY_DISABLED`, `GATEWAY_DISABLED_ROUTES`, revoked; 503).
3. `Fleet-Actor-Binding` is sent once, as `none` or `cnf-verified` (phase 1 always sends `none`). Otherwise 400.
4. `Fleet-Actor-Token` is the kjøring's Substrate actor JWT, sent once. Its signature is checked against `ACTOR_JWT_ISSUER`'s key set, then `iss`, `aud` exactly `ACTOR_JWT_AUDIENCE`, `exp`/`nbf` and `sub` (`actor/fleet-<team>/r-<runUID>`). A token for the Vertex proxy has another `aud` and gets 401. Key set outage: 503. Team and run come only from this token.
5. `X-Fleet-Run-Id` and `X-Fleet-Lease-Id` are each sent once, as lowercase UUIDs (otherwise 400). The egress proxy sets them from trusted context and strips any copy from the harness (harness contract v1 §1); the gateway reads them only after step 1. `X-Fleet-Run-Id` must equal the token's run (otherwise 401, also for an older job-attempt token).
6. fleet-control's lease lookup for exactly that pair (`run_uid`, `lease_id`), with the gateway's own app token and `Fleet-Capabilities: approval=v1` (2 s timeout, no cache). An answer without `policyVersion` 1 gives no grants; a grant whose `approval` is not `None` (missing and unknown count as `Required`) is dropped until the gateway runs the approval flow, so its calls are 403. A 404 with `no-store` is 403: the pair is unknown, ended (after a 410 to the worker), under a kill switch, or its profile or binding is gone. `lease_ttl_seconds: 0`, or an answer that arrives after its own TTL (counted from send), is 403. Any other failure, an answer for another run, lease or team, trailing data, or a grant with `max_risk` other than `read`, is 503.
7. A profile with principal `Autonomous` is 403 `McpNotAllowed`. A route without a grant in the profile generation the agentøkt was created under is 403.
8. The gateway drops `Authorization` and the agent headers. Without `AGENT_ASSERTION_KMS_KEYS` the call stops here with 403 `McpUnavailable`, and nothing goes upstream.
9. The person's token (#3745): fetched from fleet-control (`/internal/v1/runtime/orderertokens`) with the gateway's own app token, for the pair from steps 4 and 5; fleet-control serves it only while the stored `oid` is the agentøkt's person. It is cached in memory by team and run, and served only for the lease ID it was fetched under, for at most 60 s and never past its expiry. A lease 404, an expired lease or another lease ID drops it, and a fetch still in flight then caches nothing. The answer must be `no-store`, carry this call's run and lease ID, and the token's `oid` must equal `orderer_oid`; otherwise, and when fleet-control answers 404 or 410, 403 `McpUnavailable`. Right before the OBO the gateway checks again that at least 2 minutes are left; otherwise 403 `McpUnavailable`. Other failures: 503.
10. The proxy runs as for a person, with the agent checks from #3734 and the grant's tools ANDed with the route's allowlist. The upstream token is a Texas OBO of the person's token to the route's target. Just before the call leaves, the gateway signs `Fleet-Agent-Assertion` (below) and checks the lease's TTL once more. A signing error is 503 and nothing goes upstream.

### Fleet-Agent-Assertion

An ES256 JWT, per call (mcp-pilot-design part 12). Header: `alg` `ES256`, `kid` (RFC 7638 thumbprint), `typ` `fleet-agent+jwt`. Claims: `iss` (`BASE_URL`), `aud` (the route's upstream URL in canonical form: lower-case scheme and host, no trailing slash, query or fragment; for `upstream_url: http://mcp.team-a/mcp/` the MCP server expects exactly `http://mcp.team-a/mcp`), `iat`, `nbf`, `exp` (60 s after `iat`), `jti`, `session` (agentøkt uid), `run` (kjøring uid), `profile` (`<namespace>/<name>`), `profile_uid`, `principal`, `team`, `tool` (only for `tools/call`) and `ath` (base64url SHA-256 of the OBO token sent with it). The public keys are at `GET /.well-known/jwks.json`.

`AGENT_ASSERTION_KMS_KEYS` lists Cloud KMS key versions (`EC_SIGN_P256_SHA256`), comma separated. The first signs; all are published. Rotate by adding the new version last, moving it first an hour later, and removing the old one an hour after its last use. Remove a leaked key at once. Startup stops if the variable is set without the agent ingress or `NAIS_TOKEN_EXCHANGE_ENDPOINT`, or if a public key cannot be read. The pod's Workload Identity service account needs `roles/cloudkms.signerVerifier` on those key versions; KMS is called over REST with a token from the GKE metadata server.

Every 503 carries `Retry-After`. The proxy passes these answers on unchanged. An MCP server's own `Retry-After` reaches the caller on both paths.

`ACTOR_JWT_AUDIENCE` is the gateway's own audience per environment. Startup refuses it when it equals `FLEET_CONTROL_AUDIENCE` or `AZURE_APP_CLIENT_ID`, and refuses `AGENT_INGRESS_CLIENT_IDS` that lists the gateway itself. fleet-control must run with `FLEET_LEASE_LOOKUP=on`.

## Security

MCP request metadata headers: `Mcp-Name` and `Mcp-Method` may appear once and hold at most 1024 bytes; `Mcp-Param-*` is capped at 32 headers of 4096 bytes each. A value in any `Mcp-*` header with a byte in 0x80–0xFF (obs-text) is rejected. These requests get `400` before any token exchange. The server sets `MaxHeaderBytes` to 192 KiB, enough for every `Mcp-Param-*` at its cap plus a bearer token. The gateway never decides anything on these headers; the JSON-RPC body is the truth. The `audit mcp` record sets `context.header_mismatch: true` when `Mcp-Method` or (for `tools/call`) `Mcp-Name` disagrees with the body.

The audit record logs `action.name` and `action.properties.tool` as they are when they are short visible ASCII. Anything else (spaces, control characters, invisible characters such as U+200B) is logged Go-quoted and escaped, for example `"whoami "`, so a denied name never reads as a listed tool.

Accepted risk (owner decision 2026-11-17): consent is remembered for 30 days and loopback redirect URIs accept any port. Another process on the developer's machine can start a login as an allowlisted public client and get a token without a click, through browser SSO and the remembered consent. PKCE does not help, because the attacker starts the flow. This is the same threat model as public-client logins in the az and gh CLIs. Mitigations: tokens are scoped to fleet-gateway, access tokens are capped at 12 hours and sessions at 7 days, and tokens can be revoked.

DCR clients must register `grant_types` as `[authorization_code]` (the default) or `[authorization_code, refresh_token]`. Only the latter get a gateway refresh token.

### Rate limits

Each unauthenticated endpoint, `/authorize`, `/token`, `/revoke`, and `/register`, has its own in-memory rate limiter. By default each limiter allows 30 requests per minute per IP via `RATE_LIMIT_REQUESTS`, 300 requests per minute globally via `RATE_LIMIT_GLOBAL_REQUESTS`, and up to 4096 IP buckets via `RATE_LIMIT_MAP_CAP`. Traffic to one endpoint cannot exhaust another endpoint's budget. When the IP table stays full after sweeping expired windows, a new IP evicts the bucket with the earliest reset time instead of failing closed, while the global ceiling still applies.

### Client IP

The rate-limit key is the last valid IP in `X-Forwarded-For`, which the Nais ingress appends, falling back to `RemoteAddr` when absent or unparseable. Earlier client-supplied entries are ignored. This is only safe because the pod is reachable only through the ingress, and is not yet verified on an external host (#2360).

## Development

```bash
mise run install  # Download Go modules
mise run lint     # Run golangci-lint
mise run test     # Run tests with -race
mise run check    # Run fmt, vet, staticcheck, lint, test
mise run build    # Build binary to bin/fleet-gateway
```

A field the gateway will require from fleet-control ships in fleet-control first, in a separate, earlier release (expand, then contract). The gateway starts requiring it only after that release is out. In #3848 the gateway was ready first: without `policyVersion` from fleet-control (0), every agent call would have been 403 (`agent_ingress.go`).

## References

- [MCP gateway plan](https://github.com/navikt/copilot/issues/2351)
