# fleet-gateway-runtime

Runtime app (#2686, step 1.6) with `internal/vertexproxy`, the ADR-0002 Vertex model proxy (#3369). `main` serves `/health` and `/ready` only and runs no jobs. The dev manifest is `.nais/app.yaml` with `RUNTIME_ENABLED=false`; there is no ingress and no prod manifest. Startup fails if `RUNTIME_ENABLED` is anything but unset, empty or `false`, or if `FLEET_VERTEX_PROXY` is set to `on` (the verifier, lease lookup and token source are not wired in yet). `internal/runtimecfg` lives in the fleet-control module and cannot be imported here; the worker PR decides how to share it. Deploys to dev only (`.github/workflows/fleet-gateway-runtime.yaml`).

Run the tests with `mise run test` in this directory.

## Rules the code enforces

- Off unless `FLEET_VERTEX_PROXY=on`. Unset or empty is off; any other value fails startup (`ParseSwitch`).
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
| Request body | agent, prompt injection | Closed structs, unknown fields rejected, one root value, text parts only, role enum, `candidateCount` 1, `maxOutputTokens` clamped, `labels` forced to the team; the body is re-marshalled, never forwarded |
| Replay | anyone holding a token | Audience and issuer pinned, short `exp`. Call IDs are server-made and unique in the ledger, so a call can be settled once. A replayed request is a new call with its own reservation |
| Concurrent calls | any | `MemLedger` reserves under one lock; the Postgres ledger must use `SELECT ... FOR UPDATE` per team and UTC month. Settlement uses the stored month |
| Lease, cancel, kill switch | fleet-control | Checked at admission and every `RevalidateEvery` (at most 10 s) while a call is open; a change cancels the outbound context |
| Vertex response and `usageMetadata` | Google (untrusted) | `totalTokenCount` is required and must reconcile with prompt, candidates and thoughts; anything else keeps the hold. Only 400, 401, 403, 404 and 429 release a hold; response size capped; upstream error text never reaches the agent or the log |
| Google token | `TokenSource` | Added at the outbound call only; the sandbox never sees it |
| Price and config | platform | Missing price, wrong project, off switch: `New` fails |

## IAM (documented, not changed here)

Use a custom role with `aiplatform.endpoints.predict` only, conditioned to EU Gemini 4 publisher models, instead of `roles/aiplatform.user` (review F-10). The role, the service account and the cache and logging evidence checks (F-11) are infra work for the later steps.

## Not in this PR

Shared Postgres ledger, Entra verifier, lease lookup client, token source, evidence checks for cache and request-response logging, function calling, streaming. Each is a later step in #3369.
