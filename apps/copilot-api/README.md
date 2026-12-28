# Copilot API

Internal backend API for Nav's GitHub Copilot ecosystem. This service provides authenticated access to GitHub API, BigQuery metrics, and related Copilot functionality.

## Architecture

For a detailed description of the identity resolution pattern (Strategy + Chain + Middleware), see **[ARCHITECTURE.md](ARCHITECTURE.md)**.

```
Browser → Wonderwall → my-copilot (BFF) → Texas (OBO) → copilot-api → GitHub/BigQuery
nav-pilot → copilot-cli → Texas (M2M) → copilot-api → GitHub/BigQuery
```

**Key principles:**

- **Internal-only API** — only accessible from `my-copilot`, `copilot-cli` and `copilot-survey` within NAIS network
- **Azure AD On-Behalf-Of (OBO)** authentication via Texas sidecar
- **Resource-oriented REST API** with canonical DTOs
- **RFC 7807 Problem Details** for errors
- **Background metrics collection** for `/metrics` endpoint
- **Explicit cache control** with backend-owned TTLs

## API Endpoints

### Public (no auth)

- `GET /health`: Health check
- `GET /ready`: Readiness check
- `GET /metrics`: Prometheus metrics (cached, background-collected)

### Protected (requires Azure AD OBO token)

The full route list lives in [`internal/api/router/router.go`](internal/api/router/router.go), [`internal/budget/http.go`](internal/budget/http.go), and [`internal/profile/profile.go`](internal/profile/profile.go). Main groups:

#### Usage Metrics

- `GET /api/v1/copilot/usage/metrics`: Daily usage metrics
- `GET /api/v1/copilot/usage/trends`: Monthly trends
- `GET /api/v1/copilot/usage/{quality,daily-summary,distribution,credits-per-user,copilot-prs,cohort-retention,segments,repositories,clients,editors}`: Aggregate usage views
- `GET /api/v1/copilot/usage/{team-gross,team-net,team-year,spend-bands}`: Team and spend overviews
- `GET /api/v1/copilot/usage/my-teams`: The caller's teams (per user)
- `GET /api/v1/copilot/usage/user/{username}`, `.../weekly`, `.../daily-credits`: Per-user metrics (ownership checked)
- `GET /api/v1/copilot/mimir/telemetry`: nav-pilot telemetry from the Mimir dataset

#### Billing

- `GET /api/v1/copilot/billing`: Enterprise billing overview
- `GET /api/v1/copilot/billing/premium`: Premium request usage
- `GET /api/v1/copilot/billing/{monthly,monthly-trend,model-daily,model-forecast,model-breakdown}`: Billing from BigQuery

#### Adoption

- `GET /api/v1/copilot/adoption/summary`: Adoption overview
- `GET /api/v1/copilot/adoption/teams`: Team-level adoption
- `GET /api/v1/copilot/adoption/languages`: Language-specific adoption
- `GET /api/v1/copilot/adoption/staleness`: Last activity per repository
- `GET /api/v1/copilot/adoption/cohorts`: Adoption cohorts

#### Customizations

- `GET /api/v1/copilot/customizations/details`: Customization details
- `GET /api/v1/copilot/customizations/usage`: Customization usage

#### Seats

- `GET /api/v1/copilot/seats/{username}`: User seat status
- `POST /api/v1/copilot/seats`: Assign seat to user
- `DELETE /api/v1/copilot/seats/{username}`: Remove user seat
- `GET /api/v1/copilot/saml/{identity}`: Resolve GitHub username from SAML identity
- `GET /api/v1/copilot/repo-contributors`: Repository file contributors

#### Profile

- `GET /api/v1/copilot/profile/options`, `GET|PUT /api/v1/copilot/profile`: User profile (role and GitHub team, per user). See [Profil: rolle og team](../../docs/profil-rolle-og-team.md).

#### Seat cleanup job

`copilot-api --seat-cleanup` runs as the NaisJob `copilot-seat-cleanup` (`.nais/seat-cleanup.yaml`) at 06:00 UTC on Mondays and on days 28–31 in prod. In dev the schedule is 31 February, which never occurs, because the activity data there is not updated. It removes directly assigned seats with no activity in 30 days that are older than 30 days. GitHub's `last_activity_at` and BigQuery `user_metrics` must both show no activity; either one showing activity keeps the seat. The two are joined on GitHub user ID. It removes nothing if a source fails, BigQuery's newest day is more than 3 days old, a day is missing between the cutoff and the newest day, or the removals would exceed 10 % of seats. It is a dry run unless `SEAT_CLEANUP_REMOVE=true` (`seat_cleanup_remove` in `.nais/{cluster}.yaml`: `true` in prod-gcp, `false` in dev-gcp), the cluster is `prod-gcp` and it is the last day of the month in Europe/Oslo. A removed seat is billed to the end of the billing cycle anyway, so removing earlier saves nothing (F84). Each real removal is logged at info with login and reason. Logic and tests: `internal/seatcleanup`. Trust boundary: `SECURITY.md`.

#### Budget

- `GET /api/v1/copilot/budget`: The caller's budget (per user)
- `GET /api/v1/copilot/budget/global`: Global budget. Requires a validated delegated token from `my-copilot`; the local `dev-client` gets 403.
- `GET /api/v1/copilot/budget/options`, `GET|PUT /api/v1/copilot/budget/profile` (alias for `/api/v1/copilot/profile`), `GET|POST /api/v1/copilot/budget/raises`: Budget raises (per user)

#### Admin (requires admin)

- `GET /api/v1/admin/billing/{monthly,active-users,high-consumers,budget-days,anomalies,cost-forecast,model-users,volume}`

### Public (no auth, `/public/v1/`)

- `GET /public/v1/videos`, `/public/v1/videos/{id}`, `.../play`, `.../captions`: Video feed
- `GET /public/v1/fact`: Public fact

### Internal (one caller each)

- `POST /internal/v1/saml/name-id`: Takes `{"login": "<GitHub login>"}` and returns `{"name_id": "<Nav e-mail>"}`, the nameId of the login's SAML SSO identity in navikt (current members only). 404 when the account has none. Only an app token (`idtyp=app` or role `access_as_application`) whose `azp` is copilot-survey's client id gets an answer. Any other valid token gets 403, and a missing or invalid one 401. Outside `/api/v1/`, so no identity resolver, audit line, request log or trace. Not cached. `copilot_api_saml_name_id_requests_total{status}` on `/metrics` counts the handler's outcomes (after the token check and method match, so 401 and 405 are not counted). copilot-survey's tokens get 403 on every other authenticated route, since Nais inbound access is pod-wide. The `CopilotApiSamlNameIdBurst` alert in `.nais/app.yaml` fires when it grows by more than 20 in 5 minutes.
- `POST /internal/v1/github/org-membership`: copilot-cli only. Takes `{"login": "<GitHub login>"}` and returns `{"active": true|false}`: whether the login is an active navikt member (`GET /orgs/navikt/memberships/{login}` with this service's GitHub App, state `active`; a pending invitation is `false`). Nothing else about the user is returned. Only an app token whose `azp` is copilot-cli's client id gets an answer; any other valid token gets 403, a missing or invalid one 401, and a GitHub failure 503. Answers are cached for 1 minute, errors are not. Outside `/api/v1/`, so no identity resolver, audit line, request log or trace. This service's GitHub App needs *Members: read* for it. This is why the nav-pilot GitHub App, whose user tokens copilot-cli checks, needs no permissions.

## Authentication

API supports multiple authentication mechanisms via the **Identity Resolver** architecture (see [ARCHITECTURE.md](ARCHITECTURE.md)):

1. **Azure AD OBO tokens** (from `my-copilot` BFF) — resolved to GitHub username via SAML/SCIM lookup
2. **Azure AD M2M tokens** (from `copilot-cli`) — GitHub username provided via the format-validated `X-On-Behalf-Of` header on per-user usage `GET`s, `GET /api/v1/copilot/budget` and `GET /api/v1/copilot/budget/raises`. A user token carrying the header gets 401. On both budget routes, each raise contains only `createdAt`, `month`, `amountUsd`, `category`, `status` and `adminOverride`. SAML callers still receive the full raise details.

**Token validation:**

1. **Signature** — verified against Azure AD JWKS
2. **Issuer** — `https://login.microsoftonline.com/{tenant}/v2.0`
3. **Audience** — `AZURE_APP_CLIENT_ID` (supports both string and array `aud` claims)
4. **Authorized Party (azp)** — must match a pre-authorized client (`my-copilot`, `copilot-cli` or `copilot-survey`)
5. **Expiry** — token must not be expired

**User claims extracted:**

- `preferred_username`: Email address
- `NAVident`: Nav employee ID
- `name`: Display name
- `groups`: Azure AD group memberships
- `azp`: Calling application client ID

## Configuration

| Variable | Description | Default |
|---|---|---|
| `PORT` | Server port | `8080` |
| `LOG_LEVEL` | Log level (DEBUG, INFO, WARN, ERROR) | `INFO` |
| `LOGGED_ENDPOINTS` | Comma-separated paths to log | `/api/v1/` |
| `AZURE_APP_CLIENT_ID` | Expected audience in tokens | (injected by NAIS) |
| `AZURE_OPENID_CONFIG_ISSUER` | Expected issuer | (injected by NAIS) |
| `AZURE_OPENID_CONFIG_JWKS_URI` | JWKS endpoint | (injected by NAIS) |
| `AZURE_APP_PRE_AUTHORIZED_APPS` | Allowed client IDs (JSON) | (injected by NAIS) |
| `MY_COPILOT_CLIENT_ID` | `my-copilot` Entra client ID required for the global budget route. Unset or empty denies access with 403 after authentication. | (set in Nais vars per environment) |
| `GITHUB_ORG` | GitHub organization | `navikt` |
| `GITHUB_ENTERPRISE` | GitHub enterprise slug | `nav` |
| `GITHUB_APP_ID` | GitHub App ID | (secret) |
| `GITHUB_APP_PRIVATE_KEY` | GitHub App private key | (secret) |
| `GITHUB_APP_INSTALLATION_ID` | GitHub App installation ID | (secret) |
| `GCP_TEAM_PROJECT_ID` | GCP project ID | (injected by NAIS) |
| `COPILOT_METRICS_DATASET` | BigQuery metrics dataset | `copilot_metrics` |
| `COPILOT_METRICS_TABLE` | BigQuery metrics table | `usage_metrics` |
| `COPILOT_ADOPTION_DATASET` | BigQuery adoption dataset | `copilot_adoption` |
| `COPILOT_MIMIR_DATASET` | BigQuery dataset for nav-pilot telemetry | `copilot_metrics_staging` |
| `VIDEO_BUCKET_PUBLIC_DEV` | Dev public video bucket | `copilot-videos-public-dev` |
| `VIDEO_BUCKET_PUBLIC_PROD` | Prod public video bucket | `copilot-videos-public-prod` |
| `VIDEO_MANIFEST_URL` | Manifest URL (prefer `gs://...` to bypass object cache) | `gs://<bucket>/video_manifest.json` |
| `VIDEO_MANIFEST_PATH` | Local fallback manifest path for tests/dev (not primary runtime source) | `video_manifest.local-fallback.json` |
| `VIDEO_PUBLIC_BASE_URL` | Optional override for public GCS base URL | `https://storage.googleapis.com/<bucket>` |
| `VIDEO_FEED_CACHE_SECONDS` | Feed response and manifest cache TTL | `60` |
| `ENABLE_DEV_QUERY` | Set to `true` to register the unauthenticated raw-SQL `POST /dev/query` endpoint. Only takes effect when the environment is `local` (i.e. `NAIS_CLUSTER_NAME` is unset) — both conditions are required so the endpoint can never appear in a deployment just because an env var went missing | (unset) |
| `DB_URL` | Postgres for budget raises (Nais `sqlInstances`, prefix `DB`). Unset or down: only the raise endpoints answer 503 | (injected by NAIS) |
| `GITHUB_BILLING_TOKEN` | Classic PAT. Used for budget reads only when `BILLING_PAT_FALLBACK=true`; never for writes. Being retired | (optional) |
| `BILLING_PAT_FALLBACK` | `true`: budget reads use `GITHUB_BILLING_TOKEN` instead of the budget app, with a warning at startup. Transition only | `false` |
| `BUDGET_WRITES` | `off`, `dry_run` or `on`. Anything else is `off`. Dry runs audit attempts without changing GitHub | `off` |
| `BUDGET_RAISE_CAP_USD` | Monthly self-service ceiling, in whole USD | `750` |
| `BUDGET_RAISE_AMOUNTS_USD` | Comma-separated list of distinct positive whole-dollar top-ups, each at most the ceiling. The smallest is the step | `150,300` |
| `BUDGET_GITHUB_APP_ID`, `BUDGET_GITHUB_APP_PRIVATE_KEY`, `BUDGET_GITHUB_APP_INSTALLATION_ID` | Enterprise GitHub App with Enterprise billing (write for raises) that reads and writes budgets: `/api/budget`, budget days and raises. Unset and no read-only PAT fallback: GitHub billing reads are unavailable | (secret `copilot-api`) |
| `BUDGET_GITHUB_BUDGET_TYPE` | `budget_type` sent when creating a user budget, with `budget_product_sku: ai_credits` | `BundlePricing` |
| `BUDGET_DEFAULT_USD` | Default monthly budget for reporting. A raise adds to the verified effective budget from GitHub | `150` |
| `BUDGET_TIME_ZONE` | Time zone for the raise month and `expires_at` (first day of next month) | `Europe/Oslo` |
| `BUDGET_RAISES_OPEN` | `true` opens raises for everyone; otherwise only `BUDGET_TEST_USERS` | (unset) |
| `BUDGET_TEST_USERS` | Comma-separated GitHub logins allowed to raise before opening | (unset) |
| `BUDGET_RECONCILE_INTERVAL_SECONDS` | Interval in seconds for reconciling stuck `pending` budget raises (`<= 0` falls back to `300`) | `300` |

For each new top-up, copilot-api fetches the user's effective budget directly from GitHub without using cached data. It refuses the top-up unless GitHub returns a complete list with a single matching effective budget and valid budget and consumption amounts. After writing, copilot-api reads the budget back to detect out-of-band edits that leave different values in GitHub. This check cannot prevent an overwrite.

Deploy `copilot-api` before `my-copilot`. Wait until all API replicas run the new version before deploying a client that sends `amountUsd`. Older clients can still omit `amountUsd`: the API uses the configured step (150 USD by default) and applies the same top-up checks.

## Development

```bash
# Install dependencies
cd apps/copilot-api
go mod download

# Run locally (dev mode, no auth)
mise dev

# Run tests
mise test

# Run all checks (fmt, vet, staticcheck, lint, test)
mise check

# Build
mise build
```

## Deployment

Deployed via NAIS to `dev-gcp` and `prod-gcp`:

- **Image:** `ghcr.io/navikt/copilot-api`
- **Access:** Internal-only (inbound rules for `my-copilot`, `copilot-cli` and `copilot-survey`)
- **Observability:** OpenTelemetry auto-instrumentation, Prometheus metrics, Loki logs

## Testing

The budget raise tests need Postgres: set `TEST_DATABASE_URL` (CI also sets `COPILOT_API_REQUIRE_PG=1`, so they cannot skip there).

```bash
# Unit tests
mise test

# With coverage
mise test:coverage

# Lint
mise lint

# All checks
mise check
```

## Security

- **Zero trust** — validates all tokens, doesn't trust BFF blindly
- **Least privilege** — only `my-copilot`, `copilot-cli` and `copilot-survey` can call the API (azp validation)
- **Audit logging** — all mutations logged with user identity
- **Secrets rotation** — GitHub App credentials stored in NAIS secrets
- **Rate limiting** — GitHub API calls respect rate limits with exponential backoff

## Cache Strategy

| Data Type | Backend Cache | BFF Cache |
|---|---|---|
| Seat status | 60s TTL + invalidation | Optional |
| Billing | 1h TTL | Yes (1h stale) |
| BigQuery dashboards | 1h TTL | Yes (1h stale) |
| Seat mutations | None | None |
| `/metrics` | Background refresh (5min) | No |

## Error Handling

API returns **RFC 7807 Problem Details** for all errors:

```json
{
  "type": "https://copilot-api.nav.no/errors/unauthorized",
  "title": "Unauthorized",
  "status": 401,
  "detail": "Invalid or expired token"
}
```

Common error types:

- `unauthorized`: Missing or invalid token
- `forbidden`: Valid token but insufficient permissions
- `not_found`: Resource not found
- `invalid_request`: Malformed request
- `github_error`: GitHub API error
- `bigquery_error`: BigQuery error

## Monitoring

Prometheus metrics:

| Metric                               | Type  | Labels | Description                             |
| ------------------------------------ | ----- | ------ | --------------------------------------- |
| `copilot_seats_total`                | Gauge | —      | Total Copilot seats in the organization |
| `copilot_seats_active_this_cycle`    | Gauge | —      | Seats active in current billing cycle   |
| `copilot_seats_inactive_this_cycle`  | Gauge | —      | Seats inactive in current billing cycle |
| `copilot_seats_added_this_cycle`     | Gauge | —      | Seats added in current billing cycle    |
| `copilot_seats_pending_invitation`   | Gauge | —      | Seats with pending invitations          |
| `copilot_seats_pending_cancellation` | Gauge | —      | Seats pending cancellation              |
- `github_metrics_last_success_timestamp`: Last successful collection

## License

MIT
