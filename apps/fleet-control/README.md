# fleet-control

Single source of truth for the MCP registry and fleet-gateway routes (#2334). It serves a read-only internal API for fleet-gateway and mcp-registry, and a write API for teams. Prod has no ingress; dev has a naisdevice-only one on the `/apis/fleet.nav.no/v1alpha1` prefix (#3317). It runs in dev-gcp and prod-gcp (prod since 2026-11-25, #2855).

## Access

Every `/internal/v1` request needs an Entra app token (client credentials) from an allowed caller. fleet-control validates it with Texas and maps `azp` to a caller by the full client id from config, never by name.

| Endpoint                              | fleet-gateway | mcp-registry | fleet-gateway-runtime (dev only) |
| ------------------------------------- | ------------- | ------------ | -------------------------------- |
| `GET /internal/v1/snapshots/routes`   | yes           | no           | no                               |
| `GET /internal/v1/snapshots/registry` | no            | yes          | no                               |
| `GET /internal/v1/runtime/leases` (only with `FLEET_LEASE_LOOKUP=on`) | yes | no | yes |
| `POST /internal/v1/runtime/leases/budget` (only with `FLEET_LEASE_LOOKUP=on`) | no | no | yes |
| `GET /internal/v1/runtime/orderertokens` (only with the orderer token variables) | yes | no | no |

Missing or invalid token, or a user token: 401. Valid app token from another caller: 403. Texas unreachable or failing: 503. None of them return data.

`accessPolicy.inbound` admits the same apps at the network layer; fleet-gateway-runtime only in dev.

## Write API

Teams register and change servers through `/apis/fleet.nav.no/v1alpha1` (see below). Every `/admin/v1` route is gone and answers 404 or 405 (#2895, #3640).

Every request needs a person's Entra token that my-copilot obtained on their behalf (OBO), with `azp` equal to `MY_COPILOT_CLIENT_ID` (in dev, prod my-copilot is also accepted, for `GET .../whoami` only unless `FLEET_PROD_CALLER_ROUTES` opens more, see below), a `NAVident` and a `preferred_username` (used for team membership). App tokens and guest accounts are refused: `idtyp` must be absent or `user`, and `acct` must be 0 when present; without `acct` the token needs `tid` equal to `AZURE_APP_TENANT_ID` and no `#EXT#` in `preferred_username`. Input is validated: names, target, upstream URL, tools and the registry entry. A registry name belongs to the team (#2853): team `<ns>` may use `no.nav.<ns>/<name>` or `io.github.navikt/<ns>`. The platform team (`FLEET_CONTROL_OPERATOR_TEAM`) may use any name. See [External MCP servers](#external-mcp-servers) for vendor names such as `com.atlassian/*`. Names under another team's `no.nav.` or `io.github.navikt` prefix are always refused. Registry names are unique regardless of case; the first approved one wins (409 `RegistryNameTaken`), and a pending generation reserves nothing. Names published before this rule stay; startup logs those the rule now refuses as `published registry names outside their team's prefix`, and a rollback to one is refused. Every change writes a row to `audit_events` with the actor and the state before and after, in the same transaction as the change. Writes to one server lock its row, so concurrent approvals publish once.

| Answer | Meaning                                                                  |
| ------ | ------------------------------------------------------------------------ |
| 400    | Invalid name or body                                                     |
| 401    | Missing or invalid token, app token, or a token from another client      |
| 403    | Approving as an owner team outside the platform team (`NotPlatformTeam`), or a submitter or approver without an oid. Nobody approves their own submission (`SelfApproval`, F181) |
| 404    | Unknown server, or not a member of the owning team                       |
| 409    | Not the pending version, wrong hash, wrong state, or registry name taken |
| 503    | Texas, team lookup or Postgres unavailable                               |

Not built yet: `force` for the shrink guard.

### External MCP servers

A team registers a remote MCP server that does not run through fleet-gateway (vendor SaaS or self-hosted) as a server without `upstream`. Rules (design v2, 2026-12-15):

- **Name.** A team may request a name outside `no.nav.` and `io.github.navikt` (an external name, for example `com.atlassian/mcp`) for a server without upstream. Only a person may request one; fleet-deploy (CI) gets 422 `RegistryNameNotYours`, and approval refuses a CI generation with one. The platform team approves it, and every later change to it escalates, text included. Submission, approval, rollback and the startup log apply the same rule. There is no API to move an external name to another team; the platform team does it by hand for now.
- **Remote only.** A new server without upstream from a team other than the platform team, and every server with an external name, publishes only `name`, `title`, `description`, `version`, `websiteUrl`, `repository`, `tags` and `remotes`. Each remote has `type` `streamable-http` or `sse`, an https `url` without query or fragment, and `headers` with `name` and `description` only: a header value would be published to everyone. Anything else is 422. Approval re-checks this, and so does rollback for an external name, so a generation an older image accepted cannot publish such keys.
- **Unique remote URL.** A remote URL another published server has is refused with 409 `RemoteURLTaken`, naming that server. URLs compare by scheme, host in lower case, port unless 443, path without trailing slash, and query. Gateway and loopback remotes are not compared; a revoked server frees its URLs. Submission checks without the routes lock (advisory); approval, auto-publish and rollback check under it. A URL the server already publishes stays allowed, so duplicates from before the rule keep working; startup logs them as `remote URLs published by more than one server`. The check catches obvious duplicates; the approver is the real gate.
- **`dataCategory`.** Required for every new generation of a server without upstream, checked after the unchanged-content match, so an unchanged re-apply or a label-only PUT of an older spec still passes. Approval refuses a pending generation without it; submit it again. `Fortrolig` is allowed.
- **`spec.auth`.** `{"method": "oauth" | "pat" | "none", "note": "..."}`, only without upstream. `note` is untrusted text of at most 512 bytes without control characters except newline. Not part of the registry entry, the catalogue or the Slack notice.

## Agent profiles (#2582)

An agent profile says which caller app may use which tools on which gateway routes, on behalf of a signed-in user. fleet-gateway does not enforce profiles yet; this slice stores and serves them.

- A profile says what an agent may do. It names no app: which Nais workloads may order with it is a WorkloadBinding (#3756, below).
- Mode is `delegated` only. fleet-control rejects agent principals, in the API and in the schema.
- Grants list routes (`<namespace>/<name>`) and exact tool names. Every tool must be on the published route. Wildcards are rejected. `max_risk` is `read`.
- Quotas, DPIA owner and reference are required.
- A profile starts as `draft`. A person's submission grants the routes on the team's own servers (F180); another team's route needs a person from that team, never the author, unless the server's `consumerAccess` covers every tool asked for (F183, see «Consumer access per MCP server»). The first `Autonomous` generation also needs team copilot. Approval re-checks that the route is still published with the granted tools. Once every route has approved (F180: no team approval), the profile is `approved` and expires six months later. The owner team or a route owner can revoke it. Revocation is final. An expired profile is marked `expired` when a new profile needs its name or client id.
- Every change writes an audit event.

Agent profiles are written through `/apis/fleet.nav.no/v1alpha1/namespaces/{namespace}/agentprofiles` (#2748). The pre-v1alpha1 tables `agent_profiles` and `agent_profile_approvals` are dropped in migration `011` (#2895). `SEED_AGENTS_FILE` imports drafts on startup in dev only (`seed/agents.dev.json`, the Aksel Studio draft). The app refuses `SEED_AGENTS_FILE` outside dev-* clusters.

## API v1alpha1 (#2748)

`/apis/fleet.nav.no/v1alpha1` follows the design in copilot-intern `fleet/api-v1alpha1.md` (v0.6). It is Kubernetes-shaped JSON over REST on Postgres: `MCPServer`, `AgentProfile` and `WorkloadBinding` with `metadata`, `spec` and `status` (`metav1.Condition`), errors as `metav1.Status`.

- MCPServer `POST` and `PUT` accept an optional `Idempotency-Key`, scoped to the caller's `oid` and `azp`, the method and the path. A key stored before `azp` was part of the scope is never replayed. Matching requests can replay the stored response for 24 hours after a fresh token and team check. Reusing a live key with a different body returns 409 `Conflict` with cause field `idempotency-key` before spec validation, as for AgentSession. The public adapter in `my-copilot` maps it to 400 `invalid_request` and carries the controller's `idempotency-key` cause field into `causes`. See the [Fleet v1 contract](../my-copilot/docs/fleet-v1-contract.md#4-503-rule-and-envelope).
- AgentSession `POST` (create), `messages` and `inputrequests/{id}/decision` accept the same optional `Idempotency-Key`. The key is scoped to the caller's `oid` and `azp`, the method and the path, and needs a person token. A matching retry within 24 hours passes the same access checks as a new request (token, team, binding, profile) and then gets the stored answer with `Idempotency-Replayed: true`; concurrent requests with the same key wait for the first. Only a successful answer is stored, in the same transaction as the write, so a refused write can be retried with the same key. Expired answers are deleted by the periodic sweep. Reusing a live key with a different body returns 409 with cause field `idempotency-key`. `Idempotency-Request-Hash` and `Idempotency-Replay-Only` are MCPServer `PUT` only.

- `?dryRun=All` on `POST` and `PUT` of `mcpservers`, `agentprofiles` and `workloadbindings`, and on `POST` of `repositorybindings`, runs the real write in a transaction that is always rolled back (#3717). Validation, authz, the widening calculation and every 409 are the same code, and so is the answer: the same status code and object. Nothing is kept: no rows, no audit event, no `Idempotency-Key` entry, no Slack notice. The one exception is sequences: a dry run uses up numbers from `resource_version` and `audit_events.id`, as the applyset preview does. So `metadata.resourceVersion` in its answer is never valid for a later `PUT`. Any other `dryRun` value, a key such as `dryrun`, a query string that cannot be parsed, or `dryRun` on any other route, is 400, before the route runs. `POST applysets` accepts `?dryRun=All` and ignores it: the mode comes from the GitHub token's event.
- An `applysets` call on `pull_request` (the preview) runs the apply's own submit in the same rolled-back transaction and answers, per object, `requiresApproval` and `approvals` from `DecideWrite` (#3818). No preview row is committed and no notice is sent. The sequences `fleet_resource_version` and `audit_events.id` can still advance. `ci_rate` and `ci_token_jti` are written before it, each in its own transaction.
- Every answer to these writes, dry or not, carries `Fleet-Requires-Approval: true|false` and `Fleet-Approvals`, a comma-separated list of what the resource still waits for: `Operator`, and `Grant:<namespace>/<name>` for each MCP server whose owner team has not yet given an agent profile its grant. For `MCPServer` and `AgentProfile` submits they, the body and the `ETag` are read in the write's own transaction; for the other writes they are read right after it, so a concurrent approval can show up in them. An `Idempotency-Key` replay carries neither.

- Writing a spec proposes it. `POST` and `PUT` make a new `generation` only when the spec changes; a label change keeps what is pending. `PUT` needs a fresh `metadata.resourceVersion`, otherwise 409.
- With `spec.dataCategory: Fortrolig`, every allowed tool must resolve to `read` or `propose`. Set `spec.defaultRisk` or `spec.toolRisk` to cover every tool; missing risk counts as `write`. If any tool resolves to `write`, submission, approval and rollback return 422 with cause `spec.toolRisk`, in every cluster and even with `spec.rosRef`.
- Any Nais team may submit servers and new versions in its own namespace (membership per Nais Console). A member of another team, the platform team included, gets 404.
- `spec` is always the published generation; the one awaiting approval is in `status.pending`, for the owner team and the platform team.
- `GET /apis/fleet.nav.no/v1alpha1/` is discovery, built from `routeTable`, the same table that admits callers and mounts every route: a resource and its subresources (`agentprofiles/approval`), with `namespaced` true when it has routes under `namespaces/{ns}`. History subresources have kind `AuditEvent`, and routes that only answer 405 are left out. Discovery lists the whole surface, so routes that need the operator group or fleet-ci answer 404 where those are not configured. A route without a row in `routeTable` is never mounted.
- An `AgentProfile` whose pending generation has no person as submitter (a seeded draft) has condition `ResubmitRequired=True` (reason `SubmitterNotPerson`); a person must submit it again before anyone can approve it.
- Every list under `/apis` pages the same way: 50 items by default, ordered by namespace and name (history newest first, apps by environment and name). Set `limit` to 1–200 and pass `metadata.continue` as `continue` with the same filters for the next page. `metadata` is always present; `continue` only when more items follow. The value is opaque and a key, not an offset, so items added before it do not shift the next page; the list is not frozen between requests. An invalid `limit` or `continue` is 400 `BadRequest`. Agent jobs do not page yet.
- Only the platform team (`FLEET_CONTROL_OPERATOR_TEAM`, `copilot`) approves, in every namespace, with `generation` and `contentHash` (`POST .../approval`) (owner decision 2026-11-26, #2634). The approver is never the submitter, by oid or NAVident, also for team copilot's own servers (F181, replaces the exception in F10): 403 `SelfApproval`. The audit row has `outcome: approved` and `submittedBy`. Owner-team members outside the platform team get 403, others 404. Unset team: nobody approves, and startup logs it. The platform team reads servers and agent profiles in every namespace, with their generations and history (`teamReader`, read only: editing and granting stay with the owner teams), and its list (`GET /apis/.../mcpservers`) adds every namespace with a pending generation, or with `?all=true` every namespace. Others' `?all=true` is ignored: their list stays their own teams. A person token without `oid` gets 401. A seeded submitter, or one from before v1alpha1, cannot be approved: a person submits again.
- Only a change that adds access waits for the platform team. Everything else publishes when submitted, in the same transaction and with the same route lock and snapshot budget as an approval. The audit row is `auto_published` with `approvedBy: auto` and `changed` (the spec fields that differ). `model.Classify` decides, and a field it does not know escalates. Escalations: the first version; a new allowed tool; any change to a kept tool's risk, raised or lowered (a tool without risk is `write`; agents are capped at `read`, so lowering widens access); any `dataCategory` change on a server with upstream, and a raise on one without (setting a class where none was counts as a raise unless it is `Aapen`); a changed or removed `auth`; a changed or removed `rosRef` (prod needs it for write tools); any `upstream` change, removal included; any registry field other than `description`, `title`, `version`, `websiteUrl` and `repository`; any other unknown spec field. Not escalations: removed tools, `readme`, `tools` (descriptions), an added `rosRef`, an added `auth` and the registry text above. On a server with an external name, every change escalates. An auto-published change sends the same Slack notice as an approval, with the changed fields. A server that is revoked, or whose published generation the platform team never approved, always escalates. An escalation waits for the platform team in dev-* too (F181; the dev exception from 2026-12-03 is gone).
- `contentHash` is `v1:sha256:` over the normalised spec (sets sorted) in RFC 8785 form. Hashes compare as whole strings. Agent profiles have one hash per grant, which the server's owner team approves.
- `server_versions.approved_via` records how a generation was published: `platform`, `auto` or `seed`. Generations approved by two owner-team members before 2026-11-26 have none. A database check keeps `self_approved` consistent with the approver and submitter on the row, and a trigger refuses any new self-approval (migration `20261209T1400`); rows from before stay. The database cannot check team membership, so the API enforces who approves.
- Agent profiles: the team decides alone (F180, replaces the team approval of #3583). A person's submission gives every grant on the team's own MCP servers at once (`agent_profile_access_granted` with `role: team-self`) and publishes when nothing else is missing. The owner team of another team's server still grants access to it («Gi tilgang»), unless its `consumerAccess` level covers the grant (F183), never the submitter, also when the submitter is in both teams. A seeded draft, or any submitter that is not a person, gets no grants and stays pending until a person submits it again. `POST .../approval` without `serverRef` is 422 `Invalid`. Every publish queues a notice to the team (see «Notices to the team»).
- `revocation` (one person in the owner team or `FLEET_CONTROL_OPERATOR_TEAM`) needs a `reason` and is final for that generation; `rollback` never lifts it and refuses revoked or blocked generations and their content with 409. `block: true` stops the content from ever being submitted again. The platform team may revoke an MCPServer in any namespace (owner decision 2026-11-26, #2752); change and rollback there stay closed to it. Rollback belongs to the owner team and goes only to a generation with `approved_via` set; any other target is 409. The audit row has the reason and `by: platform`, and the Slack notice goes to team copilot's channel.
- `mcpservercatalogentries` shows published, unrevoked servers to every signed-in person, with its own field list. Each entry carries the published `spec.consumerAccess` (`ApproveAll` when unset). The single entry also lists the live agent profiles with access (`status.consumers`, names only).
- `GET .../namespaces/{team}/apps` lists the team's Nais applications (name and environment) from the Nais Console API, for the registration wizard in `/fleet`. Members only (404 otherwise); 503 where no Console service account is bound.
- Non-members get 404 whether or not a resource exists. A failed team lookup is 503.

### AgentProfile principal (#3776)

Every AgentProfile has `spec.principal`: `Delegated` («På vegne av person») or `Autonomous` («På vegne av team»). It is required; any other value is 422, and the old `spec.mode` is an unknown field (400). An app that needs both gets two profiles and two bindings.

`spec.sandbox` is reserved for exactly one of `preset`, `toolchain` or `image` (#3717). For now only `{}` or `{"preset": "standard"}` is accepted, and both mean the same as no field, so it is not stored. Anything else is 400 `SandboxNotSupported`.

`spec.harness` is reserved for exactly one of `preset` or `image` (F179). For now only `{"preset": "opencode"}` or `{"preset": "openai-agents"}` (F178) is accepted; `{}` means no field, and Fleet chooses per run type. Anything else is 400 `HarnessNotSupported`. Changing the value is a new generation that needs approval like any widening.

- What each type may do is one table, `principalDefaults` in `internal/api/principal.go`. Validation and the order path read only that table. `Autonomous` is read-only: no MCP grants (422 `AutonomousNoMCP`), no pull requests, `maxRisk` no higher than `Delegated`. Lifting it later is a change to that row.
- The first `Autonomous` generation of a profile (create, a type change, or a re-create after revoke) also needs team copilot: `GET`/`POST namespaces/{ns}/agentprofiles/{name}/operatorapproval` with `{"generation", "contentHash"}`, operator group only. The approver is neither the submitter nor anyone who granted access in the generation (403 `SelfApproval`). A generation that does not need it gets 409 `OperatorApprovalNotNeeded`. `status.awaitingOperatorApproval` and `status.operatorApprovedBy` show the state. The operator group lists the queue with `GET /apis/fleet.nav.no/v1alpha1/agentprofiles?awaitingOperatorApproval=true`: profiles whose newest generation waits for team copilot and has not expired, as the full object, ordered by namespace and name, paged with `limit` (1-200, default 50) and `continue` from `metadata.continue`. Other persons get 403, app tokens 401. Without the parameter the route is the team list (`?awaitingApprovalBy=me`), and any other value is 400. A database trigger enforces the same rule on every publish.
- A type change is a widening. Publishing it ends the profile's queued and running kjøringer and closes their agentøkter (`ProfileChanged`). Every binding approved before that moment stops serving (`Ready` false, reason `ProfilePrincipalChanged`), also if the type later changes back, until the team submits it again; the binding's content hash includes the principal.
- Every agentøkt records the profile generation it was created under, and a kjøring's lease is live only while that generation and its grants still are. A person via `/fleet` may start an agentøkt with either type; a person through a Delegated app's binding only with that binding's Delegated profile (403 `PrincipalMismatch` otherwise). App tokens come with #3707.
- `spec.sessionVisibility` (`Team`, the default, or `ApproverOnly`) says who reads an Autonomous agentøkt's content. On a Delegated profile, or with another value, it is 400.
- `spec.runDeadline` is each kjøring's deadline as a duration (`15m`), from `5m` to `24h`; otherwise 400. Without it, the platform default (`FLEET_RUNTIME_MAX_JOB_RUNTIME`, 1 hour). Create, messages and decisions read it from the generation the agentøkt is locked to.
- A kjøring may spend 5 USD and an agentøkt 25 USD (`purposeLimits` in `internal/api/budget.go`).

### WorkloadBinding (#3756)

A WorkloadBinding says which Nais workloads may start agentøkter with an AgentProfile. The profile says what, the binding says who. Routes: `namespaces/{ns}/workloadbindings` with list, `GET`, `POST`, `PUT`, `POST {name}/revocation` and `GET {name}/history`, for members of `{ns}` (the platform team reads and may revoke). The operator group has `GET /apis/fleet.nav.no/v1alpha1/workloadbindings` (bindings waiting for it) and `GET`/`POST namespaces/{ns}/workloadbindings/{name}/operatorapproval`. App tokens reach none of them.

- `spec.profileRef.name` names an AgentProfile in the same namespace; another namespace is 422. `spec.workloads` lists 1 to 20 `{cluster, namespace, app}`, each in the binding's own namespace (422 otherwise).
- The team never writes a client id. fleet-control looks every workload up in `AZURE_APP_PRE_AUTHORIZED_APPS` on submit (one failure fails the submit: 403 `AppNotPreAuthorized` or 503 `IdentityLookupFailed`) and shows the result in `status.pendingWorkloads` and, once published, `status.workloads`. A `status` in the request is 400. `contentHash` covers the spec and the resolved client ids, so an approval is for the exact client ids. Before publishing, every client id is looked up again; a change is 409 `ClientIDChanged`, and the team submits again.
- One live binding per workload and per client id for each principal (409 `WorkloadInUse` or `ClientIDInUse`, checked on submit and by unique indexes on publish), so a token's `azp` resolves to one profile. Several workloads may share a profile.
- The team publishes alone (F180): a submit publishes at once unless it needs team copilot. Team copilot (the operator group) approves a workload or client id that is not live in any binding, and a switch of the published binding to `Autonomous` (`PendingApproval` reason `AwaitingOperatorApproval`); revoking a binding makes its workloads new again. A switch from `Autonomous` to `Delegated` is the team alone. Never the submitter (403 `SelfApproval`). If the app becomes known while the binding waits, applying the same spec again publishes it (the operator route answers 409 `AppAlreadyKnown`). The SQL function `workload_binding_needs_operator` decides for the API and for the publish trigger, which refuses any publish without team copilot when it is needed. A widening (`widening` stored at submit) queues a notice to the team.
- `revocation` takes the workloads out at once and ends the agentøkter its apps started: their kjøringer are `Killed` with reason `BindingRevoked`, the agentøkter close. A narrowing kills their running kjøringer (`BindingNarrowed`) and leaves the agentøkter open.
- Conditions: `Approved`, `PendingApproval`, `IdentityVerified`, `Revoked`, `Ready`. `Ready` is computed on read: the binding is published and its profile is published with active grants (`AgentProfileNotReady` otherwise).
- Migration `20261208T2330` drops the profile identity (F146): every app is down until its team applies a binding and it is approved.
- Migration `20261209T1400` (F180) closes what waited only for the team, decided from the rows under a table lock: a RepositoryBinding without approval is revoked (`revoked_reason` `F162 drop-team-approval`); a WorkloadBinding or AgentProfile generation that needs neither team copilot nor another team's grant loses its pending generation, with the audit row `pending_closed` by `System` (a profile's grants get `lapsed_at`). A profile generation that still waits for team copilot or another team's grant stays, and its grants on its own team's servers are given in the submitter's name; with a submitter that is not a person it is closed. The team submits again.

### Agentøkter og kjøringer (#3812)

An agentøkt is a conversation with an agent under one AgentProfile generation. Each turn is a kjøring, which fleet-runtime claims and runs once; a kjøring is never retried. The AgentJob API is gone: migration `20261209T1200` drops its tables and rows. fleet-runtime's routes and the internal gateway routes are in Run API for fleet-runtime and `docs/fleet-runtime-run-contract.md`.

Routes under `namespaces/{ns}/agentsessions`, for a person via `/fleet` (a member of `{ns}`) or through one of the team's apps. Through an app with a Delegated profile, membership is not required: every grant reaches its server with the person's own token, so the app decides who its users are (okter-design 6.1 and 14.13). The team's Autonomous agentøkter need membership now on every route:

| Route | What |
|---|---|
| `GET` list, `GET {name}` | Metadata for the team and team copilot. The app list holds what the person started through it and, for a member, the team's Autonomous agentøkter. `limit`/`continue`. Under Pause (the kill switch) an open agentøkt is `Idle` with reason `KillSwitch`, and a pending request keeps it `InputRequired`. |
| `POST` | Creates the agentøkt and its first kjøring. `spec.agentProfile` is `{kind: AgentProfile, name}`; `AgentProfileDraft` is 400. `status.purpose` is always `Production`. 409 `AlreadyExists` for a taken name, whoever owns it. |
| `POST {name}/messages` | `{text}`, 202 with the new kjøring. 409 `RunInProgress` while one runs. On an Autonomous agentøkt, only a team member via `/fleet`, and only when it stored `Team` visibility: `ApproverOnly` or no stored visibility is 404 (F177). |
| `GET {name}/events` | `Accept: text/event-stream` gives SSE from the stored events after `Last-Event-ID` (or `?after`), a comment every 15 s, and the end at `session.closed`, the agentøkt's expiry or idle expiry, the token's verified `exp` or after 5 minutes. Every 30 s the stream checks the binding, team membership and visibility again and ends if one fails. A token without `exp` gets 401. The client reconnects with `Last-Event-ID`, and that request is checked again from the start. Without it, a JSON page (`after`, `limit`, `continue`). An id that is no longer stored is 410 `EventsExpired`: read the agentøkt again. |
| `GET {name}/inputrequests`, `GET {name}/inputrequests/{id}` | Requests with their arguments, target (`server`, `route`) and `argumentsHash` for content readers and, under `ApproverOnly`, for an approver's pending requests; these reads are audited. Other metadata readers (team copilot, the rest of the team, `/fleet` on a `Delegated` agentøkt) get the request without `arguments`, `server` and `route`, unaudited. The app shows a request from `GET {id}` before it enables Approve. |
| `GET {name}/runs`, `GET {name}/runs/{run}` | The kjøringer (`<name>-r<n>`): trigger, state, reason, times, spend, `mcp`. For every metadata reader; the worker's message is left out. |
| `POST {name}/inputrequests/{id}/decision` | `{decision: Approve\|Reject, reason, argumentsHash}`. The hash must be the request's (409), the profile generation unchanged (409 `ProfileChanged`). Starts a kjøring with `trigger: Decision` bound to the request (`approved_for_run`). |
| `POST {name}/interruption`, `POST {name}/termination` | Stops the running kjøring (`Failed`/`Interrupted`); termination (`mode` `Cancel` or `Kill`) also closes the agentøkt. The team and team copilot may stop; team copilot, as operator, is fleet-innsikt (okter-design 14.18) and stops agentøkter in every namespace. |

- **Content** (title, message, events, input requests) is for the person behind a Delegated agentøkt, through the app that started it, and nobody else; `/fleet` gets metadata. An Autonomous agentøkt's content is for every member of the team, via `/fleet` or any of the team's apps (owner decision 2026-12-08, F177), or with `ApproverOnly` only its pending requests, to members who may approve (not the person who started it, F181). An agentøkt stored without a visibility (written by an older version) shows metadata only. The same rule decides who may send it a message. Everyone else gets 404, as for a name that does not exist. Every content read writes a `session_content_read` audit row.
- **Who decides** is stored on the request (`approverPolicy`): `SessionPrincipal` is the person through the app that started it (the same person through another app or `/fleet` gets 403), and their fresh token is stored on the new kjøring. `ProfileTeam` is any member of the team now except the person who started the agentøkt (F181), through any of the team's apps, with their own person token, which only authorizes and is never stored; the new kjøring does not run under that binding. `/fleet` gets 403. Follow-up kjøringer run only under the workload binding stored on the agentøkt at create. An app token is 401.
- **Token per kjøring**: create, messages and a Delegated decision seal the caller's fresh OBO token for the new kjøring, only when the caller is the agentøkt's person. A token with under 10 minutes left is not stored: create and messages run without MCP (`mcp.reason` `TokenTooShort`), and a decision is 401 `TokenTooShort` (get a new token and try again).
- **Expiry** (F175): an agentøkt has 7 days idle (`idle_expires_at`, reset by each new kjøring) and 30 days in all (`expires_at`). Past either, messages and decisions are 409 `SessionExpired`, and its lease is gone: heartbeat and a repeated claim are 410, and the gateway's lease lookup and the token fetch find nothing.
- **Budget**: 5 USD per kjøring and 25 USD per agentøkt (`Production`). Reaching the agentøkt's cap closes it `BudgetExceeded` like any other close: pending requests expire and the stream gets `session.closed`.
- **Audit**: every close (termination, budget, a killed or revoked profile, a revoked workload binding) writes a `session_closed` audit row with the reason and the actor in the same transaction. Break-glass closes over budget in the database function and writes the same row, with the database login as actor and the given NAVident as `claimed_ident`.
- `?dryRun` is 400 on these routes. No `PUT` or `DELETE` (405).

- **Preauthorize each app by hand.** A delegated app needs fleet-control's `accessPolicy.inbound` to list it, or Texas refuses its token. Texas and fleet-control check the audience, so this list is the only gate before fleet-control checks the agent profile. Add an app there before its team submits the workload binding: submission looks the client id up in that list. Being listed lets no app start anything on its own; the approved binding does. None is listed yet.

### RepositoryBinding (#3596)

A binding locks a GitHub repository, by numeric id, to a team's namespace, for the CI apply path (#3597). `namespaces/{ns}/repositorybindings` has list, `GET`, `POST`, `POST {name}/revocation` (`{"reason": "..."}`) and `GET {name}/history`.

- **Who.** Members of `{ns}` only, with a person's token from my-copilot; others get 404. An app token (`idtyp: app`) gets 401 `PersonTokenRequired`, as on the other `/apis` routes. Delegated tokens from other apps do not reach these routes.
- **Spec.** `repositoryID`, `repositoryOwnerID` and `namespace` (equal to `metadata.namespace`). There is no workflow path per binding: the platform workflow is one fixed value checked in the core (#3598). `repositoryOwnerID` must equal `FLEET_GITHUB_ORG_ID`; anything else is 422 `Invalid`, and with the variable unset every create is 503. There is no update: the ids are fixed, and a change is a revocation plus a new binding. Valid JSON the binding cannot take (unknown field, wrong type, wrong kind, another `metadata.namespace`, `repositoryID` ≤ 0) is 422 `Invalid`; only malformed JSON is 400 `BadRequest`. A `status` sent by the client is ignored. `PUT` and `DELETE` are 405.
- **No approval step** (F180, replaces the second person of F119). `POST` creates the binding approved at generation 1, with the creator as approver; `status.conditions` `Approved` and `Ready` are `True`. The id lock (`repositoryOwnerID` equal to `FLEET_GITHUB_ORG_ID`) is checked on create; revocation needs no org id. fleet-control makes no GitHub calls: `status.declarationVerifiedAt` stays `null` until the repo's first apply (below), which still needs the declaration in the default branch and a protected branch.
- **One live binding per repository and team** (partial unique index on `(namespace, repositoryID)`): a second binding for the same `repositoryID` in the same namespace is 409 `RepositoryAlreadyBound` until the first is revoked. Two teams may each hold an unverified binding for the same repository, so a binding can neither squat a repository nor reveal another team's binding; a team lists and reads only its own namespace. A second index allows one verified binding per repository across all namespaces (`declarationVerifiedAt` set, not revoked). #3597 sets `declarationVerifiedAt` in the same transaction as the verification, and only then does the losing team get 409 `RepositoryAlreadyBound`.
- **Default branch.** `spec.defaultBranch` (default `main`) is the only branch apply accepts. A binding is never edited (`PUT` is 405), so another branch means a new binding.
- **Revocation** by a team member needs a `reason` of 1 to 500 characters (otherwise 422 `Invalid`), is final and shows at once (`Approved` and `Ready` false, `Revoked` true, reason `Revoked`). Revocation by the operator group follows once the kill-switch group check (#3589) is merged.
- Create and revocation each write an audit row and queue a notice to the team in the same transaction. `GET {name}/history` shows the audit rows to the team.

### Notices to the team (F180)

With no second person in the team, the notice is the control at team level. Every change the team makes alone, and every publish after team copilot or a grant, writes a row to `notice_outbox` in the change's own transaction: a new or revoked RepositoryBinding, a widening WorkloadBinding publish or a revocation, every AgentProfile publish or revocation, and a revoked grant (`access-revoked`). An AgentProfile publish that raises a quota limit or changes an image is `widened`, other publishes `published`. A revoked grant on another team's server queues one row for each team (`team` holds the server's team) and an `agent_profile_access_revoked` event in the server's history, since that team cannot read the profile's. The row holds the committed `generation` and the role that published (`team-self`, `operator`, `grant`); the publish audit row has the same `role`. A rolled-back change leaves no notice. The publish triggers fire on `UPDATE OF published_generation`, so `agent_profile_resources` and `workload_binding_resources` refuse an `INSERT` that is already published.

A sender in each replica (every 30 s, `FOR UPDATE SKIP LOCKED`, one row per transaction) posts one Slack line per row to `FLEET_SLACK_WEBHOOK_URL`: kind, change, who decided (the team, team copilot, the server's owner team), namespace, name, generation, team and, for a revoked grant, the MCP server. A name that holds a NAVident or an oid is shown as «(navn skjult)». Never a person's name, NAVident or oid (F181, privacy); the name is in the history in /fleet behind login. A delivery sets `delivered_at` and writes the audit row `notice_delivered` (`audit_events` cannot be updated). Delivery is at least once: a crash between the Slack call and the commit sends the line again, and each line names the resource and generation so a repeat is easy to spot. A failure counts `fleet_control_notify_failures_total` and retries with backoff from 30 s up to 1 h; the fifth failure logs at ERROR. Without the webhook the sender does not run, the rows stay, and the team's history is the only notice. The channel is team copilot's until a channel per team exists.

A cross-team grant also writes `agent_profile_access_granted` under the server, so its owner team sees it in the server's history.

### Consumer access per MCP server (F183)

`spec.consumerAccess` decides how freely other teams' agent profiles get access to a server. Design: copilot-intern `underlag/fleet/plan/forbrukerniva.md`.

- `ApproveAll` (or unset): every grant waits for the owner team, as before. An explicit `ApproveAll` is stored unset, so both give the same `contentHash`.
- `ApproveWrites`: a grant is given at submission only when every tool the profile asks for on the server is `read` (`toolRisk`, else `defaultRisk`, else `write`) and `dataCategory` is below `Fortrolig`. One write tool in the grant, and the whole grant waits. `readOnlyHint` from the server is never read.
- `Open`: every grant is given at submission. Refused (422, cause `spec.consumerAccess`) unless `dataCategory` is `Aapen` or `Intern`; submission, approval and rollback check this.
- An unknown value is 422, never the default.

A grant has a `basis`: `Consent` (the owner team, or the team's own submission) or `Level` (written by fleet-control, `grantedBy` kind `System`). Existing grants are `Consent`. No client sets it. The level applies only to other teams' profiles, and only to a person's submission: a seeded draft gets nothing. `Autonomous` has no grants, and `Delegated` still gets only what the person has.

A looser level, or a tool changing risk, waits for team copilot like any widening (C14, F181). On approval, pending generations the new level covers get `Level` grants and publish when nothing else is missing. A stricter level publishes at once: in the same transaction it revokes every `Level` grant the new level no longer covers (the grant is pending again; the owner team can grant it as `Consent`), keeps `Consent` grants and queues one `access-revoked` notice per consumer team. On a published profile the revoked grant stops it, as an owner revoke does; the team submits again. A rollback to a generation whose level gives more access is 409 `RollbackTargetNotApproved`: submit it as a new generation. A profile submission locks every granted server row (`FOR SHARE`, serverRef order) right after the profile row and before any grant row, so a narrowing that commits first is the level it reads, and the two never wait on each other in opposite order. Only grants on a profile's pending or published generation are reconciled. Known limits: pending profiles are granted after the widening commits, best effort (a failure is logged and the owner team can still grant); during a rolling deploy an older replica that approves a generation does not reconcile `Level` grants. Audit: `consumer_access_changed` (from, to, widening or narrowing, approver), and `grant.granted_by_level` / `grant.revoked_by_level` in both the profile's and the server's history.

On every start fleet-control fills `spec` and `spec_hash` on published server versions that lack them.

### ApplySet token check (#3598)

`POST /apis/fleet.nav.no/v1alpha1/applysets` admits only fleet-ci, and only with two tokens: fleet-ci's Entra app token in `Authorization` and the workflow's GitHub OIDC token in `X-Fleet-GitHub-Token`. fleet-control verifies the GitHub token itself: RS256 against GitHub's JWKS (cached an hour, fetched at most once a minute), exact `iss`, `aud` as one string (an array is refused), `exp`/`nbf`/`iat` with 60 s skew, a lifetime of at most 600 s, `repository_owner_id` equal to `FLEET_GITHUB_ORG_ID`, the event gate (`push` or `workflow_dispatch` on a branch, or `pull_request` on `refs/pull/<n>/merge`) and `job_workflow_ref` and `job_workflow_sha` equal to `FLEET_CI_WORKFLOW_REF` and one of `FLEET_CI_WORKFLOW_SHAS`. `runner_environment` must be `github-hosted`, because a same-organisation reusable workflow can run on the caller's self-hosted runners. Each `jti` is spent once in Postgres (`ci_token_jti`), shared by all replicas.

Answers are `metav1.Status`. 401 (`Unauthorized`, empty message, no details): a token missing, invalid or doubled, or a reused `jti`. 403 (`Forbidden`): another caller, or the event or workflow is not allowed. 503: JWKS unreachable without a valid cache, a `kid` the cache lacks when no fresh fetch was possible (failed, or within the minute), Texas or Postgres down. On every other route, probes included, the header or a bearer token with fleet-ci's `azp` is 403 for every caller; probes without a token still answer. GitHub's `iat`, `ref_protected` (`"true"` or `"false"`) and numeric `actor_id` are required: a token without them is 401.

### ApplySet declaration and binding (#3597)

After the token, fleet-control picks the binding. The repository and owner ids come only from the token; `spec.declaration` (the repo's `.nais/fleet/repositorybinding.yaml`, sent by the pinned workflow from the token's `sha`) only chooses among that repository's bindings:

- No binding for the repository: 404 `NotFound`. Only revoked ones: 403 `Forbidden`.
- No `spec.declaration` (absent or `null`): 403 `DeclarationMissing`. Not `fleet.nav.no/v1alpha1` `RepositoryBinding`, or without `metadata.namespace` and `metadata.name`: 422 `Invalid`.
- No approved, live binding with the declared namespace and name: 403 `DeclarationMismatch`.

For `push` and `workflow_dispatch`, one transaction locks the binding (`lock_timeout` 5 s, then 503 `ServiceUnavailable`) and checks it again (ids, approved at the current generation, not revoked). The token's `ref` must be `refs/heads/<defaultBranch>` of the locked row and `ref_protected` must be true, or 403 `BranchNotProtected`. The first apply sets `declarationVerifiedAt`; if another team's binding holds the repository, 409 `RepositoryAlreadyBound`. A failed apply rolls the verification back. The audit row `binding_declaration_verified` carries `sha`, `run_id`, `run_attempt`, `ci_actor_id`, `repository_id`, `binding_uid` and fleet-ci's `X-Request-Id`.

The declaration is not read from GitHub: it is only as trustworthy as the pinned workflow that sends it.

The global switch and the `ci` switch (#3601) both stop Git deploys: `POST applysets`, the `pull_request` preview included, answers 503 `KillSwitchOn`. The switch is read before the body, again in the rate-limit transaction and again in the apply transaction under the shared kill-switch lock, so an apply either commits before an engage or is refused. A read error is refused, never read as off. A team switch does not stop Git deploys. Pods from before #3601 already refuse applysets on a `ci` row, but list it as `global` until the rollout is done.

## Audit identities and retention (#2763, #2762)

Each audit row keeps the NAVident in `actor` and the Entra oid in `actor_oid`, with `actor_kind` and `actor_client_id` beside them. API answers never show either (#3717): an Actor has `kind` (`User`, `Application` or `System`), and a `User` has only `displayName` (when known), `team` and `self` (true when it is the caller). `name` is set only for an app or for fleet-control itself. A history `detail` field that holds a NAVident is left out. An Actor whose kind is unknown (rows before 005) is left out. The oid is the stable key if the token format changes. Migration 009 fills `actor_oid` on older rows where another table pairs the NAVident with exactly one oid.

Audit rows are kept for 90 days. Deletion is off by default: set `FLEET_AUDIT_RETENTION_DELETE=true` and each start deletes older rows with the owner role (`PG*`). The runtime role has no DELETE right. The append-only trigger lets a DELETE through only for rows older than 90 days, and only in a session that set `fleet.audit_retention = 'on'`. Export to a long-term store is not built yet, because the target is not decided.

Status does not read audit rows. It reads `resource_status`, which keeps the newest time per resource and action and the revoking role (`platform`, `owner`). A trigger on `audit_events` fills it on every insert, also from older images. It holds no NAVident, so retention never changes what a status shows.

## Snapshot versions (#2764)

`generation` comes from the `snapshots` table, so it only grows, also across restarts. `checked_at` is when the serving replica last confirmed the snapshot is the newest in the database. It stops moving whenever a rebuild fails, both during a database outage and when the rebuild is rejected (for example an empty snapshot), so the gateway refuses a snapshot that stays unconfirmed past its maximum age.

A route entry has no `extensions` field yet. fleet-gateway reads it to turn on skills and MCP Apps per route, so without it both stay off on every route. Sending it waits for an approval path for extensions.

Publish and rollback return 409 when the routes snapshot would pass 960 KiB, under fleet-gateway's 1 MiB limit, or when the writing team's routes would pass 64 KiB (#2735). Only the writing team's budget is checked, so one team cannot block the others.

`GET /internal/v1/snapshots/routes` and `/registry` carry `schema_version: 1`, and fleet-gateway and mcp-registry refuse other versions. v1alpha1 does not change them. Rules for later changes:

1. New optional fields do not raise `schema_version`. fleet-gateway ignores unknown fields; check mcp-registry before the first addition.
2. Changed or removed fields raise `schema_version`. fleet-control then serves both versions, chosen with `?schema_version=N` (default 1).
3. Deploy the gateway first with support for both versions. Remove the old version from fleet-control only when no gateway asks for it.
4. A consumer may start requiring an optional field only after every fleet-control replica serves it. `checked_at` (#2849) works this way: deploy fleet-control first, then fleet-gateway. Ship the field in one release and require it in a later one, so the gateway accepts the snapshot with and without it in between. #2861 required `checked_at` before dev fleet-control served it, and dev route sync failed for 14 hours on 24–25 Nov 2026 until #2910.
5. Agent profiles in the gateway become their own kind with their own `schema_version: 1`, not a change to `routes`.

## Run API for fleet-runtime

fleet-runtime has no inbound surface. It fetches its work from fleet-control: it claims a kjøring, holds its lease by heartbeat and reports how the kjøring ended. The Go types in `runs.go` and `docs/fleet-runtime-run-contract.md` are the contract. Stopping goes through the kill switch, on the operator group routes below (#3640).

The kill switch routes are under `/apis/fleet.nav.no/v1alpha1`, for the button in `/fleet`, and are mounted only when `FLEET_CONTROL_OPERATOR_GROUP_ID` is set (dev today; prod has no runtime yet, #3609). Turning a switch on kills every queued and running kjøring in scope at once; while it is on, none is claimed, and a heartbeat or finish on one is 410. They need a person's OBO token from my-copilot whose `groups` claim holds `FLEET_CONTROL_OPERATOR_GROUP_ID`, and do no Nais Console lookup, so a Console outage cannot block a stop. A token without the group is 403, also when the claim is missing. The group must be listed under `azure.application.claims.groups` in the manifest; Nais then sends it for direct members only.

Each switch is a `KillSwitch` resource: `killswitches/global` and `killswitches/ci` (cluster-scoped) and `namespaces/{ns}/killswitches/team`. `ci` stops Git deploys (`applysets`) only and kills no kjøring. `status` has `engaged`, and while engaged also `reason`, `setAt`, `setByOperator` and `setBy`, an `Actor` with the operator's name from the token (stored on every write), never the NAVident.

- `POST killswitches/global/engage`, `POST killswitches/ci/engage` and `POST namespaces/{ns}/killswitches/team/engage` with `{"reason": "..."}` (1 to 500 characters): turn the switch on and answer with that switch. Never takes a `resourceVersion` and never answers 409, so two operators or an old tab can always stop. The switch is marked as set by the operator team.
- `POST .../release` with `{"reason": "..."}` (same limit): turn it off and answer with the switch, `status: {"engaged": false}`.
- `GET killswitches/global`, `GET killswitches/ci` and `GET namespaces/{ns}/killswitches/team`: one switch. A switch that is off answers 200 with `engaged: false`.
- `GET killswitches`: `KillSwitchList` with the engaged switches. A read error is 503, never an empty list.

`RuntimeBinding` (#3603) decides which teams' kjøringer a fleet-runtime client may claim. The rules (who proposes, approves and revokes, and that a missing binding is 403) are in copilot-intern `underlag/fleet/design/5-api-flater.md`. The routes are the same group routes, cluster-scoped: `runtimebindings` (list, `GET`, `POST`), `runtimebindings/{name}/approval` (`{"generation": N}`) and `runtimebindings/{name}/revocation` (`{}`). What only the code shows:

- A client id outside `FLEET_RUNTIME_CLIENT_IDS` is 422 `UnknownClient`, on proposal and approval. A live binding for the client id is 409; a revoked one can be proposed again under the same name, and its generation goes up.
- Another `apiVersion` or `kind` is 400 `KindMismatch`, a `metadata.namespace` 400 `NamespaceMismatch`, labels or annotations 422. Self-approval (same Entra oid) is 403 `SelfApproval`, another generation 409.
- `status.conditions` has `Approved` (reason `Approved`, `AwaitingApproval` or `Revoked`), `Revoked` (`Revoked` or `NotRevoked`) and `Ready` (`Serving` when approved), each with `observedGeneration`.

Each proposal, approval and revocation writes an audit row. At start, each client in `FLEET_RUNTIME_CLIENT_IDS` that has no binding row at all gets an approved binding with the env's teams and an audit row `runtime_binding_seeded` with actor `FLEET_RUNTIME_CLIENT_IDS` of kind `System`, never a person. A revoked or proposed binding is never touched, so the env cannot undo a revocation. If seeding fails, or a client id is not a lowercase DNS label or is already another binding's name, the error is logged and that worker gets 403. During a rolling upgrade from a version without bindings, the old replicas still serve from the env until they are gone, so a revocation made during the rollout takes full effect when the rollout completes.

Break-glass, when my-copilot or Entra is down: an operator gets personal write access and runs the function in autocommit (no `BEGIN`), then checks from a new connection that the switch is on and posts in Slack:

```sh
nais postgres psql fleet-control -t copilot -e <env> --access-level write --reason "<why>"
```

```sql
SELECT public.fleet_pause_engage('team:<name>', '<NAVident>', '<reason>');  -- or 'global'
```

There is no role of its own. The function is `SECURITY DEFINER` with `EXECUTE` to `PUBLIC`, but it refuses any login that lacks one of the table rights it uses, and the owner itself. It grants nothing new: whoever passes could already write the tables directly. It gives one locked, audited path. The gate checks the login (`session_user`), not a role taken with `SET ROLE`. A Nais `read` login is refused. Break-glass has no `ci` scope; `global` also stops Git deploys. The function only turns a switch on, with the same lock, audit rows and killed kjøringer as the button, in one transaction, and closes an agentøkt that reached its budget `BudgetExceeded` as the button does. The actor and `set_by` are the database login; the NAVident given is only stored as `claimed_ident`. The function cannot release a switch; in the app only the operator group can. A personal write login could delete the row directly, as it could any row. A call blocked on the kill-switch lock fails after 10 seconds instead of hanging. Break-glass audit rows are written by the database, so they are not in the `audit fleet-control` log lines in Loki, only in `audit_events` and in the Nais audit log of the personal access. `fleet_break_glass_engage` stays until the rollback window is over; the migration takes every grant on it, so only the owner can call it.

Break-glass drill in dev (done 2026-12-09, #3852):

- Personal access `nais postgres psql fleet-control --access-level write`, autocommit: `fleet_pause_engage('team:fleet-drill', …)` returned 0 (no kjøringer to kill). `session_user` was the personal login.
- From a new connection with `--access-level read`: the switch was on (`set_by_operator` true), and the audit row was `kill_switch` with `via` `break-glass` and the given ident only as `claimed_ident`.
- The same call with `--access-level read` was refused: «lacks INSERT on public.runtime_kill_switches: break-glass needs Nais --access-level write».
- `team:fleet-drill` is not a real team. Its switch stays on until someone in the operator group releases it in /fleet.
- Not tested: the drill with Entra or my-copilot actually down.

fleet-runtime calls, with an Entra app token (`idtyp=app`) whose `azp` is in `FLEET_RUNTIME_CLIENT_IDS` and that has an approved `RuntimeBinding`. Without one, every runtime route is 403 (plain text). A runtime claims only kjøringer of the teams its binding names. Claim, a claim retry, heartbeat and finish check the binding against the agentøkt's team in their own transaction, so a revocation or a narrower binding stops the next call. The lease lookup (`GET /internal/v1/runtime/leases`) answers 404 for a lease the binding no longer serves:

| Route | Body | Answer |
| --- | --- | --- |
| `POST /runtime/v1/claim` | `claim_token` (16 to 128 of `[A-Za-z0-9._-]`) | 200 with `lease_id`, `lease_ttl_seconds`, `lease_expires_at`, `run_uid`, `session_uid`, the agentøkt, `trace_id`, `deadline`, the profile generation and, for a `Create` kjøring, the first message; or 204 after waiting up to 25 s. The same token returns the same lease with its remaining TTL; 410 once that lease has ended |
| `POST /runtime/v1/heartbeat` | `run_uid`, `lease_id` | 200 with `command` (`continue`), `lease_ttl_seconds` and `lease_expires_at`. 410: stop now |
| `POST /runtime/v1/complete`, `/fail` | `run_uid`, `lease_id`, `reason`, `message` (at most 500 characters) | 204. A reason outside the catalogue is stored as `HarnessError`. A status, never the kjøring's output |

The runtime's deadline is the monotonic time it sent the request plus `lease_ttl_seconds`, so time in transit only shortens the lease. `lease_expires_at` uses fleet-control's clock and is for information only. A heartbeat answer other than 200, a timeout, a network error, or an answer that arrives after the deadline is not an ack. Bound each heartbeat request by the time left. The runtime stops the kjøring on 410 and when the countdown reaches zero, so lost contact stops it on both sides. The lease TTL is `FLEET_RUNTIME_LEASE_TTL` (default 60 s); heartbeat at a third of it. Each kjøring has a fixed `deadline`, and no lease is extended past it. A background worker ends expired leases every `FLEET_RUNTIME_SWEEP_INTERVAL` (default 15 s): the kjøring ends `Failed`/`Interrupted`, or `Failed`/`DeadlineExceeded` past its deadline, and is not queued again. The sweep uses `SKIP LOCKED`, so replicas sweeping at once never end a kjøring twice.

Claims lock the run row with `FOR UPDATE SKIP LOCKED`, and a unique index allows one lease per kjøring, so concurrent claims get one winner. Claims, ends and kill switches each write `audit_events` in the same transaction, with `session_uid`, `run_uid` and `trace_id`. A plain heartbeat that only extends the lease is not audited. The claim long-poll works because the server has no `WriteTimeout`; `ReadTimeout` covers reading the request only.

### Nødstopp (#2686)

With `FLEET_NODSTOPP=on`, a detector checks stop criteria every sweep interval and raises an alert when one is met. It never pauses anything itself: a person reads the alert and decides whether to pause the pilot with the kill switch (owner decision F109, 2026-12-07; no automatic pause before the pilot). It needs `FLEET_RUNTIME_CLIENT_IDS`. In the Nais manifest, the template variable `nodstopp: true` sets the variable and adds the `FleetNodstoppCheckStale` alert; neither environment sets it yet.

Criteria:

- `lease_not_expiring`: an active lease is more than 2 × sweep interval + 30 s past expiry, or has no finite expiry, or the sweep ended it that late since the checkpoint. The sweep should have ended it in time, so this signals a stalled sweeper. Each such lease is one piece of evidence.
- `security_incident`: a runtime's own audit row (`run_claimed`, or `run_ended` from its heartbeat or finish) is on a team outside its `RuntimeBinding`, or outside the time that binding was approved (from approval to revocation; a binding seeded from `FLEET_RUNTIME_CLIENT_IDS` also covers the time before seeding). Each such row is one piece of evidence. The sweeper writes its `run_ended` rows as `System`/`fleet-control`, so they are not counted; plain heartbeats are not audited, so they are not covered. A binding proposed again after a revocation has no approved time until it is approved, so older rows on it can trigger the check.

The detector reads the pilot's tables and writes only `nodstopp_checkpoints` and `nodstopp_signals`. Each criterion reads from its checkpoint, the database time the last successful read started, minus 2 × sweep interval + 30 s, so a restart or a late commit does not skip evidence. New evidence becomes a row in `nodstopp_signals`, recorded once whichever replica sees it, and the checkpoint moves forward in the same transaction. Every replica sets `fleet_nodstopp_signal{criterion,team}` to the number of unacknowledged rows, so an alert survives restarts and does not clear when the cause goes away. New evidence also logs `nødstopp: stop criterion met` at warn level with `criterion` and `team`. `team` is a team from `FLEET_RUNTIME_CLIENT_IDS`; any other value becomes `unknown`.

A failed read or write adds to `fleet_nodstopp_read_errors_total{category}` (`timeout`, `permission` or `other`) and logs `nødstopp: read failed` with the category and SQLSTATE, never the error text. The signal keeps its last value. `fleet_nodstopp_last_success_timestamp{criterion}` is the time of the last successful check on that replica.

The kill switch stays the only pause, and it fails closed: claim, heartbeat and finish read it in their own transaction and refuse when it cannot be read. Sandbox and budget criteria follow with the egress guard and the durable cost ledger.

The budget ledger per kjøring is `run_budget_reservations`, one row per kjøring, and `run_budget_calls`, one row per model call keyed by a reservation ID the proxy picks (`internal/api/budget.go`). A kjøring may spend 5 USD and an agentøkt 25 USD. The claim reserves the kjøring's hold (the smaller of its cap and what the agentøkt has left); with nothing left the kjøring ends `Killed`/`BudgetExceeded` and the agentøkt closes. The Vertex proxy (`fleet-gateway-runtime`, only that caller) uses `POST /internal/v1/runtime/leases/budget` with `{"op":"reserve"|"settle"|"release","run_uid","lease_id","reservation_id","amount_micro_usd"}`, mounted with `FLEET_LEASE_LOOKUP=on`. A reserve on a pair that is no longer live is 410; over the hold it is 403 `{"code":"budget_exceeded"}` and the kjøring is killed. Every end of a kjøring settles it at what its calls charged, once. A live kjøring's spend in the API (`budgetUsedUSD`, the agentøkt's total) is the sum of its calls so far. A settle after the end recomputes that. The same reservation ID with the same values counts once; with other values it is 409.

#### Pause and resume (runbook)

The kill switch cannot pause prod yet: prod does not set `operator_group_id`, so the routes are not mounted there and answer 404 until #3609 turns them on. The commands below work in dev only for now.

Only a direct member of the operator group (`FLEET_CONTROL_OPERATOR_GROUP_ID`) can pause. Use the button in `/fleet`. Without it, send a person's OBO token issued through my-copilot whose `groups` claim holds the group, and reach the service from the cluster. Take the cluster from the alert, and check it before you send anything: in prod the pause stops the real pilot and kills its kjøringer.

Dev alert:

```sh
kubectl --context dev-gcp -n copilot port-forward svc/fleet-control 8080:80
```

**Prod alert** (once #3609 is done, this stops the production pilot):

```sh
kubectl --context prod-gcp -n copilot port-forward svc/fleet-control 8080:80
```

Pause: every queued and running kjøring in scope is killed at once, new claims get 204, and heartbeats get 410. Give the alert and criterion as the reason (1 to 500 characters).

```sh
curl -fsS -w '%{http_code}\n' -X POST http://localhost:8080/apis/fleet.nav.no/v1alpha1/killswitches/global/engage \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"reason":"FleetNodstoppSignal security_incident team-x"}'
```

Confirm the stop after 2 × lease TTL, before you resume: no lease in the paused scope is active (SQL: `SELECT count(*) FROM run_leases l JOIN agent_runs r ON r.uid = l.run_uid JOIN agent_sessions s ON s.uid = r.session_uid WHERE l.ended_at IS NULL`, add `AND s.namespace = '<team>'` for a team pause), **and** the runtime pods are stopped or Substrate has no actors in `RUNNING`. The lease lookup endpoint cannot show this, and an empty lease table alone does not prove a runtime stopped. If either check fails, stop the runtime app (`kubectl scale --replicas=0`).

Resume once the cause is fixed. Killed kjøringer do not come back; a new message to the agentøkt starts a new one.

```sh
curl -fsS -w '%{http_code}\n' -X POST http://localhost:8080/apis/fleet.nav.no/v1alpha1/killswitches/global/release \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"reason":"cause fixed"}'
```

Acknowledge the signals once you have handled them, so the alert clears. Use the database (`nais postgres proxy`). List the open rows, then acknowledge only the refs you reviewed, so evidence that arrived later stays open:

```sql
SELECT criterion, ref, team, seen_at FROM nodstopp_signals WHERE acked_at IS NULL ORDER BY seen_at;
UPDATE nodstopp_signals SET acked_at = now(), acked_by = '<your NAV ident>'
WHERE acked_at IS NULL AND criterion = 'security_incident' AND ref IN ('<ref>', '<ref>');
```

Both answer 200 with the switch as it is after the change, or with a success `Status` if the change committed but the switch could not be read; `-f` makes curl fail on 401, 403 or 503. 200 confirms the write succeeded; another operator can change the switch before the read, and a success `Status` reports no state. A request that changes it writes a `kill_switch` row to `audit_events`; turning off a switch that is already off writes none. To stop one team only, use `namespaces/<team>/killswitches/team/engage` and `.../release`.

Not built yet: the public ingress fleet-runtime will reach this through (#2686), and LISTEN/NOTIFY instead of polling every second.

## Configuration

| Variable                                  | Meaning                                                                                                                                                                                                                                                                                                                                                                                     |
| ----------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `FLEET_GATEWAY_CLIENT_ID`                 | fleet-gateway's Entra client id in this cluster                                                                                                                                                                                                                                                                                                                                             |
| `MCP_REGISTRY_CLIENT_ID`                  | mcp-registry's Entra client id in this cluster                                                                                                                                                                                                                                                                                                                                              |
| `NAIS_TOKEN_INTROSPECTION_ENDPOINT`       | Texas, set by Nais                                                                                                                                                                                                                                                                                                                                                                          |
| `READWRITE_PG*`                           | The runtime role's connection, set by Nais. Missing in Nais (`NAIS_CLUSTER_NAME` set): startup fails instead of running as the owner role (#2854). Outside Nais, `DB_URL` is used                                                                                                                                                                                                           |
| `MY_COPILOT_CLIENT_ID`                    | my-copilot's Entra client id, fallback for `AZURE_APP_PRE_AUTHORIZED_APPS`. Neither gives it: no `/apis` routes                                                                                                                                                                                                                                                                                                                                   |
| `NAIS_SERVICE_ACCOUNT_TOKEN_PATH`         | Set by Nais when a service account is bound to the workload in Console. When set, team membership comes from the Nais Console GraphQL API (`user(email).teams`), keyed on the token's `preferred_username`, trimmed and lowercased. Answers are cached for one minute; errors are not cached. Approval, revocation, rollback and input-request decisions ask Console again, so a member removed from a team loses them at once. An unreachable API, a rejected or missing token, a GraphQL error or an empty answer (also `teams` without `nodes`) gives 503 |
| `FLEET_CONTROL_STATIC_TEAMS`              | Local fallback without a service account token path: JSON mapping teams to member emails. The app trims emails and matches them case-insensitively against the token's `preferred_username`. Setting this variable when `NAIS_CLUSTER_NAME` is set, even empty, stops startup, even if the variable is empty or a service account token path is set. |
| `FLEET_RUNTIME_CLIENT_IDS`                | fleet-runtime's Entra client ids, comma-separated: `<client-id>=<team>[\|<team>...]`. Only these clients may hold a `RuntimeBinding`. The teams seed a binding for a client with none; after that the binding decides. An entry without teams stops startup. Unset: no `/runtime` routes                                                                                                                                                                                                         |
| `FLEET_RUNTIME_LEASE_TTL`                 | Lease TTL, 10s to 10m. Default 60s                                                                                                                                                                                                                                                                                                                                                          |
| `FLEET_RUNTIME_MAX_JOB_RUNTIME`           | Deadline of each kjøring, 1m to 24h. Default 1h                                                                                                                                                                                                                                                                                                                                              |
| `FLEET_LEASE_LOOKUP` | `on` mounts `GET /internal/v1/runtime/leases` (live lease of one kjøring: run, agentøkt, team, lease, expiry, profile and grants) for the runtime gateway (dev) and fleet-gateway's agent ingress, and the budget route for the runtime gateway only. Empty: off. Any other value stops startup. See `docs/fleet-runtime-run-contract.md` |
| `FLEET_GATEWAY_RUNTIME_CLIENT_ID` | fleet-gateway-runtime's Entra client id (the Vertex proxy, #3369), local fallback for `AZURE_APP_PRE_AUTHORIZED_APPS`. Lease lookup only. Outside a dev cluster any id stops startup; it must differ from the other callers and admin clients |
| `FLEET_RUNTIME_SWEEP_INTERVAL`            | Lease sweep interval, 1s to 5m. Default 15s                                                                                                                                                                                                                                                                                                                                                 |
| `FLEET_SESSION_RETENTION_INTERVAL` | Agentøkt retention sweep interval (see «Agentøkt retention»), 1m to 24h. Default 1h. Any other value stops startup |
| `FLEET_NODSTOPP`                          | `on` runs the nødstopp detector, which only alerts; it needs `FLEET_RUNTIME_CLIENT_IDS`. Unset: no detector. Anything else, `off` included, stops startup |
| `FLEET_CONTROL_OPERATOR_TEAM`             | Platform team: the only approver of MCPServer versions, revocation in every namespace, vendor registry names. Dev and prod: `copilot`. Required: no start without it.                                                                                                                                                                                                                                                                                         |
| `FLEET_CONTROL_OPERATOR_GROUP_ID`         | Entra group object id whose direct members engage and release the kill switch from `/fleet`, read from the token's `groups` claim. Needs `FLEET_CONTROL_OPERATOR_TEAM` too. Unset: those routes are not mounted. Not a UUID: startup fails |
| `FLEET_GITHUB_ORG_ID` | The navikt GitHub organisation's numeric id; a binding's `repositoryOwnerID` must equal it. Unset: no binding can be proposed (503). Not a number: startup fails |
| `FLEET_CI_CLIENT_ID` | fleet-ci's Entra client id, local fallback for `AZURE_APP_PRE_AUTHORIZED_APPS`. Unset: `POST applysets` is not mounted. Set: the three variables below are required, or startup fails |
| `FLEET_CI_GITHUB_AUDIENCE` | Exact `aud` of the workflow's GitHub token, per environment: `https://fleet-deploy.ekstern.dev.nav.no` in dev, `https://fleet-deploy.nav.no` in prod |
| `FLEET_CI_WORKFLOW_REF` | The one platform workflow at a pinned ref, compared exactly with `job_workflow_ref`: `owner/repo/.github/workflows/<file>.yml@refs/tags/<tag>` or `@<commit sha>` (F140) |
| `FLEET_CI_WORKFLOW_SHAS` | Comma-separated 40-hex commits the release tag (`FLEET_CI_WORKFLOW_REF`) has pointed to, each optionally `@YYYY-MM-DD`: a superseded commit is accepted until the end of that day (UTC), whether or not another release follows. `job_workflow_sha` must be one of them. Taking a commit off the list rolls it back. Required with fleet-ci; a malformed entry stops startup |
| `NAIS_CLUSTER_NAME`                       | Set by Nais. Route targets must be in this cluster |
| `FLEET_ORDERER_TOKEN_KMS_KEY`, `FLEET_ORDERER_OBO_TARGET`, `NAIS_TOKEN_EXCHANGE_ENDPOINT` | The person's token for MCP per kjøring (see below). All unset: off, and no kjøring gets MCP. Only some set, a key that is not `projects/<p>/locations/<l>/keyRings/<r>/cryptoKeys/<k>`, a target that is not `api://<cluster>.<namespace>.<app>/.default`, or no `FLEET_RUNTIME_CLIENT_IDS`: startup fails |

Client ids come from `AZURE_APP_PRE_AUTHORIZED_APPS` (set by Nais from `accessPolicy.inbound`), matched on `<NAIS_CLUSTER_NAME>:copilot:<app>`. Local callers fall back to their explicit variables. Every token must also carry `aud` equal to `AZURE_APP_CLIENT_ID` (string or array) and `iss` equal to `AZURE_OPENID_CONFIG_ISSUER`, checked by fleet-control itself on top of Texas; a missing or other value is 401 on every route that reads a token (an `iss` of the wrong JSON type is 503, as any Texas decode error; a wrong-typed `aud` is 401). Startup fails if either variable is empty, or if the gateway or registry id is missing, those ids match, the Texas endpoint is missing or invalid, or the pre-authorized list is invalid JSON.

The snapshot, lease lookup, runtime and kill switch routes are authorised only through one table in code, route × caller type (`internal/api/authtable.go`, #3602). A route missing from the table cannot be mounted, and a caller missing from its row is refused: 401 for the wrong token kind (an app token on the kill switch, a person token elsewhere), 403 for an app the row does not list.

The `/apis` routes are mounted only with the local my-copilot id. In `dev-*`, the exact `prod-gcp:copilot:my-copilot` entry adds a second admin id. If that entry is missing, is not one lowercase UUID, appears with two different ids, or `AZURE_APP_PRE_AUTHORIZED_APPS` is invalid JSON, startup fails (ADR 0002). The id is read once per process, so a failed start leaves the old pod serving with its old config. If the extra id matches the gateway, registry or local my-copilot id, startup fails. The extra id (prod my-copilot) may call only `GET /apis/fleet.nav.no/v1alpha1/whoami` (#3321) unless `FLEET_PROD_CALLER_ROUTES` is `v1-servers` (default empty, any other value counts as empty). Then it may also call these routes, matched by exact mux pattern and method: `GET mcpservers`, `GET|POST namespaces/{ns}/mcpservers`, `GET|PUT namespaces/{ns}/mcpservers/{name}`, `GET .../{name}/history`, `GET .../{name}/generations/{n}`, `GET namespaces/{ns}/mcpservercatalogentries/{name}` and `GET namespaces/{ns}/apps` (#3322). The lists (`GET mcpservers`, `GET namespaces/{ns}/mcpservers`, `GET .../{name}/history` and `GET namespaces/{ns}/apps`) take only `limit` (1 to 200) and `continue`, once each; every other route takes no query, and any other parameter, such as `?all=true`, is 400 `BadRequest`. Every other registered `/apis` route answers 403 `UnknownClient`, before name validation. A pattern that is not registered is 404 for every caller. Person tokens from the local my-copilot id go through team checks on every route. Every route the prod my-copilot client may call except `whoami` also needs the person behind the token to be listed in `FLEET_PROD_CALLER_SUBS` (ADR 0002, second layer): a comma list of lowercase SHA-256 hex of the Entra `oid` claim, or exactly `all`. Empty or unset means nobody, so those routes are 403 `UnknownClient`; a malformed entry (uppercase, wrong length, `all` mixed with hashes) stops startup. A token without `oid` is 401. Prod uses only its local my-copilot id.

If no Console service account token path or local static list is configured, the app starts, every team lookup answers 503, and `/ready` reports it while still returning 200. A change rolls out pod by pod, so for a short time old and new replicas may accept different callers.

## Dev smoke caller (fleet-smoke)

Dev only. With `FLEET_SMOKE_ENABLED` exactly `true`, the app token of the Naisjob `fleet-smoke` acts as a synthetic member of team `smoke-fleet`. Any other flag value turns it off.

- With the flag on, startup fails unless `NAIS_CLUSTER_NAME` is exactly `dev-gcp` and `AZURE_APP_PRE_AUTHORIZED_APPS` holds exactly one `dev-gcp:copilot:fleet-smoke` entry with a lowercase UUID. No other env variable is read. Startup also fails if that id matches another caller or admin client.
- The token must have `idtyp` `app`, an `azp` that matches the id exactly and a UUID `oid`. A person token from the same client never becomes the smoke.
- The smoke may call only the routes in `smokeRoutes` (`internal/api/smoke.go`): `whoami`, discovery, the team's MCP servers and agent profiles, and the `team` kill switch, all in namespace `smoke-fleet`. Every other route answers 403, a route added later included, and the 403 is written to `audit_events` as `smoke_forbidden`. It never gets the global or `ci` switch, and it cannot approve MCP servers.
- Audit rows use `actor_kind` `Application`, actor `smoke:fleet-smoke`, the token's real `oid` and its client id.
- The template variable `fleet_smoke: true` adds the flag, the inbound rule and the `FleetSmokeFailed` alert. It is on in `dev-gcp.yaml`. `TestFleetSmokeAbsentInProd` fails if `prod-gcp.yaml` names `fleet_smoke` at all.
- The Naisjob `fleet-smoke` (`.nais/smoke.yaml`, image from `smoke/Dockerfile`) runs every hour in dev-gcp. It takes a token from Texas for `dev-gcp:copilot:fleet-control` and runs `TestDevSmoke` (`smoke/dev_test.go`) against `http://fleet-control`: reads, the MCP server draft `smoke-server` (created once, resubmitted each run, since a server that was never published cannot be revoked or deleted), and the `team` switch on and off. `TestSmoke` runs the same flow in CI. The workflow deploys the job to dev-gcp before fleet-control and never to prod; a failed job deploy does not stop fleet-control's deploy.

## The person's token for MCP (#3744)

Phase 1 of the MCP pilot (design: copilot-intern `underlag/fleet/plan/mcp-pilot-design.md`, parts 2, 5 and 7).

- **At start.** When a person starts or continues an agentøkt, or decides on its input request, fleet-control gets an OBO token for fleet-gateway from Texas and seals it with its own Cloud KMS key (Workload Identity, REST) with AAD = kjøring, the person's `oid` and `expires_at` (`fleet-run-token/v1`). It is stored on the new kjøring (`run_tokens`), with `mcp.until` and `mcp.reason` on the kjøring. If Texas or KMS fails, the kjøring runs without MCP, and the audit has `run_token_unavailable` with the cause. Plaintext is never stored.
- **Fetch.** `GET /internal/v1/runtime/orderertokens?run_uid=&lease_id=`, fleet-gateway's app token only. 200 only for the live pair, while the stored `oid` is the agentøkt's person and the token has not expired: `{"token", "expires_at", "orderer_oid", "run_uid", "lease_id"}` with `Cache-Control: no-store`. Every other case is 404, so the gateway learns nothing more. The lease is checked again after KMS decrypts; a lease that ended meanwhile is 404 (audit `ended_during_fetch`). 503 when the database, KMS or the audit write fails; there is no fallback.
- **Deletion.** Every end of a kjøring deletes its token in the same transaction. The lease sweep deletes tokens past their expiry, and any left on an ended kjøring; never a live kjøring's unexpired token.
- **Audit.** `run_token_stored`, `run_token_unavailable`, `run_token_fetch` (outcome `served`, `no_live_token`, `ended_during_fetch`, `kms_error`) and `run_token_deleted` (reason), actor `System`/`fleet-control`, with `session_uid`, `run_uid` and `trace_id`. The person's `oid` is on the agentøkt, never in these rows or in logs.

## Migrations

Migrations run at startup under an advisory lock (`db.go`). During a rolling deploy, old and new replicas run against the same schema, so every migration must keep the previous image working:

- A migration only adds: new tables, nullable columns or columns with a default, new indexes, wider checks.
- A destructive change (drop or rename a column or table, `SET NOT NULL`, a narrower check) takes two releases. Release 1 stops the code from using the old shape. Release 2, after release 1 runs everywhere, removes it.
- An image from before the migration must still start, read and write. If it cannot, the migration is wrong, not the image.

Name new files in `internal/store/migrations/` with a UTC timestamp prefix: `YYYYMMDDTHHMM_<slug>.sql` (for example `20261126T0752_pending_expiry.sql`). Timestamps sort after the existing `001_`–`014_` files, which stay unchanged so applied rows in `schema_migrations` still match. `TestMigrationPrefixesUnique` fails if two files share a prefix or if a new file uses a sequential number.

Existing migrations, checked against the rule (#2761):

| Migration     | Verdict                                                                                                                                                                                                                                                              |
| ------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| 001, 003, 004 | New tables only                                                                                                                                                                                                                                                      |
| 002           | Drops `NOT NULL` and widens the status check (loosening). Adds `servers_published_status`, which old code already satisfied                                                                                                                                          |
| 005           | Additive; new columns nullable or defaulted                                                                                                                                                                                                                          |
| 006           | Revokes rights from the runtime role on `audit_events`. Old code never updated or deleted audit rows                                                                                                                                                                 |
| 007           | Defaulted columns; replaces the `(team, name)` unique index with a wider one (loosening)                                                                                                                                                                             |
| 008           | New unique index on `lower(registry_name)`. Tightening: an old image that writes a case-only duplicate now gets an error instead of a second row. Intended (#2853)                                                                                                   |
| 010           | Adds `runtime_kill_switches.set_by_operator` with a default. An old image ignores it, so it can clear an operator-set switch (#2854)                                                                                                                                 |
| 011           | **Destructive, the approved exception (#2895).** Drops `agent_profiles`, `agent_profile_approvals` and `server_versions.content_hash` in one release, before prod has data                                                                                           |
| 012           | Nullable columns `identity_issuer`/`identity_subject` and `orderer_issuer`/`orderer_client`/`orderer_sub`, filled on each start from `AZURE_OPENID_CONFIG_ISSUER` (#2896); drops `NOT NULL` on `entra_client_id` (loosening). Checks old rows and old images satisfy |
| 20261209T1800 | Routes come from `spec` alone. Drops the 001 checks that tie `route_path`, `target`, `upstream_url` and `tools` together and requires a registry entry or `spec.upstream`. New versions leave those columns NULL, so an older image does not see their routes. No rollback to an older image (F162) |
| 20261209T2300 | **Destructive.** Rerunnable. Drops `server_versions.route_path`, `target`, `upstream_url`, `enabled` and `tools` with their 001 checks, and makes `spec` `NOT NULL`. Stops with an error if any version has no `spec` object, or a legacy route column without the spec value that replaces it: any of `route_path`, `target`, `upstream_url` or `tools` needs `spec.upstream.app`, `upstream_url` also needs `spec.upstream.url`, and `tools` also needs a non-empty `spec.allowedTools`. Otherwise the route would exist only in the dropped columns. The #3847 image and later read and write `spec` alone, so rolling the app back to them needs no restore. An image from before #3847 reads or writes the dropped columns and fails; to run one, restore from a backup taken before this migration, as for 011 |

### Rollback after 011

A rollback to an image from before migration `011` is no longer possible. That image reads `agent_profiles` and writes `content_hash`, which no longer exist, so it fails on agent profile reads and on every server draft. During the rolling deploy of `011` itself, old replicas fail the same way until they are replaced; this was accepted because fleet-control then ran in dev only, and `011` shipped before prod had data.

To undo `011`, restore the database from a backup taken before it (see "Backup and restore") together with the older image. Do not recreate the tables by hand.

`011` and `20261209T2300` are the approved exceptions to "a migration only adds" (owner decision 2026-11-24, #2895; legacy sweep PR 3). The rule above applies again to every migration after them. Undo `20261209T2300` the same way (backup plus older image) only to run an image from before #3847.

## Audit retention

`FLEET_AUDIT_RETENTION_DELETE=true` in all clusters: at startup the app deletes `audit_events` older than 90 days. Owner decision 2026-11-24: Loki is the archive. Until #2876 merges, the variable has no effect.

Every committed `audit_events` row is also written to stdout as one JSON line, `audit fleet-control`, so Loki keeps the trail after the database deletes it. The line is logged only after the transaction commits; a rolled-back write logs nothing. Fields, in the fleet-gateway `audit mcp` shape:

- `at`: the row's time
- `subject.type` (`user`, `application`, `system`), `subject.id` (NAVident), `subject.properties.oid`, `subject.properties.client_id`
- `action.name`
- `resource.type`, `resource.id` (`namespace/name`), `resource.properties.namespace`, `.name`, `.generation`
- `context.outcome`: always `committed`

`detail` and tokens are not logged. Find the writes by one person, or to one resource:

```logql
{service_name="fleet-control"} |= "audit fleet-control" | json | subject_id="Z123456"
{service_name="fleet-control"} |= "audit fleet-control" | json | resource_id="team-a/my-server"
```

## Agentøkt retention (#3887)

Closed agentøkter are cleaned up by a sweep in every replica, hourly by default (okter-design part 10, F163, F175). An open agentøkt (`closed_at` empty) is never touched.

- **30 days after `closed_at`:** content is blanked. `agent_sessions.title` and `message` become NULL, `agent_session_events.data` becomes `{}`, and `agent_input_requests.arguments` becomes empty. Type, time, ids, hashes, state and decisions stay.
- **90 days after `closed_at`:** the agentøkt and every row that hangs on it are deleted: runs, leases, person tokens, budget reservations and calls, events and input requests.
- An agentøkt that still has a queued or running kjøring waits for both steps. Deletion also waits while another transaction holds any of its kjøringer, such as a late budget settlement.
- `audit_events` keeps its own 90 days on `at` (see «Audit retention»), independent of the agentøkt. A row written after closing, such as `session_content_read`, lives 90 days from that read.
- `resource_status` keeps the newest time per action for the agentøkt's namespace and name after the agentøkt is gone. It holds no person and no content.

Each batch (100 agentøkter) is one transaction that locks its rows with `FOR UPDATE SKIP LOCKED`, so two replicas never take the same agentøkt. The two steps run independently, each with its own five minutes: a failing or slow deletion does not hold back blanking. Each batch writes one `session_retention` audit row with counts only (`step`, `sessions`, `events`, `input_requests`), never content. A failed sweep counts `fleet_control_session_retention_failures_total`, logs a warning and runs again at the next interval. It never stops the server.

No migration: blanked values fit the existing columns, so older replicas keep reading the rows during a rolling deploy. Artefakter and `SessionState` in the object store are not built yet and are not covered.

## Alerts

The PrometheusRule `fleet-control-alerts` in `.nais/app.yaml` links each alert to a section here. The AlertmanagerConfig `fleet-control-slack` sends alerts with `alert_type: custom` and `app` `fleet-control` or `fleet-ci` to #github-copilot-alerts. Metrics are on `/metrics`, all prefixed `fleet_control_`.

### FleetControlDown

Severity critical. No pod reports `up` for 5 minutes. Gateways stay fail-static (see [While fleet-control is down](#while-fleet-control-is-down)). Run `kubectl -n copilot get pods -l app=fleet-control` and read the pod logs. Usual causes: Postgres unreachable at startup, a missing client id, or a failed migration.

### FleetControlHigh5xxRate

Severity warning. More than 10 % of responses are 5xx over 5 minutes, with at least 20 requests. Break down `fleet_control_http_requests_total` by `route` and `code`. The `route` label is the mux pattern. 503 from the snapshot or admin routes usually means the database or Console is down: check the two alerts below.

### FleetControlConsoleLookupsFailing

Severity warning. Three or more Nais Console team lookups failed in 10 minutes. Team checks fail closed, so writes answer 503. Break down `fleet_control_console_lookups_total` by `outcome` (`ok`, `error`, `503`) and look at `fleet_control_console_lookup_duration_seconds`. `503` points at Console itself; `error` can also be an expired service account token or a changed answer.

### FleetControlDBErrors

Severity warning. More than 5 failed statements in 10 minutes (`fleet_control_db_errors_total`, not counting cancelled requests or constraint violations). Check the Postgres instance in Nais Console and the pod logs. `fleet_control_audit_write_failures_total` counts failed `audit_events` inserts: the write rolls back with them.

### FleetControlSnapshotStale

Severity warning. No successful snapshot build of one kind for 10 minutes (`fleet_control_snapshot_last_success_timestamp_seconds`). Snapshots are built when a gateway or the registry polls. Search the logs for `snapshot rebuild failed`. A build refused by the fail-closed checks (for example a route over the team budget) needs the offending MCPServer fixed or revoked. `fleet_control_snapshot_build_duration_seconds` and `fleet_control_snapshot_bytes` show build time and size.

### FleetControlAuditWriteFailing

Severity critical. An `INSERT INTO audit_events` failed in the last 10 minutes (`fleet_control_audit_write_failures_total`). The change in the same transaction rolled back. Read the DB errors in the pod logs. A pause writes its audit row in the same transaction (`internal/api/runs.go`), so it can fail for the same reason. Only if a pause you need fails, stop the runtime directly:

```sh
kubectl --context <cluster> -n <namespace> scale deployment/<runtime-app> --replicas=0
```

Then confirm the stop as [Pause and resume](#pause-and-resume-runbook) describes.

### FleetControlPostgresUnscraped

Severity warning. Prometheus has not scraped a fleet-control Postgres pod (`postgres="fleet-control"`) for 5 minutes (`up == 0`), or no such target exists. The database may be fine: on 2026-12-09 a scrape gap on the primary made the Nais alert `PostgresNoWritablePrimary` fire with no failover. Before you assume a failover, check `cnpg_pg_replication_in_recovery` on the pods that are still scraped, pod restarts and `fleet_control_db_errors_total`. If writes succeed, check the affected pod's health and scrape target before treating this as a monitoring-only incident.

### FleetNodstoppSignal

Severity critical. A nødstopp criterion is met (`fleet_nodstopp_signal > 0`); the `criterion` and `team` labels say which. The alert stays until the rows in `nodstopp_signals` are acknowledged (see [Pause and resume](#pause-and-resume-runbook)). `security_incident`: a runtime acted on a team it does not serve. Pause first, then investigate: per team, or globally when `team="unknown"` (see [Pause and resume](#pause-and-resume-runbook)). Then read the runtime's rows in `audit_events` (`ref` is the audit row id). `lease_not_expiring`: the sweep has stalled or did not end expired leases in time (`ref` is the lease id). Stop the runtime app directly (`kubectl scale --replicas=0`), then check `fleet_control_db_errors_total` and the logs for the sweep. Confirm the stop as the runbook describes before you resume.

### FleetNodstoppReadErrors

Severity warning. Nødstopp reads failed in 10 minutes, held for 5 minutes (`fleet_nodstopp_read_errors_total`, by `category`). The detector cannot see, so a met criterion may not show. Search the logs for `nødstopp: read failed`; it is usually the database (see FleetControlDBErrors). Pause by hand if the pilot runs while it is blind.

### FleetNodstoppCheckStale

Severity critical. A criterion has had no successful check on any replica for 3 sweeps (105 s with the default 15 s interval, including scrape slack; raise the threshold with the interval), or no replica reports it at all. The detector is blind or not running, so a met criterion would not alert. Check that fleet-control runs with `FLEET_NODSTOPP=on`, then search the logs for `nødstopp: read failed`. Pause by hand if the pilot runs while it is blind.

### FleetSmokeFailed

Severity warning, dev only. The hourly `fleet-smoke` run failed; the alert clears about an hour after the run. Read the log with `kubectl -n copilot logs job/<job name>` in dev-gcp: the failing step and the status fleet-control answered are in the `--- FAIL` lines. A 401 on every call usually means fleet-control started without the smoke client (check `AZURE_APP_PRE_AUTHORIZED_APPS` and `FLEET_SMOKE_ENABLED`). A 403 means a route the smoke uses is no longer in `smokeRoutes`. Run it again with `kubectl -n copilot create job --from=cronjob/fleet-smoke fleet-smoke-manual`.

### Legacy agent profiles (no alert)

`fleet_control_legacy_agent_profiles{identity_cluster}` (#3320) counts agent profiles whose newest unrevoked generation has a `spec.identity.cluster` that differs from this cluster. Labels are `dev-gcp`, `prod-gcp`, `missing` and `other`; all four are present after the first successful count. It is set at startup and every 5 minutes, and keeps the last value when a count fails. No alert.

## Backup and restore

Nais Postgres ([doc.nais.io](https://doc.nais.io/persistence/postgres/reference/recovery-window/)) takes a nightly base backup and archives the write-ahead log continuously, into a bucket in the team's project. That gives point-in-time recovery to any second in the window. `.nais/postgres.yaml` sets `spec.pitr.windowDays: 7` (Nais default 2, range 2 to 30). CI deploys the file with the app (`nais-resource` in `.github/workflows/fleet-control.yaml`). Cost at 5Gi is about 5 x 8 x 0.02 = 0.80 EUR a month.

- RPO: seconds (WAL archive), within 7 days.
- RTO: clone time plus one deploy, about 5 minutes in the dev drill below.

### While fleet-control is down

fleet-gateway is fail-static: it keeps serving its last snapshot of routes and agent profiles and does not drop to an empty route set. Writes (publish, approve, revoke, kjøringer) fail until fleet-control is back. A new fleet-gateway pod loads the last snapshot stored in its own Postgres (`fleet_gateway_routes_from_stored_snapshot` is 1, #2892). Only with no valid stored snapshot do its MCP routes answer 503 and `/ready` fail until fleet-control answers (#2797). Avoid restarting or deploying fleet-gateway during a long outage anyway; the stored snapshot is the only thing keeping a new pod up.

### Restore runbook

A restore never overwrites the source. It clones into a new database ([how-to](https://doc.nais.io/persistence/postgres/how-to/restore-point-in-time/)).

1. Pick the time just before the bad write, as RFC3339 (`2026-11-16T12:00:00Z`). Check the earliest restore point with `nais postgres get fleet-control --team copilot --environment <env>`.
2. Clone: `nais postgres clone fleet-control fleet-control-restore --team copilot --environment <env> --at "<time>"`. Confirm.
3. Wait until `nais postgres get fleet-control-restore --team copilot --environment <env>` shows Clone status `Completed` and Status `Ready`.
4. Inspect the clone as a personal user: row counts in `servers`, `agent_profile_resources`, `agent_sessions`, and the latest `audit_events` time.
5. Stop writes: scale fleet-control to 0, or accept that writes made from here on are lost.
6. Change `uses.postgres[].name` in `.nais/app.yaml` to `fleet-control-restore`, open a PR and deploy. Startup runs the migrations (no-op on a clone) and re-applies the `audit_events` revokes.
7. Check `/ready`, then that fleet-gateway fetches a snapshot again: its snapshot age metric drops back.
8. Keep the source until the clone is verified and nothing uses it. Then delete it, or rename back in a later change.

The audit log in the clone ends at the restore time. Events after it exist only in Loki. Find them with `{service_name="fleet-control"} |= "audit fleet-control" | json` over the time since the restore point. Audit rows older than 90 days are pruned again at the next start.

### Restore drill in dev (done 2026-11-25)

Needs a human with write access to dev-gcp. Fill in and commit the result here. Done on 2026-11-25 (#2881) in two runs: a clone-and-verify run, then a repoint run that moved the dev app to a clone and back.

- [x] Date, who: 2026-11-25, an agent on the owner's authorization, dev-gcp only.
- [x] Note a test write and its time T: no write was made to the source. The app itself wrote `snapshots` routes generation 2 at 09:30:25Z, after the clone point, which serves as T.
- [x] Clone started (time): 09:34:33Z, `nais postgres clone fleet-control fleet-control-restore-drill` without `--at`. Clone point 09:24:33Z (latest point, 10 minutes back).
- [x] Clone `Completed` and `Ready` (time): 09:38:35Z (polled every 20 s). Clone duration: about 4 minutes.
- [x] fleet-control deployed against the clone, `/ready` (time): repoint run, clone 09:53:03Z to `Completed` 09:56:50Z (3 min 47 s). Repoint patched 09:57:13Z, rolled out and ready 09:57:49Z (36 s). The repoint used `kubectl patch application` on `spec.uses.postgres[0].name`, not a PR, because CI deploys only from main. Do that in dev only; in prod, follow step 6.
- [x] fleet-gateway snapshot age dropped (time): snapshot age 6 s after the repoint, 0 sync failures.
- [x] Data matches T (yes/no, what differed): yes. Row counts are equal in all 12 tables except `snapshots` (source 3, clone 2); the missing row is routes generation 2 from after the clone point. Migration version `011_drop_legacy.sql` in both. `audit_events` and `resource_status` ACLs are identical (only `app` may write), and the `CheckAuditLocked` query returns owner=false, change rights=false on both for a personal read user. Latest `audit_events` row 2026-11-23 in both.
- [x] Total RTO, step 2 to step 7: about 4 min 46 s (clone start to app ready on the clone), plus lost writes since the clone point: up to about 10 minutes without `--at`.
- [x] Switched back and clone deleted: repoint run switched back to the source in 52 s, snapshot age 18 s, 0 sync failures; that clone was deleted. First run: `nais postgres delete fleet-control-restore-drill` at 09:39:45Z; pods gone and the instance no longer in `nais postgres list` at 09:41:12Z. Source `fleet-control` still `Ready`.
- [x] Surprises or doc fixes: without `--at` the clone point is 10 minutes back, so writes from the last 10 minutes are missing. Pass `--at` for a recent point. `nais postgres psql --access-level read` is enough for step 4.

## Prod rollout (#2754)

Done: fleet-control and `/fleet` run in prod, and prod fleet-gateway reads routes only from fleet-control (2026-11-26). The rollout record is in [docs/fleet/prod-rollout.md](../../docs/fleet/prod-rollout.md).

## Development

```sh
mise check
```
