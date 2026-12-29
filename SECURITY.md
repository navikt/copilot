# Security architecture

Security boundaries, authentication flow, and trust zones for the navikt/copilot ecosystem. Read this before you touch authentication, authorization, network policies or secret management.

## System overview

```
┌─────────────┐    ┌──────────────┐    ┌──────────────┐    ┌──────────────────┐
│   Browser   │───▶│  Wonderwall  │───▶│  my-copilot  │───▶│   copilot-api    │
│  (User)     │    │  (Sidecar)   │    │  (Next.js)   │    │   (Go backend)   │
└─────────────┘    └──────────────┘    └──────────────┘    └──────────────────┘
                    Azure AD login      BFF (no secrets)    Holds all secrets
                    Sets Authorization  Token exchange
                    header              via Texas sidecar
```

## Trust zones

### Zone 1: public (no auth required)

Pages and redirect routes served by Next.js that contain no sensitive data:

- `/`, landing page
- `/nyheter`, news
- `/praksis`, best practices
- `/retningslinjer`, guidelines
- `/verktoy`, catalog of Copilot customizations
- `/ordbok`, glossary
- `/ordliste`, permanent redirect to `/ordbok`
- `/kom-i-gang`, getting started
- `/cplt`, CLI documentation
- `/nav-pilot`, agent documentation
- `/install/*`, route handlers that redirect VS Code install badges to `vscode:` URLs
- `/personvern`, privacy statement
- `/tilgjengelighet`, accessibility statement
- `/best-practices`, `/practice`, `/customizations`, `/usage`, `/stats`, `/overview` and `/cost`, old paths that answer with a permanent redirect only. Four of them point at `/statistikk` and `/kostnad`, which are Zone 2 and still require a login.

Wonderwall lists these under `autoLoginIgnorePaths`, and the Next.js middleware lets them through.

copilot-api serves an unauthenticated route group of its own, `/public/v1/`, registered on the mux outside `authMiddleware`:

- `GET /public/v1/videos`, paginated feed of published videos
- `GET /public/v1/videos/{id}`, metadata for one published video
- `GET /public/v1/videos/{id}/play`, playback URL for the HLS master
- `GET /public/v1/videos/{id}/captions`, caption track URL for one video
- `GET /public/v1/fact`, the front page's «Dagens innsikt»: one finished sentence and a link, built from Nav-wide aggregates (rules in `internal/api/public/public_fact.go`)

The group serves published entries from the video manifest only, and no Copilot, billing or user data. The handlers validate their own input: the feed rejects a `limit` outside 1-50 and a `cursor` that is not a non-negative integer, every id must match `^[a-z0-9][a-z0-9-]{1,63}$`, and the detail and play endpoints are rate limited to 60 requests per minute per client IP.

### Zone 2: protected (Azure AD auth required)

Pages and API routes that show organization-level Copilot data (`PRIVATE_PAGE_PATHS` and `PRIVATE_API_PATHS` in `apps/my-copilot/src/lib/private-paths.ts`, re-exported by `src/proxy.ts`):

- `/statistikk`, `/innsikt/team`, `/innsikt/forbruk`, `/innsikt/bruk`, `/innsikt/tilpasninger`, `/innsikt/nav-pilot`, `/innsikt/trender`, `/innsikt/undersokelser`, usage and insight pages (BigQuery)
- `/admin`, admin page
- `/adopsjon`, adoption metrics (BigQuery)
- `/kostnad`, billing overview (GitHub API)
- `/abonnement`, seat management (GitHub API, **mutating**)
- `/min-side`, the user's own budget (`/min-side/budsjett`)
- `/nav-pilot/undersokelse`, survey results
- `/api/*` and `/statistikk/json`, all private API routes (including `/api/copilot` for seat management)

Wonderwall lists these paths under `autoLoginIgnorePaths` too, so the sidecar does not redirect them; the comment in that config says auth is handled in the application layer. `apps/my-copilot/src/proxy.ts` sends the bearer token to Texas for introspection. When the token is missing or inactive, or Texas does not answer, it redirects page requests to `/oauth2/login` and answers the private API routes with 401. The protected pages also call `getUser()`, which introspects the token again and redirects to the login endpoint when it is not valid.

### Zone 3: backend API (OBO token required)

copilot-api endpoints that reach external services:

- `GET /api/v1/copilot/billing`, organization billing data
- `GET /api/v1/copilot/seats/{username}`, individual seat status
- `POST /api/v1/copilot/seats`, assign seat (**mutating**)
- `DELETE /api/v1/copilot/seats/{username}`, unassign seat (**mutating**)
- `GET /api/v1/copilot/saml/{identity}`, SAML identity lookup
- `GET /api/v1/copilot/usage/*`, BigQuery usage data
- `GET /api/v1/copilot/adoption/*`, BigQuery adoption data
- `GET /api/v1/copilot/customizations/*`, BigQuery customization data
- `GET /api/v1/copilot/mimir/telemetry`, BigQuery nav-pilot telemetry
- `GET|PUT|POST /api/v1/copilot/budget*`, budget and budget raises (raises are **mutating**)
- `GET /api/v1/admin/billing/*`, admin billing views (admin only, `auth.RequireAdmin`)

The NaisJob `copilot-seat-cleanup` (`apps/copilot-api/.nais/seat-cleanup.yaml`) runs the same image with `--seat-cleanup` and is the one write path with no user behind it. It reads its own Nais secret `copilot-seat-cleanup`, which holds only the GitHub App keys (`GITHUB_APP_ID`, `GITHUB_APP_PRIVATE_KEY`, `GITHUB_APP_INSTALLATION_ID`), and uses the app's existing `organization_copilot_seat_management: write` permission, nothing new. It gets no database, budget or billing keys. BigQuery access is the job's own workload identity with `READ` on `copilot_metrics`. Without the secret the pod does not start, and with incomplete keys the job logs `Seat cleanup aborted: GitHub client` and exits non-zero. Its trust boundary:

- Inputs: the seat list from GitHub (`GET /orgs/navikt/copilot/billing/seats`, including `last_activity_at` and `assigning_team`) and per-user activity from BigQuery `copilot_metrics.user_metrics`, written by copilot-metrics. No HTTP input; the job serves nothing.
- It removes a seat only when both sources show no activity in 30 days and the seat is older than 30 days. Activity in either source keeps the seat.
- The sources are joined on the GitHub user ID (`assignee.id` against `$.user_id`), so a renamed user still matches.
- It fails closed: a GitHub or BigQuery error, a seat list that does not add up to `total_seats`, a missing day in `user_metrics` between the 30-day cutoff and the newest day, or a newest day more than 3 days old removes nothing and exits non-zero. More than 10 % of seats in one run aborts with no removals.
- Team-assigned seats and seats pending cancellation are never removed. Removals go one user at a time through `DELETE /orgs/navikt/copilot/billing/selected_users` and stop at the first error, logging how many went through.
- It is a dry run unless `SEAT_CLEANUP_REMOVE` is exactly `true`, `NAIS_CLUSTER_NAME` is `prod-gcp` and it is the last day of the month in Europe/Oslo; dev never removes. Each removal checks the date again, so a run that crosses Oslo midnight stops removing. Each real removal is logged at info with login and reason. Dry-run logins appear only at debug.

copilot-api validates the Azure AD JWT (signature, issuer, audience, expiry) and checks the `azp` claim against the pre-authorized apps list. It fails closed if that list is empty.

## Authentication flow

```
1. Browser → Wonderwall: User navigates to protected page
2. Wonderwall → Azure AD: Redirects for login (autoLogin: true)
3. Azure AD → Wonderwall: Returns token after authentication
4. Wonderwall → Next.js: Sets Authorization: Bearer <token> header
5. Next.js → Texas sidecar: Introspects token (validates user session)
6. Next.js → Texas sidecar: Exchanges token (OBO) for copilot-api audience
7. Next.js → copilot-api: Calls API with OBO Bearer token
8. copilot-api: Validates JWT signature via JWKS, checks iss/aud/exp/azp
```

### Key design decisions

- **Wonderwall sets the Authorization header, but does not strip one the client sent.** Wonderwall proxies a request without a valid session "to the upstream host as-is without modifications" ([Wonderwall README](https://github.com/nais/wonderwall#unauthenticated-requests)), so on the Zone 2 paths, which are in `autoLoginIgnorePaths`, it reaches the app with whatever `Authorization` header the client set. The header is therefore never trusted on presence alone: `proxy.ts` and `getUser()` both validate the token with Texas introspection, so a private request costs two introspection calls to the local sidecar.
- **Texas handles token exchange.** Next.js never sees client secrets. The OBO exchange goes through `NAIS_TOKEN_EXCHANGE_ENDPOINT`.
- **Azure AD OBO, NOT TokenX.** TokenX is for ID-porten, which is citizen-facing with BankID. This system uses Azure AD/Entra ID for Nav employees.
- **azp validation is fail-closed.** If `AZURE_APP_PRE_AUTHORIZED_APPS` is empty or missing, copilot-api rejects ALL requests. No silent bypass.

## Secret isolation

| Secret | Location | Access |
|--------|----------|--------|
| GitHub App ID | copilot-api pod (via Nais Secret) | copilot-api only |
| GitHub App Private Key | copilot-api pod (via Nais Secret) | copilot-api only |
| GitHub Installation ID | copilot-api pod (via Nais Secret) | copilot-api only |
| BigQuery credentials | copilot-api pod (via GCP Workload Identity) | copilot-api only |
| nav-pilot GitHub App client ID + secret | copilot-cli pod (via Nais Secret) | copilot-cli only; checks a user token, grants nothing on the org by itself |
| Azure AD client config | Both pods (injected by Nais) | Auto-managed |

The GitHub App private key and installation credentials, and the BigQuery credentials, live exclusively in the copilot-api pod. `my-copilot` holds none of them; it reaches Copilot billing, seat and BigQuery data through `copilot-api`, using Azure AD OBO tokens.

## Network policy

### copilot-api (`apps/copilot-api/.nais/app.yaml`)

```yaml
accessPolicy:
  inbound:
    rules:
      - application: my-copilot     # my-copilot web BFF
        namespace: copilot
      - application: copilot-cli    # CLI gateway for nav-pilot (see below)
        namespace: copilot
      - application: copilot-survey # Only for POST /internal/v1/saml/name-id
        namespace: copilot
  outbound:
    external:
      - host: api.github.com               # GitHub REST + GraphQL API
      - host: bigquery.googleapis.com       # BigQuery data access
      - host: storage.googleapis.com        # BigQuery storage API
      - host: login.microsoftonline.com     # Azure AD JWKS endpoint
```

### copilot-cli (`apps/copilot-cli/.nais/app.yaml`)

New service (see [issue #337](https://github.com/navikt/copilot/issues/337)) that
lets `nav-pilot` fetch personal Copilot usage data from the terminal, without
routing through the my-copilot web BFF.

```
nav-pilot ──(GitHub token)──▶ copilot-cli ──(M2M token via Texas)──▶ copilot-api
                                          └──(M2M token via Texas)──▶ copilot-survey (survey routes)
```

1. The developer's GitHub token (from `nav-pilot auth login`, device flow) is
   sent to copilot-cli as a Bearer token — copilot-cli never issues or stores
   GitHub credentials itself.
2. copilot-cli checks with the nav-pilot GitHub App's own credentials that the
   token was issued to that app (`POST /applications/{client_id}/token`), so a
   token another app holds for the same user cannot be replayed, and takes the
   login from that answer. It then asks copilot-api
   (`POST /internal/v1/github/org-membership`, M2M, copilot-cli's token only)
   whether that login is an active `navikt` member; copilot-api answers with
   its own GitHub App, so the user token needs no GitHub permissions. The
   outcome is cached 5 min (`OrgMembershipCacheTTL`), never past the token's
   expiry, and copilot-api caches the org membership lookup for 1 min, so a user
   removed from `navikt` retains access through copilot-cli for at most 6 min.
   Fails closed: any GitHub or copilot-api error rejects the request.
3. copilot-cli exchanges its own workload identity for an M2M access token via
   the Texas sidecar (`NAIS_TOKEN_ENDPOINT`), scoped to the audience of the
   service it calls: copilot-api, or copilot-survey for the survey routes.
4. copilot-cli calls that service with the M2M token and an
   `X-On-Behalf-Of: <github-username>` header identifying the verified user.

- GitHub is the only sign-in path. No app in the cluster calls copilot-cli:
  `accessPolicy.inbound` is empty, and `azure.application` is on only for the
  M2M tokens to copilot-api and copilot-survey.
- Inbound: the `.intern.nav.no` ingress, which requires naisdevice. No CORS:
  browsers never call it.
- Secrets: the nav-pilot GitHub App's client id and secret (for the token
  check). No GitHub App private key, no survey key, no database.
- Outbound: copilot-api and copilot-survey (service discovery) +
  `api.github.com` / `github.com`.
- Survey answers go to copilot-survey with the M2M token and
  `X-On-Behalf-Of`. copilot-survey has no ingress, holds the survey keys and
  the database, and asks copilot-api for a login's Nav e-mail. A second
  answer is refused through a per-survey keyed HMAC of the e-mail in a
  participation table, and the answers go to a separate table with no
  identifier, written as each answer arrives. The key and the participation rows
  are deleted when the survey closes. Data model, key lifecycle and residual
  risks: `apps/copilot-survey/README.md`.

> **Status:** copilot-api trusts `X-On-Behalf-Of` via its Identity Resolver
> architecture (see `apps/copilot-api/ARCHITECTURE.md`). The
> `OnBehalfOfIdentityResolver` activates when the calling token's `azp` claim
> matches copilot-cli's client ID, which copilot-api derives automatically
> from `AZURE_APP_PRE_AUTHORIZED_APPS` (NAIS injects it from
> `accessPolicy.inbound.rules` — no manual secret step). The token must also be
> an app token (`idtyp=app` or the `access_as_application` role, with no
> NAVident or e-mail). Trust is scoped to read-only `GET`s on the per-user
> usage and budget routes (`onBehalfOfRoutes` in `internal/auth/identity_onbehalfof.go`). A user token
> carrying the header gets 401. The header value is format-validated against
> GitHub's username rules before being accepted. If copilot-cli is not
> a pre-authorized inbound app the trust path stays disabled (fails closed).

#### Accepted risk: copilot-cli asserts who answered a survey

copilot-cli also forwards survey answers to copilot-survey, with an M2M token
for that service and the same `X-On-Behalf-Of` header (#1089, #1090).
copilot-survey cannot check the login itself: it trusts copilot-cli, as
copilot-api does for usage reads. #337 accepted that trust for reads; this
accepts it for one write.

- What a compromised copilot-cli can do: submit one answer per navikt member
  per open survey, under that member's real dedup hash, so the member gets
  409 when they answer themselves. Learn from the status whether a login has
  answered (409), has not (201, and is now blocked) or has no Nav identity
  (403). Read every answer nav-pilot sends through it, with the login, before
  copilot-survey hashes it. Answers are written as they arrive, so with database
  access it needs no padding to tie an answer to its participant while the
  survey is open (see "Linkable while open" in `apps/copilot-survey/README.md`).
- What it cannot do: read stored answers, change or delete one, answer twice
  for anyone, or look up an e-mail. copilot-api's name-id route takes
  copilot-survey's token only, and copilot-survey never returns the e-mail.
- Blast radius: every navikt member, one answer per open survey. Forged
  answers are indistinguishable from real ones once stored, so a detected
  burst means discarding that survey, not removing rows, and a blocked member
  has no way to answer. Nothing outside surveys.
- Why it is accepted: the M2M token only exists inside the copilot-cli pod,
  and a signed per-request token would not help against a compromised pod.
- Limits in code: copilot-survey honours the header only on an app token
  (`idtyp=app` or the `access_as_application` role, no NAVident or e-mail)
  whose `azp` is copilot-cli, only on `GET /api/v1/surveys/{id}/status` and
  `POST /api/v1/surveys/{id}/responses`, and only with a well-formed GitHub
  login. A user token with the header is refused.
- Detection: `survey_submissions_total{survey,status}` on copilot-survey and
  `copilot_api_saml_name_id_requests_total{status}` on copilot-api count
  answers and e-mail lookups, with no identity. Each service alerts when its
  counter grows by more than 20 in 5 minutes: `CopilotSurveySubmissionBurst`
  on copilot-survey and `CopilotApiSamlNameIdBurst` on copilot-api, both
  severity warning, defined in each app's `.nais/app.yaml`. Normal traffic is
  at most a few answers a minute, so a survey launch can trip them; anything
  else needs a look.

Owner: the survey owner. Revisit if copilot-cli gets an ingress without
naisdevice, a route that skips the GitHub token check, or a second write
route.

### my-copilot (`apps/my-copilot/.nais/app.yaml`)

Inbound is public via ingress, and Wonderwall enforces auth on the protected routes. Outbound goes to copilot-api through Nais service discovery.

Prod has one more outbound host, `fleet-control.intern.dev.nav.no` (`extra_external_hosts` in `prod-gcp.yaml`; dev has none). Only the dev reads in `/api/fleet/v1` call it (`fleet_dev_api`, limited to the accounts in `fleet_dev_api_subs`), with a person's token exchanged for the dev fleet-control audience.

## Input validation

| Input | Validation | File |
|-------|-----------|------|
| GitHub username (path param) | Regex: `^[a-zA-Z0-9]([a-zA-Z0-9-]{0,37}[a-zA-Z0-9])?$` | `internal/api/copilot/github_handlers.go` |
| SAML identity (path param) | Non-empty, max 254 chars, no `/` | `internal/api/copilot/github_handlers.go` |
| Request body (POST /seats) | `http.MaxBytesReader` 1KB limit, JSON decode | `internal/api/copilot/github_handlers.go` |
| BigQuery `days` param | Integer, range 1–365 | `internal/api/copilot/bigquery_handlers.go` |
| BigQuery table/view refs | Server-side only (from config, not user input) | `internal/bigquery/bigquery.go` |
| BigQuery day filter | Parameterized query (`@days`) | `internal/bigquery/bigquery.go` |

## Audit logging

All mutating operations log the actor:

```go
slog.Info("Copilot seat assigned",
    "username", req.Username,        // Target user
    "actor", user.Email,             // Who did it
    "actor_navident", user.NAVident, // NAV employee ID
    "seats_created", result.SeatsCreated,
)
```

Debug logs use NAVident only, no email or other PII at debug level.

## Error handling

- Client-facing errors use RFC 7807 Problem Details (`application/problem+json`).
- Internal errors are logged server-side with full details, but clients get a generic message back.
- No raw error strings from upstream APIs (GitHub, BigQuery) are forwarded to clients.

## Observability

| Endpoint | Auth | Purpose |
|----------|------|---------|
| `/health` | None | Kubernetes liveness probe |
| `/ready` | None | Kubernetes readiness probe |
| `/metrics` | None (pod-level only) | Prometheus scraping |

These are not the whole unauthenticated surface; the `/public/v1/` video group in Zone 1 also needs no auth. Metrics are NOT exposed via ingress. Prometheus scrapes the pod directly. `/metrics` needs no auth because it contains only aggregate seat counts, no PII.

## Development mode

When `NAIS_CLUSTER_NAME` is unset (local development):

- copilot-api skips Azure AD validation and injects a mock user (`DEV001`).
- my-copilot skips the OBO token exchange and calls the backend directly without auth.
- In both apps the bypass requires BOTH a missing cluster name AND missing Azure config, so it cannot be triggered by accident in production.

## Boundaries

### ✅ Always

- Use parameterized queries for any data access
- Log mutations with actor identity (NAVident)

### ⚠️ Ask first

- Changing authentication mechanisms or token exchange
- Modifying NAIS access policies
- Adding new outbound network rules
- Changing audit log format

### 🚫 Never

- Commit secrets or credentials to git
- Log PII (email, FNR) at INFO level or above, except the minimal actor identity required for audit logging of mutations
- Forward raw upstream error messages to clients, return a generic message instead
- Skip input validation on external boundaries
- Bypass `azp` validation on any backend API request, even for "internal" services
- Give my-copilot, or any app other than copilot-api, a GitHub App private key or installation token. copilot-cli holds only the nav-pilot App's client id and secret, which check a user token and grant nothing on the org by themselves.

---

## fleet-gateway (apps/fleet-gateway)

OAuth 2.1 authorization server in front of Microsoft Entra ID plus an MCP proxy to team MCP servers. It is internal only today behind naisdevice ingress. Public ingress comes later and needs a new security review. See [plan issue #2351](https://github.com/navikt/copilot/issues/2351) and [apps/fleet-gateway/docs/runbook.md](apps/fleet-gateway/docs/runbook.md).

### Trust boundaries and flow

```
client (Copilot CLI via CIMD, OpenCode via DCR)
  -> fleet-gateway (login against Entra as confidential client)
  -> Texas OBO exchange
  -> team MCP server (accessPolicy.inbound admits only fleet-gateway)
```

On non-decision endpoints exposed through the gateway, each team MCP server must validate the OBO token, check that `azp` equals the gateway's Entra client ID, and require `NAVident`. Texas does not check `azp` or reject app tokens, so each team MCP server must enforce those checks itself. Team MCP servers decide who may use their data and tools from claims such as groups. The gateway authenticates the user and applies the per-route tool allowlist and risk checks below.

### Controls

- **Public registry.** mcp-registry serves fleet-control's public registry snapshot in dev and prod.
- **Consent.** Remembered 30 days per `NAVident`, `client_id` and route via `CONSENT_TTL`. `/revoke` clears it. DCR clients show as unverified on the consent page.
- **Session store and refresh tokens.** Sessions live in Postgres via `SESSION_STORE=postgres` and are capped at 12 hours via `SESSION_MAX_AGE`. Postgres holds sessions, consent records and DCR clients sealed with `RT_KEYS` using AES-256-GCM, plus the revoked-token denylist. With client-encrypted refresh tokens, the Entra refresh token is sealed inside the client refresh token, and short-lived server-side copies also exist in authorization-code records (60 s, single use) and in the rotated token pair kept for the refresh grace window (`REFRESH_GRACE_WINDOW`, 30 s).
- **Tool allowlist.** In dev and prod the gateway reads routes from fleet-control; each route lists its allowed tools, and the gateway rejects other `tools/call` requests and ambiguous JSON-RPC bodies. A route with `passAllTools: true` skips tool enforcement and ambiguous-body rejection. The resource bare PRM advertises comes from `PRIMARY_RESOURCE`; the gateway refuses to start without it and rejects a snapshot that drops it. MCP `readOnlyHint` is untrusted and never a security boundary.
- **MCP sessions (#3687).** A person can only use an `Mcp-Session-Id` the gateway has bound to them. An id bound to someone else gets `403`; an unbound id gets `404`, which tells the client to initialize again. An id the gateway could not bind is removed from the upstream's reply.
- **Confidential writes (#3127).** On routes with any class other than `Aapen` and `Intern`, or whose `data_class` from fleet-control is missing, empty or unreadable (#3685), `RISK_ENFORCEMENT=enforce` refuses write calls for every caller, including unknown tool risk and batches with tool calls. Only a Git-file route may have an empty classification, which adds no restriction. `report` logs and counts `would_deny` and forwards. In either mode, receivers must reject tokens whose `azp` equals the gateway's Entra client ID on decision endpoints (operations that decide a case). Resolve `<cluster>:copilot:fleet-gateway` to its `clientId` in `AZURE_APP_PRE_AUTHORIZED_APPS`, as [mcp-onboarding](apps/mcp-onboarding/entra.go) does, and fail closed if the ID cannot be resolved. Ordinary non-decision writes are outside the receiver's decision-endpoint rule.
- **Who approves in fleet-control (owner decision 2026-11-26, #2634, #2752).** Any Nais team submits MCP servers in its own namespace (Nais Console membership; others get 404, the platform team included). Only `FLEET_CONTROL_OPERATOR_TEAM` (`copilot` in dev and prod) approves a change that adds access, in every namespace, and its member may approve their own submission (audit `outcome: self_approved`); there is no four-eyes rule. A change that adds no access publishes on submit (`auto_published`, `approvedBy: auto`, changed fields); `model.Classify` decides and treats an unknown field as an escalation. Owner teams grant agent profiles access to their own server, revoke it and roll back to a generation the platform team approved (`approved_via` set). The platform team may revoke in any namespace with a required reason (`by: platform`). Fails closed: unset operator team means nobody approves (logged at startup), a Console lookup failure is 503. The database cannot check membership; the API enforces it. The ROS must state that one person in the platform team can both submit and approve.
- **Egress.** The gateway may reach any pod in a team namespace (namespaces with a `team` label; platform namespaces are excluded) through the NetworkPolicy `fleet-gateway-egress`, so a new MCP server needs no gateway manifest change (owner decision 2026-11-25, #2985). Nais drops outbound rules with `application: "*"`, hence a plain NetworkPolicy. ROS delta: the gateway can reach any team pod whose own policy allows it. The controls are the receiver's inbound accessPolicy, the receiver's `azp` validation, and fleet-control as the only source of upstream URLs, so write access to fleet-control is a key control. The runbook lists the receiver checks before a route goes live; known gaps are in #2995. External egress stays limited to the hosts in `.nais/app.yaml`.
- **Audit.** Every MCP request writes one `audit mcp` line in OpenID AuthZEN shape to stdout with the user key, route, tool and decision. The user key is an HMAC of the `NAVident` under `LOCKOUT_KEY`: the same person always has the same key, and only someone who can run `user-key` in the pod can link it to a `NAVident` ([runbook](apps/fleet-gateway/docs/runbook.md#find-the-person-behind-a-user-key)). No log line holds a `NAVident` (#3681). Tool arguments and tokens are never logged. Owner decision 2026-11-18: audit lines go to Loki; retention measured at 90 days or more, but the limit is not confirmed by the platform team. All teams can read them, owner-accepted.
- **Kill switches.** Disable one route with «Avpubliser» in `/fleet` (owner team or platform team) or at once with `GATEWAY_DISABLED_ROUTES`, which works without fleet-control, or stop all `/mcp/*` routes with `GATEWAY_DISABLED=true` returning `503`. Procedures are in [apps/fleet-gateway/docs/runbook.md](apps/fleet-gateway/docs/runbook.md).

### Accepted risks

- **Silent login by a local process.** Consent is remembered for 30 days and loopback redirect URIs accept any port, the same model as the `az` and `gh` CLIs. Mitigations are tokens scoped to `fleet-gateway`, 12-hour sessions and revocation. Revisit when a new route with write tools or citizen data is added, or before external (public) opening.
- **DCR enabled on internal ingress.** Dynamic client registration stays on while ingress is naisdevice-only, with flood limits tracked in #2279. Revisit before external (public) opening.
- **Client-encrypted refresh token.** Whoever holds `RT_KEYS` and the Entra client secret can redeem every sealed Entra refresh token for up to 90 days. Revisit if the refresh-token strategy in #2090 changes, when a new route with write tools or citizen data is added, or before external (public) opening.
- **No high availability.** A Postgres outage makes `/ready` fail and all calls fail. Revisit when a route carries production traffic that teams depend on, or before external (public) opening.
- **Audit readable by all teams.** The lines hold a user key, not a `NAVident` (#3681); lines written before that change keep the `NAVident` until Loki drops them. Owner decision 2026-11-18: audit lines go to Loki; retention measured at 90 days or more, but the limit is not confirmed by the platform team. All teams can read them, owner-accepted. Revisit when a new route with write tools or citizen data is added, or before external (public) opening.

## fleet-control (apps/fleet-control)

Registry and route control service. Trust boundary for the step-2 work in #3321.

- **Confidential data.** Submission, approval and rollback reject `Fortrolig` specs with any `write` tool, including tools with missing risk. Dev and ROS references do not waive the rule. Already published generations keep serving when an operation is refused.
- **Ingress.** Prod has none. Dev has one naisdevice-only ingress, `https://fleet-control.intern.dev.nav.no/apis/fleet.nav.no/v1alpha1` (#3317, #3382). Only that prefix is routed; `/internal`, `/admin`, `/runtime`, `/metrics` and `/health` answer 404 there.
- **What the ingress admits.** Anyone on naisdevice, and any pod with egress to `intern.dev.nav.no`. `accessPolicy.inbound` does not filter ingress traffic, so the Entra token is the only gate: Texas validates it and the receiver checks `azp` and `NAVident`. Team-protected resources answer 404 to non-members; discovery and `whoami` need no team membership. No route takes a person's token from an app other than my-copilot since the AgentJob routes were removed (#3812); the agentøkt routes that will (PR2 of #3812) check the app's WorkloadBinding and the person's team membership.
- **Callers.** In-cluster `accessPolicy.inbound` admits `fleet-gateway`, `mcp-registry` and `my-copilot` in namespace `copilot`, each checked by `azp`. Prod has no rule with a `cluster` key. In dev, one more rule admits `my-copilot` from cluster `prod-gcp` (#3321 pilot, `my_copilot_inbound_cluster` in `dev-gcp.yaml`), which puts `prod-gcp:copilot:my-copilot` in `AZURE_APP_PRE_AUTHORIZED_APPS`; without that entry the receiver has no such client and refuses it. The receiver accepts its `azp` for `GET /apis/fleet.nav.no/v1alpha1/whoami` only, until `FLEET_PROD_CALLER_ROUTES=v1-servers` opens the exact list in ADR 0002 (`prodCallerRoutes` in `internal/api/prodcaller.go`, method and mux pattern per entry, query keys per route, no wildcard; off by default, unset in both manifests). In dev a missing `prod-gcp:copilot:my-copilot` entry stops startup. Every other `/apis` route answers 403 and `/admin` answers 401 to it. Dev is never a caller of prod.
- **Direction.** Dev is never a caller of prod. A test (`manifest_test.go`) fails if the rendered prod manifest gets `ingresses`, or if the rendered prod manifest has an inbound rule with a `cluster` key or one that names `dev-gcp`. It also fails unless dev renders exactly one rule with a `cluster` key: `my-copilot`, namespace `copilot`, cluster `prod-gcp` (#3321, set by `my_copilot_inbound_cluster` in `dev-gcp.yaml`). Any such change needs a new security review.
- **fleet-ci stays dev-only.** `TestFleetCIIsDevOnly` in `manifest_test.go` fails if `prod-gcp.yaml` sets any `fleet_ci_*` key, or if the rendered prod manifest gets a `FLEET_CI_*` variable or an inbound rule for `fleet-ci`.
- **CI self-approval is allowed (F153).** CI drafts store no submitter Entra object id (`submitted_by_oid` is empty), so the self-approval check cannot match the pusher, and an operator can approve a draft built from their own push. Branch protection review on the team repo is the only check on this. Until #3836 the approval is audited with outcome `approved` and `self_approved` stays `false`.

## OpenCode providers (nav-pilot)

nav-pilot sets the session's `enabled_providers` to `github-copilot` and, when
local inference is enabled, `mlx`. All available Copilot models remain selectable.
The restriction is session-scoped; standalone OpenCode settings are unchanged.
OpenCode 2 can give existing provider policies precedence over session config,
so conflicting allow rules in inspected local config cause nav-pilot to refuse
the launch.

This is configuration control, not a network security boundary. It does not
constrain plugins or config changes after launch. Remote configuration and
managed organization policies are not inspected. cplt remains the sandbox and
egress boundary.

## Copilot auth mode (nav-pilot)

When nav-pilot launches Copilot inside `cplt`, `cplt` is the component that can
resolve the GitHub token, and only when its gh guard is on. `gh_guard` and
`git_guard` are on in both cplt's default `standard` preset and in `strict`,
and off in `permissive` and `full-trust`. Under `standard` they block
`gh pr merge`, pushes to the default branch and force pushes; the agent can
push its own branches and open pull requests. `strict` blocks every push and
also forces egress through the proxy with a fail-closed domain allowlist.
`nav-pilot doctor` recommends neither preset; it only reports a preset cplt
cannot honour on the machine. In the setup wizard `strict` is the Locked down
level.

With the gh guard on, `cplt` skips extraction when the child already carries a
non-blank `GH_TOKEN`, `GITHUB_TOKEN` or `COPILOT_GITHUB_TOKEN`, and otherwise
runs `gh auth token --hostname github.com` in the unsandboxed parent with those
variables stripped from the subprocess, so `gh` answers from its own credential
store. It then serves the token through a one-time-read 0600 file in the scratch
dir rather than the environment (`gh_guard.block_auth_token` is on by default,
`gh_guard.inject_token` off).

With the gh guard off, `cplt` does none of this and Copilot authenticates on its
own, which on macOS means its login in the Keychain.

nav-pilot does not extract or inject a token in either case. `copilot_auth_mode`
constrains which sources reach `cplt`, and lets a launch be refused outright
rather than silently falling back to another one.

### `copilot_auth_mode`

| Value | Behaviour |
|-------|-----------|
| `auto` (default) | No constraint. The choice is left to `cplt`. |
| `env_only` | The launch aborts unless `GH_TOKEN`, `GITHUB_TOKEN` or `COPILOT_GITHUB_TOKEN` already holds a non-blank value. |
| `gh_only` | Those three variables are removed from the child environment, so no env token reaches the sandbox. |

`env_only` and `gh_only` are set in `~/.nav-pilot/config.toml`; `auto` is the
default and changes nothing.

`env_only` holds unconditionally, because nav-pilot enforces it before launching.
What `gh_only` leads to depends on the gh guard: with it on, `cplt` has nothing
to inherit and goes to `gh auth token`; with it off, Copilot falls back to its
own login. Either way the guarantee `gh_only` actually makes is the negative one,
that no environment token is handed to the sandbox.

### What this is and is not

This is a configuration control, not a security boundary. It decides where a
credential comes from. It does not change what the sandboxed agent can reach.
An agent running as the same UID can invoke `gh auth token` itself and get the
same token.

It does not reduce the Keychain access the sandbox profile grants either. On
`cplt` today `sandbox.keychain_substitute` is off by default and the Copilot
agent declares no substitute variables, so the Keychain grant is intact whatever
this setting says. Narrowing that grant is `cplt`-side work, tracked in the
nav-pilot follow-up issue.

`gh_only` is the one mode that changes exposure, and only a little. Removing the
token variables from the child environment keeps a token out of every process in
the sandbox, and under the strict preset it leaves `cplt`'s out-of-environment
channel, a one-time-read 0600 file in the scratch dir, as the way the token
arrives. `cplt` documents the limits of that channel itself. It is not
confidentiality against an adversarial same-UID agent.

### Platform notes

The env and `gh auth token` sources work on every platform `cplt` supports.
There is no direct Keychain reader on any platform: `gh` reaches the macOS
Keychain internally, and nav-pilot never does.
