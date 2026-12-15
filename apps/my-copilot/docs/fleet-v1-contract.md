# #3320 contract design: /api/fleet/v1 over two fleet-controls

Scope: public schema, handles, errors, envelope, paging, policy. Implementation: `apps/my-copilot/src/lib/fleet-v1/` behind `/api/fleet/v1`. Fixtures in `apps/my-copilot/src/lib/fleet-v1/testdata/` pin the wire shape.

## 1. Environment is a field

`environment` in `{dev-gcp, prod-gcp}`, a closed enum validated first. Anything else is 400 `invalid_environment`. It never selects a URL, audience or path; the dispatcher maps the enum to a fixed target. Identity of a resource is `(kind, environment, team, name)`. `team/name` is only a display group.

## 2. Handles and preconditions

One opaque token type for edit preconditions and action handles: AEAD (AES-256-GCM, 12-byte random nonce, AAD `fleet-v1-handle`) over the JSON payload, wire `kid.base64url(nonce||ct)`. Encryption keeps `rev/gen/digest` private (R1-1). Cursors use the same codec with AAD `fleet-v1-cursor`. Payload fields: `v, kind, env, team, name, op` (`edit|approve|revoke|rollback|grant|ungrant`), `rev` (private revision), `gen` and `digest` (reviewed generation and content hash; rollback also `fromGen`; grant ops `serverRef` as env+team+name), `exp` (15 min), `sub` (SHA-256 of the caller's person oid; verified equal to the caller, R1-5). The raw `resourceVersion` is never public. Verify order: AEAD, `sub`, every field equals the request path/body, then expiry (a tampered or mismatched handle never reveals that it was also expired). Any mismatch is rejected before dispatch: wrong env, kind, team, name, op, serverRef = 409 `action_scope_mismatch`; an AEAD failure, unknown `kid` or bad format = 409 `action_scope_mismatch` too (no oracle on which); wrong `sub` same; handle expiry = 409 `stale_precondition`. Handles are not single-use: replay is stopped by the controller's atomic `rev/gen/digest` recheck (stale or blocked), tested per race (section 9). Handle env must equal body env, so a prod handle replayed against dev fails. Keys: one secret set shared by every replica, ordered by `kid`; issue with the newest, verify any `kid` still listed; keep a retired key listed at least 30 min (2x handle life), and 24 h 30 min while keyed `PUT` retries may still replay (the retry must open its original handle). No key = refuse to issue or verify (fail closed). The controller still rechecks `rev/gen/digest` atomically (private additive preconditions); the handle is the first gate, not the only one.

## 3. Public causes

Never leak private reasons or detail text. Map by table (private reason -> public):

- `stale_precondition` 409: StaleResourceVersion, GenerationNotPending, FromGenerationMismatch, ContentHashMismatch, GrantRevokedSinceApproval, handle expiry (adapter-made). `approval_expired` 410: private `PendingExpired` on an approval (R1-4).
- `already_exists` 409: AlreadyExists, AlreadyGranted (same resource exists in that env), RemoteURLTaken (cause field `spec.registry.remotes`: another published server has the remote URL).
- `registry_name_taken` 409: RegistryNameTaken, RegistryNameNotYours, ClientIDInUse (cause field `spec.registry.name` / `spec.identity.clientId`).
- `blocked` 409 (one status, pinned in fixture): ContentBlocked, GenerationBlocked, ContentRefused, GenerationRevoked, ServerRevoked, ProfileRevoked.
- `action_scope_mismatch` 409, `approval_expired` 410, `invalid_spec` 422 (causes `{field,code}`), `not_found` 404, `invalid_request` 400, `invalid_cursor` 400, `invalid_environment` 400, `request_too_large` 413, `rate_limited` 429, `dependency_unavailable` 503 (ConsoleUnavailable, ServiceUnavailable, OBO or transport failure), `write_outcome_unknown` 503.
- Remaining reasons, each explicit: `forbidden` 403: NotPlatformTeam, NotOperatorTeam, SelfApproval, NotServerOwnerTeam, ApproverNoOid, SubmitterNotPerson. `invalid_credentials` 401: PersonTokenRequired. `invalid_request` 400: BadRequest, SandboxNotSupported, HarnessNotSupported, Invalid, ReasonRequired, KindMismatch, NameMismatch, NamespaceMismatch, MethodNotAllowed. `invalid_spec` 422: RosRequired (cause `spec.rosRef`), InvalidSnapshot. `not_found` 404: NotFound, NotPublished, NoActiveGrant, GrantNotInGeneration. `blocked` 409: RollbackRevoked. `invalid_request` 400: RollbackTargetNotApproved, RollbackTargetNotEligible (diagnosable, unlike handle tampering). `rate_limited` 429: OverTeamBudget. Not reachable via v1 (kill switch, jobs, snapshots): KillSwitchOn, AlreadyKilling, JobNotActive, LeaseEnded, OrdererUnknown, OverSnapshotBudget. `dependency_unavailable` 503: ConsoleUnavailable, ServiceUnavailable, IssuerNotConfigured, UnknownClient. A test fails if a v1 route emits a not-reachable reason (it maps to 503 and is logged).
- Unmapped private reason fails closed to `dependency_unavailable` 503 and is logged, never echoed. A test pins that every entry of `reasons.json` has a mapping.
  The my-copilot adapter reports a dev environment that is switched off (`fleet_dev_api`) as `unavailable` with error code `not_enabled`.
  Wire shape `{error:{code, causes?:[{field,code}]}}`; #3345's distinctions kept, its format not.

## 3b. Views

`profile` (agent profile, full): `{environment,team,name,spec,status,precondition?}`; `precondition` only when the caller may edit. `grantExcerpt`: `{environment,team,name,grant:{serverRef,state}}` only; hides spec, other grants, actors, preconditions. `server` = `{environment,team,name,spec,status,precondition?}`. Fixtures pin all three.

## 4. 503 rule and envelope

The reference envelope defines four states: `ok`, `notFound`, `forbidden`, and `unavailable`. The my-copilot adapter produces only `ok`, `notFound` (controller `404`), and `unavailable` (controller `403` or failure). A controller `403` is a receiver route denial and maps to `dependency_unavailable`.

Reads return `{items, results:[{environment,state,nextCursor?,error?:{code}}], complete}`. In the reference envelope, `forbidden` means the controller answered `403` and the result has no items. List: 200 unless no env is `ok` and one is `unavailable` (then 503); lists where every env says notFound/forbidden are 200 with no items; zero answers is 503. `sub` in tokens is `SubjectHash(oid)`; the service rejects anything else. An unknown state or a repeated environment in a backend answer makes that environment `unavailable` with one result and no items. Detail: any `ok` -> 200; all `notFound`/`forbidden`: 404 if any `notFound`, else 403 in the reference envelope (owner may fold 403 into 404; existence policy open); any `unavailable` with no `ok` (incl. notFound+unavailable) -> 503, never 200 or 404; body keeps the envelope plus top-level `error`. Items carry their own environment; nothing is filled from another env; an item whose environment differs from its result's dispatch target is dropped and that env marked `unavailable` (dev cannot speak for prod). `complete=false` if any env unavailable or has `nextCursor`. Partial 200s must show a per-env banner in the UI (#3322; fixture `read-partial.json`).

Writes return only the affected environment. MCP server create (`POST`) and replace (`PUT`) accept an optional `Idempotency-Key`. Send exactly one value matching `[A-Za-z0-9._~-]{1,128}`. The controller scopes it to `(environment, caller oid, HTTP method, request path, key)`. It hashes the JSON encoding of the decoded, typed request with SHA-256. Whitespace does not affect the hash. Field order matters only inside raw JSON fields such as `spec.registry`.

Concurrent calls in the same scope wait on a Postgres advisory lock. For 24 hours, a matching request replays the stored status and body, with `Idempotency-Replayed: true` and the original ETag if present. The controller checks the token, team membership and request body again before replay; a matching replay needs no current `resourceVersion`. After decoding the request and before spec validation, the controller returns 409 `Conflict` (cause `idempotency-key`) if an existing live key has a different body hash; older controllers returned 400 `BadRequest`, which the adapter maps the same way. The public adapter in `my-copilot` (PR 3) must return `invalid_request` and carry the controller's `idempotency-key` cause field into `causes`.

The adapter rebuilds the `PUT` body from current labels, annotations and registry fields when it writes, so its body hash changes after an intervening edit. It therefore also sends `Idempotency-Request-Hash`, a SHA-256 hex digest (64 lowercase characters) of the client's own request (environment, team, name, handle revision, spec). The controller stores it in `idempotency_keys.request_hash` and, when both the stored row and the request carry one, compares that hash instead of the body hash. Rows from before the column existed have none and fall back to the body hash. The value is attested by the caller within its own scope `(environment, oid, method, path, key)`, so a wrong value can only replay that caller's earlier answer.

Every keyed `PUT` first sends `Idempotency-Replay-Only: true` (with a request hash, `PUT` only; `Idempotency-Request-Hash` itself is refused on `POST`, which keeps the body hash) as a probe. The adapter only rebuilds the body and writes when the probe finds no stored key and the handle is still live; an expired handle stops there. The controller does not decode or validate the body and writes no resource, version or audit row (it may still refresh the caller's display name, as on any request): after the token and team check it returns the stored answer for an exact hash match, 409 `Conflict` (cause `idempotency-key`) for another hash, and 409 `StaleResourceVersion` when no live row exists. That includes an expired row and a row without `request_hash`. Only a 409 `StaleResourceVersion` without `Idempotency-Replayed: true` is a miss. A key mismatch, or any other 409, is final and returns its normal error mapping (`400 invalid_request` for the mismatch) whatever the age of the handle. On a miss, with a live handle it goes on to read current state and write, and with an expired handle it returns `stale_precondition`. A 409 with `Idempotency-Replayed: true` is a stored answer from the original write and is final: the adapter returns it with its normal error mapping, with no read and no write, whatever the age of the handle.

The controller stores 200/201 and deterministic 409/422 responses from the write. Body and spec validation failures are recomputed. After a lost response, reconcile with `GET` in the same environment and compare the spec before retrying, even when a key was sent. Without a key or once the 24 hours have elapsed, report `write_outcome_unknown`. Never fall back to another environment.

## 5. Pagination

Deterministic order `(team, name)` (history: generation desc). Cursor opaque (same AEAD codec), bound to `env, kind, query hash, sub, last key, exp` (15 min); wrong env/query/sub, expiry or AEAD failure = 400 `invalid_cursor` (no separate expiry code). Per env default 50, max 200 items and 1 MiB body per page; a page that would exceed the byte cap is cut at an item boundary and gets `nextCursor`. One item over cap = that env `unavailable` with `error.code=item_too_large`, logged with kind/env/name. Never silent truncation (`complete=false` instead). Constants are provisional until the worst case in seed and testdata is measured; the measured numbers go into the PR and fixtures.

## 6. Stays deployment-local

`v1alpha1` private types and URLs, raw `resourceVersion`, snapshots, kill switch, agentøkter, runtime, metrics, health, legacy admin, storage namespaces, controller-side policy (approval classification, ROS, blocked hashes, audit, Console membership, one-minute caches). `GET /mcpservers?all=true` waits for #3289. Old form endpoints stay as adapters.

## 7. Approval policy (per env, `ApprovalRule(env)`)

dev: publish without routine platform approval (#3290); blocked content and revoke protections apply. prod: no-new-access edits auto-publish; first publication, upstream, qualifying ROS and unknown-field changes escalate; approval needs a `copilot` member; self-approval allowed, audited `self_approved`. Grants: owner-team of the server, in that env, self-grant ban, never approved by dev auto-publish. `ApprovalRule` is a UI preview only; the selected controller decides. `spec.identity.cluster == environment` for profiles, else `invalid_spec` (`spec.identity.cluster`).

## 8. Trust boundary (all fail closed)

| Input                          | Controlled by                               | Rule                                                                                                                |
| ------------------------------ | ------------------------------------------- | ------------------------------------------------------------------------------------------------------------------- |
| `environment` (body, query)    | user                                        | enum only, 400 else; the dev-only staging deployment (from its own server config, never request input) rejects prod |
| path team/name                 | user                                        | canonical-name regex, mismatch with handle -> 409                                                                   |
| handle / cursor                | user (opaque)                               | AEAD + exp + sub + field equality; bad -> 409 / 400; unknown key -> reject                                          |
| AEAD key set                   | web process secret                          | key set missing = refuse to issue or verify; never default                                                          |
| spec, reason, serverRef        | user                                        | size cap 413, shape 422; serverRef must carry same env                                                              |
| backend response               | dev controller (untrusted), prod controller | per-env dispatch tag; items and cursors from env X can only land in X; sizes bounded; text is display data          |
| backend error text             | controller                                  | never forwarded; mapped to codes                                                                                    |
| older/newer controller version | rollout                                     | unknown reason -> 503; unknown fields ignored on read, never trusted for auth                                       |
| dev unavailable / slow         | network                                     | that env `unavailable`; other env unaffected; no fallback                                                           |
| principal (team memberships)   | each controller                             | evaluated per env, never unioned; `/me` not a gate                                                                  |

## 9. Tests (both layouts)

The Go black-box suite below was removed with `internal/fleetv1` (#3718). The adapter tests in `apps/my-copilot/src/lib/fleet-v1/` pin the `error-*.json` fixtures; the read and view fixtures are reference examples. The design record follows.

Black-box suite runs the same names, revisions, hashes, handles through (a) two single-env backends and (b) one backend keyed by env, for create, edit, approve, revoke, rollback, profile create/edit/revoke, grant, ungrant. Results must be identical. Race cases, both layouts, each must fail `blocked` or `stale_precondition`: (a) handle issued, then revoke, then approve with the old handle; (b) grant handle used after its server is revoked; (c) rollback handle after a revoke. Mixed-state fixtures: 403 in one env plus ok/notFound/unavailable in the other. Each guard (AEAD, exp, each handle field, env tag, cursor binding, 503 rule, reason map, byte cap) has a test that fails when the guard is removed.

## Round 1 review

Findings R1-1..15 applied above; R1-10 left to owner. Race tests added to section 9: handle then revoke then approve; grant handle after server revoke; each in both layouts.

## Not done in this step

Legacy profile cluster-mismatch count and team membership parity need live prod/dev access (#3318): provisional, #3320 only partly met until the owner runs them. No Next.js, Entra or cookie code.

**Idempotency-Key (ADR 0002, 4 December 2026).** `POST` and `PUT` accept an optional `Idempotency-Key` (at most 128 characters from a restricted set; anything else is 400 `invalid_request`). The receiver stores it per `(environment, person oid, method, path, key)` with a hash of the canonical request, in the same transaction as the write and the audit row, and answers a repeat within 24 hours with the stored response after a fresh token and team check. The same key with another hash is 400 `invalid_request` (cause `idempotency-key`). Only completed answers (2xx and deterministic 409 or 422) are stored, never 401, 403 or 5xx. This supersedes the deferral in R1-7.
