# MCP Registry

Public registry service for Nav-approved MCP servers, implementing the [MCP Registry v0.1 specification](https://github.com/modelcontextprotocol/registry).

**Public URL:** `https://mcp-registry.nav.no`

## Architecture

Dev and prod serve the [fleet-control snapshot](#fleet-control-source). Manage catalogue entries in [Fleet](#adding-servers).

- **Legacy write API**: `POST /api/v1/entries` submits a pending version. `POST /api/v1/entries/{name}/approve` or `/reject` decides it. Each step writes an audit row, including a `supersede` row when a newer version replaces an earlier one. This API stores entries in its own database and does not publish to the public catalogue.
- **Database**: Nais Postgres (`.nais/postgres.yaml`, Postgres 18, `spec.uses.postgres`). Connection settings come from the libpq `PG*` environment variables with TLS client certificates, no password. Migrations run with the unprefixed admin credentials; the running app uses the `READWRITE_` credentials. `DB_URL` overrides both for local runs and tests. The connection goes through PgBouncer in transaction mode, so the app uses the simple query protocol and keeps no session state.
- **Migrations**: applied at startup, each inside a transaction holding a Postgres transaction-level advisory lock (`pg_advisory_xact_lock`), so only one replica migrates at a time.
- **Database outage**: legacy writes answer 503 while the app retries connection and migration. Reads continue from the fleet-control snapshot.
- **Auth**: the bearer token is checked with Texas introspection. App tokens (`idtyp` = `app`) are rejected, and a NAVident is required. The token `azp` must be in `ALLOWED_WRITE_AZP`, a list of `cluster:namespace:app` names resolved through Nais `AZURE_APP_PRE_AUTHORIZED_APPS` (the manifest sets `{{cluster}}:copilot:my-copilot`; the Entra app uses `tenant: nav.no`). An empty list rejects every write with 403. The free-text reason an admin gives when rejecting an entry is not logged. A 401 is logged without its cause; a 403 logs the rejected `azp`, or the NAVident of a non-admin. Approve and reject also require membership in `ADMIN_GROUP_ID` (team copilot in dev and prod).
- **Personal data**: rows store the NAVident, never the email. Audit rows are deleted after 90 days. Version rows are kept, but `submitted_by` is cleared after 90 days. `registry_entries.owner_navident` is kept while the entry exists, because it decides who may update the entry; this exception to the 90-day rule belongs in the privacy document ([#2092](https://github.com/navikt/copilot/issues/2092)).

## fleet-control source

mcp-registry fetches `FLEET_CONTROL_URL/internal/v1/snapshots/registry` at startup and every 30 seconds. It sends `If-None-Match` after the first ETag and gets its app token from Texas (`NAIS_TOKEN_ENDPOINT`, audience `FLEET_CONTROL_AUDIENCE`).

`GET /v0.1/servers` returns `200` with an empty list until the first valid snapshot. A fetch failure, a snapshot over 4 MiB, an older generation, or a malformed, empty or invalid snapshot leaves the last good list in place.

Check the pod log for the fetch or validation error. `.nais/app.yaml` alerts on `registry_fleet_control_snapshot_age_seconds` (age over 10 minutes) and `registry_fleet_control_fetch_failures_total` (failures for 15 minutes). A successful 200 or 304 resets the age.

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

- `FLEET_CONTROL_URL`, `FLEET_CONTROL_AUDIENCE`, `NAIS_TOKEN_ENDPOINT` - Required snapshot and Texas configuration
- `NAIS_TOKEN_INTROSPECTION_ENDPOINT` - Texas endpoint for the legacy write API
- `PORT` (default: `8080`) - Server port
- `LOG_LEVEL` (default: `INFO`) - `DEBUG` | `INFO` | `WARN` | `ERROR`
- `LOGGED_ENDPOINTS` (default: `/,/v0.1/servers`) - Comma-separated endpoint paths to log
- `DOMAIN_INTERNAL` (default: `intern.dev.nav.no`) - Internal domain for template substitution
- `DOMAIN_EXTERNAL` (default: `ekstern.dev.nav.no`) - External domain for template substitution
- `ALLOWED_WRITE_AZP` - Comma-separated client ids (token `azp`) allowed to call the write endpoints. An entry shaped `cluster:namespace:app` is resolved through `AZURE_APP_PRE_AUTHORIZED_APPS`. Empty means every write gets 403.

Audit and version rows record the caller's NAVident, never the email address. An hourly job deletes audit rows older than 90 days and clears the submitter on older version rows; entry ownership is kept on the entry itself.

### Domain Template Variables

Remote URLs in the fleet-control snapshot support template variables for environment-specific domains:

- `{{domain_internal}}` → replaced with `DOMAIN_INTERNAL` value
- `{{domain_external}}` → replaced with `DOMAIN_EXTERNAL` value

Example:

```json
{
  "remotes": [{ "type": "streamable-http", "url": "https://fleet-gateway.{{domain_internal}}/mcp/team-a/my-server" }]
}
```

- In dev: `https://fleet-gateway.intern.dev.nav.no/mcp/team-a/my-server`
- In prod: `https://fleet-gateway.intern.nav.no/mcp/team-a/my-server`

## Development

Set `FLEET_CONTROL_URL`, `FLEET_CONTROL_AUDIENCE`, and `NAIS_TOKEN_ENDPOINT` before starting the service locally. The tests use local snapshot and token fixtures.

```bash
mise run version  # Generate version string
mise run install  # Download dependencies
mise run dev      # Run with DEBUG logging
mise run test     # Run tests with verbose output
mise run check    # Run all checks (fmt, vet, staticcheck, lint, test)
mise run build    # Build binary to bin/mcp-registry
```

**Available tasks:** Run `mise tasks` to see all available commands.

## Deployment

Automatic via GitHub Actions on merge to main.

- Production: `https://mcp-registry.nav.no` (public)
- Development: `https://mcp-registry.ekstern.dev.nav.no` (public)

## Setup

For user-facing MCP documentation, see [Hvor du finner hva](../../README.md#hvor-du-finner-hva) in the main README.

## Registry Format (v0.1)

Snapshot entries follow the [MCP Server JSON Schema](https://static.modelcontextprotocol.io/schemas/2025-12-11/server.schema.json):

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

For servers behind fleet-gateway, fill in the registry fields when you register or edit the server in [Fleet](https://ki-utvikling.nav.no/fleet). Team copilot reviews new access under «Til godkjenning». fleet-control publishes approved entries in its next registry snapshot.

For external and local servers, contact team copilot for a security review. Until Fleet supports external registrations in the UI ([#3349](https://github.com/navikt/copilot/issues/3349)), team copilot uses the [fleet-control MCPServer API](../fleet-control/README.md) to create or update an entry, and `revocation` to remove it.

**Required fields**: `name`, `description`, `version`

**Optional fields**: `status` (default: `active`), `publishedAt`, `remotes`, `packages`, `setupInstructions`, `sandboxHosts`, `toolRisk`, `audience`, `protocolVersions`, `owner`

`setupInstructions` is an array of `{ "title", "description", "commands" }` steps, shown with copyable commands in Min Copilot.

`sandboxHosts` lists bare host names the server needs besides its remotes, such as an OAuth endpoint (`["api.figma.com"]` for Figma). It is served under `_meta."io.github.navikt/registry".sandboxHosts`, and nav-pilot asks the user before allowing these hosts in cplt's sandbox.

`toolRisk` classes the tools in `tools` that do more than read, as `{"tool": "write|external|host-exec"}`. A tool without an entry is a read. `write` changes the repo or project, `external` has a visible effect in another system (an issue, a PR, a file in Figma, outbound traffic), and `host-exec` runs on the user's machine outside cplt's sandbox (a terminal command in IntelliJ, say). It is served under `_meta."io.github.navikt/registry".toolRisk`. `nav-pilot mcp enable` turns on read and write tools and leaves external and host-exec tools off until the user picks them. Every key must be in `tools`, and a server on localhost must list its tools.

`audience` names the Nais teams a server is meant for, as `{"teams": ["team-a", "team-b"]}`. It is served unchanged under `_meta."io.github.navikt/registry".audience`. A server without `audience` is meant for everyone. This is visibility, not access control: the registry stays public and unauthenticated, so the team list is public too, and clients such as nav-pilot decide what to show. Name the teams explicitly; the registry does not derive them from `owner`. `teams` must hold 1 to 50 unique slugs matching `^[a-z0-9-]+$`, at most 63 characters each. Set it in the fleet-control registry entry. Snapshot validation and the legacy write API (`POST /api/v1/entries`, field `audience` next to `owner`) share the same validator.

`protocolVersions` lists the MCP protocol revisions the server supports, as dated strings: `["2026-07-28"]`. It is served unchanged under `_meta."io.github.navikt/registry".protocolVersions`. The official `server.json` schema (2025-12-11) has no field for this, so it lives in the Nav extension. Leave it out when unknown. nav-pilot uses it to set OpenCode's per-server `protocol`: `2026-07-28` alone pins that revision, a list that also has older revisions gets `auto`. The list must hold 1 to 10 unique `YYYY-MM-DD` dates. Only the format is checked, so a new MCP revision needs no registry release. Snapshot validation and the legacy write API (field `protocolVersions`) share the same validator.

`owner` is the Nais team responsible for the server. Use a Nais team slug in the fleet-control registry entry or in the legacy write API, where it is required. The snapshot exposes it under `_meta."io.github.navikt/registry".owner`. The reserved `gateway` and `toolHashes` fields describe the gateway route and the SHA-256 of each tool's name, description and input schema. The registry does not enforce them ([#2101](https://github.com/navikt/copilot/pull/2101)).

### Remote Servers (HTTP)

For MCP servers accessible over the network via Streamable HTTP or SSE:

```json
{
  "name": "io.github.navikt/my-server",
  "description": "My remote MCP server.",
  "version": "1.0.0",
  "remotes": [{ "type": "streamable-http", "url": "https://fleet-gateway.{{domain_internal}}/mcp/team-a/my-server" }]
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
  "remotes": [{ "type": "streamable-http", "url": "https://dual-mcp.example.com/mcp" }],
  "packages": [
    {
      "registryType": "npm",
      "identifier": "@navikt/dual-mcp",
      "transport": { "type": "stdio" }
    }
  ]
}
```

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
