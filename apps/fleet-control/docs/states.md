# fleet-control states and transitions

Inventory of every state and transition for `MCPServer`, `AgentProfile` and
`AgentJob`, read from the code on `main` (step 1 of #3074). It describes what
the code does today, not what it should do. The walkthrough (step 2) marks
each row as intended, bug or missing; the questions are at the end.

All paths are relative to `apps/fleet-control/internal/`. HTTP routes are
under `/apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/`
(`api/apis.go:245-275`).

## Summary

| Kind | Stored states | Derived states | Transitions |
| --- | --- | --- | --- |
| MCPServer | 3: `draft`, `published`, `revoked` | pending (live or expired), blocked generation | 11 |
| AgentProfile | 3: draft (never published), published, revoked | pending (live or expired), blocked generation, expired approval, revoked grant | 10 |
| AgentJob | 6: `queued`, `leased`, `succeeded`, `failed`, `cancelled`, `killed` | command `continue`/`cancel`/`kill`, kill switch | 15 |

Common rules:

- **Actors.** *Owner team*: member of the resource's namespace (`memberOf`,
  `api/apis.go:308-313`; anyone else gets 404). *Platform team*: member of
  the configured operator team (`isPlatform`, `api/servers_http.go:41-43`;
  unset means nobody). Reads of MCP servers and agent profiles, their
  generations and history, also admit the platform team (`teamReader`,
  `api/servers_http.go`); writes do not. *System*: seed import, the lease sweeper, a runtime.
- **Reason text.** Revoke and rollback need `reason`, 1 to 500 characters,
  else 400 `ReasonRequired` (`api/servers_http.go:191-196`).
- **Optimistic lock.** PUT needs a matching `resourceVersion`, else 409
  `StaleResourceVersion` (`api/servers_lifecycle.go:68`,
  `api/apis_agents.go:789`).
- **Pending expiry.** A pending generation is valid for 30 days from
  submission (`pendingValidity`, `api/agents.go:93`). Nothing writes the
  expiry: it is computed when approving or comparing a resubmission
  (`api/servers_lifecycle.go`, `api/agents_lifecycle.go`). An approval after
  expiry writes `approval_expired` and answers 410 `Expired`. For agent
  profiles, that attempt also records the lapsed grants (P6).
- **Blocked content.** Any submission whose hash equals a blocked
  generation's hash is 422 `ContentBlocked`
  (`api/servers_lifecycle.go:30-39`, `api/agents_lifecycle.go`). For
  `AgentProfile`, every full revocation blocks the generation, and granting a
  pending generation also refuses blocked content.
- **No delete.** `DELETE` is 405 `MethodNotAllowed`: revoke instead
  (`api/apis.go:282`).

## MCPServer

### States

| State | Stored as | Meaning |
| --- | --- | --- |
| Draft | `servers.status = 'draft'`, `published_version IS NULL` | Never published. Usually has a pending generation. |
| Published | `status = 'published'`, `published_version` set | Serving the published generation. |
| Revoked | `status = 'revoked'`, `published_version` kept | Stopped. The route stays in the snapshot as disabled, so the gateway answers 503 (`api/snapshot.go:55-68`). |
| + Pending | `servers.pending_version` set | A generation waits for the platform team. Combines with every state above. |
| + Pending expired | derived: `created_at + 30 days <= now()` | Not stored. `PendingApproval` stays `True` (`api/servers_read.go:243`). |
| Blocked generation | `server_versions.blocked` | Content can never be published or rolled back to again. |

Shape constraints: `status IN ('draft','published','revoked')` and
`published_version IS NULL` if and only if `draft`
(`store/migrations/002_write.sql:5-6`). Per generation: `approved_via IN
('platform','auto','seed')` (`store/migrations/014_platform_approval.sql:13`),
`auto` has no approver (`014_platform_approval.sql:20-21`), and
`self_approved` matches the people on the row (`014_platform_approval.sql:17-19`). A generation of CI origin is never `self_approved` (`20261208T1900_approval_hardening.sql`).

Conditions on read (`api/servers_read.go:208-245`): `Published`
(`NeverApproved`/`Approved`/`RolledBack`/`Revoked`), `PendingApproval`
(`NothingPending`/`AwaitingPlatformTeam`), `Revoked`
(`NotRevoked`/`RevokedByOwner`/`RevokedByPlatform`/`Blocked`), `Ready`
(`Serving`/`PendingApproval`/`Revoked`).

### Transitions

Submission, approval and rollback reject `Fortrolig` specs with any tool that
resolves to `write` (missing risk included), returning 422 `Invalid` with cause
`spec.toolRisk`. Already published generations keep serving when an operation
is refused.
Route seeds have no data category.

| # | From | Event | To | Actor | Preconditions (in code order) | Audit | HTTP |
| --- | --- | --- | --- | --- | --- | --- | --- |
| S1 | none | `POST mcpservers` | Draft + pending | owner team | member of ns (`api/servers_http.go:107`); spec valid (`:114`); name free, else 409 `AlreadyExists` (`api/servers_lifecycle.go:59-61`); not blocked content (`:97`). `Classify(nil, …)` always escalates: "first version" (`model/escalation.go:40-43`) | `draft_submitted` (`api/servers_lifecycle.go:131`) | 201 |
| S2 | any | `PUT`, same spec as live pending or published, not revoked | unchanged | owner team | an expired pending does not count as same (`api/servers_lifecycle.go:89-93`) | `metadata_updated` (`:94`) | 200 |
| S3 | Draft, Published, Revoked | `PUT`, change escalates | same + pending (replaces older pending) | owner team | resourceVersion (`:68`); not blocked (`:97`); escalates when not published, published generation has `approved_via IS NULL`, or `Classify` finds one (`:142-156`, `model/escalation.go:36-109`) | `draft_submitted` with `escalations` (`:131`) | 200 |
| S4 | Published | `PUT`, change does not escalate | Published (new generation), pending cleared | owner team | as S3, then route lock, registry name free, else 409 `RegistryNameTaken`; routes budget, else 409 `OverSnapshotBudget`/`OverTeamBudget`/`InvalidSnapshot` (`api/servers_lifecycle.go:161-186`, `api/snapshot.go:156-172`) | `auto_published`, `approvedBy: auto` (`:184`) | 200 |
| S5 | any + pending | `POST …/approval` | Published, pending cleared | platform team | approverGuard: owner team outside platform gets 403 `NotPlatformTeam`, others 404 (`api/servers_http.go:169-177`); generation is the pending one, else 409 `GenerationNotPending` (`api/servers_lifecycle.go:198-200`); not expired (S6); hash matches, else 409 `ContentHashMismatch` (`:215-216`); submitter is a User with oid, else 403 `SubmitterNotPerson` (`:217-218`); approver has oid, else 403 `ApproverNoOid` (`:219-221`); platform team again (`:222-223`); registry name prefix allowed, else 422 `RegistryNameNotYours` (`:224-225`); not blocked (`:228`); not `Fortrolig` with a write tool, else 422 `Invalid` (`api/servers_validate.go`, `validateConfidentialToolRisk`); route lock; registry name free (`:243-245`); routes budget (`:248`). Self-approval allowed, marked `self_approved` (`:236`); never for a generation of CI origin (`server_versions.origin`, #3715), else 403 `SelfApproval`, and a check constraint refuses it | `approved_published`, outcome `approved` or `self_approved` (`:251-255`) | 200 |
| S6 | any + pending expired | `POST …/approval` | unchanged | platform team | as S5 up to the expiry check | `approval_expired` (`:209-213`) | 410 `Expired` |
| S7 | Published | `POST …/revocation` | Revoked; generation `revoked_at`, and `blocked` if `block: true` | owner team or platform team | operatorOr: others 404 (`api/servers_http.go:181-189`); reason (`:211`); status is published, else 409 `NotPublished` (`api/servers_lifecycle.go:271-273`) | `revoked` with `by`, `blocked` (`:280`) | 200 |
| S8 | Published | `POST …/rollback` | Published (earlier generation) | owner team only | member of ns (`api/servers_http.go:226`); reason (`:239`); route lock first (`api/servers_lifecycle.go:293`); status published, else 409 `RollbackRevoked` (`:297-299`); `fromGeneration` is the published one, else 409 `FromGenerationMismatch` (`:300-302`); target earlier and once published, else 409 `RollbackTargetNotEligible` (`:309-315`); target `approved_via` not NULL, else 409 `RollbackTargetNotApproved` (`:321-327`); target not blocked/revoked/same content as either, else 409 `GenerationBlocked`/`GenerationRevoked`/`ContentRefused` (`:328-339`); registry name prefix allowed, else 422 `RegistryNameNotYours`; not `Fortrolig` with a write tool, else 422 `Invalid` (`validateConfidentialToolRisk`); registry name free, else 409 `RegistryNameTaken` (`:340-347`); routes budget (`:349`). No `Classify` | `rolled_back` (`:352`) | 200 |
| S9 | Revoked | `PUT` (any change, even same content) | Revoked + pending | owner team | as S3; always escalates because status is not published (`:143-144`) | `draft_submitted` | 200 |
| S10 | Revoked + pending | `POST …/approval` | Published | platform team | as S5; approve does not check status, and revoke leaves `pending_version` in place (`:274`) | `approved_published` | 200 |
| S11 | none | route seed at start | Published, `approved_via = 'seed'` | system | `HasServers` false and `SEED_ROUTES_FILE` set (`api/server.go`, `store.Seed`) | `seed_published` | n/a |

Revoke is final for that generation: rollback never returns to it
(`api/servers_lifecycle.go:263-264`, `:335-336`).

```mermaid
stateDiagram-v2
    [*] --> Draft: S1 create (always escalates)
    [*] --> Published: S11 seed
    Draft --> Draft: S3 resubmit (pending replaced)
    Draft --> Published: S5 approve (platform)
    Published --> Published: S4 auto-publish / S8 rollback / S3 pending set / S5 approve
    Published --> Revoked: S7 revoke (owner or platform)
    Revoked --> Revoked: S9 resubmit (pending set)
    Revoked --> Published: S10 approve pending
    note right of Draft
        Pending expires after 30 days (derived).
        Approve then gives 410 Expired (S6).
    end note
```

## AgentProfile

### States

Stored in `agent_profile_resources` and `agent_profile_generations`
(`store/migrations/005_v1alpha1.sql:45-100`). The old `agent_profiles.status`
column with `draft/approved/expired/revoked` was dropped
(`store/migrations/011_drop_legacy.sql:5-6`); state is now pointers and flags.

| State | Stored as | Meaning |
| --- | --- | --- |
| Draft | `published_generation IS NULL`, `pending_generation` set | Never published. |
| Partially granted | pending, some rows in `agent_profile_grants` | Waits for the remaining server owner teams. |
| Published | `published_generation` set, `revoked = false` | Live, if also verified and not expired. |
| Revoked | `revoked = true`, generation `revoked_at` and `blocked = true` | Stopped; the revoked generation is blocked and `pending_generation` is cleared. A new submission with different content restarts it. |
| Expired approval | derived: `expires_at <= now()`, 6 months from the oldest grant (`api/agents.go:89`, `api/apis_agents.go:962-967`) | Not stored. Condition `Expired`/`ApprovalExpired` (`api/apis_agents.go:688`, `:728-737`). |
| Revoked grant | `agent_profile_grants.revoked_at` | One server's grant removed; profile stays published. |
| + Pending expired | derived, 30 days (`api/apis_agents.go:509`) | `PendingApproval` stays `True` (`:735`). |
| Needs resubmit | pending submitted by a non-User | Seeded draft; nobody can grant it (`api/apis_agents.go:665`). |

Shape constraints: a verified generation needs a client id or identity subject
(an unverified one may have neither,
`store/migrations/20261207T1500_unresolved_identity.sql`), and
issuer and subject come in pairs
(`store/migrations/012_identity_issuer_subject.sql:13-17`).

Conditions (`api/apis_agents.go:690-740`): `Published`, `PendingApproval`
(`AwaitingGrant`, `AwaitingTeamApproval` once every grant is given, `AwaitingAppApproval` once the team has approved a new app), `Revoked`, `Expired` (`ApprovalExpired`),
`IdentityVerified` (`ClientIDMatchesApp`), `Ready`
(`Serving`/`ToolsMissing`/`NotVerified`/`Expired`/`Revoked`/`PendingApproval`).

### Transitions

| # | From | Event | To | Actor | Preconditions | Audit | HTTP |
| --- | --- | --- | --- | --- | --- | --- | --- |
| P1 | none | `POST agentprofiles` | Draft | profile's owner team | member of ns (`api/agents_http.go`); spec valid (`api/agents_validate.go`); every granted server published behind the gateway with the tools, else 422; client id looked up in `AZURE_APP_PRE_AUTHORIZED_APPS` (no entry: unverified; lookup error: 503 `IdentityLookupFailed`); name free, else 409 `AlreadyExists`; not blocked or previously revoked content, else 422 `ContentBlocked` (`api/agents_lifecycle.go`); client id not live elsewhere, else 409 `ClientIDInUse`; issuer configured, else 503 `IssuerNotConfigured` | `agent_profile_submitted` | 201 |
| P2 | any | `PUT`, same spec as live pending or published, not revoked | unchanged | owner team | (`api/agents_lifecycle.go`) | `metadata_updated` | 200 |
| P3 | any (Draft, Published, Revoked, Expired) | `PUT`, new generation | same + pending (replaces older pending; its grants lapse) | owner team | as P1 plus resourceVersion | `grant_lapsed` per unrevoked grant in the replaced generation, once; `agent_profile_submitted` | 200 |
| P4 | pending | `POST …/approval` with `serverRef`, not the last approval | Partially granted | owner team of the granted MCP server | grantTeamGuard: profile team gets 403 `NotServerOwnerTeam`, others 404 (`api/agents_http.go`); grantVisible 404 before any state is revealed (`api/agents_lifecycle.go`); pending generation, else 409 `GenerationNotPending`; submitter is a User with oid, else 403 `SubmitterNotPerson`, before any hash or state conflict; grant in generation, else 409 `GrantNotInGeneration`; created after the latest revocation, else 409 `ProfileRevoked`; not expired (P6); grant hash and `spec_hash` valid, else 409 `ContentHashMismatch`; granter is not the submitter, else 403 `SelfApproval`; not blocked or previously revoked content, else 422 `ContentBlocked`; server still published with the tools; not granted twice, else 409 `AlreadyGranted` | `agent_profile_access_granted` | 200 |
| P4b | pending | `POST …/approval` without `serverRef` (team approval, #3583) | Team-approved | another member of the profile's team | member of ns, else 404 (`api/agents_http.go`); pending generation, else 409 `GenerationNotPending`; submitter is a User with oid, else 403 `SubmitterNotPerson`; created after the latest revocation, else 409 `ProfileRevoked`; not expired, else 410 `Expired`; `contentHash` is the generation's whole-spec hash, else 409 `ContentHashMismatch`; approver is not the submitter by oid or NAVident, else 403 `SelfApproval`; approver has not given the operator approval for this generation (oid or NAVident), else 403 `SelfApproval` (#3715); not blocked content, else 422 `ContentBlocked`; once per generation, else 409 `AlreadyGranted` (`api/agents_lifecycle.go`) | `agent_profile_team_approved` | 200 |
| P4c | pending | `POST …/appapproval` (new app, #3674) | App-approved | operator group (routeTable), never the submitter | token without oid 401 `PersonTokenRequired` (gate); pending generation, else 409 `GenerationNotPending`; submitter is a User with oid, else 403 `SubmitterNotPerson`; created after the latest revocation, else 409 `ProfileRevoked`; not expired, else 410 `Expired`; whole-spec `contentHash`, else 409 `ContentHashMismatch`; approver is not the submitter by oid or NAVident, and has not given the team approval for this generation, else 403 `SelfApproval` (#3715; the publish trigger checks both); app is new: no other live (published, not revoked, not expired) generation for (namespace, cluster, app) has this generation's verified client id, else 409 `AppAlreadyKnown`; an unverified generation is always new (#3715); not blocked content, else 422 `ContentBlocked`; once per generation, else 409 `AlreadyGranted` (`api/agents_lifecycle.go`) | `agent_profile_app_approved` | 200 |
| P5 | pending | grant, team or app approval, the last of them | Published, pending cleared, `revoked = false` | owner team of the server, or the profile's team (P4b) | as P4 or P4b; publishes only when every grant and the team approval exist, and for a new app the operator group's approval (a database trigger refuses it otherwise); all servers locked and rechecked; no grant revoked and no server revoked since its grant, else 409 `GrantRevokedSinceApproval`; client id free, else 409 `ClientIDInUse`; sets `expires_at` | `agent_profile_access_granted` or `agent_profile_team_approved`, then `agent_profile_published` | 200 |
| P6 | pending expired | grant or team approval | unchanged; earlier grants lapse | owner team of the server, or the profile's team | as P4 or P4b up to the expiry check | `grant_lapsed` per unrevoked grant in the expired generation, once; `approval_expired` | 410 `Expired` |
| P7 | Published | `POST …/revocation` without `serverRef` | Revoked, pending cleared, generation blocked, client id released | profile's owner team or platform team | operatorOr (`api/agents_http.go`); reason; published and not revoked, else 409 `NotPublished` (`api/agents_lifecycle.go`) | `agent_profile_revoked` with `reason`, `blocked: true`, `by` | 200 |
| P8 | Published | `POST …/revocation` with `serverRef` | Published, grant revoked | owner team of the server | grantTeamGuard (`:424`); grantVisible (`:985`); published (`:989`); active grant, else 409 `NoActiveGrant` (`:993-1000`) | `agent_profile_access_revoked` (`:1005`) | 200 |
| P9 | Published | time passes 6 months | Expired (derived) | system (no write) | client id released lazily on the next claim of the same id (`:744-754`); jobs refuse it (`api/apis_jobs.go:84-85`) | none | n/a |
| P10 | none | dev seed | Draft by `System`, needs resubmit | system | dev clusters only (`api/agents.go:167`) | `agent_profile_submitted` (`api/apis_agents.go:1035`) | n/a |

There is no rollback for profiles.

```mermaid
stateDiagram-v2
    [*] --> Draft: P1 create / P10 seed
    Draft --> Draft: P3 resubmit / P4 partial grant
    Draft --> Published: P5 last grant or team approval
    Published --> Published: P3 pending set / P5 new generation / P8 revoke one grant
    Published --> Expired: P9 six months (derived)
    Published --> Revoked: P7 revoke (owner or platform)
    Expired --> Published: P3 + P5 resubmit and grant
    Revoked --> Published: P3 + P5 resubmit and grant
    Expired --> Revoked: P7 (revoked flag on a lapsed profile)
```

## AgentJob

### States

`runtime_jobs.state IN ('queued','leased','succeeded','failed','cancelled','killed')`
and `command IN ('continue','cancel','kill')`
(`store/migrations/004_runtime_jobs.sql:9-15`). Leases in `runtime_leases`.
Kill switches in `runtime_kill_switches`, scope `global` or `team:<name>`
(`004_runtime_jobs.sql:39-40`). Conditions: `Queued`, `Running`, `Succeeded`, `Failed` (also for `cancelled`, reason `Cancelled`), `Killed`
(`scanJob` in `api/apis_jobs.go`).

### Transitions

| # | From | Event | To | Actor | Preconditions | Audit | HTTP |
| --- | --- | --- | --- | --- | --- | --- | --- |
| J1 | none | `POST agentjobs` | queued | person in ns, or app of a published profile in ns | jobScope: unknown client 401 `UnknownClient`, other ns 404 (`api/apis_jobs.go:164-179`); live profile with active grants: profile not revoked/blocked, approved, verified, unexpired, every grant unrevoked and its MCP server published with a route and no version revoked at or after the grant (`:84-141`, `:353-379`, `:429-435`); delegated orderer needs issuer and subject, else 503 `OrdererUnknown` (`:391-393`); same name and spec returns existing, other spec 409 `AlreadyExists` (`:396-413`); kill switch off, else 503 `KillSwitchOn` (`:419-428`) | `job_created` (`:446`) | 201 (200 on idempotent retry) |
| J2 | queued | `POST /runtime/v1/claim` | leased | runtime (system) | team in runtime's teams, shared kill-switch lock, no kill switch, `jobProfileLive` (bound profile generation and all its grants and servers live), oldest first (`api/jobs.go:357-358`, `:402-409`); same token returns the same lease, or 410 `LeaseEnded` if ended, expired, killed, under a kill switch, or `jobProfileLive` is false (`:373-399`, `:435-454`) | `job_claimed` (`:423`) | 200 |
| J3 | leased | heartbeat, command continue | leased (lease extended), or `cancel` if `jobProfileLive` is false | runtime | lease held and not expired, else 410 `LeaseEnded` or 404 (`:457-475`); dead profile, revoked grant or revoked/unpublished server turns `continue` into `cancel` (`:493-508`) | none on continue (`:519-520`); `job_cancel` + `cancel_delivered` when profile/grants die | 200 |
| J4 | leased | heartbeat, command cancel | leased, lease capped at one TTL | runtime | as J3 | `cancel_delivered` on first delivery (`:523-534`) | 200 |
| J5 | leased | heartbeat, command kill or kill switch on | killed, lease ended | runtime | as J3 (`:486-518`) | `kill_delivered` (`:517`) | 200 |
| J6 | leased | `complete`/`fail`, kill pending or switch on | killed | runtime | as J3; kill wins over the reported result (`:549-565`) | `job_killed` (`:573`) | 200 |
| J7 | leased | `complete`/`fail` (not `sandbox_rejected`), cancel pending or `jobProfileLive` false | cancelled | runtime | as J3 (`:553-562`) | `job_cancelled` | 200 |
| J8 | leased | `complete` | succeeded | runtime | as J3, and `jobProfileLive` true | `job_succeeded` | 200 |
| J9 | leased | `fail` | failed | runtime | as J3, and `jobProfileLive` true, or code `sandbox_rejected` (never requeued, beats cancel, #3566) | `job_failed` | 200 |
| J10 | leased | lease expires (sweeper or claim) | killed / cancelled / queued (requeue, attempts left) / failed | system | `SKIP LOCKED` sweep under shared kill-switch lock; active kill switch kills instead of requeueing, and `NOT EXISTS (jobProfileLive)` cancels instead of requeueing (`api/jobs.go:256-304`, `:291-293`) | `lease_expired` with `after` (`:299`) | n/a |
| J11 | queued | `POST …/termination` Cancel | cancelled | orderer (same client and subject) | jobScope (`api/apis_jobs.go:464`, checks profile only, not individual grants/servers); mode and reason ≤ 500, else 400 (`:471-474`); own job by name, else 404 (`:477-480`) | `job_cancel` (`api/jobs.go:172`) | 200 |
| J12 | queued | termination Kill | killed | orderer | as J11 | `job_kill` | 200 |
| J13 | leased | termination Cancel or Kill | leased, command set | orderer | as J11; kill already set, else 409 `AlreadyKilling` (`api/jobs.go:162-165`) | `job_cancel`/`job_kill` | 200 |
| J14 | terminal | termination | unchanged | orderer | 409 `JobNotActive` (`api/jobs.go:166-167`) | none | 409 |
| J15 | queued | `POST …/killswitches/{global,team}/engage` | cancelled | operator group | exclusive kill-switch lock; team scope cancels that team's queued jobs, global cancels all queued jobs (`api/jobs.go:185-251`) | `kill_switch` (`:218`) + batched `job_cancel` per job (`:245-249`) | 200 |

Kill switch: `POST …/killswitches/global/{engage,release}` and
`…/namespaces/{ns}/killswitches/team/{engage,release}` (`api/killswitch.go`),
operator group only, else 403 `NotOperatorTeam`; reason required. The
`PUT /admin/v1` route is removed (#3640). Audit `kill_switch` (`:217`). Turning a switch on cancels every
queued job in scope with a `job_cancel` audit row each (J15), blocks J1 and J2
under the shared kill-switch lock, and kills leased jobs on J5, J6 and J10.

```mermaid
stateDiagram-v2
    [*] --> queued: J1 create
    queued --> leased: J2 claim
    leased --> leased: J3 heartbeat / J4 cancel delivered / J13 command set
    leased --> queued: J10 lease expired, requeue
    leased --> killed: J5 / J6 / J10
    leased --> cancelled: J7 / J10
    leased --> succeeded: J8
    leased --> failed: J9 / J10
    queued --> cancelled: J11 / J15
    queued --> killed: J12
    succeeded --> [*]
    failed --> [*]
    cancelled --> [*]
    killed --> [*]
```

## Questions for the walkthrough

Questions for the walkthrough, most important first.

1. **Revoke leaves the pending generation approvable (S10).** `revokeServer`
   does not clear `pending_version` (`api/servers_lifecycle.go:274`), and
   `approveServer` does not check status (`:198`). A generation submitted
   before a revocation can bring the server back with one platform approval.
   Intended restart path, or should revoke drop the pending generation?
2. **Rollback runs no escalation check (S8).** Rollback only requires the
   target to have `approved_via` set (`:321-327`). It may return to a
   generation with more tools or a lower risk than the current one, which
   `Classify` treats as an escalation on submit (`model/escalation.go:87-95`).
   #3062 says a shrinking rollback always passes; is a widening one meant to
   pass too, because it was approved once?
3. **Two meanings of "expired".** Reason `Expired` (410) is a pending
   generation older than 30 days (`api/agents.go:96-97`). Condition
   `Expired`/`ApprovalExpired` is a published profile older than 6 months
   (`api/apis_agents.go:688`, `:728-737`). MCPServer has no expiry condition
   at all, and `PendingApproval` stays `True` after a pending generation
   expires on both kinds (`api/servers_read.go:243`,
   `api/apis_agents.go:735`). Rename one, and add `PendingExpired`?
4. **Profile grants keep the four-eyes rule that servers dropped.**
   `grantProfile` refuses the submitter with 403 `SelfApproval`
   (`api/apis_agents.go:903-904`); server approval allows it and marks
   `self_approved` (`api/servers_lifecycle.go:236`). Grants also skip the
   `ApproverNoOid` check that servers have (`:219-221`), so an empty oid
   reaches the `::uuid` cast at `api/apis_agents.go:914` (likely 500, not
   verified). Align?
5. **Queued jobs stay `queued` after their profile or a grant dies.** J2
   (`api/jobs.go:350-354`, `:380-397`), J3 (`:436-451`), J7-J9 (`:496-508`),
   and J10 (`:243`) all check `jobProfileLive`, so a dead profile, revoked
   grant, or revoked/unpublished server never runs or requeues. Queued jobs
   still sit in `queued` instead of moving to `cancelled`; should revoke or
   expiry cancel them eagerly?
6. **Profile expiry is never written.** Expiry is computed at read time; the
   client id is released only when someone claims the same id
   (`api/apis_agents.go:744-754`, a marked shortcut). Is a sweeper needed
   before prod, as the comment says?
7. **Policy in CHECK constraints.** `server_versions_auto_has_no_approver`
   (`store/migrations/014_platform_approval.sql:20-21`) encodes "auto has no
   approver"; `servers_published_status` (`002_write.sql:6`) ties `draft` to
   a NULL pointer, so "revoked before ever published" cannot exist. The
   four-eyes CHECKs (`002_write.sql:17`, `005_v1alpha1.sql:22-23`) needed a
   migration to drop (`014_platform_approval.sql:14-15`). Per #3074 step 3,
   which of these are shape and which are policy to move into `Decide`?
8. **Status representations overlap.** Servers keep `status` plus two
   pointers; profiles keep a `revoked` flag plus pointers plus per-generation
   `revoked_at`/`blocked`. Revoked-by-whom comes from `resource_status`
   (`api/servers_read.go:225-229`), which only the audit trigger writes
   (`store/migrations/009_identity_retention.sql:45-78`). One stored state
   per kind?
9. **Blocked only on revoke for servers.** Servers block at revocation
   (`block: true`, `api/servers_lifecycle.go`). Answered for `AgentProfile` in
   #3151: every full revocation of a profile version sets `blocked = true`
   (no opt-in flag) and clears `pending_generation`, and `grantProfile`
   refuses blocked content and pending generations created at or before the
   latest revocation.
10. **Kill switch cancels queued jobs (resolved in #3150).** Turning a switch on
    cancels queued jobs in scope with a `job_cancel` audit row each (J15),
    `Claim` takes the shared kill-switch lock (J2), and `expireLeases` kills
    in-scope leases instead of requeueing them (J10).
11. **Legacy approvals escalate forever.** A server whose published
    generation has `approved_via IS NULL` escalates every change
    (`api/servers_lifecycle.go:152-154`) and cannot be rolled back to.
    Is a one-off backfill wanted, or is this the migration path?
12. **Partial grants before expiry (resolved in #3152).** `grant_lapsed`
    identifies the generation and records the server and content hash, once
    per grant: `agent_profile_grants.lapsed_at` is set in the same transaction,
    so audit retention cannot make a lapse be logged again. Replacing a pending
    generation (P3) records the lapse immediately and writes no
    `approval_expired`. Expiry writes nothing until a grant attempt observes
    it (P6), which records the lapse and `approval_expired` together.
