# Fleet runtime run contract

A worker claims one kjøring (run) of an agentøkt (agent session), holds its lease by heartbeat and reports how the run ended while it still holds the lease. Every call after the claim names the pair (`run_uid`, `lease_id`). A pair that is no longer live gets `410`, and the worker stops at once. A run is never retried: it has one lease for life, and a new run comes only from a new action on the agentøkt.

The worker calls `POST /runtime/v1/{claim,heartbeat,complete,fail}` with an Entra app token (`idtyp=app`). The token's `azp` must be in `FLEET_RUNTIME_CLIENT_IDS`, and the app needs an approved `RuntimeBinding` naming the teams it serves; without one every call is 403. With the allowlist unset the routes are not mounted. The worker has no inbound endpoint.

## Claim

`POST /runtime/v1/claim` takes a token the worker picks, 16 to 128 characters from `[A-Za-z0-9._-]`:

```json
{"claim_token":"claim-token-0001"}
```

Fleet-control picks the oldest queued run in a team the worker serves, whose agentøkt is open, whose profile generation and grants are still live, before its deadline and with no kill switch in scope. Two workers never get the same run. The claim waits up to 25 seconds; with no run it answers `204 No Content`.

Before the lease is written, fleet-control reserves the run's budget (see [Budget](#budget)). With nothing left on the agentøkt, the run ends `Killed`/`BudgetExceeded`, the agentøkt closes and the claim answers `204`.

`200 OK` returns a `Lease`:

```json
{
  "lease_id": "72f128bf-b0e6-4337-8fa5-14a2a796768a",
  "lease_ttl_seconds": 59,
  "lease_expires_at": "2026-12-04T10:01:00Z",
  "run_uid": "0b0c0d0e-0000-4000-8000-000000000042",
  "session_uid": "0b0c0d0e-0000-4000-8000-0000000000aa",
  "namespace": "team-a",
  "session": "okt-1",
  "trigger": "Create",
  "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736",
  "deadline": "2026-12-04T11:00:00Z",
  "profile": {"namespace": "team-a", "name": "studio", "generation": 1},
  "message": {"text": "..."},
  "resume": {"inputRequest": "<uuid>", "decision": "Approve", "reason": "...", "toolCall": {"server": "<namespace>/<name>", "route": "<upstream URL>", "tool": "...", "arguments": {}}}
}
```

`message` is the agentøkt's first message for a `Create` run and the user's message (`{text}`) for a `Message` run; `null` for a `Decision` run and once retention has removed it. `resume` is on `Decision` runs only: the decision, its reason and, on `Approve` only, `toolCall` with the stored call (server, route, tool and arguments), which the adapter sends first, before the model. `arguments` are the exact canonical JSON (RFC 8785) bytes the approval's hash covers: send them unchanged, never re-serialized. On `Reject` the adapter tells the model the person said no. If the outcome of a claim is unknown, send the same `claim_token` again: the same runtime gets the same lease with its remaining TTL. Once that lease is gone the token gets `410`.

## Lease and heartbeat

The lease TTL defaults to 60 seconds (`FLEET_RUNTIME_LEASE_TTL`, 10 seconds to 10 minutes). `lease_ttl_seconds` is the remaining server TTL, rounded down. `lease_expires_at` is in the server's clock and only for information. Each run has a fixed `deadline`; the lease never reaches past it.

Set the worker's local deadline to the monotonic **send time** of the acknowledged claim or heartbeat plus `lease_ttl_seconds`. Bound each heartbeat by the time left. A non-`200`, a timeout, a network error or an answer after the local deadline does not extend it. A timer stops the run locally even when the heartbeat hangs.

`POST /runtime/v1/heartbeat`:

```json
{"run_uid":"0b0c0d0e-0000-4000-8000-000000000042","lease_id":"72f128bf-b0e6-4337-8fa5-14a2a796768a"}
```

| Answer | What the worker does |
| --- | --- |
| `200` `{"command":"continue","lease_ttl_seconds":59,"lease_expires_at":"..."}` | Keep running; the lease is renewed. |
| `410 Gone` | Stop now. The lease expired or ended: the run finished, passed its deadline, a kill switch covers its team, its profile is no longer live, or its agentøkt closed. |

A kill switch or a dead profile seen at heartbeat ends the run in the same transaction (`Killed`/`KillSwitch` or `Killed`/`ProfileRevoked`), deletes its person token and settles its budget.

When a network break stops renewal, the run dies with its lease. The sweeper ends it `Failed`/`Interrupted`, or `Failed`/`DeadlineExceeded` past the deadline. It is not queued again.

## Complete and fail

`POST /runtime/v1/complete` (success) and `POST /runtime/v1/fail` (failure) take:

```json
{"run_uid":"0b0c0d0e-0000-4000-8000-000000000042","lease_id":"72f128bf-b0e6-4337-8fa5-14a2a796768a","reason":"Completed","message":"short status line"}
```

`reason` matches `[A-Za-z]{1,64}`; `message` is optional, at most 500 characters, a status line and never content. Both answer `204 No Content` after ending the lease, deleting the run's person token and settling its budget. A retry after that gets `410`.

| Route | Reasons the worker may send | Result |
| --- | --- | --- |
| `complete` | `Completed`, `AwaitingInput` | `Succeeded` with that reason |
| `fail` | `Interrupted`, `SandboxRejected`, `HarnessError`, `TokenUnavailable` | `Failed` with that reason |

Any other reason, including one that belongs to the other route, is stored as `HarnessError` (harness contract v1, section 10). `DeadlineExceeded`, `BudgetExceeded`, `KillSwitch` and `ProfileRevoked` are fleet-control's own; a kill switch or dead profile at finish outranks what the worker reported. Each end writes one `run_ended` audit row with `session_uid`, `run_uid` and `trace_id`.

## Active lease lookup (internal)

`GET /internal/v1/runtime/leases` answers whether a run holds a live lease. The route is off unless `FLEET_LEASE_LOOKUP=on` (empty is off; any other value fails startup). It has no ingress and takes the fleet-gateway-runtime app token (dev only) and the fleet-gateway app token, checked like every `/internal` route.

- fleet-gateway sends the pair, `?run_uid=<uuid>&lease_id=<uuid>`, from the `X-Fleet-Run-Id` and `X-Fleet-Lease-Id` headers it has checked against the actor JWT.
- fleet-gateway-runtime sends `?run_uid=<uuid>` only. The actor JWT (`sub` = `actor/fleet-<team>/r-<runUID>`) names no lease, and a run has one lease, so the run names it. The runtime takes the lease ID from this answer and sets `X-Fleet-Lease-Id` on its MCP calls itself.

`200 OK` with `Cache-Control: no-store` returns `run_uid`, `session_uid`, `team`, `lease_id`, `trace_id`, `lease_ttl_seconds`, `lease_expires_at`, `principal` (`Delegated` or `Autonomous`), `profile` (`namespace`, `name`, `generation`, `uid`: the generation the agentøkt was created under) and `grants` (that generation's MCP grants: `route` `<namespace>/<name>`, `tools`, `max_risk` in lower case, `approval` `Required` or `None`) and `policyVersion` (1). A grant above `read` has `approval: Required`, and is left out unless the request carries `Fleet-Capabilities: approval=v1` (okter-design 14.7), so a gateway without the approval flow never gets it. Lease and grants come from one statement. The answer never carries `claim_token`, the message or the person's oid.

| HTTP | Meaning |
| --- | --- |
| `400` | `run_uid` or `lease_id` is missing, repeated or not a lowercase UUID. Only fleet-gateway-runtime may leave out `lease_id`. |
| `403` | The caller is neither of the two gateways. |
| `404` | No live lease for that run: unknown run, another lease ID, an ended or expired lease, a run past its deadline, a closed agentøkt, a kill switch, a profile or grants no longer live, or no RuntimeBinding serving the team. All look the same. |

A `200` means the run held the lease at lookup time; a heartbeat, finish or kill can land before the caller sees the answer.

`GET /internal/v1/runtime/orderertokens?run_uid=&lease_id=` (fleet-gateway only) returns the person's token for a live pair, while the stored oid is the agentøkt's person. Every other case is `404`.

## Budget

`POST /internal/v1/runtime/leases/budget` (fleet-gateway-runtime only) keeps the run's ledger. A run may spend 5 USD and an agentøkt 25 USD (purpose `Production`; a purpose without limits is killed at claim). The body:

```json
{"op":"reserve","run_uid":"...","lease_id":"...","reservation_id":"<uuid per call>","amount_micro_usd":120000}
```

`op` is `reserve`, `settle` or `release`. Reserve on a pair that is no longer live is `410`; over the run's hold is `403` `{"code":"budget_exceeded"}` and the run ends `Killed`/`BudgetExceeded`. The same `reservation_id` with the same values counts once; with other values it is `409`.

## Errors

Worker routes answer in plain text.

| HTTP | Meaning |
| --- | --- |
| `400 Bad Request` | Invalid JSON, unknown field, trailing content, or an invalid claim token, run uid, lease ID, reason or message. |
| `401 Unauthorized` | Missing or invalid token, wrong audience or issuer, or not an app token. |
| `403 Forbidden` | The app's `azp` is not on the runtime allowlist, or no approved `RuntimeBinding` names the team. |
| `404 Not Found` | The runtime routes are not mounted. |
| `405 Method Not Allowed` | The routes take `POST` only. |
| `410 Gone` | Heartbeat or finish on a pair that is no longer live; a claim retry whose lease has ended. |
| `413 Request Entity Too Large` | The body is over 1 MiB. |
| `503 Service Unavailable` | Token check or database unavailable, or an unexpected store error. |

## Worker config (frozen)

`internal/runtimecfg.Load` reads the config from the environment. Every input is set by the deployer in the Nais manifest; no request, user or sandbox input reaches it. It is not wired into fleet-control startup, so existing deploys are unchanged.

| Variable | Controlled by | Accepts | Unset or empty | Other value |
| --- | --- | --- | --- | --- |
| `RUNTIME_ENABLED` | Deployer | `true`, `false` | Off; no other variable is read | Startup error |
| `TOOL_PATH` | Deployer | `ingress` | Startup error when enabled | Startup error (`psc`, `mesh`, `relay` are reserved) |
| `JOB_CHANNEL` | Deployer | `http` | Startup error when enabled | Startup error (`pubsub` is reserved) |
| `RUNTIME_INGRESS_WHITELIST` | Deployer | Comma-separated CIDRs; IPv4 not shorter than `/8`, IPv6 not shorter than `/32`, no IPv4-mapped IPv6; at most 32 entries | Startup error when enabled | Startup error on any invalid or empty entry |

The runtime is off unless `RUNTIME_ENABLED=true`. Fail closed means no fallback transport and no default whitelist.

## ModelProvider

Use the allowlist in [ADR-0002](../../../docs/fleet/adr/0002-steg-3-ett-api-og-styrt-teamkontroll.md): Gemini 4 Neon (default), GPT-6.x Sol and GPT-6.x Astra via the Copilot API only. Gemini 4 Carbon is not allowed yet; it waits until Vertex pricing and EU availability are verified. Model approval is scoped to the team, project and EU location. Changes to the list are an owner decision.

The monthly cap starts at 50 USD per team across all models, including Copilot. Reserve against that shared cap before each call, including concurrent calls and retries. No price or failed reservation means no model call. Teams can raise the cap with a logged justification. `internal/runtimecfg` pins the allowlist and default cap; it does not reserve funds.

## Ingress manifest requirement

No runtime ingress manifest exists yet. The existing fleet-control dev ingress is for `/apis` via naisdevice. The runtime ingress manifest must carry `nginx.ingress.kubernetes.io/whitelist-source-range` with a non-empty, valid CIDR list, in every document of the file. `TestRuntimeContractIngressWhitelist` shows that an empty, missing or catch-all list fails, and `TestRuntimeIngressManifestsInRepo` applies the same check to any `.nais/runtime-ingress*.yaml`. Runtime PR 4 adds that manifest; whether Nais keeps supporting the annotation is open (runtime plan step 1.2).

## Contract tests

| Guard | Test |
| --- | --- |
| Two concurrent claims have one winner | `TestRealPostgresRunClaimOneWinner` |
| Same token returns the same lease; the lease carries the run's content | `TestRealPostgresRunClaimIdempotentAndContent` |
| A worker gets runs only of the teams it serves | `TestRealPostgresRunClaimScope` |
| A stale pair is `410` | `TestRealPostgresRunStalePair410`, `TestRealPostgresRunPairStale` |
| An expired lease ends the run and it is not retried | `TestRealPostgresRunExpiredLeaseNotRetried` |
| The deadline caps the lease and ends the run | `TestRealPostgresRunDeadline` |
| A kill switch ends a running run, also when seen at heartbeat or finish | `TestRealPostgresRunKillSwitch`, `TestRealPostgresRunSwitchSeenAtHeartbeatAndFinish` |
| Reasons outside the catalogue become `HarnessError` | `TestRealPostgresRunFinishReasons` |
| Audit rows carry `session_uid`, `run_uid` and `trace_id` | `TestRealPostgresRunAuditIDs` |
| A revoked or changed profile ends the run | `TestRealPostgresRunProfileRevoked`, `TestRealPostgresRunProfileChangedClosesSessions` |
| Lease lookup: off by default, callers, parameters, the pair, the run-only form | `TestLeaseLookupConfig`, `TestLeaseLookupAuth`, `TestLeaseLookupBadParams`, `TestRealPostgresLeaseLookupPair`, `TestRealPostgresLeaseLookupRunOnly` |
| Person token: AAD, oid, kill switch, sweep, never logged | `TestRealPostgresRunTokenWrongAAD`, `TestRealPostgresRunTokenOidMismatch`, `TestRealPostgresRunTokenKillSwitch`, `TestRealPostgresRunTokenSweep`, `TestRealPostgresRunTokenNotLogged` |
| Budget: run and agentøkt caps, no double settlement, stale pair | `TestRealPostgresBudgetRunCap`, `TestRealPostgresBudgetSessionCapAcrossRuns`, `TestRealPostgresBudgetNoDoubleSettlement`, `TestRealPostgresBudgetStalePair` |
| Worker app outside the allowlist gets `403` | `TestRuntimeGuardsFailClosed` |
| Deadlines count from send time; late acks are ignored; the worker stops on `410` or a hung heartbeat | `TestStubRuntimeAnchorsToSendTime`, `TestStubRuntimeAnchorsHeartbeatRenewalToSendTime`, `TestStubRuntimeIgnoresLateAck`, `TestStubRuntimeStopsOnHeartbeatGone`, `TestStubRuntimeStopsWhileHeartbeatHangs` |
| Worker config fails closed; off by default | `TestRuntimeContractConfig`, `TestRuntimeContractLoad` |
| Ingress whitelist is non-empty and not catch-all | `TestRuntimeContractIngressWhitelist`, `TestRuntimeIngressManifestsInRepo` |
| Model allowlist, Copilot-only restriction and default cap | `TestRuntimeContractModelAllowlist`, `TestRuntimeContractCopilotOnlyModels`, `TestRuntimeContractDefaultMonthlyCap` |
