import { Suspense, createElement } from "react";
import { cleanup, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { audience, devHost, fakeFleetV1Backends, localHost, texas } from "@/test/fake-fleet-v1-backends";
import { visibleEnvironments } from "@/lib/fleet-v1/env";
import { sha256 } from "@/lib/fleet-v1/identity";
import { environmentsForCaller } from "@/lib/fleet-v1/page";

vi.mock("next/headers", () => ({
  headers: async () => new Headers({ Authorization: "Bearer user-token" }),
  cookies: async () => ({ get: () => undefined }),
}));
vi.mock("next/navigation", () => ({
  notFound: vi.fn(() => {
    throw new Error("NEXT_NOT_FOUND");
  }),
  redirect: vi.fn((to: string) => {
    throw new Error(`NEXT_REDIRECT ${to}`);
  }),
  usePathname: () => "/fleet",
  useRouter: () => ({ refresh: vi.fn(), replace: vi.fn(), push: vi.fn() }),
}));

import { EnvironmentSection, ServerEnvironments } from "./environments";
import ServerPage from "./mcp-servere/[namespace]/[name]/page";
import EditServerPage from "./mcp-servere/[namespace]/[name]/endre/page";
import { EditServer } from "./server-edit";

const keys = `new=${Buffer.alloc(32, 1).toString("base64")}`;
let fake: ReturnType<typeof fakeFleetV1Backends>;

function setup(cluster: "dev-gcp" | "prod-gcp", devApi: string | undefined) {
  fake = fakeFleetV1Backends(cluster);
  vi.stubGlobal("fetch", fake.fetch);
  vi.stubEnv("FLEET_CONTROL_URL", localHost);
  vi.stubEnv("NAIS_CLUSTER_NAME", cluster);
  vi.stubEnv("NAIS_TOKEN_INTROSPECTION_ENDPOINT", `${texas}/introspect`);
  vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", `${texas}/exchange`);
  vi.stubEnv("FLEET_V1_KEYS", keys);
  vi.stubEnv("FLEET_DEV_API_ENABLED", devApi);
  vi.stubEnv("FLEET_DEV_API_SUBS", sha256(fake.principal.oid!));
}

type Element = ReactElement<{ children?: unknown; [prop: string]: unknown }>;
function elements(node: unknown, found: Element[] = []) {
  if (Array.isArray(node)) node.forEach((n) => elements(n, found));
  else if (node && typeof node === "object" && "props" in node) {
    found.push(node as Element);
    // Elements in props such as fallback are part of the tree too.
    Object.values((node as Element).props).forEach((v) => elements(v, found));
  }
  return found;
}

/** What the page renders for each environment: the async sections, rendered as the server would. */
async function renderStack(submitted?: string) {
  const environments = await environmentsForCaller();
  const sections = elements(ServerEnvironments({ team: "team-a", name: "svc", submitted, environments })).filter(
    (e) => e.type === EnvironmentSection
  );
  const done = await Promise.all(sections.map((s) => EnvironmentSection(s.props as never)));
  done.forEach((tree) => render(tree));
  return sections.map((s) => s.props.env);
}

beforeEach(() => vi.stubEnv("NODE_ENV", "production"));
afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
});

describe("visibleEnvironments", () => {
  it.each([
    ["prod-gcp", undefined, ["prod-gcp"]],
    ["prod-gcp", "false", ["prod-gcp"]],
    ["prod-gcp", "TRUE", ["prod-gcp"]],
    ["prod-gcp", "true", ["dev-gcp", "prod-gcp"]],
    ["dev-gcp", "true", ["dev-gcp"]],
    ["dev-gcp", undefined, ["dev-gcp"]],
    ["unknown", "true", []],
  ])("%s with switch %s shows %j", (cluster, devApi, expected) => {
    vi.stubEnv("NAIS_CLUSTER_NAME", cluster);
    vi.stubEnv("FLEET_DEV_API_ENABLED", devApi);
    vi.stubEnv("FLEET_DEV_API_SUBS", "all");
    vi.stubEnv("NAIS_TOKEN_INTROSPECTION_ENDPOINT", `${texas}/introspect`);
    expect(visibleEnvironments("a".repeat(64))).toEqual(expected);
  });

  it("keeps dev hidden without an authenticated sub even with all enabled", async () => {
    setup("prod-gcp", "true");
    vi.stubEnv("FLEET_DEV_API_SUBS", "all");
    fake.principal.oid = undefined;
    expect(await environmentsForCaller()).toEqual(["prod-gcp"]);
    expect(fake.exchanges).toEqual([]);
    expect(fake.calls).toEqual([]);
  });
});

describe("the stacked server page", () => {
  it("with the switch off shows only prod and makes no call to dev", async () => {
    setup("prod-gcp", "false");
    expect(await renderStack()).toEqual(["prod-gcp"]);
    expect(screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent)).toEqual(["Prod"]);
    expect(fake.calls.every((c) => c.url.startsWith(localHost))).toBe(true);
    expect(fake.exchanges).toEqual([audience("prod-gcp")]);
  });

  it("with the switch on stacks Dev above Prod, each labelled, with its own edit link", async () => {
    setup("prod-gcp", "true");
    expect(await renderStack()).toEqual(["dev-gcp", "prod-gcp"]);
    expect(screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent)).toEqual(["Dev", "Prod"]);
    expect(screen.getByRole("button", { name: "Endre svc i Dev" })).toHaveAttribute(
      "href",
      "/fleet/mcp-servere/team-a/svc/endre?miljo=dev-gcp"
    );
    expect(screen.getByRole("button", { name: "Endre svc i Prod" })).toHaveAttribute(
      "href",
      "/fleet/mcp-servere/team-a/svc/endre?miljo=prod-gcp"
    );
    expect(screen.getByText("Dev er ikke i Copilot-registeret.")).toBeInTheDocument();
    expect(screen.getAllByText("Ingen utkast")).toHaveLength(2);
    expect(screen.getAllByText("Ingen rute")).toHaveLength(2);
    expect(screen.getByRole("region", { name: "Dev" })).toBeInTheDocument();
  });

  it("shows a visible warning for a dev that is down, and prod still renders with its actions", async () => {
    setup("prod-gcp", "true");
    fake.remote.mode = "down";
    await renderStack();
    expect(screen.getByRole("region", { name: "Dev" })).toHaveTextContent("Vi får ikke kontakt med Dev");
    expect(screen.queryByRole("button", { name: "Endre svc i Dev" })).toBeNull();
    expect(screen.getByRole("button", { name: "Endre svc i Prod" })).toBeInTheDocument();
  });

  it("gives up on a slow dev after the 2 second budget while prod answers at once", async () => {
    setup("prod-gcp", "true");
    vi.useFakeTimers();
    fake.remote.mode = "slow";
    const dev = EnvironmentSection({ env: "dev-gcp", team: "team-a", name: "svc" });
    const prod = await EnvironmentSection({ env: "prod-gcp", team: "team-a", name: "svc" });
    render(prod);
    expect(screen.getByRole("button", { name: "Endre svc i Prod" })).toBeInTheDocument();
    await vi.advanceTimersByTimeAsync(2000);
    render(await dev);
    expect(screen.getByRole("region", { name: "Dev" })).toHaveTextContent("Vi får ikke kontakt med Dev");
  });

  it("tells a server that is not there apart from an environment that failed", async () => {
    setup("prod-gcp", "true");
    fake.remote.mode = "404";
    await renderStack();
    expect(screen.getByRole("region", { name: "Dev" })).toHaveTextContent("Serveren finnes ikke i Dev");
    expect(screen.getByRole("region", { name: "Dev" })).not.toHaveTextContent("kontakt");
  });

  it("loads each environment behind its own Suspense boundary", async () => {
    setup("prod-gcp", "true");
    const environments = await environmentsForCaller();
    const boundaries = elements(ServerEnvironments({ team: "team-a", name: "svc", environments })).filter(
      (e) => e.type === Suspense
    );
    expect(
      boundaries.map((b) => elements(b.props.children).filter((e) => e.type === EnvironmentSection).length)
    ).toEqual([1, 1]);
  });

  it("counts sign-in in dev's 2 second budget", async () => {
    setup("prod-gcp", "true");
    vi.useFakeTimers();
    const hang = vi.fn(async (input: string | URL, init?: RequestInit) =>
      String(input).endsWith("/introspect") ? new Promise<Response>(() => {}) : fake.fetch(input, init)
    );
    vi.stubGlobal("fetch", hang);
    const dev = EnvironmentSection({ env: "dev-gcp", team: "team-a", name: "svc" });
    await vi.advanceTimersByTimeAsync(2000);
    render(await dev);
    expect(screen.getByRole("region", { name: "Dev" })).toHaveTextContent("Vi får ikke kontakt med Dev");
  });

  it("shows the receipt for the environment written to, from that environment's own server", async () => {
    setup("prod-gcp", "true");
    fake.remote.servers[0].status = { publishedGeneration: 7, pending: { generation: 8 } } as never;
    await renderStack("dev-gcp");
    expect(screen.getByText("svc er sendt til godkjenning")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Prod" })).not.toHaveTextContent("sendt til godkjenning");
  });

  it("gives a person who is not on the team no edit link and a 404 edit page, even though the server is readable", async () => {
    setup("prod-gcp", "true");
    fake.remote.teams = [];
    await renderStack();
    expect(screen.getByRole("region", { name: "Dev" })).toHaveTextContent("Publisert versjon");
    expect(screen.queryByRole("button", { name: "Endre svc i Dev" })).toBeNull();
    await expect(
      EditServerPage({
        params: Promise.resolve({ namespace: "team-a", name: "svc" }),
        searchParams: Promise.resolve({ miljo: "dev-gcp" }),
      })
    ).rejects.toThrow("NEXT_NOT_FOUND");
  });

  it("treats a spec the form cannot read as that environment being unavailable, not a crash", async () => {
    setup("prod-gcp", "true");
    fake.remote.servers[0].spec = { allowedTools: "search" } as never;
    await renderStack();
    expect(screen.getByRole("region", { name: "Dev" })).toHaveTextContent("Vi får ikke kontakt med Dev");
    expect(screen.getByRole("region", { name: "Prod" })).toHaveTextContent("Publisert versjon");
  });

  it.each([
    ["a pending spec", { status: { publishedGeneration: 1, pending: { generation: 2, spec: { allowedTools: "x" } } } }],
    [
      "a tool description that is not text",
      {
        status: {
          publishedGeneration: 1,
          pending: { generation: 2, spec: { tools: [{ name: "a", description: {} }] } },
        },
      },
    ],
    ["an upstream address that is not text", { spec: { upstream: { app: "svc", url: 42 } } }],
  ])("treats %s the form cannot read as unavailable", async (_, patch) => {
    setup("prod-gcp", "true");
    Object.assign(fake.remote.servers[0], patch);
    await renderStack();
    expect(screen.getByRole("region", { name: "Dev" })).toHaveTextContent("Vi får ikke kontakt med Dev");
  });

  it("gives the prod explanation only in a prod receipt", async () => {
    setup("prod-gcp", "true");
    await renderStack("dev-gcp");
    expect(screen.getByRole("region", { name: "Dev" })).toHaveTextContent("Versjon 1 gjelder nå");
    expect(screen.getByRole("region", { name: "Dev" })).not.toHaveTextContent("ga ikke mer tilgang");
    cleanup();
    await renderStack("prod-gcp");
    expect(screen.getByRole("region", { name: "Prod" })).toHaveTextContent("ga ikke mer tilgang");
  });

  it("hands client components data without function props", async () => {
    setup("prod-gcp", "true");
    Object.assign(fake.remote.servers[0].spec, { upstream: { url: "http://svc.team-a/mcp" } });
    const edit = await EditServerPage({
      params: Promise.resolve({ namespace: "team-a", name: "svc" }),
      searchParams: Promise.resolve({ miljo: "dev-gcp" }),
    });
    expect(elements(edit).some((e) => e.type === EditServer)).toBe(true);
    const trees = [
      ServerEnvironments({ team: "team-a", name: "svc", environments: await environmentsForCaller() }),
      await EnvironmentSection({ env: "prod-gcp", team: "team-a", name: "svc" }),
      edit,
    ];
    const fns = trees.flatMap((t) =>
      elements(t).flatMap((e) =>
        typeof e.type === "function"
          ? Object.entries(e.props)
              .filter(([k, v]) => k !== "children" && typeof v === "function")
              .map(([k]) => `${(e.type as { name: string }).name}.${k}`)
          : []
      )
    );
    expect(fns).toEqual([]);
  });
});

describe("the edit page in an environment", () => {
  const page = (miljo?: string) =>
    EditServerPage({
      params: Promise.resolve({ namespace: "team-a", name: "svc" }),
      searchParams: Promise.resolve({ miljo }),
    });
  const enablePicker = () => {
    for (const backend of [fake.local, fake.remote]) {
      Object.assign(backend.servers[0].spec, { upstream: { url: "http://svc.team-a/mcp" } });
    }
  };
  const appLabel = "Nais-appen som kjører MCP-serveren";

  it("edits dev through /api/fleet/v1 when the switch is on, and says which environment", async () => {
    setup("prod-gcp", "true");
    render(await page("dev-gcp"));
    expect(screen.getByText("Dev", { selector: "strong" })).toBeInTheDocument();
    expect(fake.calls.some((c) => c.url.startsWith(devHost))).toBe(true);
  });

  it("offers only the dev controller's apps in the dev edit form", async () => {
    setup("prod-gcp", "true");
    enablePicker();
    render(await page("dev-gcp"));
    expect(screen.getByRole("combobox", { name: appLabel })).toBeInTheDocument();
    expect(screen.getByRole("option", { name: "dev-gcp-app (dev-gcp)" })).toBeInTheDocument();
    expect(screen.queryByRole("option", { name: "prod-gcp-app (prod-gcp)" })).toBeNull();
  });

  it.each([undefined, "prod-gcp"])("keeps the local picker with miljo=%s", async (miljo) => {
    setup("prod-gcp", "false");
    enablePicker();
    fake.local.apps.items = [
      { name: "app", environment: "dev-gcp" },
      { name: "app", environment: "prod-gcp" },
    ];
    render(await page(miljo));
    expect(screen.getByRole("option", { name: "app (dev-gcp, prod-gcp)" })).toBeInTheDocument();
    expect(fake.calls.every((c) => c.url.startsWith(localHost))).toBe(true);
  });

  it("offers an app named constructor without crashing the form", async () => {
    setup("prod-gcp", "true");
    enablePicker();
    fake.remote.apps.items = [{ name: "constructor", environment: "dev-gcp" }];
    render(await page("dev-gcp"));
    expect(screen.getByRole("option", { name: "constructor (dev-gcp)" })).toBeInTheDocument();
  });

  it("groups environments without reordering numeric app names from Nais", async () => {
    setup("prod-gcp", "true");
    enablePicker();
    fake.remote.apps.items = [
      { name: "10", environment: "dev-gcp" },
      { name: "10", environment: "prod-gcp" },
      { name: "2", environment: "dev-gcp" },
    ];
    render(await page("dev-gcp"));
    expect(screen.getAllByRole("option").map((option) => option.textContent)).toEqual([
      "Velg app",
      "10 (dev-gcp, prod-gcp)",
      "2 (dev-gcp)",
    ]);
  });

  it.each(["down", "slow"] as const)("keeps manual entry when the dev app endpoint is %s", async (mode) => {
    setup("prod-gcp", "true");
    enablePicker();
    vi.useFakeTimers();
    fake.remote.apps.mode = mode;
    const pending = page("dev-gcp");
    await vi.advanceTimersByTimeAsync(2000);
    render(await pending);
    expect(screen.getByRole("textbox", { name: appLabel })).toBeInTheDocument();
    expect(screen.getByText("Vi fikk ikke hentet appene fra Nais. Skriv navnet på appen selv.")).toBeInTheDocument();
  });

  it("keeps manual entry when the app list has a malformed item", async () => {
    setup("prod-gcp", "false");
    enablePicker();
    fake.local.apps.items = [{ name: "app", environment: "prod-gcp" }, { name: "other-app" }];
    render(await page("prod-gcp"));
    expect(screen.getByRole("textbox", { name: appLabel })).toBeInTheDocument();
    expect(screen.getByText("Vi fikk ikke hentet appene fra Nais. Skriv navnet på appen selv.")).toBeInTheDocument();
  });

  it("does not load apps for a server that only has a registry entry", async () => {
    setup("prod-gcp", "true");
    const edit = await page("dev-gcp");
    expect(elements(edit).some((e) => e.type === EditServer)).toBe(true);
    render(edit);
    expect(screen.getByRole("textbox", { name: "Navn" })).toHaveValue("svc");
    expect(fake.calls.some((c) => c.url.endsWith("/apps"))).toBe(false);
  });

  it.each([
    ["off", "false"],
    ["unset", undefined],
  ])("is 404 for dev with the switch %s, without a call to dev", async (_, value) => {
    setup("prod-gcp", value);
    await expect(page("dev-gcp")).rejects.toThrow("NEXT_NOT_FOUND");
    expect(fake.calls.some((c) => c.url.startsWith(devHost))).toBe(false);
  });

  it("is 404 for a caller outside the dev allowlist, without a dev call or exchange", async () => {
    setup("prod-gcp", "true");
    vi.stubEnv("FLEET_DEV_API_SUBS", "a".repeat(64));
    await expect(page("dev-gcp")).rejects.toThrow("NEXT_NOT_FOUND");
    expect(fake.calls).toEqual([]);
    expect(fake.exchanges).toEqual([]);
  });

  it("says a revoked dev server's new version waits for approval", async () => {
    setup("prod-gcp", "true");
    fake.remote.servers[0].status = {
      publishedGeneration: 1,
      conditions: [{ type: "Revoked", status: "True", reason: "x" }],
    } as never;
    const tree = elements(
      await EditServerPage({
        params: Promise.resolve({ namespace: "team-a", name: "svc" }),
        searchParams: Promise.resolve({ miljo: "dev-gcp" }),
      })
    );
    expect(tree.map((e) => e.props?.description).find((d) => typeof d === "string")).toMatch(/avpublisert.*godkjennes/);
  });

  it("is 404 for an unknown environment", async () => {
    setup("prod-gcp", "true");
    await expect(page("staging")).rejects.toThrow("NEXT_NOT_FOUND");
  });

  it("is 404 when the server is not the person's to edit", async () => {
    setup("prod-gcp", "true");
    fake.remote.mode = "404";
    await expect(page("dev-gcp")).rejects.toThrow("NEXT_NOT_FOUND");
  });

  it("shows the problem alert, not a crash, when dev is down", async () => {
    setup("prod-gcp", "true");
    fake.remote.mode = "down";
    render(await page("dev-gcp"));
    expect(screen.getByText("Vi får ikke kontakt med Fleet akkurat nå")).toBeInTheDocument();
  });
});

describe("the server page", () => {
  // The fake controller has no history or agent routes; the owner view needs them.
  function withLocalHistory() {
    const base = fake.fetch;
    vi.stubGlobal("fetch", (input: string | URL, init?: RequestInit) =>
      /\/(history|agentprofiles)/.test(String(input)) ? Response.json({ items: [] }) : base(input, init)
    );
  }

  const page = (query: Record<string, string> = {}) =>
    ServerPage({ params: Promise.resolve({ namespace: "team-a", name: "svc" }), searchParams: Promise.resolve(query) });

  it.each([
    ["dev-gcp", false],
    ["prod-gcp", true],
  ] as const)("the local ?sendt=1 receipt in %s gives the approval explanation: %s", async (cluster, explains) => {
    setup(cluster, "false");
    withLocalHistory();
    const detail = elements(await page({ sendt: "1" })).find(
      (e) => typeof e.type === "function" && e.type.name === "ServerDetail"
    );
    expect(detail).toBeDefined();
    render(createElement(detail!.type, detail!.props));
    expect(screen.getByText("Endringen er publisert")).toBeInTheDocument();
    expect(screen.queryByText(/ga ikke mer tilgang/) !== null).toBe(explains);
    expect(screen.queryByText(/alle endringer med en gang/)).toBeNull();
  });

  it.each([
    [null, true],
    [null, false],
    ["missing", true],
    ["missing", false],
    [[], true],
    [[], false],
  ])("treats a 200 %j catalogue answer as a problem, not as another environment (switch %s)", async (answer, on) => {
    setup("prod-gcp", on ? "true" : "false");
    fake.local.servers.length = 0;
    const base = fake.fetch;
    vi.stubGlobal("fetch", (input: string | URL, init?: RequestInit) =>
      String(input).includes("mcpservercatalogentries") ? Response.json(answer) : base(input, init)
    );
    const tree = elements(await page());
    expect(tree.find((e) => typeof e.type === "function" && e.type.name === "FleetProblemAlert")?.props.problem).toBe(
      "unavailable"
    );
  });

  it("sends a signed-out person to log in, not to an outage warning", async () => {
    setup("prod-gcp", "true");
    fake.principal.oid = undefined;
    await expect(EnvironmentSection({ env: "prod-gcp", team: "team-a", name: "svc" })).rejects.toThrow(
      "NEXT_REDIRECT /oauth2/login"
    );
    await expect(
      EditServerPage({
        params: Promise.resolve({ namespace: "team-a", name: "svc" }),
        searchParams: Promise.resolve({ miljo: "prod-gcp" }),
      })
    ).rejects.toThrow("NEXT_REDIRECT /oauth2/login");
  });

  it("still shows the stack for a server that exists only in dev, when prod answers 404", async () => {
    setup("prod-gcp", "true");
    fake.local.servers.length = 0;
    expect(elements(await page()).some((e) => e.type === ServerEnvironments)).toBe(true);
  });

  it("is 404 for a server prod does not have when no other environment is on the page", async () => {
    setup("prod-gcp", "false");
    fake.local.servers.length = 0;
    await expect(page()).rejects.toThrow("NEXT_NOT_FOUND");
  });

  it("gives the receipt to the environment written to and not to the local server", async () => {
    setup("prod-gcp", "true");
    withLocalHistory();
    const tree = elements(await page({ sendt: "1", miljo: "dev-gcp" }));
    expect(tree.find((e) => e.type === ServerEnvironments)?.props.submitted).toBe("dev-gcp");
    const detail = tree.find((e) => typeof e.type === "function" && e.type.name === "ServerDetail");
    expect(detail).toBeDefined();
    expect(detail?.props.submitted).toBe(false);
  });

  it("shows no receipt without sendt=1, and none when the environment it names is not on the page", async () => {
    setup("prod-gcp", "true");
    withLocalHistory();
    const only = elements(await page({ miljo: "dev-gcp" }));
    expect(only.find((e) => e.type === ServerEnvironments)?.props.submitted).toBeUndefined();
    expect(only.find((e) => typeof e.type === "function" && e.type.name === "ServerDetail")?.props.submitted).toBe(
      false
    );
    vi.stubEnv("FLEET_DEV_API_ENABLED", "false");
    const off = elements(await page({ sendt: "1", miljo: "dev-gcp" }));
    expect(off.find((e) => e.type === ServerEnvironments)?.props.submitted).toBeUndefined();
    expect(off.find((e) => typeof e.type === "function" && e.type.name === "ServerDetail")?.props.submitted).toBe(
      false
    );
  });

  it("is still 404 when the local server is there and only its history is missing", async () => {
    setup("prod-gcp", "true");
    await expect(page()).rejects.toThrow("NEXT_NOT_FOUND");
  });

  it("names the environment of the history and approval block, and has one edit link per environment", async () => {
    setup("prod-gcp", "true");
    withLocalHistory();
    const tree = elements(await page());
    expect(tree.some((e) => e.props?.id === "lokalt-miljo")).toBe(true);
    expect(tree.some((e) => e.props?.["aria-labelledby"] === "lokalt-miljo")).toBe(true);
    expect(tree.some((e) => e.props?.href === "/fleet/mcp-servere/team-a/svc/endre")).toBe(false);
  });

  it("shows only prod for a caller outside the dev allowlist, without a dev call or exchange", async () => {
    setup("prod-gcp", "true");
    withLocalHistory();
    vi.stubEnv("FLEET_DEV_API_SUBS", "a".repeat(64));
    const tree = elements(await page({ sendt: "1", miljo: "dev-gcp" }));
    const stack = tree.find((e) => e.type === ServerEnvironments)!;
    expect(stack.props.submitted).toBeUndefined();
    expect(tree.some((e) => e.props?.id === "lokalt-miljo")).toBe(false);
    expect(tree.some((e) => e.props?.href === "/fleet/mcp-servere/team-a/svc/endre")).toBe(true);
    const sections = elements(ServerEnvironments(stack.props as never)).filter((e) => e.type === EnvironmentSection);
    for (const section of sections) render(await EnvironmentSection(section.props as never));
    expect(screen.getAllByRole("heading", { level: 2 }).map((h) => h.textContent)).toEqual(["Prod"]);
    expect(fake.calls.every((c) => c.url.startsWith(localHost))).toBe(true);
    expect(fake.exchanges).not.toContain(audience("dev-gcp"));
  });
});

describe("loadDevServers", () => {
  it("lists the team's servers in dev when the dev plane is on", async () => {
    setup("prod-gcp", "true");
    const { loadDevServers } = await import("@/lib/fleet-v1/page");
    const found = await loadDevServers("team-a");
    expect(found?.map((s) => s.metadata.name).sort()).toEqual(["svc", "zzz"]);
    expect(await loadDevServers("team-b")).toEqual([]);
  });

  it("is null when dev does not answer", async () => {
    setup("prod-gcp", "true");
    fake.remote.mode = "down";
    const { loadDevServers } = await import("@/lib/fleet-v1/page");
    expect(await loadDevServers("team-a")).toBeNull();
  });
});

describe("loadDevServers paging and shape", () => {
  const filler = (n: number) =>
    Array.from({ length: n }, (_, i) => ({
      kind: "MCPServer",
      metadata: { namespace: "team-b", name: `f${String(i).padStart(4, "0")}` },
      spec: {},
      status: { publishedGeneration: 1 },
    }));

  it("follows the cursor to a team whose servers sort after the first page", async () => {
    setup("prod-gcp", "true");
    const { loadDevServers } = await import("@/lib/fleet-v1/page");
    const own = fake.remote.servers.map((s) => ({ ...s, metadata: { ...s.metadata, namespace: "team-z" } }));
    fake.remote.servers = [...filler(205), ...own] as typeof fake.remote.servers;
    const found = await loadDevServers("team-z");
    expect(found?.map((s) => s.metadata.name).sort()).toEqual(["svc", "zzz"]);
  });

  it("is null when the list does not end within the page cap", async () => {
    setup("prod-gcp", "true");
    const { loadDevServers } = await import("@/lib/fleet-v1/page");
    fake.remote.servers = filler(20 * 200 + 1) as typeof fake.remote.servers;
    expect(await loadDevServers("team-a")).toBeNull();
  });

  it("is null when a dev spec is not readable", async () => {
    setup("prod-gcp", "true");
    const { loadDevServers } = await import("@/lib/fleet-v1/page");
    fake.remote.servers[0].spec = { dataCategory: { x: 1 } } as never;
    expect(await loadDevServers("team-a")).toBeNull();
  });
});
