# fleet-gateway-runtime

Runtime app (#2686, step 1.6) with `internal/vertexproxy`, the ADR-0002 Vertex model proxy (#3369). `main` serves `/health` and `/ready` and runs no kjøringer. With `FLEET_VERTEX_PROXY=on` it also serves the proxy, in `dev-gcp` only. The dev manifest is `.nais/app.yaml` with `RUNTIME_ENABLED=false`; there is no ingress and no prod manifest. Startup fails if `RUNTIME_ENABLED` is anything but unset, empty or `false`. With `FLEET_VERTEX_PROXY=on` it also fails outside `dev-gcp`, or without `FLEET_VERTEX_PRICE_INPUT_MICRO_USD`, `FLEET_VERTEX_PRICE_OUTPUT_MICRO_USD` (micro-USD per million tokens), `ACTOR_JWT_ISSUER` and `ACTOR_JWT_AUDIENCE`, or when the issuer's discovery document or key set cannot be read. `internal/runtimecfg` lives in the fleet-control module and cannot be imported here; the worker PR decides how to share it. Deploys to dev only (`.github/workflows/fleet-gateway-runtime.yaml`).

Run the tests with `mise run test` in this directory.

## Rules the code enforces

- Off unless `FLEET_VERTEX_PROXY=on`. Unset or empty is off; any other value fails startup (`ParseSwitch`).
- Callers authenticate with a Substrate actor JWT only, which `atenet-egress` injects (design ch. 1, #3575). There is no Texas or Entra path for callers and no fallback. The shared verifier (`lib/actorjwt`) pins `ACTOR_JWT_ISSUER` (`https://<host>`), reads its discovery document and key set at startup, accepts ES256 and RS256 only (checked before any key lookup), reads header and claims by exact member name, refetches the key set at most once a minute for an unknown `kid` (also after the TTL), and uses cached keys for 10 minutes after the last good fetch; after that a failed refetch is 503, retried at most every 5 s. A fetch runs detached from the caller with a 10 s timeout, one at a time, and cached keys keep verifying while it runs. The proxy then requires exact `iss`, `aud` equal to `ACTOR_JWT_AUDIENCE` and nothing else, `exp` and `nbf` within 60 s, and `sub` = `actor/fleet-<team>/r-<runUID>`: exactly three segments, the team a namespace name and the run uid a lowercase UUID. The old job form `j-<job>-<attempt>` is refused.
- Wiring (`vertex.go`): fleet-control's lease lookup (`GET /internal/v1/runtime/leases?run_uid=`, with the runtime's own Entra token) gives the grant for exactly that kjøring, at admission and every 5 s. A kjøring has one lease, so the run names it; the lease ID and session uid come from fleet-control's answer, never from the token or the caller. The lease ends locally at send time + `lease_ttl_seconds`: a late answer is refused, a revalidation may not run past the last confirmed expiry, and an open Vertex call is cancelled at that expiry. Lookups for one kjøring run one at a time, and each publishes its verdict to `vertexproxy.Leases`, the only place a lease end is written. Admission, the check just before send and the periodic check all go through it. A confirmed end, earlier or later, wakes every open call on that lease. A different lease ID (a lease_id mismatch), a 404 from the lookup handler, `lease_ttl_seconds: 0` or a late answer ends the lease generation (full table on `Leases` in `internal/vertexproxy/lease.go`), and every call admitted on it stops; an outage or malformed answer refuses only a call being admitted; an open call keeps running to the last confirmed lease end, since only a verdict stops it. Fleet-control is asked again right before the request is sent and before a result is returned, so a revoke inside the 5 s poll window still withholds the result (the hold stays). Revalidation runs beside the timer, so a slow lookup cannot hold the cancel back. A grant without a lease generation is refused. The pod's metadata token is traded for a 15-minute token for `fleet-gateway-runtime@copilot-dev-e17a`, refused if its lifetime is under 2 or over 16 minutes. Answers from Texas, fleet-control, the issuer and Google are read whole, capped at 1 MiB, with no trailing data. At most 4 calls at a time; the fifth gets 503 before its body is read. One kjøring has at most 2 open calls; the third gets 429. A caller that drops the connection does not cut the call: it runs to its deadline and settles the real cost instead of keeping the whole hold. A body is at most 1 MiB, since the hold counts one input token per body byte. A body has at most 2048 parts in `contents` and 64 in `systemInstruction`. Before decoding, a token pass counts the array elements that become structs (contents, parts, tools, declarations, stop sequences) and refuses the body above 4,432. Only bodies refused by this count, or by invalid JSON found during it, skip the decode; a body under the count is decoded before the remaining checks (part limits, roles, tools) can refuse it. Numbers stay as text in this pass, so values such as `1e400` inside `args` or `response` pass. JSON kept as raw bytes (`args`, `response`, `parameters`) is not counted. `TestPeakMemoryFourMaxCalls` runs 4 concurrent calls with 1 MiB bodies and 8 MiB replies. Measured before the body cap fell from 4 MiB to 1 MiB, peak RSS of the test process, fake upstream and recorder included, was 187-213 MiB for accepted bodies and 82-87 MiB for refused ones (66-70 MiB before the calls), under the 256 MiB pod limit and `GOMEMLIMIT` 230 MiB. These numbers hold for the tested shapes only. Each call first reserves against the kjøring's ledger in fleet-control (`POST /internal/v1/runtime/leases/budget` with `run_uid`, `lease_id`, `op`, `reservation_id` and `amount_micro_usd`, runtime Entra token); without a 200 there is no call. Settle and release are retried up to 3 times with the same reservation ID; a call with an ambiguous outcome is settled at the full hold. The team's monthly cap is still `MemLedger` (one replica, lost on restart); the audit record is one JSON line on stdout, and a failed write stops the call.
- Function calling in dev (owner, 7 Dec): `tools` may hold `functionDeclarations` only; parts may hold `functionCall` (model turns), `functionResponse` (user turns), `thought` and `thoughtSignature` (model turns). One payload per part. The signature must decode as base64 (standard or URL, padded or not), so re-marshalling cannot change it, and it is forwarded as the original string; and the response goes to the agent as Vertex sent it. Google Search, retrieval, code execution, URL context, `toolConfig`, `cachedContent`, inline and file data stay refused. `systemInstruction` has no role and plain text only.
- Thinking: `thinkingLevel` LOW, MEDIUM or HIGH. `thinkingBudget` in any spelling, and `thinking_level`, are refused with 400 (Vertex refuses budget and level together).
- Call deadline up to 15 minutes (`MaxCallDeadline`), since HIGH thinking can take minutes before the first token, and never past the caller's token expiry. The server write timeout is 2 minutes longer, which covers token checks, lookups, the body read, reservation, settlement and the reply.
- `generateContent` only, on `POST /v1/models/gemini-4-neon:generateContent`. Streaming, `countTokens`, encoded paths, query strings and `Content-Encoding` are refused.
- One model: Gemini 4 Neon. Carbon is not allowed until price, EU entitlement and abuse terms are pinned (ADR-0002, review F-14). Sol and Astra go through the Copilot API, never here.
- Project, host (`aiplatform.eu.rep.googleapis.com`), location `eu`, model ID (pinned const) and path are fixed. The agent chooses none of them.
- Budget: reserve an upper bound before each call (body bytes as input tokens, clamped `maxOutputTokens` as output, thinking included), settle from the final usage, refund the unspent part. Overrun refunds nothing and is recorded. Ambiguous outcomes after dispatch (5xx, transport error, missing usage) keep the whole hold. A lost lease settles the actual cost when usage is known and keeps the whole hold only when it is not. If the reservation itself gets no clear answer (5xx, transport error), Vertex is not called: the proxy answers 503 and sends a best-effort release with the same reservation ID, since fleet-control may have committed it. Refusals before a charge can exist (400, 401, 403, 429, token failure) release it.
- A kjøring's spend is capped at 5 USD, and an agentøkt's at 25 USD, in fleet-control. Over it the proxy answers 403. The cap blocks new reservations only. A settle above its hold is charged in full, so spend can pass the cap by the overruns of the calls already admitted (at most 2 open per kjøring). Startup fails unless the largest possible hold (body cap plus the proxy's own additions, and `maxOutputTokens`, at the configured prices) is below the cap.
- Team cap starts at 50 USD per month. A team can raise it with a logged reason (who, when, old, new). Above the platform ceiling (150 USD) the change is refused here; that needs platform approval.
- 401 for a token that fails any check above, 403 for a valid token whose kjøring has no live lease (also model and cap denials, same body). Issuer or lookup outage is 503. Upstream 401/403 become 502 `model_auth`.
- The abuse log (`AuditRecord`) holds metadata only. It has no field for prompt, response, thought text, tool data, headers or tokens. The `admitted` row is written before dispatch; if that fails, nothing is sent.

## Trust boundary

| Input | Controlled by | Fails closed by |
|---|---|---|
| Bearer token | `atenet-egress` mints it; the caller can send anything | `actorjwt.Verifier`: ES256/RS256 signature by a key from the pinned issuer's key set; `none`, `HS*` and every other `alg` fail. Then exact `iss`, `aud` exactly `[ACTOR_JWT_AUDIENCE]`, `exp`/`nbf` with 60 s skew, strict `sub`. Anything else is 401 |
| Issuer URL, audience | platform config (`ACTOR_JWT_ISSUER`, `ACTOR_JWT_AUDIENCE`) | Required, `https://<host>` only; the discovery document must name the same issuer and a `jwks_uri` on the same host, or startup stops |
| Discovery document, key set | Substrate's ate-idp-server | Read at startup; an empty or non-ES256/RS256 set stops startup. Unknown `kid`: one refetch per minute, then 401. Keys older than 10 minutes with the issuer down: 503 |
| `sub` (team, run) | Substrate, after verification | Only source of the run. fleet-control answers 404 for an unknown run or no live lease; the proxy compares run and team in the answer again. A malformed `sub` is 401 before any model verdict |
| Lease ID, session uid | fleet-control's lease answer | Never from the token or the caller; not a UUID: 503 |
| Clock | pod | `exp`/`nbf` skew 60 s at admission; the outbound call still stops at `exp` |
| Path, query, method, headers | caller | Fixed regex on the decoded path, `RawPath` and query must be empty; the outbound request copies no caller header |
| Request body | agent, prompt injection | Closed structs, unknown fields rejected, one root value, text and function parts only (rules above), role enum, `candidateCount` 1, `maxOutputTokens` clamped, `labels` forced to the team; the body is re-marshalled, never forwarded |
| Replay | anyone holding a token | Audience and issuer pinned, short `exp`. Call IDs are server-made and unique in the ledger, so a call can be settled once. A replayed request is a new call with its own reservation |
| Concurrent calls | any | `MemLedger` reserves under one lock; the Postgres ledger must use `SELECT ... FOR UPDATE` per team and UTC month. Settlement uses the stored month |
| Lease, cancel, kill switch | fleet-control | Checked at admission and every `RevalidateEvery` (5 s in `main`) while a call is open; a change cancels the outbound context. Only answers with `Cache-Control: no-store` (the lookup handler) are verdicts: 404 is no live lease for that kjøring (403). A 401, a bare 404 and anything else is 503. The lease generation is kept per kjøring |
| Vertex response and `usageMetadata` | Google (untrusted) | `totalTokenCount` is required and must reconcile with prompt, candidates and thoughts; anything else keeps the hold. Only 400, 401, 403, 404 and 429 release a hold; response size capped; upstream error text never reaches the agent or the log |
| Google token | `TokenSource` | Added at the outbound call only; the sandbox never sees it |
| Price and config | platform | Missing price, wrong project, off switch: `New` fails |

## MCP proxy (#3747)

`internal/mcpproxy` is the agent's MCP path. Off unless `FLEET_MCP_PROXY=on`; unset or empty is off, any other value fails startup. With it on, startup also fails outside `dev-gcp`, without `ACTOR_JWT_ISSUER`, with `ACTOR_JWT_MCP_AUDIENCE` empty, padded with spaces or equal to `ACTOR_JWT_AUDIENCE`, with a `FLEET_GATEWAY_URL` that is neither exactly `http://fleet-gateway` (in-cluster, behind a Cilium policy) nor a bare `https://` origin (no path, query, fragment or userinfo), or when the issuer cannot be read. The manifest does not turn it on.

- The sandbox calls `GET|POST|DELETE /mcp/<namespace>/<name>` with its actor JWT in `Authorization`. Each segment is a DNS label; encoded paths are 404, any query is 400, other methods 405.
- The token must have `aud` exactly `[ACTOR_JWT_MCP_AUDIENCE]`, so a token for the Vertex proxy gets 401 here and the reverse. Otherwise the same checks as the Vertex proxy (`lib/actorjwt`).
- fleet-control's lease lookup admits the call (no lease: 403, outage: 503), is asked again right before the request leaves, and every 2.5 s while it is open, with no cached answer. A new lease generation, a lease end, token expiry, any failed revalidation, or no confirmed answer within 5 s (counted from when that lookup started; lookups start every 2.5 s on a fixed schedule) ends the call. Once the response streams, ending it also sets a past write deadline, so a client that stopped reading cannot hold it.
- The outbound request to `<FLEET_GATEWAY_URL>/agent/v1/mcp/<namespace>/<name>` has fresh headers only: `Authorization` with the runtime's own Entra token for `api://dev-gcp.copilot.fleet-gateway/.default`, `Fleet-Actor-Token` with the actor JWT byte for byte, `Fleet-Actor-Binding: none`, `X-Fleet-Run-Id` from the verified token and `X-Fleet-Lease-Id` from the lease answer (the sandbox's own copies are dropped), and from the sandbox only `Content-Type`, `Accept`, `Mcp-Session-Id`, `Mcp-Protocol-Version`, `Last-Event-Id`, `Mcp-Method`, `Mcp-Name` (a second copy of any of these, or of `Authorization`, is 400) and `Mcp-Param-*`. Never `Fleet-Agent-Assertion`, cookies or forwarding headers. The proxy never fetches a person's token.
- Own client: no redirects followed, no proxy from the environment, 10 s to response headers, no overall timeout. The response keeps its status and body; only `Content-Type`, `Cache-Control`, `Mcp-Session-Id`, `Mcp-Protocol-Version`, `Last-Event-Id` and `Retry-After` pass. The gateway's `metav1.Status` answers reach the sandbox unchanged.
- Calls end after 15 minutes or at the token's `exp`, whichever is first. A request body is at most 1 MiB, read within 10 s; GET and DELETE take none. At most 16 calls at a time; the 17th gets a `metav1.Status` 503 with `Retry-After: 5`. One SSE event is at most 10 MiB (fleet-gateway's cap on a whole non-SSE answer); SSE headers are flushed before the first event. An upstream read error, an oversized event or a failed write cuts the response instead of ending it cleanly, and the log line says `interrupted`.
- One JSON log line per call (slog's JSON handler): team, run, session, lease, route, method and status. Only validated values are logged; a rejected route is logged empty. No token, header or body.

## IAM (dev, by hand)

Custom role `fleetGatewayRuntimePredict` (`aiplatform.endpoints.predict` only) on service account `fleet-gateway-runtime@copilot-dev-e17a`. The Nais app's own Google service account has `roles/iam.serviceAccountTokenCreator` on that one service account and nothing else. No prod grants.

## Zero data retention: implicit caching off (owner step)

With `FLEET_VERTEX_PROXY=on`, startup reads `cacheConfig` for `copilot-dev-e17a` with the service account token and refuses to start unless `disableCache` is `true`. A read error, a non-200 answer, malformed JSON, a missing field or `false` all refuse. Until both steps below are done, the dev deploy fails closed. Egress to the global `aiplatform.googleapis.com` (cacheConfig is a project-wide resource without a location) is in `.nais/app.yaml`; model calls stay on the EU endpoint.

1. Turn caching off. This needs `aiplatform.cacheConfigs.update`; Google's page names `roles/aiplatform.admin`:

   ```sh
   gcloud auth print-access-token | sed 's/^/Authorization: Bearer /' |
     curl -sS -X PATCH --header @- \
       --header 'Content-Type: application/json' \
       --data '{"name":"projects/copilot-dev-e17a/cacheConfig","disableCache":true}' \
       https://aiplatform.googleapis.com/v1/projects/copilot-dev-e17a/cacheConfig
   ```

   Check it:

   ```sh
   gcloud auth print-access-token | sed 's/^/Authorization: Bearer /' |
     curl -sS --header @- \
       https://aiplatform.googleapis.com/v1/projects/copilot-dev-e17a/cacheConfig
   ```

   The token goes through a pipe, never into argv. `--header @-` needs curl 7.55 or newer.

   The answer must contain `"disableCache": true`.

2. Let `fleet-gateway-runtime@copilot-dev-e17a` read it: permission `aiplatform.cacheConfigs.get`. Add it to the custom role `fleetGatewayRuntimePredict`, which then holds `aiplatform.endpoints.predict` and `aiplatform.cacheConfigs.get`. The narrowest predefined role that holds it is `roles/aiplatform.viewer` (Agent Platform Viewer), which also grants read access to the rest of Vertex in the project.

Sources: [data governance, turn off caching](https://docs.cloud.google.com/vertex-ai/generative-ai/docs/data-governance), [access control](https://docs.cloud.google.com/vertex-ai/docs/general/access-control).

## Not built yet

Shared Postgres ledger for the team cap (before prod: `MemLedger` resets on every restart and rolling deploy), audit table, evidence checks for cache and request-response logging (F-11), streaming, ingress. Each is a later step in #3369.
