# mcp-dolly

MCP server for Dolly, Nav's test data tool (`dolly-fasade`, namespace `dolly`, `dev-gcp`). It runs in namespace `copilot` behind `fleet-gateway` and has no ingress.

`DELETE` calls, `fraidenter` and `importfrapdl` must never be used.

## Tools

Read tools call `dolly-fasade` with `GET` only. `pageSize` defaults to 20, max 50.

- `dolly_current_user`: `GET /api/v1/bruker/current`
- `dolly_list_groups`: the caller's groups (`GET /api/v1/bruker/current`, then `GET /api/v1/gruppe?brukerId=…&pageNo=&pageSize=`)
- `dolly_get_group`: `GET /api/v1/gruppe/{gruppeId}/page/{pageNo}?pageSize=`
- `dolly_search`: `kind: gruppe` calls `GET /api/v1/naviger/gruppe/fragment?fragment=`, `kind: bestilling` calls `GET /api/v1/naviger/bestilling/fragment?fragment=` (fragment 1 to 100 characters). Returns a list of `{id, navn}`, no paging.
- `dolly_get_order`: `GET /api/v1/dolly/bestilling/{bestillingId}`, summarised to `ferdig`, `stoppet`, `feil`, per-system statuses and an `errors` list of the `Feil:` lines.
- `dolly_list_group_orders`: reads `GET /api/v1/gruppe/{gruppeId}/page/{pageNo}?pageSize=` and returns the order ids (`bestillingId`) per ident. Dolly has no per-group order list and the page carries no status; call `dolly_get_order` for that. Paging is by persons.

Write tool (on the prod gateway route behind the server-enforced two-step confirmation below; ROS in copilot-intern#146):

- `dolly_create_order`: two-step. `create_order` stays as a deprecated alias with identical behaviour and the same confirmation binding (a token from one name works for the other, never for another tool); its description starts with a deprecation note. The first call returns a preview and a single-use `confirmationToken` (5 min, HMAC-bound to the user, the exact parameters and the issuing process, per-pod seen-set) and orders nothing; only a second call with the token orders and charges quota. `POST /api/v1/dolly/bestilling/gruppe/{gruppeId}` (`RsDollyBestillingRequest`). Dolly answers with the bare `bestillingId`, which the tool returns; the order runs asynchronously, so the agent polls `dolly_get_order`. Clients that declare form elicitation (MCP 2026-07-28) never see the token: the first call returns `input_required` with an `elicitation/create` form, the token travels in `requestState`, and the order is sent only when the retry carries `accept` with `confirm: true`. Those clients get no `confirmationToken` in `tools/list`, and a `confirmationToken` argument from them is refused. Clients without form elicitation get the two-step flow only when `MCP_DOLLY_CREATE_ORDER_TWO_STEP=true` (dev); otherwise (prod, default) `dolly_create_order` refuses them without issuing a token and names the supported clients. An unknown value fails startup, and startup logs the mode. Verifies group ownership (`opprettetAv.brukerId` against `/api/v1/bruker/current`), caps `antall` at 1 to 5, restricts `environments` to a subset of `q1`, `q2`, `q4`, enforces a per-user quota of 20 persons per rolling 24h in memory per pod keyed by hashed `NAVident`, and writes one audit log line per tool call (below).

  State store: production (and dev) runs `MCP_DOLLY_STORE=memory` (default) with 1 replica and a `Recreate` rollout (no overlapping pods, a deploy has a few seconds of downtime); used tokens and the rolling 24 h quota live in memory and reset on pod restart. `MCP_DOLLY_STORE=postgres` is an optional code path not deployed in Nais: with `MCP_DOLLY_DATABASE_URL` (or `PGURL`), it stores used tokens and a UTC-day quota in Postgres, creating tables at first use under an advisory lock and deleting expired tokens and quota rows older than yesterday every minute. Both modes refuse a confirmation when the user already has 20 unexpired used tokens. In Postgres mode, if the database cannot answer within 2 s, `dolly_create_order` refuses and orders nothing; read tools are unaffected, and sharing state across replicas requires shared HMAC keys (#2584).

  The preview carries a `defaults` line (team Dolly, 2026-11-20): persons get FNR, name, gender, place of birth, date of birth, marital status, residential address, Norwegian citizenship and `personstatus=bosatt`; age 30-60 and even gender split unless set; children 0-17, parents 60-80; spouse within ±3 years; every 20th couple (5%) same-sex. Only `antall`, `environments`, `minAlder`, `maxAlder` and `kjoenn` can be set here; anything else needs the Dolly UI.

- Audit log: every `tools/call` writes exactly one line, message `audit dolly tool call` (level info on `outcome=ok`, warn on `error`), with `tool` (as requested, so alias use is countable; `unknown` for unknown names), `outcome`, `duration_ms`, `trace_id` and `call_id` (also sent to Dolly as `Nav-Call-Id`). Order and stop calls add `gruppeId`, `bestillingId`, and for orders `antall` and `environments`. Never query strings, idents, age or gender. Replaces the earlier `audit dolly create_order`, `audit dolly stop_order` and `... failed` lines.
- Tool results drop null, empty-string, empty-array and empty-object members; `false` and `0` stay.
- `stop_order`: stops a running order, `PUT /api/v1/dolly/bestilling/{bestillingId}/stop`. Same confirmation flow as `dolly_create_order` (two-step token in dev, elicitation in prod) and available only when `dolly_create_order` is. Reads the order status for its `gruppeId` and verifies group ownership before the `PUT`. Does not count against the quota. An already finished or unknown order returns Dolly's message.

Dolly answers 4xx with `application/problem+json`. The tool passes the `detail` text to the agent, stripped of control characters and capped at 500 characters. 401, 403 and 5xx bodies are never passed on.

Upstream bodies are capped at 1 MiB and tool results at 128 KiB. Logs never contain response bodies, idents or tokens.

## Configuration

| Variable | Default | Description |
| --- | --- | --- |
| `DOLLY_URL` | `https://dolly-fasade.ekstern.dev.nav.no` | Base URL for `dolly-fasade` |
| `DOLLY_SCOPE` | — | Entra scope for Texas OBO (`api://dev-gcp.dolly.dolly-fasade/.default`) |
| `CONFIRM_KEYS` | — | Required. `kid:base64,kid:base64`, newest first, each at least 32 bytes. Signs with the first key, verifies with any. From the secret `mcp-dolly-keys`. |
| `USER_HASH_KEY` | — | Required. Base64, at least 32 bytes. HMAC key for hashed `NAVident`. From `mcp-dolly-keys`. |
| `MCP_DOLLY_GENERATED_KEYS` | `false` | Local development only: generates both keys per process and logs a warning. Refused in `prod-*` and together with configured keys. |

Startup fails when a key is missing, too short, not base64 or has a bad or duplicate `kid`. Errors never contain key material.

### Rotating `CONFIRM_KEYS`

The first key signs and every key verifies, so a key placed later in the list is verify-only. Pods restart one at a time, so rotate in three rollouts:

1. Add the new key as verify-only: `CONFIRM_KEYS=k1:<old>,k2:<new>`. Roll out.
2. Promote it to signer: `CONFIRM_KEYS=k2:<new>,k1:<old>`. Roll out.
3. Wait at least 5 minutes (token lifetime) after the last pod signing with `k1` stopped, then remove it: `CONFIRM_KEYS=k2:<new>`. Roll out.

While the used-token set is in memory, tokens are also bound to the process that issued them, so a token never survives a restart.

Changing `USER_HASH_KEY` resets every user's quota count; rotate it only if it leaks.

`/ready` returns 503 until Texas and `DOLLY_SCOPE` are configured.

## Authentication

Same model as `mcp-kodeverk`: Texas introspection, `azp` must equal `$NAIS_CLUSTER_NAME:copilot:fleet-gateway`, `NAVident` is required and app tokens are rejected. Each tool call exchanges the user's token via Texas OBO for `DOLLY_SCOPE`. Both apps are in the `nav.no` tenant, so OBO works across clusters.

## Dolly access

- Prod: team Dolly pre-authorized `mcp-dolly` (`copilot`, `prod-gcp`) in navikt/testnorge#4427. The prod route `/mcp/copilot/dolly` is enabled.
- `dolly-fasade` exists only in dev and produces only test data, so the prod gateway calling dev Dolly is intended (owner decision 2026-11-24).
- Dev-gcp: access for `mcp-dolly` is still pending (#2662).
