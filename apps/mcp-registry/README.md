# MCP Registry

Public registry service for Nav-approved MCP servers, implementing the [MCP Registry v0.1 specification](https://github.com/modelcontextprotocol/registry).

**Public URL:** `https://mcp-registry.nav.no`

## Architecture

The registry serves the static `allowlist.json` merged with approved entries from Postgres. Without a database (`DB_URL` or `PGHOST` unset) it serves the static source only (`allowlist.json`, or fleet-control's snapshot, see `REGISTRY_SOURCE`). Decisions behind it: [MCP gateway plan and decisions log](https://github.com/navikt/copilot/issues/2351).

- **Read path**: approved entries from Postgres are merged with `allowlist.json` and cached. A background refresher reloads them. On a name collision the static entry wins. If a reload fails, the last good set keeps serving; if the database never answered, only static entries are served.
- **Write path**: `POST /api/v1/entries` submits an entry as a pending version. `POST /api/v1/entries/{name}/approve` or `/reject` decides it. Every step writes an audit row, including a `supersede` row when a newer version replaces an earlier one.
- **Database**: Nais Postgres (`.nais/postgres.yaml`, Postgres 18, `spec.uses.postgres`). Connection settings come from the libpq `PG*` environment variables with TLS client certificates, no password. Migrations run with the unprefixed admin credentials; the running app uses the `READWRITE_` credentials. `DB_URL` overrides both for local runs and tests. The connection goes through PgBouncer in transaction mode, so the app uses the simple query protocol and keeps no session state.
- **Migrations**: applied at startup, each inside a transaction holding a Postgres transaction-level advisory lock (`pg_advisory_xact_lock`), so only one replica migrates at a time.
- **Static source**: `REGISTRY_SOURCE` is `git` (default, `allowlist.json` only), `shadow` (#2765) or `fleet-control` (dev #2641, prod since the shadow diff held at 0). See [fleet-control source](#fleet-control-source).
- **Startup and outage**: if the database is unreachable, reads serve the static source and the last loaded database entries, writes answer 503, and the app retries connect and migrate in the background with backoff. It does not exit.
- **Auth**: the bearer token is checked with Texas introspection. App tokens (`idtyp` = `app`) are rejected, and a NAVident is required. The token `azp` must be in `ALLOWED_WRITE_AZP`, a list of `cluster:namespace:app` names resolved through Nais `AZURE_APP_PRE_AUTHORIZED_APPS` (the manifest sets `{{cluster}}:copilot:my-copilot`; the Entra app uses `tenant: nav.no`). An empty list rejects every write with 403. The free-text reason an admin gives when rejecting an entry is not logged. A 401 is logged without its cause; a 403 logs the rejected `azp`, or the NAVident of a non-admin. Approve and reject also require membership in `ADMIN_GROUP_ID` (team copilot in dev and prod).
- **Personal data**: rows store the NAVident, never the email. Audit rows are deleted after 90 days. Version rows are kept, but `submitted_by` is cleared after 90 days. `registry_entries.owner_navident` is kept while the entry exists, because it decides who may update the entry; this exception to the 90-day rule belongs in the privacy document ([#2092](https://github.com/navikt/copilot/issues/2092)).

## fleet-control source

With `fleet-control`, `allowlist.json` serves until the first good snapshot from `FLEET_CONTROL_URL/internal/v1/snapshots/registry`. The snapshot is fetched every 30 seconds with `If-None-Match` and an M2M token from Texas (`NAIS_TOKEN_ENDPOINT`, audience `FLEET_CONTROL_AUDIENCE`). Entries are validated like `allowlist.json`. A snapshot over 4 MiB, malformed, empty or invalid, an older generation, or a fleet-control or Texas failure keeps the current set.

With `shadow`, the same fetch and validation run, but `allowlist.json` keeps serving. Differences in server names are logged (`Shadow fleet-control snapshot differs from allowlist.json`) and exported as `registry_fleet_control_shadow_diff{side="only_allowlist|only_fleet_control"}`.

Metrics: `registry_fleet_control_snapshot_age_seconds` (since the last good fetch, 200 or 304) and `registry_fleet_control_fetch_failures_total`. Alerts `McpRegistrySnapshotStale` (age over 10 minutes) and `McpRegistrySnapshotFetchFailing` (failures for 15 minutes) are in `.nais/app.yaml`; the pod log line says what failed.

Prod runs `fleet-control`. Rollback: set `registry_source: shadow` in `.nais/prod-gcp.yaml`; `allowlist.json` serves again and the diff metric resumes. New `allowlist.json` entries reach fleet-control at its next start (import of missing entries); changes and removals of existing entries do not, see [Adding Servers](#adding-servers).

## Endpoints

- `GET /` - Service information and available endpoints
- `GET /v0.1/servers` - List all registered MCP servers
- `GET /v0.1/servers/{name}/versions/{version}` - Get specific server version
- `GET /v0.1/servers/{name}/versions/latest` - Get latest version of a server
- `GET /health` - Health check endpoint
- `GET /ready` - Readiness check endpoint
- `GET /metrics` - Prometheus metrics endpoint

**Server names must be URL-encoded** - the `/` in names like `io.github.navikt/github-mcp` becomes `%2F`.

## Configuration

**Environment Variables:**

- `PORT` (default: `8080`) - Server port
- `LOG_LEVEL` (default: `INFO`) - `DEBUG` | `INFO` | `WARN` | `ERROR`
- `LOGGED_ENDPOINTS` (default: `/,/v0.1/servers`) - Comma-separated endpoint paths to log
- `DOMAIN_INTERNAL` (default: `intern.dev.nav.no`) - Internal domain for template substitution
- `DOMAIN_EXTERNAL` (default: `ekstern.dev.nav.no`) - External domain for template substitution
- `ALLOWED_WRITE_AZP` - Comma-separated client ids (token `azp`) allowed to call the write endpoints. An entry shaped `cluster:namespace:app` is resolved through `AZURE_APP_PRE_AUTHORIZED_APPS`. Empty means every write gets 403.

Audit and version rows record the caller's NAVident, never the email address. An hourly job deletes audit rows older than 90 days and clears the submitter on older version rows; entry ownership is kept on the entry itself.

### Domain Template Variables

URLs in `allowlist.json` support template variables for environment-specific domains:

- `{{domain_internal}}` → replaced with `DOMAIN_INTERNAL` value
- `{{domain_external}}` → replaced with `DOMAIN_EXTERNAL` value

Example:

```json
{
  "remotes": [{ "type": "streamable-http", "url": "https://my-server.{{domain_internal}}/mcp" }]
}
```

- In dev: `https://my-server.intern.dev.nav.no/mcp`
- In prod: `https://my-server.intern.nav.no/mcp`

## Development

```bash
mise run version  # Generate version string
mise run install  # Download dependencies
mise run dev      # Run with DEBUG logging
mise run test     # Run tests with verbose output
mise run check    # Run all checks (fmt, vet, staticcheck, lint, test)
mise run build    # Build binary to bin/mcp-registry
mise run validate # Validate allowlist.json by starting server
```

**Available tasks:** Run `mise tasks` to see all available commands.

## Deployment

Automatic via GitHub Actions on merge to main.

- Production: `https://mcp-registry.nav.no` (public)
- Development: `https://mcp-registry.ekstern.dev.nav.no` (public)

## Setup

For user-facing setup instructions (enterprise admin configuration, IDE setup, Copilot CLI), see the [main README](../../README.md#mcp-registry--server-discovery).

## Registry Format (v0.1)

`allowlist.json` structure follows the [MCP Server JSON Schema](https://static.modelcontextprotocol.io/schemas/2025-12-11/server.schema.json):

```json
{
  "servers": [
    {
      "$schema": "https://static.modelcontextprotocol.io/schemas/2025-12-11/server.schema.json",
      "name": "io.github.navikt/github-mcp",
      "description": "Nav's GitHub MCP Server",
      "version": "1.0.0",
      "status": "active",
      "publishedAt": "2025-01-15T00:00:00Z",
      "remotes": [{ "type": "streamable-http", "url": "https://api.githubcopilot.com/mcp/" }]
    }
  ]
}
```

### Server Name Format

Names follow reverse-DNS with exactly one `/`:

- Format: `{namespace}/{name}` (e.g., `io.github.navikt/github-mcp`)
- Pattern: `^[a-zA-Z0-9][a-zA-Z0-9.-]*[a-zA-Z0-9]/[a-zA-Z0-9][a-zA-Z0-9._-]*[a-zA-Z0-9]$`

### Response Format

**List servers:** `GET /v0.1/servers`

```json
{
  "servers": [{ "server": {...}, "_meta": {...} }],
  "metadata": { "count": 1 }
}
```

**Get server:** `GET /v0.1/servers/io.github.navikt%2Fgithub-mcp/versions/latest`

```json
{
  "server": {
    "name": "io.github.navikt/github-mcp",
    "description": "...",
    "version": "1.0.0",
    "remotes": [...]
  },
  "_meta": {
    "io.modelcontextprotocol.registry/official": {
      "status": "active",
      "publishedAt": "2025-01-15T00:00:00Z",
      "updatedAt": "2025-01-15T00:00:00Z"
    }
  }
}
```

## Adding Servers

Servers behind fleet-gateway: set the registry entry (name, title, description, website, repository, tags, remotes) in `/fleet` when you register or edit the server. New access is approved by team copilot, and prod mcp-registry serves the entry from fleet-control's snapshot. New external servers (not behind fleet-gateway) use the steps below. fleet-control imports only entries it does not have yet, so editing or deleting an existing entry in `allowlist.json` alone does not reach prod. Until the `/fleet` form handles external servers ([#3349](https://github.com/navikt/copilot/issues/3349)), team copilot changes one with `PUT` or removes it with `revocation` on `mcpservers` in the fleet-control API, and makes the same change in `allowlist.json` so the fallback and a rollback to `shadow` stay in step.

1. Edit `allowlist.json`
2. Run `mise run check` to validate
3. Submit PR (requires security review)

**Required fields**: `name`, `description`, `version`

**Optional fields**: `status` (default: `active`), `publishedAt`, `remotes`, `packages`, `setupInstructions`, `sandboxHosts`, `toolRisk`, `audience`, `protocolVersions`

`setupInstructions` is an array of `{ "title", "description", "commands" }` steps, shown with copyable commands in Min Copilot.

`sandboxHosts` lists bare host names the server needs besides its remotes, such as an OAuth endpoint (`["api.figma.com"]` for Figma). It is served under `_meta."io.github.navikt/registry".sandboxHosts`, and nav-pilot asks the user before allowing these hosts in cplt's sandbox.

`toolRisk` classes the tools in `tools` that do more than read, as `{"tool": "write|external|host-exec"}`. A tool without an entry is a read. `write` changes the repo or project, `external` has a visible effect in another system (an issue, a PR, a file in Figma, outbound traffic), and `host-exec` runs on the user's machine outside cplt's sandbox (a terminal command in IntelliJ, say). It is served under `_meta."io.github.navikt/registry".toolRisk`. `nav-pilot mcp enable` turns on read and write tools and leaves external and host-exec tools off until the user picks them. Every key must be in `tools`, and a server on localhost must list its tools.

`audience` names the Nais teams a server is meant for, as `{"teams": ["team-a", "team-b"]}`. It is served unchanged under `_meta."io.github.navikt/registry".audience`. A server without `audience` is meant for everyone. This is visibility, not access control: the registry stays public and unauthenticated, so the team list is public too, and clients such as nav-pilot decide what to show. Name the teams explicitly; the registry does not derive them from `owner`. `teams` must hold 1 to 50 unique slugs matching `^[a-z0-9-]+$`, at most 63 characters each. `allowlist.json` and the write API (`POST /api/v1/entries`, field `audience` next to `owner`) share one validator. As with other fields, `allowlist.json` ignores unknown keys and the write API rejects them.

`protocolVersions` lists the MCP protocol revisions the server supports, as dated strings: `["2026-07-28"]`. It is served unchanged under `_meta."io.github.navikt/registry".protocolVersions`. The official `server.json` schema (2025-12-11) has no field for this, so it lives in the Nav extension. Leave it out when unknown. nav-pilot uses it to set OpenCode's per-server `protocol`: `2026-07-28` alone pins that revision, a list that also has older revisions gets `auto`. The list must hold 1 to 10 unique `YYYY-MM-DD` dates. Only the format is checked, so a new MCP revision needs no registry release. `allowlist.json` and the write API (field `protocolVersions`) share one validator.

`owner`, `gateway` and `toolHashes` are reserved in `_meta."io.github.navikt/registry"` ([#2101](https://github.com/navikt/copilot/pull/2101)) but cannot be set in `allowlist.json` yet. `owner` is the Nais team that answers for the server, `gateway` is the MCP gateway route that fronts a team server, and `toolHashes` pins each tool to a sha256 of its name, description and input schema (not enforced yet).

Postgres is the second source next to `allowlist.json`: teams submit gateway MCP servers through the write API, and admins approve them. Gateway MCP servers are now registered in `/fleet` on ki-utvikling and approved by team copilot under «Til godkjenning» (`/fleet/godkjenning`), stored in fleet-control ([#2099](https://github.com/navikt/copilot/issues/2099)). Prod mcp-registry serves fleet-control's snapshot (`registry_source: fleet-control`; shadow phase in [#2765](https://github.com/navikt/copilot/issues/2765)). New external servers start as PRs to `allowlist.json`. See the [MCP gateway plan](https://github.com/navikt/copilot/issues/2351).

### Remote Servers (HTTP)

For MCP servers accessible over the network via Streamable HTTP or SSE:

```json
{
  "name": "io.github.navikt/my-server",
  "description": "My remote MCP server.",
  "version": "1.0.0",
  "remotes": [{ "type": "streamable-http", "url": "https://my-server.{{domain_internal}}/mcp" }]
}
```

### Local Servers (stdio via packages)

For MCP servers that run locally as processes (e.g. via `pnpm dlx`), use the `packages` field instead of `remotes`. This follows the [MCP Registry Package Types](https://modelcontextprotocol.io/specification/draft/basic/transports#stdio) specification.

```json
{
  "name": "com.example/my-local-mcp",
  "description": "Local MCP server for development tooling.",
  "version": "1.0.0",
  "packages": [
    {
      "registryType": "npm",
      "identifier": "@example/my-mcp-server",
      "transport": { "type": "stdio" }
    }
  ]
}
```

**Package fields:**

| Field                  | Required | Description                                                               |
| ---------------------- | -------- | ------------------------------------------------------------------------- |
| `registryType`         | Yes      | Package registry: `npm`, `pypi`, `oci`, `nuget`, or `mcpb`                |
| `identifier`           | Yes      | Package name (e.g. `@playwright/mcp`, `mcp-server-fetch`)                 |
| `version`              | No       | Specific version to pin                                                   |
| `runtimeHint`          | No       | Runtime command hint (e.g. `pnpm dlx`, `uvx`)                             |
| `transport.type`       | Yes      | Transport type: `stdio` for local, `streamable-http` or `sse` for network |
| `environmentVariables` | No       | Array of env vars the server needs (API keys, config)                     |

**Environment variable entry:**

```json
{
  "name": "API_KEY",
  "description": "API key for the service",
  "isRequired": true,
  "isSecret": true
}
```

#### Examples from Official MCP Registry

**npm with stdio** ([Chrome DevTools MCP](https://github.com/ChromeDevTools/chrome-devtools-mcp)):

```json
{
  "name": "io.github.ChromeDevTools/chrome-devtools-mcp",
  "description": "Chrome DevTools MCP for browser debugging and performance analysis.",
  "version": "0.1.0",
  "packages": [
    {
      "registryType": "npm",
      "identifier": "chrome-devtools-mcp",
      "transport": { "type": "stdio" }
    }
  ]
}
```

**npm with stdio** ([Playwright MCP](https://github.com/microsoft/playwright-mcp)):

```json
{
  "name": "com.microsoft/playwright-mcp",
  "description": "Browser automation and testing using Playwright.",
  "version": "0.1.0",
  "packages": [
    {
      "registryType": "npm",
      "identifier": "@playwright/mcp",
      "transport": { "type": "stdio" }
    }
  ]
}
```

**npm with stdio** ([Next.js DevTools MCP](https://github.com/vercel/next-devtools-mcp)):

```json
{
  "name": "com.vercel/next-devtools-mcp",
  "description": "Next.js dev server diagnostics for coding agents.",
  "version": "0.1.0",
  "packages": [
    {
      "registryType": "npm",
      "identifier": "next-devtools-mcp",
      "transport": { "type": "stdio" }
    }
  ]
}
```

**Both remotes and packages** — a server can offer both remote and local installation options:

```json
{
  "name": "io.github.navikt/dual-mcp",
  "description": "MCP server available both remotely and locally.",
  "version": "1.0.0",
  "remotes": [{ "type": "streamable-http", "url": "https://dual-mcp.{{domain_internal}}/mcp" }],
  "packages": [
    {
      "registryType": "npm",
      "identifier": "@navikt/dual-mcp",
      "transport": { "type": "stdio" }
    }
  ]
}

## Metrics

Exposed via `GET /metrics` in Prometheus format.

| Metric                          | Type      | Labels                          | Description                                              |
| ------------------------------- | --------- | ------------------------------- | -------------------------------------------------------- |
| `http_requests_total`           | Counter   | `method`, `path`, `status_code` | HTTP requests by method, path, and status                |
| `http_request_duration_seconds` | Histogram | `method`, `path`                | HTTP request latency                                     |
| `registry_server_lookups_total` | Counter   | `server`, `result`              | Server lookups by name and result (`found`, `not_found`) |

Grafana dashboards: [`dashboards/tenant/nav-fleet-ops.json`](../../dashboards/tenant/nav-fleet-ops.json) for health and [`dashboards/tenant/nav-fleet-insights.json`](../../dashboards/tenant/nav-fleet-insights.json) for usage. See [`dashboards/README.md`](../../dashboards/README.md).

## References

- [MCP Registry v0.1 Specification](https://github.com/modelcontextprotocol/registry)
- [MCP Server JSON Schema](https://static.modelcontextprotocol.io/schemas/2025-12-11/server.schema.json)
- [MCP Registry Supported Package Types](https://modelcontextprotocol.io/specification/draft/basic/transports#stdio) — npm, PyPI, Docker, OCI, MCPB
- [MCP Registry Quickstart: Publish a Server](https://modelcontextprotocol.io/quickstart/publish)
- [MCP Transports: stdio](https://modelcontextprotocol.io/specification/draft/basic/transports#stdio) — how stdio transport works
- [GitHub MCP Registry Configuration](https://docs.github.com/en/copilot/how-tos/administer-copilot/manage-mcp-usage/configure-mcp-registry)
- [MCP Specification](https://modelcontextprotocol.io)
