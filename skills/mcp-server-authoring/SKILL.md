---
name: mcp-server-authoring
description: 'Skriv, test og registrer MCP-servere bak fleet-gateway på Nais, med Texas-auth, ROS og OWASP MCP Top 10. Bruk når du bygger en MCP-server (MCP server, tools).'
license: MIT
compatibility: MCP server on Nais behind fleet-gateway (Kotlin, TypeScript or Go)
metadata:
  domain: platform
  tags: mcp fleet-gateway texas kotlin typescript go owasp security
---

# MCP Server Authoring

Build an MCP server that Nav teams can run behind fleet-gateway. Workflow adapted from Anthropic's `mcp-builder` (Apache-2.0, see `NOTICE`); the Nav layer is added.

## When to Use

- Creating a new MCP server on Nais, or adding tools to one
- Registering a server in the registry and the gateway
- Reviewing an MCP server for security or agent usability

## Workflow

1. **Plan tools.** List the tasks an agent must finish, not the API endpoints. Merge list+filter into one search tool. Aim for few tools.
2. **Implement.** Pick the SDK (see Language notes), add auth (Nav layer), input validation, caps.
3. **Test.** Unit-test each tool. Run the server locally and call it with MCP Inspector. Test the auth rejects (wrong audience, wrong `azp`, app token).
4. **Evaluate.** Write 10 realistic multi-step questions with a known answer. Measure accuracy, number of calls, errors. Fix descriptions first, code second.
5. **Register and ship.** ROS, registry entry, gateway route, then rollout.

## Guidelines (source of truth)

The full rules, each linked to OWASP MCP Top 10 and the MCP `2026-07-28` spec, live in one place: [Retningslinjer for MCP-servere](https://ki-utvikling.nav.no/mcp/tilby-server/retningslinjer) (`apps/my-copilot/src/app/(nb)/(mcp)/mcp/tilby-server/retningslinjer/page.tsx`). Do not repeat them here; read the page. Registration steps: [fleet-gateway for teams](https://ki-utvikling.nav.no/mcp/tilby-server).

Checklist:

- [ ] Texas introspection; `azp` is fleet-gateway, `NAVident` present, app tokens rejected; OBO, no passthrough.
- [ ] Read tools first; writes only after ROS sign-off.
- [ ] Write tools: the server enforces confirmation itself (two-step preview + short-lived token, as `mcp-dolly` `create_order`); a client prompt or `input_required` alone is not enough.
- [ ] Explicit `tools:` list in route and registry, no `passAllTools`.
- [ ] Caps on input, request body, page size and response size; timeouts upstream.
- [ ] `Mcp-*` headers checked against the body (`-32020`).
- [ ] No tokens or personal data in logs.
- [ ] Static descriptions; all four annotations set; annotations are hints only.
- [ ] Per-tool metrics with bounded labels (tool name, outcome).
- [ ] Output is an API: `outputSchema` + `structuredContent` (also the serialized JSON as a `content` text block, for clients that ignore `structuredContent`); only add fields.
- [ ] Never truncate silently: cut on characters, not bytes, with a marker and a tool hint; lists carry `truncated` and the remaining count.
- [ ] Oversized backend replies are errors, not truncated data.
- [ ] Free text written by others is marked or left out of what the model reads.
- [ ] User ID from the token (`NAVident`), never from tool arguments.
- [ ] No citizen or case data; never log content.
- [ ] Few tools; no demo tools in prod.
- [ ] Negative tests: expired token, app token, wrong `azp`, missing `NAVident`, wrong tool, oversized body.
- [ ] Fresh login before writes once the owner has set the rule (#2964, not decided).
- [ ] One ROS per server (template: `fleet-gateway/ros-mcp-server-mal.md` in the private `navikt/copilot-intern` repo).

## Git deploy (`.nais/fleet/`)

Publish Fleet objects from the team repo instead of clicking in /fleet. Full rules and every error message: [`docs/fleet/team-workflow.md`](https://github.com/navikt/copilot/blob/main/docs/fleet/team-workflow.md) (errors under «Feilmeldinger»).

- [ ] Files sit directly in `.nais/fleet/` (no subfolders), end in `.yaml` (`.yml` is ignored), and are regular files, never symlinks (nor `.nais` or `.nais/fleet`).
- [ ] `.nais/fleet/repositorybinding.yaml` (kind `RepositoryBinding`) exists, names the repo access approved in /fleet, and is the only file with that kind.
- [ ] One YAML document per file: no `---` second document, no anchors, aliases or `<<`, no duplicate keys.
- [ ] Top level only `apiVersion: fleet.nav.no/v1alpha1`, `kind`, `metadata` (just `namespace` and `name`) and `spec`; namespace equals the binding's.
- [ ] Kind `MCPServer` only. `AgentProfile` and `WorkloadBinding` pass CI but fleet-control refuses them with 422 today.
- [ ] At least one object file: an empty `.nais/fleet/` is 422. Delete objects in /fleet.
- [ ] Limits: at most 50 object files, 64 KiB per file, 256 KiB in total; no two files with the same kind, namespace and name.
- [ ] Caller job: `uses: navikt/copilot/.github/workflows/fleet-deploy.yaml@v1` with `cluster: dev-gcp` (prod is not open), `permissions: id-token: write, contents: read`, and `if: ${{ !startsWith(github.head_ref, 'fleet/') }}`. Copy the full job from team-workflow.md.
- [ ] A PR runs a preview, a push to `main` publishes. Branches named `fleet/*` (agent branches) get no preview.
- [ ] Publishing needs branch protection or a ruleset on the binding's default branch, or it is 403 `BranchNotProtected`.
- [ ] A new server, more access than before, a changed `registry.title` or `registry.description`, or a tool risk changed in either direction stays «Venter på godkjenning» until team copilot approves it in /fleet. The job is still green.
- [ ] `consumerAccess: Open` needs a `dataCategory` other than `Fortrolig`; on `Fortrolig` or with no `dataCategory` it is 422.

```yaml
# .nais/fleet/min-server.yaml
apiVersion: fleet.nav.no/v1alpha1
kind: MCPServer
metadata:
  namespace: team-a
  name: min-server
spec:
  # fields: see /fleet
```

## Registry and gateway route

- Registry: add the registry entry in Fleet (`/fleet`). The `name` (e.g. `io.github.navikt/kodeverk`) must not contain the transport.
- Gateway: register the route in Fleet with an explicit tool list. If you set `spec.registry.tools` through the API, keep it in sync with `spec.allowedTools`. Only the operator uses `passAllTools`.
- Network: allow `fleet-gateway` from the `copilot` namespace in the server's `accessPolicy.inbound`.

## Further reading

[OWASP MCP Top 10](https://owasp.org/www-project-mcp-top-10/), [MCP authorization](https://modelcontextprotocol.io/specification/2026-07-28/basic/authorization), [tools spec](https://modelcontextprotocol.io/specification/2026-07-28/server/tools), [Writing tools for agents](https://www.anthropic.com/engineering/writing-tools-for-agents).

## Language notes

- **Kotlin:** official [Kotlin MCP SDK](https://github.com/modelcontextprotocol/kotlin-sdk) with Ktor (`mcpStreamableHttp`). The README says nothing on auth or spec version: add the Texas check as a Ktor plugin and test the `2026-07-28` behaviour yourself.
- **TypeScript:** official [TypeScript SDK](https://github.com/modelcontextprotocol/typescript-sdk) (v2 follows `2026-07-28`, Streamable HTTP). Validate tokens before the transport sees the request.
- **Go:** no SDK needed; copy the pattern from `apps/mcp-kodeverk` (reference for auth, caps, pagination, output schema, compliance test `mcp2026_compliance_test.go`).

## References

- `apps/mcp-kodeverk` — read-only reference server
- `apps/mcp-dolly` — write tool (`create_order`) with caps, quota, ownership, audit line
- `apps/fleet-gateway/README.md` — routes, tool lists, limits
- [fleet-gateway for teams](https://ki-utvikling.nav.no/mcp/tilby-server)
- [Retningslinjer for MCP-servere](https://ki-utvikling.nav.no/mcp/tilby-server/retningslinjer)
- [Anthropic mcp-builder](https://github.com/anthropics/skills/tree/main/skills/mcp-builder) (source of the workflow, Apache-2.0)
