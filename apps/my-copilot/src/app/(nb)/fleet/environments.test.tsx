import { cleanup, render, screen } from "@testing-library/react";
import type { ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { audience, devHost, fakeFleetV1Backends, localHost, texas } from "@/test/fake-fleet-v1-backends";
import { visibleEnvironments } from "@/lib/fleet-v1/env";

vi.mock("next/headers", () => ({
  headers: async () => new Headers({ Authorization: "Bearer user-token" }),
  cookies: async () => ({ get: () => undefined }),
}));
vi.mock("next/navigation", () => ({
  notFound: vi.fn(() => {
    throw new Error("NEXT_NOT_FOUND");
  }),
  usePathname: () => "/fleet",
  useRouter: () => ({ refresh: vi.fn(), replace: vi.fn(), push: vi.fn() }),
}));

import { EnvironmentSection, ServerEnvironments } from "./environments";
import EditServerPage from "./mcp-servere/[namespace]/[name]/endre/page";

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
}

type Element = ReactElement<{ children?: unknown; [prop: string]: unknown }>;
function elements(node: unknown, found: Element[] = []) {
  if (Array.isArray(node)) node.forEach((n) => elements(n, found));
  else if (node && typeof node === "object" && "props" in node) {
    found.push(node as Element);
    elements((node as Element).props.children, found);
  }
  return found;
}

/** What the page renders for each environment: the async sections, rendered as the server would. */
async function renderStack() {
  const sections = elements(ServerEnvironments({ team: "team-a", name: "svc" })).filter(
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
    expect(visibleEnvironments()).toEqual(expected);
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
    expect(screen.getByRole("button", { name: "Endre i Dev" })).toHaveAttribute(
      "href",
      "/fleet/mcp-servere/team-a/svc/endre?miljo=dev-gcp"
    );
    expect(screen.getByRole("button", { name: "Endre i Prod" })).toHaveAttribute(
      "href",
      "/fleet/mcp-servere/team-a/svc/endre?miljo=prod-gcp"
    );
    expect(screen.getByText("Dev er ikke i Copilot-registeret.")).toBeInTheDocument();
    expect(screen.getByRole("region", { name: "Dev" })).toBeInTheDocument();
  });

  it("shows a visible warning for a dev that is down, and prod still renders with its actions", async () => {
    setup("prod-gcp", "true");
    fake.remote.mode = "down";
    await renderStack();
    expect(screen.getByRole("region", { name: "Dev" })).toHaveTextContent("Vi får ikke kontakt med Dev");
    expect(screen.queryByRole("button", { name: "Endre i Dev" })).toBeNull();
    expect(screen.getByRole("button", { name: "Endre i Prod" })).toBeInTheDocument();
  });

  it("gives up on a slow dev after the 2 second budget while prod answers at once", async () => {
    setup("prod-gcp", "true");
    vi.useFakeTimers();
    fake.remote.mode = "slow";
    const dev = EnvironmentSection({ env: "dev-gcp", team: "team-a", name: "svc" });
    const prod = await EnvironmentSection({ env: "prod-gcp", team: "team-a", name: "svc" });
    render(prod);
    expect(screen.getByRole("button", { name: "Endre i Prod" })).toBeInTheDocument();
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

  it("hands client components only strings, never a function", async () => {
    setup("prod-gcp", "true");
    const trees = [
      ServerEnvironments({ team: "team-a", name: "svc" }),
      await EnvironmentSection({ env: "prod-gcp", team: "team-a", name: "svc" }),
      await EditServerPage({
        params: Promise.resolve({ namespace: "team-a", name: "svc" }),
        searchParams: Promise.resolve({ miljo: "prod-gcp" }),
      }),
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

  it("edits dev through /api/fleet/v1 when the switch is on, and says which environment", async () => {
    setup("prod-gcp", "true");
    render(await page("dev-gcp"));
    expect(screen.getByText("Dev", { selector: "strong" })).toBeInTheDocument();
    expect(fake.calls.some((c) => c.url.startsWith(devHost))).toBe(true);
  });

  it.each([
    ["off", "false"],
    ["unset", undefined],
  ])("is 404 for dev with the switch %s, without a call to dev", async (_, value) => {
    setup("prod-gcp", value);
    await expect(page("dev-gcp")).rejects.toThrow("NEXT_NOT_FOUND");
    expect(fake.calls.some((c) => c.url.startsWith(devHost))).toBe(false);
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
