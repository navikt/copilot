# Fleet runtime job contract

Workers pull jobs over HTTP, renew their lease by heartbeat, and report a result while they still hold the lease. Fleet-control sends `cancel` and `kill` in heartbeat responses. If the connection breaks, the worker stops the running attempt when its local lease deadline passes and fleet-control expires the lease independently.

The worker calls `POST /runtime/v1/{claim,heartbeat,complete,fail}` with an Entra app bearer token (`idtyp=app`). The token's `azp` must appear in `FLEET_RUNTIME_CLIENT_IDS`, and the client needs an approved `RuntimeBinding` naming the teams it serves; without one every call is 403. An unset allowlist leaves these routes unmounted. The worker has no inbound job endpoint.

## Claim

`POST /runtime/v1/claim` takes a worker-chosen token of 16 to 128 characters from `[A-Za-z0-9._-]`:

```json
{"claim_token":"claim-token-0001"}
```

Fleet-control takes the oldest queued job the worker can serve, with a live bound profile generation and grants and no active kill switch in scope. Concurrent claims for a single job give it to one worker. The claim uses a 25-second long-poll window. If no eligible job is found, it returns `204 No Content` with an empty body. `AwaitingInput` is not claimable. The current schema does not store that state; only `queued` is claimable.

`200 OK` returns a `Lease`:

```json
{
  "lease_id": "72f128bf-b0e6-4337-8fa5-14a2a796768a",
  "lease_ttl_seconds": 59,
  "lease_expires_at": "2026-12-04T10:01:00Z",
  "job_id": 1,
  "team": "team-a",
  "kind": "review",
  "params": {"repo":"navikt/x"},
  "attempt": 1
}
```

Reuse the same `claim_token` if the outcome of a claim is unknown. A retry by the same runtime returns the same active lease with its remaining TTL. It does not increment the attempt or renew the lease. Once that lease is gone, the token returns `410`; use a new token to claim again.

The AgentJob API allows one attempt for profiles that may write, including `Propose`: `maxAttempts` defaults to 1 and a higher value is rejected. Read profiles default to 3 attempts. Old jobs without a bound profile generation can still appear in the person-facing AgentJob API as `job-<id>`; workers cannot claim them.

## Lease and heartbeat

Fleet-control's lease TTL defaults to 60 seconds (`FLEET_RUNTIME_LEASE_TTL`, allowed range 10 seconds to 10 minutes). `lease_ttl_seconds` is the remaining server TTL rounded down to whole seconds. `lease_expires_at` is in the server's clock and is for information only. A job has a fixed deadline from its first claim (`FLEET_RUNTIME_MAX_JOB_RUNTIME`, default 1 hour), kept across retries: `lease_ttl_seconds` never reaches past it, and after it heartbeat and finish return 410.

Set the worker's local deadline to the monotonic **send time** of the acknowledged claim or heartbeat plus `lease_ttl_seconds`. Bound each heartbeat by the time left. A non-`200`, timeout, network error, or response that arrives after the local deadline does not extend it. A timer must stop the job locally even if the heartbeat hangs. A late reply cannot restart the job.

`POST /runtime/v1/heartbeat` takes a lowercase UUID:

```json
{"lease_id":"72f128bf-b0e6-4337-8fa5-14a2a796768a"}
```

`200 OK` returns a `HeartbeatResponse`. Example responses for `continue`, `cancel`, and `kill`, respectively:

```json
{"command":"continue","lease_ttl_seconds":59,"lease_expires_at":"2026-12-04T10:01:20Z"}
```

```json
{"command":"cancel","lease_ttl_seconds":59,"lease_expires_at":"2026-12-04T10:01:40Z"}
```

```json
{"command":"kill","lease_ttl_seconds":0,"lease_expires_at":"2026-12-04T10:00:41Z"}
```

| Response | Worker action and server state |
| --- | --- |
| `200 continue` | Keep running. Fleet-control renews the lease. |
| `200 cancel` | Stop the work and report the result while the lease is held. Fleet-control caps the lease at one TTL from the first delivery; repeated heartbeats do not move that cap. A profile or grant that is no longer live can also trigger cancel. |
| `200 kill` | Stop immediately. Fleet-control has ended the lease and marked the job `killed`. A kill switch in scope also produces this command. |
| `410 Gone` | Stop immediately. The lease has expired or ended. |

When a network break prevents renewal, the current attempt dies. After expiry, the sweeper or next claim ends the lease in storage. Fleet-control marks the job `failed` unless it can requeue it under `onExpiry: Requeue` with attempts left. A pending kill or active kill switch takes precedence; a pending cancel or dead profile or grant results in `cancelled` when no kill applies. A write profile whose only attempt expired cannot be requeued.

## Complete and fail

Send `POST /runtime/v1/complete` for success or `POST /runtime/v1/fail` for failure. Both take `FinishRequest`. `code` matches `[a-z0-9_]{1,64}`; optional `message` is at most 500 bytes. Send a status summary only, without job content.

```json
{"lease_id":"72f128bf-b0e6-4337-8fa5-14a2a796768a","code":"ok"}
```

```json
{"lease_id":"72f128bf-b0e6-4337-8fa5-14a2a796768a","code":"cancelled"}
```

Both return `204 No Content` with an empty body after ending the lease. Fleet-control keeps the reported result. A pending kill or active kill switch sets `killed`; a pending cancel or dead profile or grant otherwise sets `cancelled`. Without an override, complete sets `succeeded` and fail sets `failed`. A retry after finish returns `410`.

### Sandbox rejection

When the sandbox refuses or stops the actor, send `POST /runtime/v1/fail` with `"code":"sandbox_rejected"`. The job ends `failed` for good: it is never requeued, whatever `onExpiry` says, and a pending cancel or dead profile or grant does not turn it into `cancelled`. Only a pending kill or active kill switch wins and sets `killed`. The audit row `job_failed` keeps the code. `complete` refuses this code with `400`. Only the runtime that holds the lease can report it; a retry after the first report returns `410`, which the worker treats as done. Report the rejection before the lease expires: an expired lease follows the expiry rules above.

## Active lease lookup (internal)

The Vertex proxy in fleet-gateway-runtime asks fleet-control whether one job attempt holds a live lease: `GET /internal/v1/runtime/leases?job_id=<n>&team=<namespace>&attempt=<n>`. It takes `team` and `attempt` from the `sub` of a verified actor JWT (`actor/fleet-<team>/j-<job>-<attempt>`, #3575). The route is off unless `FLEET_LEASE_LOOKUP=on` (empty is off; any other value fails startup). It has no ingress and accepts the fleet-gateway-runtime Entra app token (dev clusters only) and the fleet-gateway app token, for its agent ingress (#3768), checked like every `/internal` route (Texas, plus `aud` and `iss` in fleet-control). The budget route stays runtime-gateway only.

`200 OK` returns `job_id`, `team`, `attempt`, `lease_id`, `workload_client_id`, `lease_ttl_seconds`, `lease_expires_at`, `command` (`continue` or `cancel`), `principal`, `profile` (`namespace`, `name`, `generation`: the generation the job was ordered under) and `grants` (that generation's MCP grants: `route` `<namespace>/<name>`, `tools`, `max_risk` in lower case), with `Cache-Control: no-store`. The grants are read in the same statement as the lease, so a caller never pairs a live lease with other grants. `workload_client_id` is the Entra client id of the app that ordered the job, recorded on the job row from its WorkloadBinding at order time, and `null` for a person's job from my-copilot. The lease is live only while that binding is unrevoked, still binds the client id and names the job's profile. The proxy never takes it from token claims. The answer never has `claim_token` or job params.

| HTTP | Meaning |
| --- | --- |
| `400` | `job_id` or `attempt` is not a positive integer in canonical form, or `team` is not a namespace name. |
| `403` | The caller is neither the runtime gateway nor fleet-gateway. |
| `404` | No live lease for that attempt. An unknown team, another team, a missing job, a stale or future attempt, an ended or expired lease, a kill or kill switch, a profile or grants that are no longer live, a replaced generation and rows without a bound profile all look the same. |

The lookup is read-only and reads the lease, the attempt, the expiry and the profile row in one statement. A `200` means the attempt held the lease at lookup time; a heartbeat, finish or kill can land before the proxy sees the answer.

## Errors

Worker endpoints return plain text errors. The separate `/apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentjobs` API returns JSON `Status` for handler errors and exposes the `reason` field.

| HTTP | Where | Meaning |
| --- | --- | --- |
| `400 Bad Request` | Worker | Invalid JSON, unknown field, trailing content, or invalid claim token, lease ID, code or message. |
| `401 Unauthorized` | Worker | Missing or invalid token, including wrong audience or issuer, or a token that is not an app token. |
| `401 Unauthorized` | AgentJob | An unknown or unverified orderer profile gives `UnknownClient` (`ReasonUnknownClient`). This is the current code's response where the PRD specifies `403` for an unknown orderer profile. |
| `403 Forbidden` | Worker | An authenticated app's `azp` is not on the runtime allowlist, or it has no approved `RuntimeBinding` naming the job's team. Plain text. |
| `404 Not Found` | AgentJob | `NotFound` for the wrong orderer app or subject. A known, verified profile outside its namespace also gets `404`; this profile check has no `403` branch. |
| `404 Not Found` | Worker | Lease ID is unknown or belongs to another runtime, or the runtime routes are unmounted. |
| `405 Method Not Allowed` | Worker | The mounted routes accept `POST` only. |
| `410 Gone` | Worker | Heartbeat or finish on an expired or ended lease. Claim retry also returns `410` for a lease that has ended or expired, has a pending kill or kill switch in scope, or no longer has a live bound profile and grants. |
| `413 Request Entity Too Large` | Worker | Request body exceeds 1 MiB. |
| `422 Unprocessable Entity` | AgentJob | `Invalid` on create, for example when a known profile lacks active grants or a write profile requests more than one attempt. |
| `503 Service Unavailable` | Worker | Token introspection or database unavailable, or an unexpected store error. |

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
| Wrong orderer app or subject returns `404 NotFound` | `TestRuntimeContractOrderer/wrong_app`, `TestRuntimeContractOrderer/wrong_subject` |
| Wrong worker team gets no job | `TestRealPostgresClaimOnlyServedTeams` |
| Concurrent claims have one winner | `TestRealPostgresConcurrentClaimsOneWinner` |
| Same token returns the same lease and remaining TTL | `TestRealPostgresIdempotentClaim`, `TestRealPostgresLeaseTTLSeconds` |
| `AwaitingInput` cannot be claimed | `TestRuntimeContractAwaitingInputNotClaimable` |
| Unknown and unverified profiles give `401 UnknownClient`; wrong namespace gives `404` | `TestRealPostgresAgentJobDelegated`, `TestRealPostgresAgentJobUnverifiedProfile` |
| Invalid job specs or profile references return `422 Invalid` | `TestRealPostgresAgentJobPerson`, `TestRealPostgresAgentJobDelegated` |
| Expired profiles, revoked grants or servers, and malformed grant rows block job creation with `422 Invalid` when the caller can still reach create | `TestRealPostgresAgentJobExpiredProfile`, `TestRealPostgresCreateJobBlockedByRevokedGrantOrServer`, `TestRealPostgresCreateJobFailsClosedOnMalformedRows` |
| A `sandbox_rejected` fail ends the job: no requeue or new claim, beats cancel, refused on complete | `TestRealPostgresSandboxRejectionEndsJob` |
| Worker app outside the allowlist gets `403` | `TestRuntimeGuardsFailClosed` |
| Write and Propose profiles default to one attempt and reject two with `422 Invalid` | `TestRealPostgresAgentJobWriteProfile/Write`, `TestRealPostgresAgentJobWriteProfile/Propose` |
| Kill is delivered by heartbeat; the ended lease returns `410` | `TestRealPostgresHeartbeatAndKill`, `TestRealPostgresKillSwitches`, `TestStubRuntimeStopsOnKill` |
| Cancel is delivered by heartbeat and cannot extend the grace period | `TestRealPostgresCancel`, `TestRealPostgresCancelDoesNotExtendLease` |
| Lease expiry stops the attempt; requeue depends on policy and attempts left | `TestRealPostgresLeaseExpiry`, `TestRealPostgresSweepWorker`, `TestStubRuntimeStopsWithoutHeartbeatAck` |
| Claim and heartbeat renewal deadlines use send time; acknowledgments after expiry are ignored | `TestStubRuntimeAnchorsToSendTime`, `TestStubRuntimeAnchorsHeartbeatRenewalToSendTime`, `TestStubRuntimeIgnoresLateAck` |
| A hanging heartbeat has only the remaining lease time; the worker stops at expiry | `TestStubRuntimeStopsWhileHeartbeatHangs` |
| The worker stops on a `410` heartbeat response without retrying | `TestStubRuntimeStopsOnHeartbeatGone` |
| Worker config fails closed; off by default | `TestRuntimeContractConfig/unknown_tool_path`, `TestRuntimeContractConfig/empty_tool_path`, `TestRuntimeContractConfig/non_http_channel`, `TestRuntimeContractLoad` |
| Ingress whitelist is non-empty and not catch-all | `TestRuntimeContractIngressWhitelist`, `TestRuntimeIngressManifestsInRepo`, `TestRuntimeContractLoad/enabled_requires_whitelist` |
| Model allowlist, Copilot-only restriction and default cap | `TestRuntimeContractModelAllowlist`, `TestRuntimeContractCopilotOnlyModels`, `TestRuntimeContractDefaultMonthlyCap` |
| Lease lookup: off by default; 401 unknown profile; 404 other team or profile; no expired, ended or killed lease; heartbeat race | `TestLeaseLookupConfig`, `TestLeaseLookupAuth`, `TestRealPostgresLeaseLookupClient`, `TestRealPostgresLeaseLookupScope`, `TestRealPostgresLeaseLookupInactive`, `TestRealPostgresLeaseLookupFinished`, `TestRealPostgresLeaseLookupKilled`, `TestRealPostgresLeaseLookupHeartbeatRace` |
