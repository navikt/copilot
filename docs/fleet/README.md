# Fleet

## Kort fortalt

- **fleet-control** er registeret og styringen for MCP-servere og agentprofiler. Dev og prod har hver sin instans og database ([`apps/fleet-control`](../../apps/fleet-control/)).
- **fleet-gateway** slipper KI-klienter inn til MCP-serverne og henter rutene fra øyeblikksbilder fra sitt eget miljø.
- **mcp-registry** er katalogen Copilot leser ([`apps/mcp-registry`](../../apps/mcp-registry/)).
- **/fleet** på ki-utvikling.nav.no er brukergrensesnittet i my-copilot. Det skal styre begge miljøene gjennom ett API.
- Teknisk design for fleet-control ligger i [`apps/fleet-control/docs/`](../../apps/fleet-control/docs/).

## Innhold

Beslutninger:

- [0001 Ett grensesnitt, to kontrollplan](adr/0001-ett-grensesnitt-to-kontrollplan.md)

Runbooks:

- [Slette en ubrukt Nais-database](runbook-slette-database.md)

Spikes (korte undersøkelser med tall og kilder):

- [Rightsizing i desember 2026](spikes/rightsizing-2026-12.md)
- [3317 Dev-ingress for fleet-control](spikes/3317-dev-ingress.md)
- [3318 Teammedlemskap i dev](spikes/3318-teammedlemskap-dev.md)
- [3319 Dev-først-utrulling](spikes/3319-dev-forst-utrulling.md)
- [Vertex AI: EU-endepunkt for Gemini 4](spikes/vertex-eu-endepunkt.md)
- [Gemini 4: liten kjøring i Copilot](spikes/gemini-4-liten-kjoring.md)
