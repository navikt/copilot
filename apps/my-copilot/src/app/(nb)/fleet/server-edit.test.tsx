import { act, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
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

    expect(screen.getByText(/^Denne MCP-serveren har ingen rute/)).toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "App og adresse" })).not.toBeInTheDocument();
    expect(screen.queryByRole("heading", { name: "Verktøy og risiko" })).not.toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "Hent verktøy" })).not.toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Hva endres" })).toBeInTheDocument();
    const addresses = screen.getByRole("textbox", { name: "Adresser" });
    expect(addresses).toHaveValue("https://mcp.figma.com/mcp");
    expect(addresses).toHaveAccessibleDescription("Én https-adresse per linje.");
    expect(screen.getByRole("textbox", { name: "Navn i registeret" })).toBeRequired();
    expect(screen.getByRole("button", { name: "Publiser endringen" })).toBeDisabled();

    fireEvent.change(addresses, { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: "Send til godkjenning" }));
    expect(addresses).toHaveAccessibleDescription(/Skriv minst én adresse/);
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
    expect(screen.getByRole("textbox", { name: "Adresser" })).not.toBeRequired();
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
    fireEvent.change(screen.getByRole("textbox", { name: "Adresser" }), {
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
        rosRef: "https://ros.example/1",
        // null: no entry in the form, so an entry held by fleet-control is removed (explicit, never by omission).
        registry: null,
      },
    });
  });

  it("raising the data category needs approval", () => {
    render(<EditServer {...props} />);
    fireEvent.click(screen.getByRole("radio", { name: "Fortrolige data" }));
    expect(within(changes()!).getByText("Datakategori: Interne data til Fortrolige data")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Send til godkjenning" })).toBeEnabled();
  });
});

describe("EditServer in an environment (/api/fleet/v1)", () => {
  const v1 = { ...props, environment: "dev-gcp", precondition: "handle.1" };
  const url = "/api/fleet/v1/mcpservers/team-a/docs";
  const written = () =>
    reply({ items: [{ environment: "dev-gcp", data: { environment: "dev-gcp", team: "team-a", name: "docs" } }] });
  const publish = () =>
    fireEvent.click(screen.getByRole("button", { name: /^(Publiser endringen|Send til godkjenning)$/ }));
  const touch = () => fireEvent.click(screen.getByRole("checkbox", { name: "Tillat search" }));
  const failure = (code: string, status: number) => reply({ error: { code } }, status);
  const registry = { name: "no.nav.team-a/docs", description: "Dokumenter.", websiteUrl: "https://docs.example" };
  let fetch: ReturnType<typeof vi.fn>;
  beforeEach(() => {
    fetch = vi.fn();
    vi.stubGlobal("fetch", fetch);
    router.push.mockClear();
  });

  it("PUTs the environment, the handle and an Idempotency-Key to the shared service, and names the environment", async () => {
    render(<EditServer {...v1} />);
    expect(screen.getByText("Dev", { selector: "strong" })).toBeInTheDocument();
    touch();
    fetch.mockResolvedValueOnce(written());
    publish();
    await waitFor(() =>
      expect(router.push).toHaveBeenCalledWith("/fleet/mcp-servere/team-a/docs?sendt=1&miljo=dev-gcp")
    );
    const [path, init] = fetch.mock.calls[0];
    expect(path).toBe(url);
    expect(init.method).toBe("PUT");
    expect(init.headers["Idempotency-Key"]).toMatch(/^[A-Za-z0-9._~-]{1,128}$/);
    const body = JSON.parse(init.body);
    expect(body).toMatchObject({ environment: "dev-gcp", precondition: "handle.1" });
    expect(body.spec.registry).toBeNull();
  });

  it("promises approval only in prod: dev publishes every change at once", () => {
    const raise = () => fireEvent.click(screen.getByRole("radio", { name: "Fortrolige data" }));
    const { unmount } = render(<EditServer {...v1} />);
    raise();
    expect(screen.getByRole("button", { name: "Publiser endringen" })).toBeEnabled();
    expect(screen.queryByRole("button", { name: "Send til godkjenning" })).toBeNull();
    expect(screen.getByText(/publisert med en gang, uten godkjenning/)).toBeInTheDocument();
    unmount();
    render(<EditServer {...v1} environment="prod-gcp" />);
    raise();
    expect(screen.getByRole("button", { name: "Send til godkjenning" })).toBeEnabled();
  });

  it.each([
    ["stale_precondition", 409, /Noen andre har endret/],
    ["forbidden", 403, /Bare eierteamet/],
    ["dependency_unavailable", 503, /ikke kontakt/],
  ])("shows a visible message for %s and allows another try", async (code, status, text) => {
    render(<EditServer {...v1} />);
    touch();
    fetch.mockResolvedValueOnce(failure(code, status));
    publish();
    expect(await screen.findByText(text)).toBeInTheDocument();
    expect(router.push).not.toHaveBeenCalled();
    expect(screen.getByRole("button", { name: /^(Publiser endringen|Send til godkjenning)$/ })).toBeEnabled();
  });

  it.each([
    ["a lost answer", () => fetch.mockRejectedValue(new TypeError("lost"))],
    ["write_outcome_unknown", () => fetch.mockResolvedValue(failure("write_outcome_unknown", 503))],
    ["a proxy 504 without a Fleet error", () => fetch.mockResolvedValue(new Response("<html>", { status: 504 }))],
    ["a 2xx that is not a Fleet answer", () => fetch.mockResolvedValue(new Response("{}", { status: 200 }))],
    ["a 2xx with an empty item", () => fetch.mockResolvedValue(reply({ items: [null] }))],
    [
      "a 2xx for another environment",
      () =>
        fetch.mockResolvedValue(
          reply({
            items: [{ environment: "prod-gcp", data: { environment: "dev-gcp", team: "team-a", name: "docs" } }],
          })
        ),
    ],
    [
      "a 2xx whose data names another environment",
      () =>
        fetch.mockResolvedValue(
          reply({
            items: [{ environment: "dev-gcp", data: { environment: "prod-gcp", team: "team-a", name: "docs" } }],
          })
        ),
    ],
    [
      "a 2xx for another name",
      () =>
        fetch.mockResolvedValue(
          reply({
            items: [{ environment: "dev-gcp", data: { environment: "dev-gcp", team: "team-a", name: "other" } }],
          })
        ),
    ],
    [
      "a 2xx for another server",
      () =>
        fetch.mockResolvedValue(
          reply({ items: [{ environment: "dev-gcp", data: { environment: "dev-gcp", team: "team-b", name: "docs" } }] })
        ),
    ],
    ["a 5xx with a code Fleet does not send", () => fetch.mockResolvedValue(failure("bad_gateway", 502))],
  ])("after %s the write may have happened: no second PUT until the page is reloaded", async (_, arrange) => {
    render(<EditServer {...v1} />);
    touch();
    arrange();
    publish();
    await screen.findByText(/Vi vet ikke om endringen ble lagret/);
    expect(screen.getByRole("button", { name: /^(Publiser endringen|Send til godkjenning)$/ })).toBeDisabled();
    expect(screen.getByRole("button", { name: "Last inn siden og sjekk serveren" })).toBeInTheDocument();
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(router.push).not.toHaveBeenCalled();
  });

  // Gap 2 (queue A): the shared service keeps an omitted field, so a removed entry is null and a cleared field is null.
  it("sends null for a registry entry the form removes, or a field the form clears", async () => {
    const held = { ...spec, registry: { ...registry, websiteUrl: "https://x.example.com" } };
    const { unmount } = render(<EditServer {...v1} server={{ ...server, spec: held }} published={held} />);
    fireEvent.change(screen.getByRole("textbox", { name: "Navn i registeret" }), { target: { value: "" } });
    fetch.mockResolvedValueOnce(written());
    publish();
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(1));
    expect(JSON.parse(fetch.mock.calls[0][1].body).spec.registry).toBeNull();
    unmount();
    render(<EditServer {...v1} server={{ ...server, spec: held }} published={held} />);
    fireEvent.change(screen.getByRole("textbox", { name: /Nettside/ }), { target: { value: "" } });
    fetch.mockResolvedValueOnce(written());
    publish();
    await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2));
    expect(JSON.parse(fetch.mock.calls[1][1].body).spec.registry.websiteUrl).toBeNull();
  });

  it("publishes a text edit at once in dev for an entry with neither remotes nor ROS", async () => {
    const held = { dataCategory: "Intern", registry: { name: "no.nav.team-a/docs", description: "Gammel." } };
    render(<EditServer {...v1} server={{ ...server, spec: held }} published={held} />);
    fireEvent.change(screen.getByRole("textbox", { name: "Kort beskrivelse" }), { target: { value: "Ny tekst." } });
    fetch.mockResolvedValueOnce(written());
    fireEvent.click(screen.getByRole("button", { name: "Publiser endringen" }));
    await waitFor(() => expect(router.push).toHaveBeenCalled());
    expect(JSON.parse(fetch.mock.calls[0][1].body).spec.registry).not.toHaveProperty("remotes");
  });

  it("waits for approval in dev when the draft has empty remotes and the published entry has none", () => {
    const published = { dataCategory: "Intern", registry: { name: "no.nav.team-a/docs", description: "Gammel." } };
    const held = { ...published, registry: { ...published.registry, remotes: [] } };
    render(<EditServer {...v1} server={{ ...server, spec: held }} published={published} />);
    fireEvent.change(screen.getByRole("textbox", { name: "Kort beskrivelse" }), { target: { value: "Ny tekst." } });
    expect(screen.getByRole("button", { name: "Send til godkjenning" })).toBeInTheDocument();
  });

  it("does not clear an empty held tag list on a text edit", async () => {
    const held = { dataCategory: "Intern", registry: { name: "no.nav.team-a/docs", description: "Gammel.", tags: [] } };
    render(<EditServer {...v1} server={{ ...server, spec: held }} published={held} />);
    fireEvent.change(screen.getByRole("textbox", { name: "Kort beskrivelse" }), { target: { value: "Ny tekst." } });
    fetch.mockResolvedValueOnce(written());
    fireEvent.click(screen.getByRole("button", { name: "Publiser endringen" }));
    await waitFor(() => expect(router.push).toHaveBeenCalled());
    expect(JSON.parse(fetch.mock.calls[0][1].body).spec.registry.tags).not.toBeNull();
  });

  it("waits for approval in dev when the ROS link of an entry without route changes", () => {
    const held = {
      dataCategory: "Intern",
      rosRef: "old-ros",
      registry: { name: "no.nav.team-a/docs", description: "d" },
    };
    render(<EditServer {...v1} server={{ ...server, spec: held }} published={held} />);
    fireEvent.change(screen.getByRole("textbox", { name: "Lenke til ROS" }), { target: { value: "new-ros" } });
    expect(screen.getByRole("button", { name: "Send til godkjenning" })).toBeInTheDocument();
  });

  it("keeps the ROS reference the registry-only form cannot show", async () => {
    const held = { dataCategory: "Intern", rosRef: "held-ros", registry: { ...registry, remotes: [] } };
    render(<EditServer {...v1} server={{ ...server, spec: held }} published={held} />);
    fireEvent.change(screen.getByRole("textbox", { name: "Kort beskrivelse" }), { target: { value: "Ny tekst." } });
    fetch.mockResolvedValueOnce(written());
    publish();
    await waitFor(() => expect(router.push).toHaveBeenCalled());
    expect(JSON.parse(fetch.mock.calls[0][1].body).spec.rosRef).toBe("held-ros");
  });

  it("does not promise immediate publication for a revoked dev server", () => {
    const revoked = {
      ...server,
      status: { conditions: [{ type: "Revoked", status: "True", reason: "x" }] },
    } as MCPServer;
    render(<EditServer {...v1} server={revoked} />);
    fireEvent.click(screen.getByRole("radio", { name: "Fortrolige data" }));
    expect(screen.getByRole("button", { name: "Send til godkjenning" })).toBeEnabled();
    expect(screen.queryByText(/publisert med en gang, uten godkjenning/)).toBeNull();
  });

  it("keeps the old form path when no environment is given", async () => {
    render(<EditServer {...props} />);
    touch();
    fetch.mockResolvedValueOnce(reply({ href: "/fleet/mcp-servere/team-a/docs?sendt=1" }));
    publish();
    await waitFor(() => expect(fetch).toHaveBeenCalled());
    expect(fetch.mock.calls[0][0]).toBe("/api/fleet");
  });
});
