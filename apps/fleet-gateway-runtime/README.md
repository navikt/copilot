# fleet-gateway-runtime

Runtime app (#2686, step 1.6) with `internal/vertexproxy`, the ADR-0002 Vertex model proxy (#3369). `main` serves `/health` and `/ready` and runs no jobs. With `FLEET_VERTEX_PROXY=on` it also serves the proxy, in `dev-gcp` only. The dev manifest is `.nais/app.yaml` with `RUNTIME_ENABLED=false`; there is no ingress and no prod manifest. Startup fails if `RUNTIME_ENABLED` is anything but unset, empty or `false`. With `FLEET_VERTEX_PROXY=on` it also fails outside `dev-gcp`, or without `FLEET_VERTEX_PRICE_INPUT_MICRO_USD`, `FLEET_VERTEX_PRICE_OUTPUT_MICRO_USD` (micro-USD per million tokens) and `FLEET_VERTEX_ROLE`. `internal/runtimecfg` lives in the fleet-control module and cannot be imported here; the worker PR decides how to share it. Deploys to dev only (`.github/workflows/fleet-gateway-runtime.yaml`).

Run the tests with `mise run test` in this directory.

## Rules the code enforces

- Off unless `FLEET_VERTEX_PROXY=on`. Unset or empty is off; any other value fails startup (`ParseSwitch`).
- Wiring (`vertex.go`): Texas introspection (`entra_id`) checks the caller's token. Fleet-control's lease lookup (`GET /internal/v1/runtime/leases`, with the runtime's own Entra token) gives the grant, and the lease ID is compared in constant time, at admission and every 5 s. The lease ends locally at send time + `lease_ttl_seconds`: a late answer is refused, a revalidation may not run past the last confirmed expiry, and an open Vertex call is cancelled at that expiry. Each revalidation that succeeds, the one just before send included, resets the cancel time of every open call on that lease to the expiry it confirmed, earlier or later. Revalidation runs beside the timer, so a slow lookup cannot hold the cancel back. `New` refuses an `Authz` that does not implement `LeaseExpirer`. `command=cancel` refuses new calls. The pod's metadata token is traded for a 15-minute token for `fleet-gateway-runtime@copilot-dev-e17a`, refused if its lifetime is under 2 or over 16 minutes. Answers from Texas, fleet-control and Google are read whole, capped at 1 MiB, with no trailing data. At most 4 calls at a time; the fifth gets 503 before its body is read. A body has at most 2048 parts in `contents` and 64 in `systemInstruction`. Before decoding, a token pass counts the array elements that become structs (contents, parts, tools, declarations, stop sequences) and refuses the body above 4,432. Only bodies refused by this count, or by invalid JSON found during it, skip the decode; a body under the count is decoded before the remaining checks (part limits, roles, tools) can refuse it. Numbers stay as text in this pass, so values such as `1e400` inside `args` or `response` pass. JSON kept as raw bytes (`args`, `response`, `parameters`) is not counted. `TestPeakMemoryFourMaxCalls` runs 4 concurrent calls with 4 MiB bodies and 8 MiB replies. Peak RSS of the test process, fake upstream and recorder included, was 187-213 MiB for accepted bodies and 82-87 MiB for refused ones (66-70 MiB before the calls), under the 256 MiB pod limit and `GOMEMLIMIT` 230 MiB. These numbers hold for the tested shapes only. The ledger is `MemLedger` (one replica); the audit record is one JSON line on stdout, and a failed write stops the call.
- Function calling in dev (owner, 7 Dec): `tools` may hold `functionDeclarations` only; parts may hold `functionCall` (model turns), `functionResponse` (user turns), `thought` and `thoughtSignature` (model turns). One payload per part. The signature must decode as base64 (standard or URL, padded or not), so re-marshalling cannot change it, and it is forwarded as the original string; and the response goes to the agent as Vertex sent it. Google Search, retrieval, code execution, URL context, `toolConfig`, `cachedContent`, inline and file data stay refused. `systemInstruction` has no role and plain text only.
- Thinking: `thinkingLevel` LOW, MEDIUM or HIGH. `thinkingBudget` in any spelling, and `thinking_level`, are refused with 400 (Vertex refuses budget and level together).
- Call deadline up to 15 minutes (`MaxCallDeadline`), since HIGH thinking can take minutes before the first token, and never past the caller's token expiry. The server write timeout is 2 minutes longer, which covers token checks, lookups, the body read, reservation, settlement and the reply.
- `generateContent` only, on `POST /v1/models/gemini-4-neon:generateContent`. Streaming, `countTokens`, encoded paths, query strings and `Content-Encoding` are refused.
- One model: Gemini 4 Neon. Carbon is not allowed until price, EU entitlement and abuse terms are pinned (ADR-0002, review F-14). Sol and Astra go through the Copilot API, never here.
- Project, host (`aiplatform.eu.rep.googleapis.com`), location `eu`, model ID (pinned const) and path are fixed. The agent chooses none of them.
- Budget: reserve an upper bound before each call (body bytes as input tokens, clamped `maxOutputTokens` as output, thinking included), settle from the final usage, refund the unspent part. Overrun refunds nothing and is recorded. Ambiguous outcomes (5xx, transport error, missing usage, lease lost) keep the whole hold. Refusals before a charge can exist (400, 401, 403, 429, token failure) release it.
- Team cap starts at 50 USD per month. A team can raise it with a logged reason (who, when, old, new). Above the platform ceiling (150 USD) the change is refused here; that needs platform approval.
- 401 for an unverified or unknown profile, 403 for a known profile without access (also model and cap denials, same body). Lookup outage is 503. Upstream 401/403 become 502 `model_auth`.
- The abuse log (`AuditRecord`) holds metadata only. It has no field for prompt, response, thought text, tool data, headers or tokens. The `admitted` row is written before dispatch; if that fails, nothing is sent.

## Trust boundary

| Input | Controlled by | Fails closed by |
|---|---|---|
| Bearer token | caller (untrusted) | `Verifier` checks signature; then exact issuer, exactly one audience equal to ours, `idtyp=app`, app role, `exp`/`nbf` with no skew. Anything else is 401 |
| `azp` claim | Entra, after verification | Only source of the profile. Never a caller-supplied client ID |
| `X-Fleet-Job-Id`, `X-Fleet-Lease-Id` | caller | Claims only. `Authz.Authorize` must match the lease to the active attempt (an old attempt gets 403); the proxy compares it again. Team comes from the grant. A profile is checked before any model verdict |
| Path, query, method, headers | caller | Fixed regex on the decoded path, `RawPath` and query must be empty; the outbound request copies no caller header |
| Request body | agent, prompt injection | Closed structs, unknown fields rejected, one root value, text and function parts only (rules above), role enum, `candidateCount` 1, `maxOutputTokens` clamped, `labels` forced to the team; the body is re-marshalled, never forwarded |
| Replay | anyone holding a token | Audience and issuer pinned, short `exp`. Call IDs are server-made and unique in the ledger, so a call can be settled once. A replayed request is a new call with its own reservation |
| Concurrent calls | any | `MemLedger` reserves under one lock; the Postgres ledger must use `SELECT ... FOR UPDATE` per team and UTC month. Settlement uses the stored month |
| Lease, cancel, kill switch | fleet-control | Checked at admission and every `RevalidateEvery` (5 s in `main`) while a call is open; a change cancels the outbound context. Only answers with `Cache-Control: no-store` (the lookup handler) are identity verdicts: 401 is an unknown profile, 404 no access. A 401 from the auth guard, a bare 404 and anything else is 503 |
| Vertex response and `usageMetadata` | Google (untrusted) | `totalTokenCount` is required and must reconcile with prompt, candidates and thoughts; anything else keeps the hold. Only 400, 401, 403, 404 and 429 release a hold; response size capped; upstream error text never reaches the agent or the log |
| Google token | `TokenSource` | Added at the outbound call only; the sandbox never sees it |
| Price and config | platform | Missing price, wrong project, off switch: `New` fails |

## IAM (dev, by hand)

Custom role `fleetGatewayRuntimePredict` (`aiplatform.endpoints.predict` only) on service account `fleet-gateway-runtime@copilot-dev-e17a`. The Nais app's own Google service account has `roles/iam.serviceAccountTokenCreator` on that one service account and nothing else. No prod grants.

## Not built yet

Shared Postgres ledger, audit table, evidence checks for cache and request-response logging (F-11), streaming, ingress. Each is a later step in #3369.
