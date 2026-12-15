# fleet-control states and transitions

Inventory of every state and transition for `MCPServer`, `AgentProfile` and
the kjøring (`AgentRun`), read from the code (step 1 of #3074; the kjøring since #3812). It describes what
the code does today, not what it should do. The walkthrough (step 2) marks
each row as intended, bug or missing; the questions are at the end.

All paths are relative to `apps/fleet-control/internal/`. HTTP routes are
under `/apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/`
(`api/apis.go:245-275`).

## Summary

| Kind | Stored states | Derived states | Transitions |
| --- | --- | --- | --- |
| MCPServer | 3: `draft`, `published`, `revoked` | pending (live or expired), blocked generation | 10 |
| AgentProfile | 3: draft (never published), published, revoked | pending (live or expired), blocked generation, expired approval, revoked grant | 10 |
| Kjøring (AgentRun) | 5: `Queued`, `Running`, `Succeeded`, `Failed`, `Killed` | lease live or ended, kill switch | 9 |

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
  expiry writes `approval_expired` and answers 410 `PendingExpired`. For agent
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
`self_approved` matches the people on the row (`014_platform_approval.sql:17-19`). A generation of CI origin is never `self_approved` (`20261208T1900_approval_hardening.sql`), and since `20261209T1400` no new row is (F181).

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
| S4 | Published | `PUT`, change does not escalate | Published (new generation), pending cleared | owner team | as S3, then route lock, registry name free, else 409 `RegistryNameTaken`; routes budget, else 409 `OverSnapshotBudget`/`OverTeamBudget`/`InvalidSnapshot` (`api/servers_lifecycle.go:161-186`, `api/snapshot.go:156-172`) | `auto_published`, `approvedBy: auto` (`:184`); F183: `consumer_access_changed` on a level change and `grant.revoked_by_level` for each `Level` grant the new spec no longer covers (`api/consumer_access.go`) | 200 |
| S5 | any + pending | `POST …/approval` | Published, pending cleared | platform team | approverGuard: owner team outside platform gets 403 `NotPlatformTeam`, others 404 (`api/servers_http.go:169-177`); generation is the pending one, else 409 `GenerationNotPending` (`api/servers_lifecycle.go:198-200`); not expired (S6); hash matches, else 409 `ContentHashMismatch` (`:215-216`); submitter is a User with oid, else 403 `SubmitterNotPerson` (`:217-218`); approver has oid, else 403 `ApproverNoOid` (`:219-221`); platform team again (`:222-223`); registry name rule (`registryNameUsable`: own prefix, or an external name without upstream not from CI), else 422 `RegistryNameNotYours`; a server without upstream has `dataCategory`, else 422 `Invalid`; not blocked (`:228`); not `Fortrolig` with a write tool, else 422 `Invalid` (`api/servers_validate.go`, `validateConfidentialToolRisk`); route lock; no remote URL another published server has, else 409 `RemoteURLTaken`; registry name free (`:243-245`); routes budget (`:248`). Self-approval refused for everyone, team copilot and dev-* included (F181): 403 `SelfApproval`; the trigger `server_versions_no_self_approval` refuses a new `self_approved` row; valid `consumerAccess`, else 422 `Invalid` (F183) | `approved_published`, outcome `approved`; F183: `consumer_access_changed`, `grant.revoked_by_level`, and after commit `grant.granted_by_level` on pending profiles the widening covers | 200 |
| S6 | any + pending expired | `POST …/approval` | unchanged | platform team | as S5 up to the expiry check | `approval_expired` (`:209-213`) | 410 `PendingExpired` |
| S7 | Published | `POST …/revocation` | Revoked; generation `revoked_at`, and `blocked` if `block: true` | owner team or platform team | operatorOr: others 404 (`api/servers_http.go:181-189`); reason (`:211`); status is published, else 409 `NotPublished` (`api/servers_lifecycle.go:271-273`) | `revoked` with `by`, `blocked` (`:280`) | 200 |
| S8 | Published | `POST …/rollback` | Published (earlier generation) | owner team only | member of ns (`api/servers_http.go:226`); reason (`:239`); route lock first (`api/servers_lifecycle.go:293`); status published, else 409 `RollbackRevoked` (`:297-299`); `fromGeneration` is the published one, else 409 `FromGenerationMismatch` (`:300-302`); target earlier and once published, else 409 `RollbackTargetNotEligible` (`:309-315`); target `approved_via` not NULL, else 409 `RollbackTargetNotApproved` (`:321-327`); target not blocked/revoked/same content as either, else 409 `GenerationBlocked`/`GenerationRevoked`/`ContentRefused` (`:328-339`); registry name rule (`registryNameUsable`), else 422 `RegistryNameNotYours`; no remote URL another published server has, else 409 `RemoteURLTaken`; not `Fortrolig` with a write tool, else 422 `Invalid` (`validateConfidentialToolRisk`); valid `consumerAccess`, else 422 `Invalid`; target level gives no more access than the published one, else 409 `RollbackTargetNotApproved` (F183); registry name free, else 409 `RegistryNameTaken` (`:340-347`); routes budget (`:349`). No `Classify` | `rolled_back` (`:352`) | 200 |
| S9 | Revoked | `PUT` (any change, even same content) | Revoked + pending | owner team | as S3; always escalates because status is not published (`:143-144`) | `draft_submitted` | 200 |
| S10 | Revoked + pending | `POST …/approval` | Published | platform team | as S5; approve does not check status, and revoke leaves `pending_version` in place (`:274`) | `approved_published` | 200 |

Revoke is final for that generation: rollback never returns to it
(`api/servers_lifecycle.go:263-264`, `:335-336`).

```mermaid
stateDiagram-v2
    [*] --> Draft: S1 create (always escalates)
    Draft --> Draft: S3 resubmit (pending replaced)
    Draft --> Published: S5 approve (platform)
    Published --> Published: S4 auto-publish / S8 rollback / S3 pending set / S5 approve
    Published --> Revoked: S7 revoke (owner or platform)
    Revoked --> Revoked: S9 resubmit (pending set)
    Revoked --> Published: S10 approve pending
    note right of Draft
        Pending expires after 30 days (derived).
        Approve then gives 410 PendingExpired (S6).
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
| Revoked grant | `agent_profile_grants.revoked_at` | One server's grant removed; profile stays published, `Ready` is `False` (`GrantRevoked`). |
| + Pending expired | derived, 30 days (`api/apis_agents.go:509`) | `PendingApproval` stays `True` (`:735`). |
| Needs resubmit | pending submitted by a non-User | Seeded draft; nobody can grant it (`api/apis_agents.go:665`). |

Profiles carry no app identity since migration `20261208T2330_workload_bindings.sql` (#3756).

Conditions (`api/apis_agents.go:690-740`): `Published`, `PendingApproval`
(`AwaitingGrant`, `AwaitingOperatorApproval` once every grant is given and team copilot must approve), `Revoked`, `Expired` (`ApprovalExpired`),
`Ready`
(`Serving`/`ToolsMissing`/`GrantRevoked`/`ApprovalExpired`/`Revoked`/`PendingApproval`); `GrantRevoked` is `False`: a grant on the published generation is revoked, so runs are refused.

### Transitions

| # | From | Event | To | Actor | Preconditions | Audit | HTTP |
| --- | --- | --- | --- | --- | --- | --- | --- |
| P1 | none | `POST agentprofiles` | Draft | profile's owner team | member of ns (`api/agents_http.go`); spec valid (`api/agents_validate.go`); every granted server published behind the gateway with the tools, else 422; name free, else 409 `AlreadyExists`; not blocked or previously revoked content, else 422 `ContentBlocked` (`api/agents_lifecycle.go`); issuer configured, else 503 `IssuerNotConfigured` ; a person submitter gives every grant on the team's own servers at once (F180), and on another team's server whose `consumerAccess` covers every tool asked for (F183, `api/consumer_access.go`) | `agent_profile_submitted`, `agent_profile_access_granted` (`role: team-self`), `grant.granted_by_level`, and `agent_profile_published` when nothing else is missing | 201 |
| P2 | any | `PUT`, same spec as live pending or published, not revoked, and (F183) the published generation has no `Level` grant a narrowing revoked | unchanged | owner team | (`api/agents_lifecycle.go`) | `metadata_updated` | 200 |
| P3 | any (Draft, Published, Revoked, Expired) | `PUT`, new generation | same + pending (replaces older pending; its grants lapse) | owner team | as P1 plus resourceVersion | `grant_lapsed` per unrevoked grant in the replaced generation, once; `agent_profile_submitted` | 200 |
| P4 | pending | `POST …/approval` with `serverRef`, not the last approval | Partially granted | owner team of the granted MCP server | grantTeamGuard: profile team gets 403 `NotServerOwnerTeam`, others 404 (`api/agents_http.go`); grantVisible 404 before any state is revealed (`api/agents_lifecycle.go`); pending generation, else 409 `GenerationNotPending`; submitter is a User with oid, else 403 `SubmitterNotPerson`, before any hash or state conflict; grant in generation, else 409 `GrantNotInGeneration`; created after the latest revocation, else 409 `ProfileRevoked`; not expired (P6); grant hash and `spec_hash` valid, else 409 `ContentHashMismatch`; granter is not the submitter, else 403 `SelfApproval`; not blocked or previously revoked content, else 422 `ContentBlocked`; server still published with the tools; not granted twice, else 409 `AlreadyGranted` | `agent_profile_access_granted` | 200 |
| P5 | pending | submit with only own-team grants, or the last cross-team grant or operator approval; or (F183) a team copilot approval of a server widening that covers the last missing grant (`grantPendingByLevel`) | Published, pending cleared, `revoked = false` | profile's team (submit), owner team of the server, or team copilot | as P1/P3, P4 or the operator approval; publishes when every grant exists and team copilot has approved where needed (F180: no team approval); all servers locked and rechecked; no grant revoked and no server revoked since its grant, else 409 `GrantRevokedSinceApproval`; sets `expires_at`; queues a notice in the same transaction | `agent_profile_published` with `role` (`team-self`, `grant`, `operator`) | 200 |
| P6 | pending expired | grant or operator approval | unchanged; earlier grants lapse | owner team of the server, or team copilot | as P4 up to the expiry check | `grant_lapsed` per unrevoked grant in the expired generation, once; `approval_expired` | 410 `PendingExpired` |
| P7 | Published | `POST …/revocation` without `serverRef` | Revoked, pending cleared, generation blocked | profile's owner team or platform team | operatorOr (`api/agents_http.go`); reason; published and not revoked, else 409 `NotPublished` (`api/agents_lifecycle.go`) | `agent_profile_revoked` with `reason`, `blocked: true`, `by` | 200 |
| P8 | Published | `POST …/revocation` with `serverRef` | Published, grant revoked | owner team of the server | grantTeamGuard (`:424`); grantVisible (`:985`); published (`:989`); active grant, else 409 `NoActiveGrant` (`:993-1000`) | `agent_profile_access_revoked` (`:1005`) | 200 |
| P9 | Published | time passes 6 months | Expired (derived) | system (no write) | kjøringer refuse it (`runProfileLive`, `api/runs.go`) | none | n/a |
| P10 | none | dev seed | Draft by `System`, needs resubmit | system | dev clusters only (`api/agents.go:167`) | `agent_profile_submitted` (`api/apis_agents.go:1035`) | n/a |

There is no rollback for profiles. Which apps may order with a profile is a WorkloadBinding (#3756); see the fleet-control README.

```mermaid
stateDiagram-v2
    [*] --> Draft: P1 create / P10 seed
    Draft --> Draft: P3 resubmit / P4 partial grant
    Draft --> Published: P5 submit or last grant
    Published --> Published: P3 pending set / P5 new generation / P8 revoke one grant
    Published --> Expired: P9 six months (derived)
    Published --> Revoked: P7 revoke (owner or platform)
    Expired --> Published: P3 + P5 resubmit and grant
    Revoked --> Published: P3 + P5 resubmit and grant
    Expired --> Revoked: P7 (revoked flag on a lapsed profile)
```

## Kjøring (AgentRun)

### States

`agent_runs.state IN ('Queued','Running','Succeeded','Failed','Killed')` with a
`reason` from the cause catalogue (`store/migrations/20261209T1500_agent_sessions.sql`).
One lease per kjøring in `run_leases`, at most one live kjøring per agentøkt
(`agent_runs_one_live`). A kjøring is never retried. Kill switches in
`runtime_kill_switches`, scope `global`, `ci` (stops `applysets` only, no kjøring) or `team:<name>`. Kjøringer are created
by the agentøkt routes: create, messages and decision.

### Transitions

| # | From | Event | To | Actor | Preconditions | Audit | HTTP |
| --- | --- | --- | --- | --- | --- | --- | --- |
| R1 | Queued | `POST /runtime/v1/claim` | Running | runtime | team served by an approved RuntimeBinding, agentøkt open, before the deadline, no kill switch, `runProfileLive`; budget hold reserved first; same token returns the same lease (`api/runs.go` `Claim`) | `run_claimed` | 200 |
| R2 | Queued | claim, nothing left on the agentøkt's budget | Killed `BudgetExceeded`, agentøkt Closed | runtime | as R1 (`reserveRun`, `api/budget.go`) | `run_ended` | 204 |
| R3 | Running | heartbeat | Running, lease extended up to the deadline | runtime | pair live (`lockRun`) | none | 200 |
| R4 | Running | heartbeat or finish, kill switch on or profile dead | Killed `KillSwitch` / `ProfileRevoked` | runtime | pair live | `run_ended` | 410 / 204 |
| R5 | Running | `complete` | Succeeded `Completed` or `AwaitingInput` | runtime | pair live; other reasons become `HarnessError` (Failed) | `run_ended` | 204 |
| R6 | Running | `fail` | Failed with the reported reason, or `HarnessError` | runtime | pair live | `run_ended` | 204 |
| R7 | Running | lease expires (sweeper) | Failed `Interrupted` or `DeadlineExceeded` | system | `SKIP LOCKED` sweep under the shared kill-switch lock (`SweepLeases`) | `run_ended` | n/a |
| R8 | Queued, Running | kill switch engaged (button or break-glass) | Killed `KillSwitch` | operator group | exclusive kill-switch lock (`SetKillSwitch`, `fleet_pause_engage`) | `kill_switch` + `run_ended` per kjøring | 200 |
| R9 | Queued, Running | profile type changed or revoked | Killed `ProfileChanged` / `ProfileRevoked`, agentøkt Closed | profile owner | `killProfileRuns` (`api/runs.go`) | `run_ended` | n/a |

Every end (R2, R4 to R9) ends the lease, deletes the person token and settles
the budget in the same transaction, and a kjøring ends once.

```mermaid
stateDiagram-v2
    [*] --> Queued: created with the agentøkt, a message or a decision
    Queued --> Running: R1 claim
    Queued --> Killed: R2 / R8 / R9
    Running --> Running: R3 heartbeat
    Running --> Succeeded: R5
    Running --> Failed: R5 / R6 / R7
    Running --> Killed: R4 / R8 / R9
    Succeeded --> [*]
    Failed --> [*]
    Killed --> [*]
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
3. **Two meanings of "expired" (decided, #3148).** Reason `PendingExpired`
   (410) is a pending generation older than 30 days (`api/agents.go`).
   Condition `Expired`/`ApprovalExpired`, and `Ready` reason
   `ApprovalExpired`, is a published profile older than 6 months. Still
   open: MCPServer has no expiry condition at all, and `PendingApproval`
   stays `True` after a pending generation expires on both kinds
   (`api/servers_read.go`, `api/agents_read.go`).
4. **Grants skip a check servers have.** Self-approval is refused on both
   since F181. Grants skip the
   `ApproverNoOid` check that servers have (`:219-221`), so an empty oid
   reaches the `::uuid` cast at `api/apis_agents.go:914` (likely 500, not
   verified). Align?
5. **(AgentJob, removed in #3812.) Queued jobs stayed `queued` after their profile or a grant died.** J2
   (`api/jobs.go:350-354`, `:380-397`), J3 (`:436-451`), J7-J9 (`:496-508`),
   and J10 (`:243`) all check `jobProfileLive`, so a dead profile, revoked
   grant, or revoked/unpublished server never runs or requeues. Queued jobs
   still sit in `queued` instead of moving to `cancelled`; should revoke or
   expiry cancel them eagerly?
6. **Profile expiry is never written.** Expiry is computed at read time. Is a
   sweeper needed before prod?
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
10. **(AgentJob, removed in #3812.) Kill switch cancels queued jobs (resolved in #3150).** Turning a switch on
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
