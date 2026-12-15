import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { vi } from "vitest";
import type { MCPServer } from "@/lib/fleet-control";

const router = { push: vi.fn(), refresh: vi.fn(), replace: vi.fn() };
vi.mock("next/navigation", () => ({ useRouter: () => router }));
vi.mock("@/lib/auth", () => ({ getUser: async () => ({ name: "Test" }), getUserToken: async () => "test-token" }));

import { POST } from "@/app/api/fleet/route";
import { EditServer } from "./server-edit";

// Fake values only: the repo is public.
const spec = {
  dataCategory: "Intern",
  upstream: { app: "docs-mcp", url: "http://docs-mcp.team-a/mcp" },
  allowedTools: ["search", "save"],
  tools: [{ name: "search", description: "Søker i dokumentene." }],
  defaultRisk: "read",
  toolRisk: { save: "write" },
  rosRef: "https://ros.example/1",
};
const server = {
  metadata: { namespace: "team-a", name: "docs", resourceVersion: "7" },
  spec,
  status: { publishedGeneration: 2 },
} as unknown as MCPServer;
const props = { server, published: spec, apps: null, requireRos: true, discoveryEnabled: true };
const reply = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });
const changes = () => screen.queryByRole("list", { name: "Endringer mot den publiserte versjonen" });

describe("EditServer and the shared fields", () => {
  let fetch: ReturnType<typeof vi.fn>;
  beforeEach(() => {
    fetch = vi.fn();
    vi.stubGlobal("fetch", fetch);
    router.push.mockClear();
  });
  afterEach(() => vi.unstubAllEnvs());

  it("shows team and name read-only, and pre-fills the table from the stored spec", () => {
    render(<EditServer {...props} />);
    expect(screen.getByLabelText("Team")).toHaveAttribute("readonly");
    expect(screen.getByText(/kan ikke endres/)).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "Tillat search" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Tillat save" })).toBeChecked();
    expect(screen.getByText("Søker i dokumentene.")).toBeInTheDocument();
    expect(screen.getByRole("combobox", { name: "Hva gjør search?" })).toHaveValue("read");
    expect(screen.getByRole("combobox", { name: "Hva gjør save?" })).toHaveValue("write");
    expect(screen.queryByRole("textbox", { name: /^Verktøy/ })).toBeNull();
    expect(changes()).toBeNull();
    expect(screen.getByRole("button", { name: "Publiser endringen" })).toBeDisabled();
  });

  it("preserves explicit table roles in the tool cards", () => {
    render(<EditServer {...props} />);
    const table = screen.getByRole("table", { name: /Verktøy konsumentene får bruke/ });
    expect(table).toHaveAttribute("role", "table");
    const [head, body] = within(table).getAllByRole("rowgroup");
    for (const group of [head, body]) {
      expect(group).toHaveAttribute("role", "rowgroup");
      for (const row of within(group).getAllByRole("row")) {
        expect(row).toHaveAttribute("role", "row");
        const role = group === head ? "columnheader" : "cell";
        for (const cell of within(row).getAllByRole(role)) expect(cell).toHaveAttribute("role", role);
      }
    }
  });

  it("edits a registry-only entry without app, internal address or tools", async () => {
    const registry = {
      name: "no.nav.team-a/docs",
      description: "Designkontekst.",
      version: "2.0.0",
      tags: [],
      remotes: [{ type: "sse", url: "https://mcp.figma.com/mcp" }],
    };
    const published = { dataCategory: "Intern", rosRef: "held-ros", registry };
    render(<EditServer {...props} server={{ ...server, spec: published }} published={published} />);

    expect(screen.getByText(/^Denne MCP-serveren har ingen URL/)).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "App og URL" })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Verktøy og risiko" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Hent verktøy" })).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Hva endres" })).toBeInTheDocument();
    const addresses = screen.getByRole("textbox", { name: "URL-er" });
    expect(addresses).toHaveValue("https://mcp.figma.com/mcp");
    expect(addresses).toHaveAccessibleDescription("Én https-URL per linje.");
    expect(screen.getByRole("textbox", { name: "Navn i registeret" })).toBeRequired();
    expect(screen.getByRole("button", { name: "Publiser endringen" })).toBeDisabled();

    fireEvent.change(addresses, { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: "Send til godkjenning" }));
    expect(addresses).toHaveAccessibleDescription(/Skriv minst én URL/);
    expect(fetch).not.toHaveBeenCalled();
    fireEvent.change(addresses, { target: { value: "https://mcp.figma.com/mcp" } });
    fireEvent.change(screen.getByRole("textbox", { name: "Kort beskrivelse" }), { target: { value: "Ny tekst." } });
    fetch.mockResolvedValueOnce(reply({ href: "/fleet/mcp-servere/team-a/docs?sendt=1" }));
    fireEvent.click(screen.getByRole("button", { name: "Publiser endringen" }));
    await waitFor(() => expect(router.push).toHaveBeenCalledWith("/fleet/mcp-servere/team-a/docs?sendt=1"));
    expect(JSON.parse(fetch.mock.calls[0][1].body).spec).toEqual({
      dataCategory: "Intern",
      rosRef: "held-ros",
      registry: {
        name: registry.name,
        description: "Ny tekst.",
        remotes: [{ type: "streamable-http", url: "https://mcp.figma.com/mcp" }],
      },
    });
  });

  it("submits text changes for a registry entry without addresses", async () => {
    const published = { dataCategory: "Intern", registry: { name: "no.nav.team-a/docs", description: "Gammel." } };
    render(<EditServer {...props} server={{ ...server, spec: published }} published={published} />);
    expect(screen.getByRole("textbox", { name: "URL-er" })).not.toBeRequired();
    expect(screen.getByRole("button", { name: "Publiser endringen" })).toBeDisabled();
    fireEvent.change(screen.getByRole("textbox", { name: "Kort beskrivelse" }), { target: { value: "Ny tekst." } });
    fetch.mockResolvedValueOnce(reply({ href: "/fleet/mcp-servere/team-a/docs?sendt=1" }));
    fireEvent.click(screen.getByRole("button", { name: "Publiser endringen" }));
    await waitFor(() => expect(router.push).toHaveBeenCalled());
    expect(JSON.parse(fetch.mock.calls[0][1].body).spec.registry.remotes).toEqual([]);
  });

  it("marks a registry name with a different suffix as invalid in the form", () => {
    const published = { dataCategory: "Intern", registry: { name: "no.nav.team-a/docs", description: "Dokumenter." } };
    render(<EditServer {...props} server={{ ...server, spec: published }} published={published} />);
    const name = screen.getByRole("textbox", { name: "Navn i registeret" });
    fireEvent.change(name, { target: { value: "no.nav.team-a/other" } });
    fireEvent.click(screen.getByRole("button", { name: "Send til godkjenning" }));
    expect(name).toHaveAccessibleDescription(/navnet etter skråstreken må være docs/i);
    expect(fetch).not.toHaveBeenCalled();
  });

  it("sends reordered addresses for approval and preserves the held remote objects in the PUT", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    vi.stubEnv("NAIS_CLUSTER_NAME", undefined);
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", undefined);
    const primary = { type: "sse", url: "https://first.example/mcp", headers: [{ name: "X-Test" }] };
    const secondary = { type: "streamable-http", url: "https://second.example/mcp" };
    const published = {
      dataCategory: "Intern",
      registry: {
        name: "no.nav.team-a/docs",
        description: "Dokumenter.",
        version: "2.0.0",
        remotes: [primary, secondary],
      },
    };
    const held = { ...server, spec: published };
    fetch.mockImplementation(async (url: string, init?: RequestInit) => {
      if (url === "/api/fleet") {
        return POST({
          headers: new Headers({ origin: "https://my.nav.no", host: "my.nav.no" }),
          json: async () => JSON.parse(String(init?.body)),
        } as unknown as Request);
      }
      return reply(init?.method === "PUT" ? {} : held);
    });
    render(<EditServer {...props} server={held} published={published} />);
    expect(screen.getByRole("button", { name: "Publiser endringen" })).toBeDisabled();
    fireEvent.change(screen.getByRole("textbox", { name: "URL-er" }), {
      target: { value: `${secondary.url}\n${primary.url}` },
    });
    expect(changes()).toHaveTextContent(/Oppføringen i MCP-registeret.*Må godkjennes av team copilot/);
    const send = screen.getByRole("button", { name: "Send til godkjenning" });
    expect(send).toBeEnabled();
    await act(async () => {
      fireEvent.click(send);
      const response = await fetch.mock.results[0].value;
      expect(response.status).toBe(200);
    });
    expect(router.push).toHaveBeenCalledWith("/fleet/mcp-servere/team-a/docs?sendt=1");
    const [url, put] = fetch.mock.calls.find(([, init]) => init?.method === "PUT")!;
    expect(url).toBe("http://fc/apis/fleet.nav.no/v1alpha1/namespaces/team-a/mcpservers/docs");
    expect(JSON.parse(put.body).spec.registry.remotes).toEqual([secondary, primary]);
  });

  it("edits the registry entry: tags need team copilot, description does not, and dev says it is not in the registry", () => {
    const reg = {
      name: "no.nav.team-a/docs",
      description: "Dokumenter.",
      tags: ["a"],
      remotes: [{ type: "streamable-http", url: "https://fleet-gateway.{{domain_internal}}/mcp/team-a/docs" }],
    };
    const withReg = { ...spec, registry: reg };
    const p = { ...props, server: { ...server, spec: withReg } as unknown as MCPServer, published: withReg };
    const { unmount } = render(<EditServer {...p} />);
    expect(screen.getByLabelText("Navn i registeret")).toHaveValue("no.nav.team-a/docs");
    expect(screen.queryByText(/Dev-miljøet er bare for testing/)).toBeNull();
    fireEvent.change(screen.getByLabelText("Kort beskrivelse"), { target: { value: "Nye dokumenter." } });
    expect(screen.queryByText(/Må godkjennes av team copilot/)).toBeNull();
    expect(screen.getByRole("button", { name: "Publiser endringen" })).toBeEnabled();
    fireEvent.change(screen.getByLabelText(/^Tagger/), { target: { value: "a, b" } });
    expect(screen.getByRole("button", { name: "Send til godkjenning" })).toBeEnabled();
    unmount();
    render(<EditServer {...p} requireRos={false} />);
    expect(screen.getByText(/Dev-miljøet er bare for testing/)).toBeInTheDocument();
  });

  it("«Hent verktøy» keeps allowed tools and unticks only new tools that can change something", async () => {
    fetch.mockResolvedValueOnce(
      reply({
        tools: [
          { name: "save", suggestedRisk: "write", destructive: true },
          { name: "find", description: "Finner.", suggestedRisk: "read", destructive: false },
          { name: "send", suggestedRisk: "write", destructive: false },
        ],
      })
    );
    render(<EditServer {...props} />);
    fireEvent.click(screen.getByRole("button", { name: "Hent verktøy" }));
    expect(await screen.findByText(/Fant 3 verktøy/)).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: "Tillat save" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Tillat search" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Tillat find" })).toBeChecked();
    expect(screen.getByRole("checkbox", { name: "Tillat send" })).not.toBeChecked();
    expect(screen.getByRole("combobox", { name: "Hva gjør send?" })).toHaveValue("write");
    // find is new and allowed: more access, so team copilot approves.
    expect(within(changes()!).getByText("Nytt verktøy: find (Leser)")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Send til godkjenning" })).toBeEnabled();
  });

  it("adds a tool by hand with validation and dedupe", () => {
    render(<EditServer {...props} />);
    const add = (v: string) => {
      fireEvent.change(screen.getByLabelText("Legg til verktøy"), { target: { value: v } });
      fireEvent.click(screen.getByRole("button", { name: "Legg til" }));
    };
    add("ikke gyldig");
    expect(screen.getByText(/Verktøynavn kan bare ha/)).toBeInTheDocument();
    add("search");
    expect(screen.getByText("search står allerede i lista.")).toBeInTheDocument();
    add("ny");
    expect(screen.getByRole("checkbox", { name: "Tillat ny" })).toBeChecked();
  });

  it("removing a tool publishes at once; the ROS stays required in prod while a tool is Utfører", async () => {
    render(<EditServer {...props} />);
    fireEvent.click(screen.getByRole("checkbox", { name: "Tillat search" }));
    expect(within(changes()!).getByText("Fjernet verktøy: search")).toBeInTheDocument();
    expect(screen.queryByText("Må godkjennes av team copilot")).toBeNull();
    expect(screen.getByRole("button", { name: "Publiser endringen" })).toBeEnabled();
    fireEvent.change(screen.getByLabelText("Lenke til ROS"), { target: { value: "" } });
    expect(screen.getByText("Må godkjennes av team copilot")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Send til godkjenning" }));
    expect(screen.getByText(/krever en ROS i prod. Lim inn/)).toBeInTheDocument();
    expect(fetch).not.toHaveBeenCalled();
  });

  it("submits the whole spec with the resourceVersion and opens the receipt", async () => {
    render(<EditServer {...props} />);
    fireEvent.click(screen.getByRole("checkbox", { name: "Tillat search" }));
    fetch.mockResolvedValueOnce(reply({ href: "/fleet/mcp-servere/team-a/docs?sendt=1" }));
    fireEvent.click(screen.getByRole("button", { name: "Publiser endringen" }));
    await waitFor(() => expect(router.push).toHaveBeenCalledWith("/fleet/mcp-servere/team-a/docs?sendt=1"));
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({
      action: "edit",
      namespace: "team-a",
      name: "docs",
      resourceVersion: "7",
      spec: {
        dataCategory: "Intern",
        upstream: spec.upstream,
        allowedTools: ["save"],
        defaultRisk: "read",
        toolRisk: { save: "write" },
        consumerAccess: "ApproveAll",
        rosRef: "https://ros.example/1",
        // null: no entry in the form, so an entry held by fleet-control is removed (explicit, never by omission).
        registry: null,
      },
    });
  });

  it("sends one request for a double click", async () => {
    render(<EditServer {...props} />);
    fireEvent.click(screen.getByRole("checkbox", { name: "Tillat search" }));
    fetch.mockReturnValue(new Promise(() => {}));
    const button = screen.getByRole("button", { name: "Publiser endringen" });
    // Both clicks in one act: the second comes before React re-renders the busy button.
    act(() => {
      button.click();
      button.click();
    });
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(1));
    await new Promise((r) => setTimeout(r, 0));
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it("raising the data category needs approval", () => {
    render(<EditServer {...props} />);
    fireEvent.click(screen.getByRole("radio", { name: "Fortrolige data" }));
    expect(within(changes()!).getByText("Datakategori: Interne data til Fortrolige data")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Send til godkjenning" })).toBeEnabled();
  });
});

describe("consumer access level (F183)", () => {
  let fetch: ReturnType<typeof vi.fn>;
  beforeEach(() => {
    fetch = vi.fn();
    vi.stubGlobal("fetch", fetch);
    router.push.mockClear();
  });
  afterEach(() => vi.unstubAllEnvs());

  it("starts at «Godkjenn alle» and explains each level", () => {
    render(<EditServer {...props} />);
    expect(screen.getByRole("radio", { name: "Godkjenn alle" })).toBeChecked();
    expect(screen.getByRole("radio", { name: "Åpen" })).toHaveAccessibleDescription(/uten at dere godkjenner/);
    expect(screen.getByRole("radio", { name: "Godkjenn skriving" })).toHaveAccessibleDescription(
      /risikonivået «Leser»/
    );
  });

  it("disables «Åpen» with the reason when the data is Fortrolig", () => {
    render(<EditServer {...props} />);
    expect(screen.getByRole("radio", { name: "Åpen" })).toBeEnabled();
    fireEvent.click(screen.getByRole("radio", { name: "Fortrolige data" }));
    const open = screen.getByRole("radio", { name: "Åpen" });
    expect(open).toBeDisabled();
    expect(open).toHaveAccessibleDescription(/Bare servere med åpne eller interne data/);
  });

  it("refuses a held «Åpen» once the data turns Fortrolig, before anything is sent", () => {
    const open = { ...spec, consumerAccess: "Open" };
    render(<EditServer {...props} server={{ ...server, spec: open }} published={open} />);
    fireEvent.click(screen.getByRole("radio", { name: "Fortrolige data" }));
    fireEvent.click(screen.getByRole("button", { name: "Send til godkjenning" }));
    expect(screen.getAllByText(/Bare servere med åpne eller interne data/).length).toBeGreaterThan(0);
    expect(fetch).not.toHaveBeenCalled();
  });

  it("a looser level waits for team copilot, a stricter one publishes at once", () => {
    render(<EditServer {...props} />);
    fireEvent.click(screen.getByRole("radio", { name: "Åpen" }));
    expect(changes()).toHaveTextContent(
      /Tilgang for andre team: Godkjenn alle til Åpen.*Må godkjennes av team copilot/
    );
    const open = { ...spec, consumerAccess: "Open" };
    render(<EditServer {...props} server={{ ...server, spec: open }} published={open} />);
    fireEvent.click(screen.getAllByRole("radio", { name: "Godkjenn skriving" })[1]);
    expect(screen.getAllByRole("list", { name: "Endringer mot den publiserte versjonen" })[1]).toHaveTextContent(
      /Åpen til Godkjenn skriving.*Publiseres med en gang/
    );
  });

  it("keeps the level through the BFF to fleet-control", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    vi.stubEnv("NAIS_CLUSTER_NAME", undefined);
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", undefined);
    const open = { ...spec, consumerAccess: "Open" };
    const held = { ...server, spec: open };
    fetch.mockImplementation(async (url: string, init?: RequestInit) =>
      url === "/api/fleet"
        ? POST({
            headers: new Headers({ origin: "https://my.nav.no", host: "my.nav.no" }),
            json: async () => JSON.parse(String(init?.body)),
          } as unknown as Request)
        : reply(init?.method === "PUT" ? {} : held)
    );
    render(<EditServer {...props} server={held} published={open} />);
    fireEvent.click(screen.getByRole("checkbox", { name: "Tillat search" }));
    await act(async () => {
      fireEvent.click(screen.getByRole("button", { name: "Publiser endringen" }));
      await fetch.mock.results[0].value;
    });
    const [, put] = fetch.mock.calls.find(([, init]) => init?.method === "PUT")!;
    // Dropping it would narrow the server to «Godkjenn alle» on every unrelated edit.
    expect(JSON.parse(put.body).spec.consumerAccess).toBe("Open");
  });

  it("keeps the held level for an older form without the field, and sends «Godkjenn alle» as unset", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    vi.stubEnv("NAIS_CLUSTER_NAME", undefined);
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", undefined);
    const open = { ...spec, consumerAccess: "Open" };
    fetch.mockImplementation(async (_url: string, init?: RequestInit) =>
      reply(init?.method === "PUT" ? {} : { ...server, spec: open })
    );
    const post = (s: object) =>
      POST({
        headers: new Headers({ origin: "https://my.nav.no", host: "my.nav.no" }),
        json: async () => ({ action: "edit", namespace: "team-a", name: "docs", resourceVersion: "7", spec: s }),
      } as unknown as Request);
    const sent = () => JSON.parse(fetch.mock.calls.findLast(([, init]) => init?.method === "PUT")![1].body).spec;
    expect((await post(spec)).status).toBe(200);
    expect(sent().consumerAccess).toBe("Open");
    expect((await post({ ...spec, consumerAccess: "ApproveAll" })).status).toBe(200);
    expect(sent()).not.toHaveProperty("consumerAccess");
    expect((await post({ ...spec, consumerAccess: "Everyone" })).status).toBe(400);
  });
});

describe("one save path for server edits (PRD 1)", () => {
  it("the edit page only posts to the BFF, and the v1 detail route takes no PUT", async () => {
    const source = readFileSync(join(__dirname, "server-edit.tsx"), "utf8");
    expect(source.match(/fetch\(/g)).toHaveLength(1);
    expect(source).toContain('fetch("/api/fleet", {');
    expect(source).not.toContain("/api/fleet/v1");
    const detail = await import("@/app/api/fleet/v1/mcpservers/[team]/[name]/route");
    expect(Object.keys(detail)).toEqual(["GET"]);
  });

  it("an external name says every change may wait for team copilot", () => {
    const vendor = { dataCategory: "Intern", rosRef: "r", registry: { name: "com.example/docs", description: "d" } };
    const ext = { ...server, spec: vendor } as unknown as MCPServer;
    render(<EditServer {...props} server={ext} published={vendor} />);
    fireEvent.change(screen.getByLabelText("Kort beskrivelse"), { target: { value: "Ny." } });
    expect(screen.getByText(/utenfor prefikset til team-a/)).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Send til godkjenning" })).toBeInTheDocument();
  });
});
