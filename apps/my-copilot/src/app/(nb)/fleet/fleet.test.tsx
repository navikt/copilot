import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { vi } from "vitest";

const cookieJar = new Map<string, string>();
const nav = vi.hoisted(() => ({ path: "/fleet" }));
vi.mock("next/headers", () => ({
  headers: vi.fn(),
  cookies: vi.fn(async () => ({ get: (k: string) => (cookieJar.has(k) ? { value: cookieJar.get(k) } : undefined) })),
}));
vi.mock("next/navigation", () => ({
  notFound: vi.fn(() => {
    throw new Error("NEXT_NOT_FOUND");
  }),
  redirect: vi.fn((to: string) => {
    throw new Error(`NEXT_REDIRECT ${to}`);
  }),
  permanentRedirect: vi.fn((to: string) => {
    throw new Error(`NEXT_PERMANENT_REDIRECT ${to}`);
  }),
  usePathname: () => nav.path,
  useRouter: () => ({ refresh: vi.fn(), replace: vi.fn(), push: vi.fn() }),
}));
vi.mock("@/lib/fleet-control", async (importOriginal) => {
  const actual = await importOriginal<typeof import("@/lib/fleet-control")>();
  return { ...actual, fleetDevWhoami: vi.fn(actual.fleetDevWhoami) };
});

const planes = vi.hoisted(() => ({ local: "dev-gcp", visible: ["dev-gcp"] as string[], devCalls: 0 }));
vi.mock("@/lib/fleet-v1/env", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/fleet-v1/env")>()),
  localEnvironment: () => planes.local,
}));
vi.mock("@/lib/fleet-v1/page", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/fleet-v1/page")>()),
  environmentsForCaller: async () => planes.visible,
  loadDevServers: async () => {
    planes.devCalls++;
    return [{ metadata: { namespace: "team-a", name: "only-dev" }, spec: {}, status: { publishedGeneration: 1 } }];
  },
}));

// The stacked environments are async server components; environments.test.tsx covers them.
vi.mock("./environments", () => ({ ServerEnvironments: () => null }));

import { notFound, redirect } from "next/navigation";
import FleetPage from "./page";
import ServerPage from "./mcp-servere/[namespace]/[name]/page";
import EditServerPage from "./mcp-servere/[namespace]/[name]/endre/page";
import AgentPage from "./agenter/[namespace]/[name]/page";
import OldRoutePage from "./ruter/[namespace]/[name]/page";
import CatalogPage from "./katalog/page";
import { ServerInbox } from "./inbox";
import { Historikk, SubmittedAlert } from "./fleet-ui";
import { fleetDevWhoami, type MCPServer } from "@/lib/fleet-control";

const API = "/apis/fleet.nav.no/v1alpha1";
const T = "2026-11-20T10:00:00Z";
const cond = (type: string, on: boolean, reason = "Test") => ({
  type,
  status: on ? "True" : "False",
  reason,
  observedGeneration: 3,
  lastTransitionTime: T,
});
const ref = { group: "fleet.nav.no", kind: "MCPServer", namespace: "team-a", name: "docs" };

// Fake values only: the repo is public.
const server = (revoked = false) => ({
  apiVersion: "fleet.nav.no/v1alpha1",
  kind: "MCPServer",
  metadata: { namespace: "team-a", name: "docs", generation: 3, resourceVersion: "9" },
  spec: { upstream: { app: "docs-app", url: "http://docs-app" }, allowedTools: ["search"] },
  status: {
    publishedGeneration: 2,
    route: { path: "/mcp/team-a/docs" },
    pending: { generation: 3, contentHash: "h3", spec: { dataCategory: "Intern", allowedTools: ["search"] } },
    conditions: [cond("Published", !revoked), cond("PendingApproval", true), cond("Revoked", revoked)],
  },
});

const profile = (granted: Record<string, unknown> = { granted: false }) => ({
  apiVersion: "fleet.nav.no/v1alpha1",
  kind: "AgentProfile",
  metadata: { namespace: "aksel", name: "studio" },
  spec: {
    identity: { cluster: "dev-gcp", app: "studio-api", entraClientID: "00000000-0000-0000-0000-000000000000" },
    mode: "Delegated",
    grants: [{ serverRef: ref, allowedTools: ["search"], maxRisk: "Read" }],
    quota: { maxInFlight: 2, requestsPerMinute: 60, dailyCallsPerUser: 100, dailyCalls: 1000 },
  },
  status: { pending: { generation: 1 }, grants: [{ serverRef: ref, ...granted }] },
});

const entry = (namespace: string, name: string, dataCategory = "Intern") => ({
  apiVersion: "fleet.nav.no/v1alpha1",
  kind: "MCPServerCatalogEntry",
  metadata: { namespace, name },
  spec: { dataCategory, allowedTools: ["hent_sak"] },
  status: { publishedGeneration: 1, route: { path: `/mcp/${namespace}/${name}` } },
});

const routes: Record<string, unknown> = {
  [`${API}/mcpservercatalogentries`]: { items: [entry("team-a", "docs"), entry("team-b", "saker", "Fortrolig")] },
  [`${API}/namespaces/team-b/mcpservercatalogentries/saker`]: {
    ...entry("team-b", "saker", "Fortrolig"),
    spec: {
      dataCategory: "Fortrolig",
      allowedTools: ["hent_sak"],
      tools: [{ name: "hent_sak", description: "Henter én sak." }],
    },
    status: {
      publishedGeneration: 1,
      route: { path: "/mcp/team-b/saker" },
      consumers: [{ namespace: "team-a", name: "studio" }],
    },
  },
  [`${API}/whoami`]: { name: "A123456", oid: "x", teams: ["team-a"] },
  [`${API}/namespaces/team-a/mcpservers`]: { items: [server()] },
  [`${API}/namespaces/team-a/mcpservers/docs`]: server(),
  [`${API}/namespaces/team-a/agentprofiles`]: { items: [] },
  [`${API}/agentprofiles?awaitingApprovalBy=me`]: { items: [profile()] },
  [`${API}/namespaces/team-a/mcpservers/docs/history`]: {
    items: [{ at: T, actor: { name: "A123456" }, action: "draft_submitted", generation: 3 }],
  },
  [`${API}/namespaces/aksel/agentprofiles/studio`]: profile(),
};

function stub(overrides: Record<string, unknown> = {}, status: Record<string, number> = {}) {
  const all = { ...routes, ...overrides };
  vi.stubGlobal(
    "fetch",
    vi.fn(async (url: string) => {
      const path = url.replace("http://fc", "");
      if (status[path]) return new Response("{}", { status: status[path] });
      return path in all ? new Response(JSON.stringify(all[path])) : new Response("{}", { status: 404 });
    })
  );
}

const sp = (team?: string) => ({ searchParams: Promise.resolve(team === undefined ? {} : { team }) });
const params = (namespace: string, name: string) => ({ params: Promise.resolve({ namespace, name }) });

describe("SubmittedAlert", () => {
  it("promises no gateway address for a registry-only server", () => {
    const server = {
      metadata: { namespace: "demo-team", name: "demo-ext" },
      spec: {},
      status: { publishedGeneration: 2 },
    } as unknown as MCPServer;
    render(<SubmittedAlert server={server} environment="dev-gcp" />);
    expect(screen.getByText(/gjelder nå i registeret/)).toBeTruthy();
    expect(document.querySelector("code")).toBeNull();
    cleanup();
  });
});

describe("/fleet", () => {
  beforeEach(() => {
    nav.path = "/fleet";
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
    vi.stubEnv("NODE_ENV", "development");
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    cookieJar.clear();
    stub();
  });

  it.each([
    ["prod without dev", "prod-gcp", ["prod-gcp"], false],
    ["local dev", "dev-gcp", ["dev-gcp"], false],
    ["prod with dev", "prod-gcp", ["dev-gcp", "prod-gcp"], true],
  ])("%s: environments on the team lists only with both planes", async (_, local, visible, shown) => {
    Object.assign(planes, { local, visible, devCalls: 0 });
    try {
      const { container } = render(await FleetPage(sp()));
      expect(planes.devCalls).toBe(shown ? 1 : 0);
      expect(screen.queryAllByText("only-dev").length > 0).toBe(shown);
      expect(container.querySelector('[aria-label="Miljø"]') !== null).toBe(shown);
    } finally {
      Object.assign(planes, { local: "dev-gcp", visible: ["dev-gcp"] });
    }
  });

  it("is 404 on every page without FLEET_CONTROL_URL", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "");
    await expect(FleetPage(sp())).rejects.toThrow("NEXT_NOT_FOUND");
    await expect(ServerPage(params("team-a", "docs"))).rejects.toThrow("NEXT_NOT_FOUND");
    await expect(AgentPage(params("aksel", "studio"))).rejects.toThrow("NEXT_NOT_FOUND");
  });

  it("calls only the v1alpha1 API, never /admin/v1", async () => {
    render(await FleetPage(sp()));
    render(await ServerPage(params("team-a", "docs")));
    render(await AgentPage(params("aksel", "studio")));
    const urls = vi.mocked(fetch).mock.calls.map((c) => String(c[0]));
    expect(urls.length).toBeGreaterThan(0);
    expect(urls.every((u) => u.startsWith(`http://fc${API}/`))).toBe(true);
  });

  it("wraps every table in its own scroll box, so a phone never scrolls the page sideways", async () => {
    const { container } = render(
      <>
        {await FleetPage(sp())}
        {await ServerPage(params("team-a", "docs"))}
        {await AgentPage(params("aksel", "studio"))}
        {await CatalogPage()}
      </>
    );
    const tables = [...container.querySelectorAll("table")];
    expect(tables.length).toBeGreaterThan(3);
    for (const t of tables) expect(t.parentElement).toHaveAttribute("data-fleet-table");
  });

  it("shows Kort fortalt, the inbox and the team's MCP servers with status", async () => {
    render(await FleetPage(sp()));
    expect(screen.getByText("Kort fortalt: hva er Fleet?")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Til godkjenning" })).toBeInTheDocument();
    // Main: the stat strip and the team's own versions waiting for approval.
    expect(screen.getByText("Kjører gjennom Fleet", { selector: "p" })).toBeInTheDocument();
    // The agent profiles waiting for «gi tilgang» moved to /fleet/agenter; the overview links there.
    expect(screen.getByRole("link", { name: "Se agentprofilene" })).toHaveAttribute(
      "href",
      "/fleet/agenter?team=team-a#venter-pa-tilgang"
    );
    expect(
      within(screen.getByRole("list", { name: "MCP-servere til godkjenning" })).getByRole("button", {
        name: "Se endringen",
      })
    ).toHaveAttribute("href", "/fleet/mcp-servere/team-a/docs#hva-endres");
    expect(screen.getByRole("heading", { name: "team-a" })).toBeInTheDocument();
    expect(screen.queryByRole("tab")).not.toBeInTheDocument();
    // The header button and the side navigation's button; Aksel's Button as a link keeps role="button".
    expect(screen.getAllByRole("button", { name: "Registrer MCP-server" }).map((b) => b.getAttribute("href"))).toEqual([
      "/fleet/registrer?team=team-a",
      "/fleet/registrer?team=team-a",
    ]);
    expect(screen.getByRole("navigation", { name: "Brødsmuler" })).toHaveTextContent("Fleet");
    expect(screen.getByRole("navigation", { name: "Fleet" })).toBeInTheDocument();
    expect(screen.getAllByRole("link", { name: "docs" })[0]).toHaveAttribute("href", "/fleet/mcp-servere/team-a/docs");
    // Table and phone list both render; CSS picks one.
    expect(screen.getAllByText("Ny versjon venter")).toHaveLength(2);
    // team-a has an MCP server and no agent profiles: no empty section.
    expect(screen.queryByText("team-a har ingen agentprofiler ennå")).not.toBeInTheDocument();
  });

  it("lists the team's agent profiles on their own page, and says so when there are none", async () => {
    const { default: AgentsPage } = await import("./agenter/page");
    render(await AgentsPage(sp("team-a")));
    expect(screen.getByRole("heading", { level: 2, name: "team-a har ingen agentprofiler ennå" })).toBeInTheDocument();
    expect(screen.getByText("Kommer")).toBeInTheDocument();
    expect(screen.getByRole("img", { name: /Eierteamet til MCP-serveren godkjenner/ })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Registrer MCP-server" })).toHaveAttribute(
      "href",
      "/fleet/registrer?team=team-a"
    );
    expect(screen.getByRole("link", { name: "Les om MCP i Nav" })).toHaveAttribute("href", "/mcp");
  });

  it("sends a person with no teams to the catalogue, which explains how to start", async () => {
    stub({ [`${API}/whoami`]: { name: "A123456", teams: [] } });
    await expect(FleetPage(sp())).rejects.toThrow("NEXT_REDIRECT /fleet/katalog");
    render(await CatalogPage());
    expect(screen.getByRole("heading", { name: "Kom i gang" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Nais Console" })).toHaveAttribute(
      "href",
      "https://console.nav.cloud.nais.io/"
    );
    expect(
      within(screen.getByRole("table", { name: "Kjører gjennom Fleet" })).getByRole("link", { name: "saker" })
    ).toHaveAttribute("href", "/fleet/mcp-servere/team-b/saker");
  });

  it("lists published MCP servers from every team, with search and a data category filter", async () => {
    render(await CatalogPage());
    const table = () => screen.getByRole("table", { name: "Kjører gjennom Fleet" });
    expect(table()).toHaveTextContent("team-b");
    expect(table()).toHaveTextContent("Fortrolige data");
    fireEvent.change(screen.getByRole("textbox", { name: /Søk/ }), { target: { value: "SAKER" } });
    expect(within(table()).queryByRole("link", { name: "docs" })).not.toBeInTheDocument();
    expect(within(table()).getByRole("link", { name: "saker" })).toBeInTheDocument();
    // Katalog: the search also finds a tool name.
    fireEvent.change(screen.getByRole("textbox", { name: /Søk/ }), { target: { value: "hent_sak" } });
    expect(within(table()).getByRole("link", { name: "saker" })).toBeInTheDocument();
    fireEvent.change(screen.getByRole("textbox", { name: /Søk/ }), { target: { value: "" } });
    fireEvent.change(screen.getByRole("combobox", { name: "Datakategori" }), { target: { value: "Intern" } });
    expect(within(table()).getByRole("link", { name: "docs" })).toBeInTheDocument();
    expect(within(table()).queryByRole("link", { name: "saker" })).not.toBeInTheDocument();
    expect(screen.getByText("Viser 1 av 2")).toBeInTheDocument();
  });

  it("splits the catalogue by route and describes a registry-only entry without tools or a Fleet access action", async () => {
    const routed = entry("demo-team", "demo-fleet");
    const external = {
      metadata: { namespace: "demo-team", name: "demo-ext" },
      spec: { registry: { remotes: [{ type: "sse" }] } },
      status: { publishedGeneration: 1 },
    };
    const externalServer = `${API}/namespaces/demo-team/mcpservers/demo-ext`;
    stub(
      {
        [`${API}/mcpservercatalogentries`]: { items: [routed, external] },
        [`${API}/namespaces/demo-team/mcpservercatalogentries/demo-ext`]: external,
      },
      { [externalServer]: 404 }
    );
    const { unmount } = render(await CatalogPage());
    for (const [label, name] of [
      ["Kjører gjennom Fleet", "demo-fleet"],
      ["Bare i registeret", "demo-ext"],
    ]) {
      expect(screen.getByRole("heading", { name: label, level: 2 })).toBeInTheDocument();
      for (const role of ["table", "list"]) {
        const group = within(screen.getByRole(role, { name: label }));
        expect(group.getAllByRole("link")).toHaveLength(1);
        expect(group.getByRole("link", { name })).toBeInTheDocument();
        if (name === "demo-ext") expect(group.getByText("Ekstern: sse")).toBeInTheDocument();
      }
    }
    fireEvent.change(screen.getByRole("textbox", { name: /Søk/ }), { target: { value: "demo-ext" } });
    expect(screen.queryByRole("table", { name: "Kjører gjennom Fleet" })).not.toBeInTheDocument();
    expect(screen.queryByText("0 verktøy")).not.toBeInTheDocument();
    unmount();

    render(await ServerPage(params("demo-team", "demo-ext")));
    expect(screen.getByText("Bare i registeret")).toBeInTheDocument();
    expect(screen.getByText("Ekstern: sse")).toBeInTheDocument();
    expect(screen.queryByText("0 verktøy")).not.toBeInTheDocument();
    expect(screen.queryByRole("link", { name: "Be eierteamet om tilgang" })).not.toBeInTheDocument();
  });

  const threeTeams = {
    [`${API}/whoami`]: { name: "A123456", teams: ["team-a", "team-d"] },
    [`${API}/namespaces/team-d/mcpservers`]: { items: [] },
    [`${API}/namespaces/team-d/agentprofiles`]: { items: [profile()] },
  };

  it("asks a person in several teams to choose, then remembers the team", async () => {
    stub(threeTeams);
    const { unmount } = render(await FleetPage(sp()));
    expect(screen.getByRole("heading", { name: "Velg team" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "team-d" })).toHaveAttribute("href", "/fleet?team=team-d");
    expect(screen.getByText("1 MCP-server · 1 venter på godkjenning")).toBeInTheDocument();
    unmount();
    render(await FleetPage(sp("team-d")));
    expect(document.cookie).toContain("fleet-team=team-d");
    expect(screen.getByRole("combobox", { name: "Team" })).toHaveValue("team-d");
    cookieJar.set("fleet-team", "team-d");
    render(await FleetPage(sp()));
    expect(screen.queryByRole("heading", { name: "Velg team" })).not.toBeInTheDocument();
  });

  it("ignores a remembered team the person has left, and ?team= empty shows the chooser", async () => {
    stub(threeTeams);
    cookieJar.set("fleet-team", "team-x");
    const { unmount } = render(await FleetPage(sp()));
    expect(screen.getByRole("heading", { name: "Velg team" })).toBeInTheDocument();
    expect(screen.queryByText(/ikke med i/)).not.toBeInTheDocument();
    unmount();
    cookieJar.set("fleet-team", "team-d");
    render(await FleetPage(sp("")));
    expect(screen.getByRole("heading", { name: "Velg team" })).toBeInTheDocument();
    // VelgTeam: the remembered team is marked, and the way to the catalogue is there.
    expect(within(screen.getByRole("list", { name: "Teamene dine" })).getByText("Sist brukt")).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "katalogen og Kom i gang" })).toHaveAttribute("href", "/fleet/katalog");
  });

  it("explains an unknown team and offers the chooser; ignores an invalid one", async () => {
    stub(threeTeams);
    const { unmount } = render(await FleetPage(sp("team-x")));
    expect(screen.getByText(/Du er ikke med i team-x/)).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Velg team" })).toBeInTheDocument();
    unmount();
    render(await FleetPage(sp("Not a label!")));
    expect(screen.getByText(/Du er ikke med i det teamet\./)).toBeInTheDocument();
    expect(screen.queryByText(/Not a label/)).not.toBeInTheDocument();
  });

  it("shows an Alert on 403 and 409, and a retry on 503", async () => {
    stub({}, { [`${API}/whoami`]: 403 });
    render(await FleetPage(sp()));
    expect(screen.getByText(/ikke tilgang/)).toBeInTheDocument();
    stub({}, { [`${API}/whoami`]: 409 });
    render(await FleetPage(sp()));
    expect(screen.getByText("Noen andre har endret dette. Last inn siden på nytt.")).toBeInTheDocument();
    stub({}, { [`${API}/whoami`]: 503 });
    render(await FleetPage(sp()));
    expect(screen.getByRole("button", { name: "Prøv igjen" })).toBeInTheDocument();
  });

  it("sends 401 to login", async () => {
    stub({}, { [`${API}/whoami`]: 401 });
    await expect(FleetPage(sp())).rejects.toThrow("NEXT_REDIRECT /oauth2/login");
  });

  it("shows an MCP server with its route, who acts next and its history", async () => {
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.getByText("Neste steg: Venter på team copilot.")).toBeInTheDocument();
    expect(screen.getAllByText("/mcp/team-a/docs").length).toBeGreaterThan(0);
    // Server: the curl test for the published route, the versions, and unpublishing at the bottom.
    expect(screen.getByRole("heading", { name: "Test MCP-endpointet" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Avpubliser MCP-serveren" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Versjon 3 venter" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Versjoner" })).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Kopier adressen i fleet-gateway" })).toBeInTheDocument();
    expect(screen.queryByText("Historikk")).toBeNull();
    expect(screen.queryByText("Detaljer")).toBeNull();
  });

  it("renders the untrusted readme without raw HTML, unsafe links or images, and shows tool descriptions", async () => {
    const s = server();
    Object.assign(s.status.pending.spec, {
      readme:
        '# Om docs\n\n<script>alert(1)</script><b id="raw">rå</b>\n\n[ond](javascript:alert(1)) [data](data:text/html,x) [blandet](JaVaScRiPt:alert(1)) [god](https://example.com) ![bilde](https://evil.example/x.png)',
      tools: [{ name: "search", description: "Søker i dokumentasjonen" }],
    });
    stub({ [`${API}/namespaces/team-a/mcpservers/docs`]: s });
    const { container } = render(await ServerPage(params("team-a", "docs")));
    // The readme sits in a collapsed «Om MCP-serveren», after Nødtiltak.
    fireEvent.click(within(container.querySelector('[aria-label="Om MCP-serveren"]')!).getByRole("button"));
    expect(screen.getByRole("heading", { name: "Om docs", level: 3 })).toBeInTheDocument();
    expect(container.querySelector("script")).toBeNull();
    expect(container.querySelector("#raw")).toBeNull();
    expect(container.querySelector("img")).toBeNull();
    for (const t of ["ond", "data", "blandet"]) expect(screen.getByText(t).closest("a")).toBeNull();
    expect(screen.getByRole("link", { name: "god" })).toHaveAttribute("rel", "noopener noreferrer");
    // Once as stacked rows below md, once in the table from md up.
    expect(screen.getAllByText("Søker i dokumentasjonen")).toHaveLength(2);
  });

  it("tells the owner team to resubmit a draft no person sent in", async () => {
    const p = profile();
    Object.assign(p.status, { needsResubmit: true });
    stub({ [`${API}/namespaces/aksel/agentprofiles/studio`]: p });
    render(await AgentPage(params("aksel", "studio")));
    expect(screen.getByText(/må sende det inn på nytt/)).toBeInTheDocument();
  });

  it("the overview table shows a follow-up under the status only when something waits, and no version column", async () => {
    const published = { ...server(), metadata: { ...server().metadata, name: "ferdig" } };
    published.status = { ...published.status, pending: undefined, conditions: [cond("Published", true)] } as never;
    stub({ [`${API}/namespaces/team-a/mcpservers`]: { items: [server(), published] } });
    render(await FleetPage(sp()));
    const table = screen.getByRole("table", { name: "Kjører gjennom Fleet: team-a" });
    expect(within(table).queryByRole("columnheader", { name: "Neste steg" })).toBeNull();
    expect(within(table).queryByRole("columnheader", { name: "Publisert versjon" })).toBeNull();
    const [, pendingRow, publishedRow] = within(table).getAllByRole("row");
    expect(within(pendingRow).getByText("Venter på team copilot")).toBeInTheDocument();
    expect(publishedRow.querySelectorAll("td")[1].textContent).toBe("Publisert");
    expect(within(table).queryByText("Ingen")).toBeNull();
  });

  it("groups team servers by spec and counts only published servers that are not revoked", async () => {
    const published = { publishedGeneration: 1, conditions: [cond("Published", true)] };
    const fleet: MCPServer = {
      metadata: { namespace: "demo-team", name: "demo-fleet" },
      spec: { upstream: { app: "demo-app", url: "http://demo-app" }, allowedTools: ["demo_tool"] },
      status: { ...published, route: { path: "/mcp/demo-team/demo-fleet" } },
    };
    const external: MCPServer = {
      metadata: { namespace: "demo-team", name: "demo-ext" },
      spec: { registry: { remotes: [{ url: "https://demo.example.org/mcp" }] } },
      status: published,
    };
    stub({
      [`${API}/whoami`]: { name: "A123456", teams: ["demo-team"] },
      [`${API}/namespaces/demo-team/agentprofiles`]: { items: [] },
      [`${API}/namespaces/demo-team/mcpservers`]: {
        items: [
          fleet,
          external,
          { ...external, metadata: { ...external.metadata, name: "demo-local" }, spec: {} },
          { ...fleet, metadata: { ...fleet.metadata, name: "demo-draft" }, status: { conditions: [] } },
          {
            ...external,
            metadata: { ...external.metadata, name: "demo-revoked" },
            status: { ...published, conditions: [...published.conditions, cond("Revoked", true)] },
          },
        ],
      },
    });
    render(await FleetPage(sp()));
    const routed = "Kjører gjennom Fleet";
    const registry = "Bare i registeret";
    for (const [label, count] of [
      [routed, "1"],
      [registry, "2"],
    ]) {
      expect(screen.getByRole("heading", { name: label, level: 3 })).toBeInTheDocument();
      expect(within(screen.getByText(label, { selector: "p" }).parentElement!).getByText(count)).toBeInTheDocument();
    }
    for (const role of ["table", "list"]) {
      const fleetGroup = within(screen.getByRole(role, { name: `${routed}: demo-team` }));
      expect(fleetGroup.getByRole("link", { name: "demo-fleet" })).toBeInTheDocument();
      expect(fleetGroup.getByRole("link", { name: "demo-draft" })).toBeInTheDocument();
      expect(fleetGroup.queryByRole("link", { name: "demo-ext" })).not.toBeInTheDocument();
      const registryGroup = within(screen.getByRole(role, { name: `${registry}: demo-team` }));
      expect(registryGroup.getByRole("link", { name: "demo-ext" })).toBeInTheDocument();
      expect(registryGroup.getAllByText("Ekstern: demo.example.org")).toHaveLength(2);
      expect(registryGroup.getByText("Lokal")).toBeInTheDocument();
      expect(registryGroup.queryByText(/\d+ verktøy/)).not.toBeInTheDocument();
    }
  });

  it("the overview names «Godkjenn» as the next step only for the platform team", async () => {
    render(await FleetPage(sp()));
    expect(screen.queryAllByText("Godkjenn versjon 3")).toHaveLength(0);
    expect(screen.getAllByText("Venter på team copilot").length).toBeGreaterThan(0);
    cleanup();
    stub({
      [`${API}/whoami`]: { name: "A123456", teams: ["team-a", "copilot"] },
      [`${API}/namespaces/copilot/mcpservers`]: { items: [] },
      [`${API}/namespaces/copilot/agentprofiles`]: { items: [] },
    });
    render(await FleetPage(sp("team-a")));
    expect(screen.getAllByText("Godkjenn versjon 3").length).toBeGreaterThan(0);
  });

  it("shows «Godkjenn» to the platform team only, whoever submitted", async () => {
    // Owner team, not in copilot: no button, the rule instead.
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.queryByRole("button", { name: "Godkjenn versjon 3" })).toBeNull();
    expect(screen.getByText(/^Versjon 3 venter på team copilot\.$/)).toBeInTheDocument();
    cleanup();
    // In copilot and the submitter: self-approval is allowed.
    const own = server();
    Object.assign(own.status.pending, { submittedBy: { kind: "User", name: "A123456" } });
    stub({
      [`${API}/namespaces/team-a/mcpservers/docs`]: own,
      [`${API}/whoami`]: { name: "A123456", teams: ["team-a", "copilot"] },
    });
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.getByRole("button", { name: "Godkjenn versjon 3" })).toBeInTheDocument();
  });

  it("offers approval with the pending version, and revocation only while not revoked", async () => {
    // A copilot member on another team's server (#3095 lists these).
    stub({ [`${API}/whoami`]: { name: "B654321", teams: ["copilot"] } });
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.getByRole("button", { name: "Godkjenn versjon 3" })).toBeInTheDocument();
    expect(document.querySelector('input[name="contentHash"]')).toHaveValue("h3");
    expect(screen.getByRole("button", { name: "Avpubliser…" })).toBeInTheDocument();
    expect(screen.getByRole("table", { name: /versjonen som venter/ })).toBeInTheDocument();
    stub({ [`${API}/namespaces/team-a/mcpservers/docs`]: server(true) });
    const { container } = render(await ServerPage(params("team-a", "docs")));
    expect(container.querySelector('textarea[name="reason"]')).toBeNull();
  });

  it("hides approval from the person who submitted the pending version", async () => {
    const own = server();
    Object.assign(own.status.pending, { submittedBy: { kind: "User", name: "A123456" } });
    stub({ [`${API}/namespaces/team-a/mcpservers/docs`]: own });
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.queryByRole("button", { name: "Godkjenn versjon 3" })).toBeNull();
    expect(
      screen.getByText(
        "Versjon 3 venter på team copilot. Vil du endre noe før det, bruk «Endre MCP-serveren» nederst på siden. Det blir en ny versjon som erstatter denne."
      )
    ).toBeInTheDocument();
  });

  it("gives a next step when the team has no access", async () => {
    stub({}, { [`${API}/namespaces/team-a/mcpservers/docs`]: 403 });
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.getByRole("link", { name: "Nais Console" })).toBeInTheDocument();
  });

  it("shows a never-published draft as not published, with registry changes, and no revocation", async () => {
    const draft = server();
    draft.status.conditions = [cond("Published", false), cond("Revoked", false)];
    Object.assign(draft.status.pending.spec, {
      registry: { version: "1.2.0", remotes: [{ type: "streamable-http", url: "https://x" }] },
    });
    stub({ [`${API}/namespaces/team-a/mcpservers/docs`]: draft });
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.getByText(/^Ikke publisert ennå: alt under er nytt/)).toBeInTheDocument();
    // Table on a wide screen, changed fields as a list on a phone.
    expect(screen.getAllByText("1.2.0")).toHaveLength(2);
    expect(screen.getAllByText("streamable-http https://x")).toHaveLength(2);
    expect(screen.queryByRole("button", { name: "Avpubliser…" })).toBeNull();
  });

  it("shows the registration wizard with the person's teams", async () => {
    const { default: RegisterPage } = await import("./registrer/page");
    const sp = (team?: string) => ({ searchParams: Promise.resolve({ team }) });
    render(await RegisterPage(sp()));
    expect(screen.getByRole("option", { name: "team-a" })).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Navn" })).toBeInTheDocument();
    // Registrer: the lead names the team and says nothing is published before approval.
    expect(screen.getByText(/^For team-a\. Tar rundt fem minutter\./)).toBeInTheDocument();
    // The lead names the cluster this fleet serves (#3116).
    vi.stubEnv("NAIS_CLUSTER_NAME", "prod-gcp");
    render(await RegisterPage(sp()));
    expect(screen.getByText(/^Fleet i prod-gcp\. /)).toBeInTheDocument();
    vi.stubEnv("FLEET_CONTROL_URL", "");
    await expect(RegisterPage(sp())).rejects.toThrow("NEXT_NOT_FOUND");
  });

  it("shows that a revoked MCP server with a new draft waits for approval", async () => {
    stub({ [`${API}/namespaces/team-a/mcpservers/docs`]: server(true) });
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.getByText("Avpublisert, ny versjon venter")).toBeInTheDocument();
    expect(screen.getByText("Neste steg: Venter på team copilot.")).toBeInTheDocument();
  });

  it("is 404 for an MCP server that is not in the catalogue", async () => {
    await expect(ServerPage(params("team-a", "nope"))).rejects.toThrow("NEXT_NOT_FOUND");
    await expect(ServerPage(params("other", "docs"))).rejects.toThrow("NEXT_NOT_FOUND");
  });

  it("shows another team's published MCP server read-only, without history or actions", async () => {
    render(await ServerPage(params("team-b", "saker")));
    expect(screen.getByText("Fortrolige data")).toBeInTheDocument();
    expect(screen.getByText("/mcp/team-b/saker")).toBeInTheDocument();
    expect(screen.getByText("hent_sak")).toBeInTheDocument();
    expect(screen.getByText(/Henter én sak\./)).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Godkjenn|Avpubliser|Endre/ })).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Be eierteamet om tilgang" })).toBeInTheDocument();
    expect(screen.getByRole("link", { name: "Nais Console" })).toHaveAttribute(
      "href",
      "https://console.nav.cloud.nais.io/team/team-b"
    );
    expect(screen.getByRole("heading", { name: "Konsumenter" })).toBeInTheDocument();
    // ServerRead: the read-only notice says who decides, and tools are listed with descriptions.
    expect(screen.getByText(/Utkast, historikk og handlinger ser bare eierteamet/)).toBeInTheDocument();
    const consumers = screen.getByRole("table", { name: "Agentprofiler med tilgang" });
    expect(consumers).toHaveTextContent("team-a");
    expect(consumers).toHaveTextContent("studio");
    expect(screen.getAllByText(/Teamet ditt har tilgang gjennom studio\./).length).toBeGreaterThan(0);
    const urls = vi.mocked(fetch).mock.calls.map((c) => String(c[0]));
    expect(urls).toContain(`http://fc${API}/namespaces/team-b/mcpservercatalogentries/saker`);
  });

  const catalogFetched = () =>
    vi.mocked(fetch).mock.calls.some((c) => String(c[0]).includes("mcpservercatalogentries"));

  it("does not fall back to the catalogue on 503", async () => {
    stub({}, { [`${API}/namespaces/team-b/mcpservers/saker`]: 503 });
    render(await ServerPage(params("team-b", "saker")));
    expect(catalogFetched()).toBe(false);
    expect(screen.getByText(/Vi får ikke kontakt med Fleet/)).toBeInTheDocument();
  });

  it("sends 401 on the server to login without fetching the catalogue", async () => {
    stub({}, { [`${API}/namespaces/team-b/mcpservers/saker`]: 401 });
    await expect(ServerPage(params("team-b", "saker"))).rejects.toThrow("NEXT_REDIRECT /oauth2/login");
    expect(catalogFetched()).toBe(false);
  });

  it("does not switch to the read-only view when only history is 404", async () => {
    stub({}, { [`${API}/namespaces/team-a/mcpservers/docs/history`]: 404 });
    await expect(ServerPage(params("team-a", "docs"))).rejects.toThrow("NEXT_NOT_FOUND");
    expect(catalogFetched()).toBe(false);
  });

  it("shows an agent profile to an MCP server's owner team without the history", async () => {
    render(await AgentPage(params("aksel", "studio")));
    expect(screen.getByText(/Venter på: MCP-server team-a\/docs\.$/)).toBeInTheDocument();
    expect(screen.getByText("ikke gitt tilgang")).toBeInTheDocument();
    expect(screen.queryByText("Historikk")).not.toBeInTheDocument();
    // Agent: status in #2920's words and one table row per MCP server.
    expect(screen.getByText("Venter på eierteamene")).toBeInTheDocument();
    expect(screen.getByRole("table", { name: "Tilganger per MCP-server" })).toHaveTextContent("team-a");
  });

  it("shows who granted access, and leaves it out when the excerpt hides it", async () => {
    stub({
      [`${API}/namespaces/aksel/agentprofiles/studio`]: profile({
        granted: true,
        grantedBy: { name: "B1" },
        grantedAt: T,
      }),
    });
    render(await AgentPage(params("aksel", "studio")));
    expect(screen.getByText(/^tilgang gitt av B1 /)).toBeInTheDocument();
    expect(screen.queryByText(/Venter på:/)).not.toBeInTheDocument();
    stub({ [`${API}/namespaces/aksel/agentprofiles/studio`]: profile({ granted: true, grantedAt: T }) });
    render(await AgentPage(params("aksel", "studio")));
    expect(screen.getByText(/^tilgang gitt \d/)).toBeInTheDocument();
  });

  it("reads an unknown condition or reason as not true", async () => {
    const odd = server();
    odd.status.conditions = [cond("Published", true, "SomethingNew"), { ...cond("Revoked", true), status: "Unknown" }];
    stub({ [`${API}/namespaces/team-a/mcpservers/docs`]: odd });
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.getByText("Ny versjon venter")).toBeInTheDocument();
  });

  it("sends the old /fleet/ruter page permanently to /fleet/mcp-servere", async () => {
    await expect(OldRoutePage(params("team-a", "docs"))).rejects.toThrow(
      "NEXT_PERMANENT_REDIRECT /fleet/mcp-servere/team-a/docs"
    );
  });

  it.each(["..", "%2e%2e", "a/b", "Team"])("is 404 for the name %s and never fetches or redirects", async (bad) => {
    await expect(ServerPage(params(bad, "docs"))).rejects.toThrow("NEXT_NOT_FOUND");
    await expect(ServerPage(params("team-a", bad))).rejects.toThrow("NEXT_NOT_FOUND");
    await expect(AgentPage(params(bad, "studio"))).rejects.toThrow("NEXT_NOT_FOUND");
    await expect(OldRoutePage(params("team-a", bad))).rejects.toThrow("NEXT_NOT_FOUND");
    expect(fetch).not.toHaveBeenCalled();
  });

  it("is 404 on the old /fleet/ruter page without FLEET_CONTROL_URL", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "");
    await expect(OldRoutePage(params("team-a", "docs"))).rejects.toThrow("NEXT_NOT_FOUND");
  });

  it("shows a revoked grant as revoked, not as waiting, and formats quotas", async () => {
    stub({
      [`${API}/namespaces/aksel/agentprofiles/studio`]: profile({
        granted: false,
        grantedAt: T,
        reason: "AccessRevoked",
      }),
    });
    render(await AgentPage(params("aksel", "studio")));
    expect(screen.getByText("tilgang fjernet")).toBeInTheDocument();
    expect(screen.queryByText(/Venter på:/)).not.toBeInTheDocument();
    expect(screen.getByText(/1\s000 kall i døgnet/)).toBeInTheDocument();
  });

  const waiting = () => profile({ granted: false, contentHash: "g1" });

  it("offers «gi tilgang» in the inbox and on the MCP server page, with the grant's hash", async () => {
    stub({ [`${API}/agentprofiles?awaitingApprovalBy=me`]: { items: [waiting()] } });
    const { default: AgentsPage } = await import("./agenter/page");
    const { unmount } = render(await AgentsPage(sp("team-a")));
    expect(screen.getAllByRole("button", { name: "Gi tilgang til docs" }).at(-1)!).toBeInTheDocument();
    unmount();
    render(await ServerPage(params("team-a", "docs")));
    const table = screen.getByRole("table", { name: "Agentprofiler som venter på tilgang" });
    expect(within(table).getByRole("link", { name: "aksel/studio" })).toBeInTheDocument();
    expect(within(table).getByRole("button", { name: "Gi tilgang" })).toBeInTheDocument();
    expect(table.querySelector('input[name="contentHash"]')).toHaveValue("g1");
    expect(table.querySelector('input[name="generation"]')).toHaveValue("1");
  });

  it("offers no «gi tilgang» when a person must submit the version again", async () => {
    const seeded = waiting();
    Object.assign(seeded.status, { needsResubmit: true });
    stub({ [`${API}/agentprofiles?awaitingApprovalBy=me`]: { items: [seeded] } });
    const { default: AgentsPage } = await import("./agenter/page");
    render(await AgentsPage(sp("team-a")));
    expect(screen.queryByRole("button", { name: /Gi tilgang/ })).toBeNull();
  });

  it("offers no «gi tilgang» without a pending version or hash", async () => {
    render(await FleetPage(sp()));
    expect(screen.queryByRole("button", { name: /Gi tilgang/ })).toBeNull();
  });

  it("asks in a Modal before revoking", async () => {
    render(await ServerPage(params("team-a", "docs")));
    const before = vi.mocked(fetch).mock.calls.length;
    fireEvent.click(screen.getByRole("button", { name: "Avpubliser…" }));
    const dialog = screen.getByRole("dialog", { name: "Avpublisere docs?" });
    expect(vi.mocked(fetch).mock.calls.length).toBe(before);
    // The reason is asked for in the Modal and still belongs to the form.
    const reason = within(dialog).getByRole("textbox", { name: /Begrunnelse/ });
    expect(document.getElementById(reason.getAttribute("form")!)?.tagName).toBe("FORM");
    fireEvent.change(reason, { target: { value: "lekker data" } });
    fireEvent.click(within(dialog).getByRole("button", { name: "Avpubliser" }));
    await vi.waitFor(() => expect(vi.mocked(fetch).mock.calls.length).toBe(before + 1));
    const sent = JSON.parse(String((vi.mocked(fetch).mock.calls.at(-1)![1] as RequestInit).body));
    expect(sent).toMatchObject({ action: "revoke", name: "docs", reason: "lekker data" });
  });

  it("keeps the live route's access policy while a registry-only draft waits", async () => {
    const live: MCPServer = {
      metadata: { namespace: "team-a", name: "docs" },
      spec: { dataCategory: "Intern", upstream: { app: "docs-app", url: "http://docs-app" }, allowedTools: ["search"] },
      status: {
        publishedGeneration: 1,
        route: { path: "/mcp/team-a/docs" },
        pending: { generation: 2, contentHash: "h2", spec: { dataCategory: "Intern", registry: { name: "x/docs" } } },
        conditions: [cond("Published", true), cond("PendingApproval", true)],
      },
    };
    const { ServerDetail, ServerHeader } = await import("./server-detail");
    render(
      <>
        <ServerHeader server={live} />
        <ServerDetail server={live} events={[]} owner />
      </>
    );
    expect(screen.getByText("Kjører gjennom Fleet")).toBeInTheDocument();
    expect(screen.getByText("1 verktøy")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Slipp inn fleet-gateway" })).toBeInTheDocument();
  });

  it("lets the owner revoke a published registry-only server through the Fleet API", async () => {
    const published: MCPServer = {
      metadata: { namespace: "copilot", name: "figma-mcp" },
      spec: { registry: { name: "com.figma/figma-mcp", remotes: [{ url: "https://mcp.figma.com/mcp" }] } },
      status: { publishedGeneration: 1, conditions: [cond("Published", true)] },
    };
    const { ServerDetail, ServerHeader } = await import("./server-detail");
    const { POST } = await import("@/app/api/fleet/route");
    vi.stubEnv("NAIS_TOKEN_INTROSPECTION_ENDPOINT", undefined);
    const revocation = `http://fc${API}/namespaces/copilot/mcpservers/figma-mcp/revocation`;
    const requests = vi.fn(async (url: string, init?: RequestInit) => {
      if (url === "/api/fleet") {
        return POST({
          headers: new Headers({ origin: "https://my.nav.no", host: "my.nav.no" }),
          json: async () => JSON.parse(String(init?.body)),
        } as unknown as Request);
      }
      return Response.json({}, { status: url === revocation ? 200 : 404 });
    });
    vi.stubGlobal("fetch", requests);

    render(
      <>
        <ServerHeader server={published} />
        <ServerDetail server={published} events={[]} owner />
      </>
    );
    expect(screen.getByText("Bare i registeret")).toBeInTheDocument();
    expect(screen.getByText("Ekstern: mcp.figma.com")).toBeInTheDocument();
    expect(screen.queryByText("0 verktøy")).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Slipp inn fleet-gateway" })).not.toBeInTheDocument();
    expect(screen.getByText("Oppføringen fjernes fra MCP-registeret.")).toBeInTheDocument();
    expect(screen.queryByText(/Adressen slutter å svare/)).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Avpubliser…" }));
    const dialog = within(screen.getByRole("dialog", { name: "Avpublisere figma-mcp?" }));
    expect(dialog.getByText(/^Oppføringen fjernes fra MCP-registeret\./)).toBeInTheDocument();
    expect(dialog.queryByText(/Ingen kan bruke MCP-serveren/)).not.toBeInTheDocument();
    fireEvent.change(dialog.getByRole("textbox", { name: "Begrunnelse" }), {
      target: { value: "Serveren er tatt ut av bruk." },
    });
    await act(async () => {
      fireEvent.click(dialog.getByRole("button", { name: "Avpubliser" }));
      const response = await requests.mock.results[0].value;
      expect(response.status).toBe(200);
    });
    expect(requests).toHaveBeenCalledWith(revocation, expect.objectContaining({ method: "POST" }));
    expect(JSON.parse(String(requests.mock.calls.find(([url]) => url === revocation)?.[1]?.body))).toEqual({
      reason: "Serveren er tatt ut av bruk.",
      block: false,
      generation: 1,
    });
  });

  it("tells a revoked MCP server how to come back, not «Ingen»", async () => {
    const revoked = server(true);
    delete (revoked.status as { pending?: unknown }).pending;
    stub({ [`${API}/namespaces/team-a/mcpservers/docs`]: revoked });
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.getByText("Neste steg: Send inn en ny versjon.")).toBeInTheDocument();
    expect(screen.queryByText(/Ingen\. MCP-serveren/)).toBeNull();
    expect(screen.getByRole("button", { name: "Publiser igjen" })).toHaveAttribute(
      "href",
      "/fleet/mcp-servere/team-a/docs/endre"
    );
    expect(screen.queryByRole("heading", { name: "Avpubliser MCP-serveren" })).toBeNull();
  });

  it("posts «gi tilgang» with the profile, the MCP server and the grant's hash", async () => {
    stub({ [`${API}/agentprofiles?awaitingApprovalBy=me`]: { items: [waiting()] } });
    const { default: AgentsPage } = await import("./agenter/page");
    render(await AgentsPage(sp("team-a")));
    const post = vi.fn(async () => new Response(JSON.stringify({ error: "Nei" }), { status: 403 }));
    vi.stubGlobal("fetch", post);
    fireEvent.click(screen.getAllByRole("button", { name: "Gi tilgang til docs" }).at(-1)!);
    expect(await screen.findByText("Nei")).toBeInTheDocument();
    const [url, init] = post.mock.calls[0] as unknown as [string, RequestInit];
    expect(url).toBe("/api/fleet");
    expect(JSON.parse(String(init.body))).toEqual({
      action: "grant",
      namespace: "aksel",
      name: "studio",
      serverNamespace: "team-a",
      serverName: "docs",
      generation: "1",
      contentHash: "g1",
    });
  });

  it("warns when the waiting agent profiles cannot be fetched, instead of hiding them", async () => {
    stub({}, { [`${API}/agentprofiles?awaitingApprovalBy=me`]: 503 });
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.getByText(/Vi fikk ikke hentet agentprofilene/)).toBeInTheDocument();
  });

  it("links «Endre» to the edit page only for the owner team", async () => {
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.getAllByRole("button", { name: "Endre" })[0]).toHaveAttribute(
      "href",
      "/fleet/mcp-servere/team-a/docs/endre"
    );
    expect(screen.queryByText(/Kommer i Fleet/)).toBeNull();
    cleanup();
    // Nothing waits: no «Neste steg» line.
    const live = server();
    delete (live.status as { pending?: unknown }).pending;
    stub({ [`${API}/namespaces/team-a/mcpservers/docs`]: live });
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.queryByText(/Neste steg/)).toBeNull();
    cleanup();
    stub({ [`${API}/whoami`]: { name: "A123456", teams: ["plattform"] } });
    const { container } = render(await ServerPage(params("team-a", "docs")));
    expect(container.querySelector('a[href$="/endre"]')).toBeNull();
  });

  it("states: 503 says the MCP servers still work, an empty team gets next steps, loading has a skeleton", async () => {
    stub({}, { [`${API}/whoami`]: 503 });
    render(await FleetPage(sp()));
    expect(screen.getByRole("heading", { name: "Vi får ikke kontakt med Fleet akkurat nå" })).toBeInTheDocument();
    expect(screen.getByText(/MCP-serverne virker som før/)).toBeInTheDocument();
    stub({ [`${API}/namespaces/team-a/mcpservers`]: { items: [] } });
    const { container: container0 } = render(await FleetPage(sp()));
    expect(screen.getByRole("heading", { name: "team-a har ingen MCP-servere ennå" })).toBeInTheDocument();
    expect(container0.querySelector('a[href="/fleet/registrer?team=team-a"]')).not.toBeNull();
    const { default: Loading } = await import("./loading");
    const { container } = render(<Loading />);
    expect(container.querySelector("[aria-busy=true]")).not.toBeNull();
  });

  it("states: after sending in, the MCP server page shows the receipt", async () => {
    render(await ServerPage({ ...params("team-a", "docs"), searchParams: Promise.resolve({ sendt: "1" }) }));
    expect(screen.getByRole("heading", { name: "docs er sendt til godkjenning" })).toBeInTheDocument();
  });

  it("states: an edit that published at once gets its own receipt", async () => {
    const live = server();
    delete (live.status as { pending?: unknown }).pending;
    stub({ [`${API}/namespaces/team-a/mcpservers/docs`]: live });
    render(await ServerPage({ ...params("team-a", "docs"), searchParams: Promise.resolve({ sendt: "1" }) }));
    expect(screen.getByRole("heading", { name: "Endringen er publisert" })).toBeInTheDocument();
  });

  it("Hva endres marks added and removed tools, and unchanged fields once", async () => {
    const s = server();
    s.spec = { ...s.spec, allowedTools: ["search", "old"] };
    s.status.pending.spec = { ...s.status.pending.spec, ...s.spec, allowedTools: ["search", "new"] };
    stub({ [`${API}/namespaces/team-a/mcpservers/docs`]: s });
    render(await ServerPage(params("team-a", "docs")));
    const table = screen.getByRole("table", { name: /versjonen som venter/ });
    expect(within(table).getByText("+ new")).toBeInTheDocument();
    expect(within(table).getByText("− old")).toBeInTheDocument();
    expect(within(table).getAllByText("Uendret").length).toBeGreaterThan(0);
  });

  it("keeps an unchanged ROS link visible in the narrow comparison", async () => {
    const s = server();
    Object.assign(s.spec, { rosRef: "https://ros.example/1", allowedTools: ["search"] });
    s.status.pending.spec = { ...s.status.pending.spec, ...s.spec, allowedTools: ["search", "new"] };
    stub({ [`${API}/namespaces/team-a/mcpservers/docs`]: s });
    render(await ServerPage(params("team-a", "docs")));
    const term = screen.getAllByText("Lenke til ROS").find((el) => el.tagName === "DT");
    expect(term?.nextElementSibling).toHaveTextContent("https://ros.example/1");
  });

  it("does not call a ROS link neither version has removed", async () => {
    const s = server();
    Object.assign(s.spec, { rosRef: undefined, allowedTools: ["search"] });
    s.status.pending.spec = { ...s.status.pending.spec, ...s.spec, allowedTools: ["search", "new"] };
    stub({ [`${API}/namespaces/team-a/mcpservers/docs`]: s });
    render(await ServerPage(params("team-a", "docs")));
    const term = screen.getAllByText("Lenke til ROS").find((el) => el.tagName === "DT");
    expect(term?.nextElementSibling).toHaveTextContent("Uendret");
  });

  it.each([
    {
      field: "Navn i registeret",
      before: "no.nav.team-a/docs",
      after: "no.nav.team-a/DOCS",
      patch: { name: "no.nav.team-a/DOCS" },
    },
    { field: "Tagger", before: "docs", after: "docs, search", patch: { tags: ["docs", "search"] } },
  ])(
    "shows a change to $field in both the approval table and the version card",
    async ({ field, before, after, patch }) => {
      const registry = { name: "no.nav.team-a/docs", tags: ["docs"] };
      const s = server();
      const spec = { dataCategory: "Intern", registry };
      stub({
        [`${API}/namespaces/team-a/mcpservers/docs`]: {
          ...s,
          spec,
          status: {
            ...s.status,
            route: undefined,
            pending: { ...s.status.pending, spec: { ...spec, registry: { ...registry, ...patch } } },
          },
        },
      });
      render(await ServerPage(params("team-a", "docs")));
      const table = within(screen.getByRole("table", { name: /versjonen som venter/ }));
      const row = table.getByRole("rowheader", { name: field }).closest("tr")!;
      expect(
        within(row)
          .getAllByRole("cell")
          .map((cell) => cell.textContent)
      ).toEqual([before, after]);
      const card = screen.getByText(field, { selector: "dt" }).parentElement!;
      expect(within(card).getByText(after)).toBeInTheDocument();
    }
  );

  it("does not fetch apps on the edit page for a held registry-only draft", async () => {
    const s = server();
    const spec = { dataCategory: "Intern", registry: { name: "no.nav.team-a/docs", description: "Dokumenter." } };
    stub({
      [`${API}/namespaces/team-a/mcpservers/docs`]: {
        ...s,
        spec: { ...spec, upstream: { app: "docs", url: "http://docs" } },
        status: { ...s.status, pending: { ...s.status.pending, spec } },
      },
    });
    render(await EditServerPage(params("team-a", "docs")));
    expect(screen.getByRole("textbox", { name: "Navn i registeret" })).toHaveValue(spec.registry.name);
    expect(vi.mocked(fetch).mock.calls.map(([url]) => url)).not.toContain(`http://fc${API}/namespaces/team-a/apps`);
  });

  it("excludes a revoked registry-only version from the edit page's published baseline", async () => {
    const s = server(true);
    const spec = { dataCategory: "Intern", registry: { name: "no.nav.team-a/docs", description: "Dokumenter." } };
    stub({
      [`${API}/namespaces/team-a/mcpservers/docs`]: {
        ...s,
        spec,
        status: { ...s.status, route: undefined, pending: undefined },
      },
    });
    render(await EditServerPage(params("team-a", "docs")));
    expect(screen.getByText("Ingen versjon er publisert ennå")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Send til godkjenning" })).toBeEnabled();
  });

  it("marks Katalog, not MCP-servere, on another team's server, and keeps the approval count on every page", async () => {
    nav.path = "/fleet/mcp-servere/team-b/saker";
    const { container } = render(await ServerPage(params("team-b", "saker")));
    // Desktop menu and phone link list each mark exactly one item, and it is Katalog.
    for (const list of container.querySelectorAll('nav[aria-label="Fleet"] ul')) {
      const current = [...list.querySelectorAll('[aria-current="page"]')].map((e) => e.textContent?.trim());
      if (current.length) expect(current).toEqual(["Katalog"]);
    }
    expect(container.querySelectorAll('nav[aria-label="Fleet"] [aria-current="page"]')).toHaveLength(2);
    expect(container.querySelector('nav[aria-label="Fleet"] [aria-label$="venter"]')).not.toBeNull();
  });

  it("orders the owner's MCP server page as in the sketch", async () => {
    const { container } = render(await ServerPage(params("team-a", "docs")));
    const order = [...container.querySelectorAll("h2")].map((h) => h.textContent?.trim());
    const at = (t: string) => order.indexOf(t);
    for (const t of ["Hva endres", "Test MCP-endpointet", "Versjoner", "Avpubliser MCP-serveren"])
      expect(at(t), t).toBeGreaterThanOrEqual(0);
    expect(at("Hva endres")).toBeLessThan(at("Test MCP-endpointet"));
    expect(at("Test MCP-endpointet")).toBeLessThan(at("Versjoner"));
    expect(order.at(-1)).toBe("Avpubliser MCP-serveren");
  });

  const versions = (extra: unknown[] = []) => ({
    [`${API}/namespaces/team-a/mcpservers/docs/history`]: {
      items: [
        ...extra,
        { at: T, actor: { name: "A123456" }, action: "draft_submitted", generation: 3 },
        { at: T, actor: { name: "B654321" }, action: "approved_published", generation: 2 },
        { at: T, actor: { name: "A123456" }, action: "draft_submitted", generation: 2 },
        { at: T, actor: { name: "A123456" }, action: "auto_published", generation: 1 },
      ],
    },
  });
  const serverPath = `${API}/namespaces/team-a/mcpservers/docs`;

  it("lists every version newest first, with its status and only eligible rollback buttons", async () => {
    const active = server();
    stub({
      [serverPath]: {
        ...active,
        status: { ...active.status, publishedGeneration: 5, pending: { ...active.status.pending, generation: 6 } },
      },
      [`${serverPath}/generations/4`]: {
        spec: { allowedTools: ["importert_verktøy"] },
        status: { submittedBy: { name: "seed" } },
      },
      [`${serverPath}/generations/3`]: { spec: {}, status: { submittedBy: { name: "A123456" } } },
      [`${serverPath}/generations/2`]: { spec: {}, status: { approvedAt: T } },
      [`${serverPath}/history`]: {
        items: [
          { at: T, actor: { name: "A1" }, action: "revoked", generation: 8 },
          { at: T, actor: { name: "A1" }, action: "rolled_back", generation: 7 },
          { at: T, actor: { name: "A1" }, action: "approved_published", generation: 5 },
          { at: T, actor: { name: "A1" }, action: "approved_published", generation: 2 },
          { at: T, actor: { name: "A1" }, action: "draft_submitted", generation: 3 },
        ],
      },
    });
    render(await ServerPage(params("team-a", "docs")));
    const list = screen.getByRole("list", { name: "Versjoner" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows.map((row) => within(row).getByRole("heading").textContent)).toEqual([
      "Versjon 8 Avpublisert",
      "Versjon 7 Publisert tidligere",
      "Versjon 6 Venter på godkjenning",
      "Versjon 5 I bruk",
      "Versjon 4 Fra importen",
      "Versjon 3 Aldri publisert",
      "Versjon 2 Publisert tidligere",
      "Versjon 1 Ukjent status",
    ]);
    expect(rows[3]).toHaveTextContent("Godkjent og publisert");
    expect(within(list).getAllByRole("button", { name: "Bruk denne versjonen" })).toEqual([
      within(rows[6]).getByRole("button", { name: "Bruk denne versjonen" }),
    ]);
    const expandImport = within(rows[4]).getByRole("button", { expanded: false });
    fireEvent.click(expandImport);
    expect(expandImport).toHaveAttribute("aria-expanded", "true");
    expect(within(rows[4]).getByText("importert_verktøy")).toBeVisible();
  });

  it("never offers rollback to a revoked version, on a revoked server or outside the owner team", async () => {
    stub(versions([{ at: T, actor: { name: "A1" }, action: "revoked", generation: 1 }]));
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.queryByRole("button", { name: "Bruk denne versjonen" })).toBeNull();
    cleanup();
    stub({ ...versions(), [`${API}/namespaces/team-a/mcpservers/docs`]: server(true) });
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.queryByRole("button", { name: "Bruk denne versjonen" })).toBeNull();
    cleanup();
    stub({ ...versions(), [`${API}/whoami`]: { name: "B654321", teams: ["copilot"] } });
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.queryByRole("button", { name: "Bruk denne versjonen" })).toBeNull();
  });

  it("requests and lists the newest 50 generations plus the older published and pending versions", async () => {
    stub(versions([{ at: T, actor: { name: "A1" }, action: "draft_submitted", generation: 55 }]));
    render(await ServerPage(params("team-a", "docs")));
    const newest = Array.from({ length: 50 }, (_, i) => 55 - i);
    const requests = vi
      .mocked(fetch)
      .mock.calls.map(([url]) => String(url))
      .filter((url) => url.includes("/generations/"));
    expect(requests).toEqual([...newest, 2, 3].map((n) => `http://fc${serverPath}/generations/${n}`));
    expect(
      screen.getByText("Du kan lese innholdet i de 50 nyeste versjonene og i versjonen som er i bruk.")
    ).toBeVisible();
    const list = screen.getByRole("list", { name: "Versjoner" });
    const rows = within(list).getAllByRole("listitem");
    expect(rows.map((row) => row.querySelector("h3")?.textContent)).toEqual(
      Array.from({ length: 55 }, (_, i) => {
        const n = 55 - i;
        return `Versjon ${n} ${n === 3 ? "Venter på godkjenning" : n === 2 ? "I bruk" : n === 1 ? "Publisert tidligere" : "Ukjent status"}`;
      })
    );
    fireEvent.click(within(rows[0]).getByRole("button", { expanded: false }));
    expect(within(rows[0]).getByText("Vi fikk ikke hentet innholdet i denne versjonen.")).toBeVisible();
    fireEvent.click(within(rows[54]).getByRole("button", { expanded: false }));
    expect(within(rows[54]).getByText("Innholdet i eldre versjoner hentes ikke på denne siden.")).toBeVisible();
    // An older published version is still listed; its rollback dialog says the difference cannot be shown.
    expect(within(rows[54]).getByRole("button", { name: "Bruk denne versjonen" })).toBeVisible();
  });

  it("starts at metadata.generation when it is higher than the history and dedupes published and pending", async () => {
    const active = server();
    stub({ ...versions(), [serverPath]: { ...active, metadata: { ...active.metadata, generation: 5 } } });
    render(await ServerPage(params("team-a", "docs")));
    const requests = vi
      .mocked(fetch)
      .mock.calls.map(([url]) => String(url))
      .filter((url) => url.includes("/generations/"));
    expect(requests).toEqual([5, 4, 3, 2, 1].map((n) => `http://fc${serverPath}/generations/${n}`));
    expect(screen.getByRole("heading", { name: "Versjon 5 Ukjent status" })).toBeVisible();
    expect(screen.queryByText(/de 50 nyeste versjonene/)).not.toBeInTheDocument();
  });

  it("recognizes an approved snapshot as previously published with an empty history", async () => {
    stub({
      [`${serverPath}/history`]: { items: [] },
      [`${serverPath}/generations/1`]: { spec: {}, status: { submittedBy: { name: "A1" }, approvedAt: T } },
    });
    render(await ServerPage(params("team-a", "docs")));
    const row = screen.getByRole("heading", { name: "Versjon 1 Publisert tidligere" }).closest("li")!;
    // The snapshot's approval only labels it: a revocation may have left the history, so no rollback button.
    expect(within(row).queryByRole("button", { name: "Bruk denne versjonen" })).toBeNull();
  });

  it("shows an expired pending version as requiring resubmission", async () => {
    const active = server();
    stub({
      [serverPath]: {
        ...active,
        status: { ...active.status, pending: { ...active.status.pending, expiresAt: "2000-01-01T00:00:00Z" } },
      },
    });
    render(await ServerPage(params("team-a", "docs")));
    expect(screen.getByRole("heading", { name: "Versjon 3 Utløpt, må sendes inn på nytt" })).toBeVisible();
    expect(screen.queryByRole("heading", { name: "Versjon 3 Venter på godkjenning" })).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Versjon 3 er utløpt" })).toBeVisible();
    expect(screen.queryByRole("button", { name: /Godkjenn versjon/ })).toBeNull();
    expect(screen.queryByText(/Neste steg/)).toBeNull();
  });

  it("shows effective risk changes in the rollback diff when allowed tools are unchanged", async () => {
    const allowedTools = ["search", "constructor"];
    stub({
      ...versions(),
      [serverPath]: { ...server(), spec: { allowedTools, defaultRisk: "read" } },
      [`${serverPath}/generations/1`]: { spec: { allowedTools, toolRisk: { search: "propose" } }, status: {} },
    });
    render(await ServerPage(params("team-a", "docs")));
    await act(async () => fireEvent.click(screen.getByRole("button", { name: "Bruk denne versjonen" })));
    const dialog = within(screen.getByRole("dialog", { name: "Bruke versjon 1 igjen?" }));
    const diff = within(dialog.getByRole("table", { name: /Forskjellen mellom versjonen/ }));
    const row = diff.getByRole("rowheader", { name: "Risikonivå" }).closest("tr")!;
    expect(
      within(row)
        .getAllByRole("cell")
        .map((cell) => cell.textContent)
    ).toEqual(["search (Leser), constructor (Leser)", "search (Foreslår), constructor (Utfører)"]);
    const tools = diff.getByRole("rowheader", { name: "Verktøy" }).closest("tr")!;
    expect(within(tools).queryByText(/^[+−]/)).not.toBeInTheDocument();
  });

  it("shows the rollback diff and submits only the identifiers, generations and reason", async () => {
    stub({
      ...versions(),
      [serverPath]: {
        ...server(),
        spec: {
          dataCategory: "Intern",
          upstream: { app: "live-app", url: "https://live.example.com/mcp" },
          allowedTools: ["nytt_verktøy"],
          registry: {
            name: "nav/docs",
            version: "2.0.0",
            remotes: [{ type: "streamable-http", url: "https://registry.example.com/mcp" }],
          },
        },
      },
      [`${serverPath}/generations/1`]: {
        spec: {
          dataCategory: "Fortrolig",
          upstream: { app: "old-app", url: "https://old.example.com/mcp" },
          allowedTools: ["gammelt_verktøy"],
        },
        status: {},
      },
    });
    render(await ServerPage(params("team-a", "docs")));
    const before = vi.mocked(fetch).mock.calls.length;
    fireEvent.click(screen.getByRole("button", { name: "Bruk denne versjonen" }));
    const dialog = screen.getByRole("dialog", { name: "Bruke versjon 1 igjen?" });
    const diff = within(dialog).getByRole("table", { name: /Forskjellen mellom versjonen/ });
    expect(within(diff).getByText("+ gammelt_verktøy")).toBeInTheDocument();
    expect(within(diff).getByText("− nytt_verktøy")).toBeInTheDocument();
    for (const [label, current, target] of [
      ["Datakategori", "Interne data", "Fortrolige data"],
      ["App", "live-app", "old-app"],
      ["Adresse til appen", "https://live.example.com/mcp", "https://old.example.com/mcp"],
      ["Registeroppføring", "nav/docs", "Fjernet"],
      ["Versjon i registeret", "2.0.0", "Fjernet"],
      ["Adresser i registeret", "streamable-http https://registry.example.com/mcp", "Fjernet"],
    ]) {
      const row = within(diff).getByRole("rowheader", { name: label }).closest("tr")!;
      expect(
        within(row)
          .getAllByRole("cell")
          .map((cell) => cell.textContent)
      ).toEqual([current, target]);
    }
    fireEvent.change(within(dialog).getByRole("textbox", { name: /Begrunnelse/ }), { target: { value: "feil i v2" } });
    await act(async () => {
      fireEvent.click(within(dialog).getByRole("button", { name: "Bruk denne versjonen" }));
    });
    await vi.waitFor(() => expect(vi.mocked(fetch).mock.calls.length).toBe(before + 1));
    const sent = JSON.parse(String((vi.mocked(fetch).mock.calls.at(-1)![1] as RequestInit).body));
    expect(sent).toEqual({
      action: "rollback",
      namespace: "team-a",
      name: "docs",
      fromGeneration: "2",
      generation: "1",
      reason: "feil i v2",
    });
  });

  it.each([404, 503])("warns but allows rollback if the target generation returns %s", async (status) => {
    stub(versions(), { [`${serverPath}/generations/1`]: status });
    render(await ServerPage(params("team-a", "docs")));
    fireEvent.click(screen.getByRole("button", { name: "Bruk denne versjonen" }));
    const dialog = within(screen.getByRole("dialog", { name: "Bruke versjon 1 igjen?" }));
    expect(dialog.getByText("Vi kunne ikke vise forskjellen mellom versjonene.")).toBeVisible();
    expect(dialog.queryByRole("table")).not.toBeInTheDocument();
    expect(dialog.getByRole("button", { name: "Bruk denne versjonen" })).toBeEnabled();
  });

  it("renders without the badge when the badge call is slow, after the short timeout", async () => {
    const { BADGE_TIMEOUT_MS } = await import("./frame");
    const fast = vi.mocked(fetch).getMockImplementation()!;
    vi.stubGlobal(
      "fetch",
      vi.fn((url: string, init?: RequestInit) =>
        url.endsWith("/namespaces/team-a/mcpservers") ? new Promise<Response>(() => {}) : fast(url, init)
      )
    );
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const page = ServerPage(params("team-b", "saker"));
      await vi.advanceTimersByTimeAsync(BADGE_TIMEOUT_MS + 10);
      const { container } = render(await page);
      expect(container.querySelector('nav[aria-label="Fleet"] [aria-label$="venter"]')).toBeNull();
      expect(screen.getByRole("heading", { name: "Konsumenter" })).toBeInTheDocument();
    } finally {
      vi.useRealTimers();
    }
  });

  it("ignores a malformed team cookie for the badge, and still renders", async () => {
    cookieJar.set("fleet-team", "../Ikke gyldig/%2F");
    const { fleetApi } = await import("@/lib/fleet-control");
    const servers = vi.spyOn(fleetApi, "servers");
    const { container } = render(await ServerPage(params("team-b", "saker")));
    expect(servers.mock.calls.map((c) => c[0])).not.toContain("../Ikke gyldig/%2F");
    servers.mockRestore();
    expect(screen.getByRole("heading", { name: "Konsumenter" })).toBeInTheDocument();
    const urls = vi.mocked(fetch).mock.calls.map((c) => String(c[0]));
    expect(urls.some((u) => u.includes("Ikke") || u.includes(".."))).toBe(false);
    // The nav falls back to the person's own team.
    expect(container.querySelector('nav[aria-label="Fleet"]')).toHaveTextContent("team-a");
  });

  it("starts the badge request before the page's own fetches finish", async () => {
    cookieJar.set("fleet-team", "team-a");
    render(await ServerPage(params("team-a", "docs")));
    const urls = vi.mocked(fetch).mock.calls.map((c) => String(c[0]).replace("http://fc", ""));
    const badge = urls.indexOf(`${API}/namespaces/team-a/mcpservers`);
    expect(badge).toBeGreaterThanOrEqual(0);
    // whoami runs only after the MCP server itself has loaded; the badge request is already out.
    expect(badge).toBeLessThan(urls.indexOf(`${API}/whoami`));
    // Cookie team and page team are the same: one request, not two.
    expect(urls.filter((u) => u === `${API}/namespaces/team-a/mcpservers`)).toHaveLength(1);
  });

  it("clears the badge timeout once the badge call has settled", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      render(await ServerPage(params("team-b", "saker")));
      // Every request answered at once; no 2 s timer may be left behind.
      expect(vi.getTimerCount()).toBe(0);
    } finally {
      vi.useRealTimers();
    }
  });
});

describe("/fleet/godkjenning", () => {
  const page = async (team?: string) => render(await (await import("./godkjenning/page")).default(sp(team)));
  beforeEach(() => {
    nav.path = "/fleet/godkjenning";
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
    vi.stubEnv("NODE_ENV", "development");
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    cookieJar.clear();
    stub();
  });

  it("lists what waits on the team: the pending MCP server and the waiting agent profiles", async () => {
    await page("team-a");
    expect(screen.getByRole("heading", { name: "Til godkjenning", level: 1 })).toBeInTheDocument();
    expect(screen.getByText(/docs/)).toBeInTheDocument();
    expect(screen.getByText(/1 agentprofil venter/)).toBeInTheDocument();
    expect(screen.queryByText(/Ingenting venter/)).toBeNull();
  });

  it("says «Ingenting venter» when nothing waits", async () => {
    const quiet = server();
    delete (quiet.status as { pending?: unknown }).pending;
    stub({
      [`${API}/namespaces/team-a/mcpservers`]: { items: [quiet] },
      [`${API}/agentprofiles?awaitingApprovalBy=me`]: { items: [] },
    });
    await page("team-a");
    expect(screen.getByText("Ingenting venter på team-a nå.")).toBeInTheDocument();
  });

  it("tells a person with no team to join one in Nais", async () => {
    stub({ [`${API}/whoami`]: { name: "A123456", teams: [] } });
    await page();
    expect(screen.getByText("Du må være med i et team i Nais for å godkjenne endringer.")).toBeInTheDocument();
    expect(screen.queryByText(/Ingenting venter/)).toBeNull();
  });

  it("shows a problem alert when fleet-control fails", async () => {
    stub({}, { [`${API}/whoami`]: 503 });
    await page("team-a");
    expect(screen.getByRole("button", { name: "Prøv igjen" })).toBeInTheDocument();
    expect(screen.queryByText(/Ingenting venter/)).toBeNull();
  });

  describe("platform team (#3095)", () => {
    const other = (namespace: string, name: string, expiresAt?: string) => {
      const s = server();
      s.metadata = { ...s.metadata, namespace, name };
      Object.assign(s.status.pending, { submittedBy: { kind: "User", name: "B654321" }, expiresAt });
      return s;
    };
    const soon = new Date(Date.now() + 3.5 * 24 * 60 * 60 * 1000).toISOString();
    const platform = (extra: Record<string, unknown> = {}) =>
      stub({
        [`${API}/whoami`]: { name: "A123456", oid: "x", teams: ["copilot"] },
        [`${API}/mcpservers`]: { items: [other("team-a", "docs", soon), other("team-b", "saker")] },
        ...extra,
      });
    const owner = async (eier: string) =>
      render(
        await (await import("./godkjenning/page")).default({ searchParams: Promise.resolve({ team: "copilot", eier }) })
      );

    it("lists every team's pending version from the cross-namespace list, with a team filter", async () => {
      platform();
      await page("copilot");
      const list = screen.getByRole("list", { name: "MCP-servere til godkjenning" });
      expect(within(list).getByText("team-a")).toBeInTheDocument();
      expect(within(list).getByText("team-b")).toBeInTheDocument();
      expect(screen.getByRole("combobox", { name: "Vis team" })).toBeInTheDocument();
      const urls = vi.mocked(fetch).mock.calls.map((c) => String(c[0]));
      expect(urls).toContain(`http://fc${API}/mcpservers`);
      expect(urls.some((u) => u.includes("/namespaces/team-b/"))).toBe(false);
    });

    it("counts every team's pending versions in the side menu", async () => {
      platform();
      const { container } = await page("copilot");
      const [link] = within(container.querySelector('nav[aria-label="Fleet"]') as HTMLElement).getAllByRole("link", {
        name: /Til godkjenning/,
      });
      expect(link.textContent).toContain("2");
    });

    it("filters by owner team", async () => {
      platform();
      await owner("team-b");
      const list = screen.getByRole("list", { name: "MCP-servere til godkjenning" });
      expect(within(list).queryByText("team-a")).toBeNull();
      expect(within(list).getByText("saker")).toBeInTheDocument();
    });

    it("shows days left before the version expires", async () => {
      platform();
      await page("copilot");
      expect(screen.getByText(/Utløper om 4 dager/)).toBeInTheDocument();
    });

    it("approves inline against the server's own namespace", async () => {
      platform();
      await owner("team-b");
      fireEvent.click(screen.getByRole("button", { name: "Godkjenn" }));
      await vi.waitFor(() => {
        const call = vi.mocked(fetch).mock.calls.find((c) => c[0] === "/api/fleet");
        expect(JSON.parse(String(call![1]!.body))).toMatchObject({
          action: "approve",
          namespace: "team-b",
          name: "saker",
          generation: "3",
          contentHash: "h3",
        });
      });
    });

    it("says nothing waits when no team has a pending version", async () => {
      platform({ [`${API}/mcpservers`]: { items: [] }, [`${API}/agentprofiles?awaitingApprovalBy=me`]: { items: [] } });
      await page("copilot");
      expect(screen.getByText("Ingenting venter på godkjenning nå.")).toBeInTheDocument();
    });
  });

  it("shows others only their own teams, with no filter and no «Godkjenn»", async () => {
    await page("team-a");
    expect(screen.queryByRole("combobox", { name: "Vis team" })).toBeNull();
    expect(screen.queryByRole("button", { name: "Godkjenn" })).toBeNull();
    const urls = vi.mocked(fetch).mock.calls.map((c) => String(c[0]));
    expect(urls).not.toContain(`http://fc${API}/mcpservers`);
  });

  it("marks «Til godkjenning» as current in the side menu, and only it", async () => {
    const { container } = await page("team-a");
    const current = [...container.querySelectorAll('nav[aria-label="Fleet"] [aria-current="page"]')];
    expect(current.length).toBeGreaterThan(0);
    for (const e of current) expect(e.textContent).toContain("Til godkjenning");
  });
});

describe("ServerInbox avatars", () => {
  const by = (who: string) => {
    const s = server() as unknown as MCPServer;
    s.status.pending!.submittedBy = { name: who };
    return s;
  };
  it("shows up to three initials from the signed-in person's name, never the NAVident letter", () => {
    const { container } = render(
      <ServerInbox servers={[by("Z990001")]} me="Z990001" myName="Hans Kristian Flaatten" />
    );
    expect(screen.getByText(/^Sendt inn av Hans Kristian Flaatten \(deg\) for \d+ dager siden$/)).toBeInTheDocument();
    expect(container.textContent).toContain("HKF");
  });
  it("shows «Godkjenn» on an approver's own version, not on a non-approver's", () => {
    render(<ServerInbox servers={[by("Z990001")]} me="Z990001" approver />);
    expect(screen.getByRole("button", { name: "Godkjenn" })).toBeInTheDocument();
    expect(screen.getByText("Hvem kan godkjenne:")).toBeInTheDocument();
    cleanup();
    render(<ServerInbox servers={[by("Z990001")]} me="Z990001" />);
    expect(screen.queryByRole("button", { name: "Godkjenn" })).toBeNull();
    expect(screen.getByText("Venter på:")).toBeInTheDocument();
  });
  it("shows a person icon for someone else when fleet-control has no name, only the NAVident", () => {
    const { container } = render(
      <ServerInbox servers={[by("F123456")]} me="Z990001" myName="Hans Kristian Flaatten" />
    );
    expect(screen.getByText(/^Sendt inn av F123456 for \d+ dager siden$/)).toBeInTheDocument();
    const avatar = container.querySelector("[aria-hidden]")!;
    expect(avatar.querySelector("svg")).not.toBeNull();
    expect(avatar.textContent).toBe("");
  });
  it("shows someone else's name and initials when fleet-control has it, the NAVident otherwise", () => {
    const s = by("F123456");
    s.status.pending!.submittedBy = { name: "F123456", displayName: "Ola Testmann" };
    const { container } = render(<ServerInbox servers={[s]} me="Z990001" />);
    expect(screen.getByText(/^Sendt inn av Ola Testmann for \d+ dager siden$/)).toBeInTheDocument();
    expect(container.textContent).not.toContain("F123456");
    expect(container.querySelector("[aria-hidden]")!.textContent).toBe("OT");
  });
  it("shows the history actor's name, falling back to the NAVident", () => {
    const at = new Date().toISOString();
    render(
      <Historikk
        events={[
          { at, action: "draft_submitted", actor: { kind: "User", name: "F123456", displayName: "Ola Testmann" } },
          { at, action: "approved_published", actor: { kind: "User", name: "G654321" } },
        ]}
      />
    );
    expect(screen.getByText("Ola Testmann")).toBeInTheDocument();
    expect(screen.queryByText("F123456")).toBeNull();
    expect(screen.getByText("G654321")).toBeInTheDocument();
  });
  const initials = (myName?: string) =>
    render(<ServerInbox servers={[by("Z990001")]} me="Z990001" myName={myName} />).container.querySelector(
      "[aria-hidden]"
    )!;
  it("shows one initial for a one-word name", () => {
    expect(initials("Madonna").textContent).toBe("M");
  });
  it("upper-cases æøå initials", () => {
    expect(initials("åse østby ærlig").textContent).toBe("ÅØÆ");
  });
  it("shows a person icon, not an empty circle, when the name is empty or missing", () => {
    for (const name of ["", "   ", undefined]) {
      const avatar = initials(name);
      expect(avatar.textContent).toBe("");
      expect(avatar.querySelector("svg")).not.toBeNull();
      cleanup();
    }
  });
  it("writes «deg» alone without a name, and «Navn (deg)» on the server page with one", async () => {
    const own = server();
    Object.assign(own.status.pending, { submittedBy: { kind: "User", name: "A123456" } });
    const { ServerDetail } = await import("./server-detail");
    const detail = (myName?: string) =>
      render(<ServerDetail server={own as unknown as MCPServer} events={[]} me="A123456" myName={myName} owner />);
    detail("Kari Nordmann");
    expect(screen.getByText("Kari Nordmann (deg)")).toBeInTheDocument();
    cleanup();
    detail(undefined);
    expect(screen.getByText("deg")).toBeInTheDocument();
    expect(screen.queryByText(/\(deg\)/)).toBeNull();
  });
});

describe("/fleet/admin", () => {
  const page = async () => render(await (await import("./admin/page")).default());
  const ours = () => {
    const p = profile({ granted: false, contentHash: "c1" });
    const r = { ...ref, namespace: "copilot", name: "tools" };
    p.metadata = { namespace: "team-c", name: "helper" };
    p.status.grants = p.status.grants.map((g) => ({ ...g, serverRef: r }));
    return p;
  };
  const platformRoutes = (extra: Record<string, unknown> = {}) => ({
    [`${API}/whoami`]: { name: "A123456", oid: "x", teams: ["copilot"] },
    [`${API}/mcpservers?all=true`]: { items: [server()] },
    [`${API}/agentprofiles?awaitingApprovalBy=me`]: {
      items: [ours(), profile({ granted: false, contentHash: "c2" })],
    },
    ...extra,
  });
  const platform = (extra: Record<string, unknown> = {}) => stub(platformRoutes(extra));
  const stubCluster = (
    cluster: "prod-gcp" | "dev-gcp",
    overrides: Record<string, unknown> = {},
    status: Record<string, number> = {}
  ) => {
    vi.stubEnv("NAIS_CLUSTER_NAME", cluster);
    vi.stubEnv("FLEET_CONTROL_URL", "http://fleet-control");
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "http://texas/exchange");
    const all = { ...routes, ...overrides };
    vi.stubGlobal(
      "fetch",
      vi.fn(async (url: string) => {
        if (url === "http://texas/exchange") return new Response(JSON.stringify({ access_token: "obo" }));
        const path = url.replace("http://fleet-control", "");
        if (status[path]) return new Response("{}", { status: status[path] });
        return path in all ? new Response(JSON.stringify(all[path])) : new Response("{}", { status: 404 });
      })
    );
  };
  beforeEach(() => {
    nav.path = "/fleet/admin";
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
    vi.mocked(fleetDevWhoami).mockClear();
    vi.mocked(notFound).mockClear();
    vi.mocked(redirect).mockClear();
    vi.stubEnv("NODE_ENV", "development");
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    cookieJar.clear();
    stub();
  });

  // A server component may hand a client component only serialisable props; a function crashes the page in prod.
  it("passes no function props to client components", async () => {
    platform();
    const tree = await (await import("./admin/page")).default();
    const fns: string[] = [];
    const walk = (node: unknown): void => {
      if (Array.isArray(node)) return node.forEach(walk);
      if (!node || typeof node !== "object" || !("props" in node)) return;
      const el = node as { type: unknown; props: Record<string, unknown> };
      if (typeof el.type === "function" && el.type.name === "PendingInbox")
        for (const [k, v] of Object.entries(el.props)) if (typeof v === "function") fns.push(k);
      walk(el.props.children);
    };
    walk(tree);
    expect(fns).toEqual([]);
  });

  it("is 404 for anyone outside team copilot, before any list is fetched", async () => {
    await expect(page()).rejects.toThrow("NEXT_NOT_FOUND");
    const urls = vi.mocked(fetch).mock.calls.map((c) => String(c[0]));
    expect(urls.some((u) => u.includes(`${API}/mcpservers`) || u.includes("awaitingApprovalBy"))).toBe(false);
  });

  it("offers «Gi tilgang» only on team copilot's own MCP servers; others link to the profile", async () => {
    platform();
    await page();
    expect(screen.getByRole("heading", { name: "Oversikt for team copilot", level: 1 })).toBeInTheDocument();
    expect(screen.getByText(/1 MCP-server venter på godkjenning/)).toBeInTheDocument();
    expect(screen.getAllByRole("button", { name: "Gi tilgang til tools" }).length).toBeGreaterThan(0);
    expect(screen.queryByRole("button", { name: "Gi tilgang til docs" })).toBeNull();
    expect(screen.getByRole("link", { name: "aksel/studio" })).toHaveAttribute("href", "/fleet/agenter/aksel/studio");
  });

  it("says nothing waits when nothing does", async () => {
    platform({
      [`${API}/mcpservers?all=true`]: { items: [] },
      [`${API}/agentprofiles?awaitingApprovalBy=me`]: { items: [] },
    });
    await page();
    expect(screen.getByText("Ingenting venter på team copilot nå.")).toBeInTheDocument();
  });

  it("shows a problem alert when fleet-control fails", async () => {
    stub({}, { [`${API}/whoami`]: 503 });
    await page();
    expect(screen.getByRole("button", { name: "Prøv igjen" })).toBeInTheDocument();
  });

  it("links to the page from the side menu for team copilot only", async () => {
    platform({ [`${API}/mcpservers`]: { items: [server()] } });
    nav.path = "/fleet/godkjenning";
    const { container } = render(await (await import("./godkjenning/page")).default(sp("copilot")));
    const menu = within(container.querySelector('nav[aria-label="Fleet"]') as HTMLElement);
    expect(menu.getAllByRole("link", { name: "Oversikt for team copilot" })[0]).toHaveAttribute("href", "/fleet/admin");
    cleanup();
    stub();
    const other = render(await (await import("./godkjenning/page")).default(sp("team-a")));
    const otherMenu = within(other.container.querySelector('nav[aria-label="Fleet"]') as HTMLElement);
    expect(otherMenu.queryByRole("link", { name: "Oversikt for team copilot" })).toBeNull();
  });

  it("does not run the dev probe for non-members of team copilot", async () => {
    // The admin lists succeed, so only the membership check can stop the page before the probe.
    stubCluster("prod-gcp", {
      ...platformRoutes(),
      [`${API}/whoami`]: { name: "B123456", oid: "x", teams: ["team-a"] },
    });
    vi.stubEnv("FLEET_DEV_PROBE", "true");
    await expect(page()).rejects.toThrow("NEXT_NOT_FOUND");
    expect(fleetDevWhoami).not.toHaveBeenCalled();
  });

  it("does not run the dev probe when whoami fails with 503", async () => {
    stubCluster("prod-gcp", {}, { [`${API}/whoami`]: 503 });
    vi.stubEnv("FLEET_DEV_PROBE", "true");
    await page();
    expect(screen.getByRole("button", { name: "Prøv igjen" })).toBeInTheDocument();
    expect(fleetDevWhoami).not.toHaveBeenCalled();
  });

  it("shows the dev probe section when the probe succeeds for a team copilot member", async () => {
    stubCluster("prod-gcp", platformRoutes());
    vi.stubEnv("FLEET_DEV_PROBE", "true");
    vi.mocked(fleetDevWhoami).mockResolvedValueOnce({ state: "ok", status: 200, ident: "A123456", teams: 2 });
    await page();
    expect(fleetDevWhoami).toHaveBeenCalledOnce();
    expect(screen.getByRole("heading", { name: "Diagnose: dev-fleet-control" })).toBeInTheDocument();
    expect(screen.getByText("Dev svarte 200. Identitet: A123456, 2 team.")).toBeInTheDocument();
  });

  it("shows the dev probe 401 status without navigating", async () => {
    stubCluster("prod-gcp", platformRoutes());
    vi.stubEnv("FLEET_DEV_PROBE", "true");
    vi.mocked(fleetDevWhoami).mockResolvedValueOnce({ state: "unavailable", status: 401 });
    await page();
    expect(fleetDevWhoami).toHaveBeenCalledOnce();
    expect(screen.getByRole("heading", { name: "Diagnose: dev-fleet-control" })).toBeInTheDocument();
    expect(screen.getByText("Dev svarte ikke (401).")).toBeInTheDocument();
    expect(redirect).not.toHaveBeenCalled();
    expect(notFound).not.toHaveBeenCalled();
  });

  it.each([
    ["prod-gcp" as const, undefined],
    ["dev-gcp" as const, "true"],
  ])(
    "hides the dev probe section and skips the probe when cluster=%s and FLEET_DEV_PROBE=%j",
    async (cluster, flag) => {
      stubCluster(cluster, platformRoutes());
      vi.stubEnv("FLEET_DEV_PROBE", flag);
      await page();
      expect(screen.queryByRole("heading", { name: "Diagnose: dev-fleet-control" })).toBeNull();
      expect(fleetDevWhoami).not.toHaveBeenCalled();
    }
  );
});
