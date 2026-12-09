import { vi } from "vitest";

vi.mock("next/headers", () => ({ headers: vi.fn(async () => new Headers({ Authorization: "Bearer user-token" })) }));
vi.mock("next/navigation", () => ({
  notFound: vi.fn(() => {
    throw new Error("NEXT_NOT_FOUND");
  }),
  redirect: vi.fn((to: string) => {
    throw new Error(`NEXT_REDIRECT ${to}`);
  }),
}));

import { FleetControlError, fleetApi, fleetLoad, fleetProblem, fleetTarget, killSwitchList } from "./fleet-control";
import { fakeFleetControl } from "@/test/fake-fleet-control";

const json = (body: unknown, status = 200) => new Response(JSON.stringify(body), { status });

describe("fleet-control client", () => {
  beforeEach(() => {
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
    vi.stubEnv("NAIS_CLUSTER_NAME", undefined);
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", undefined);
  });

  it("is 404 without FLEET_CONTROL_URL", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "");
    await expect(fleetApi.whoami()).rejects.toThrow("NEXT_NOT_FOUND");
  });

  it.each([
    ["dev-gcp", "api://dev-gcp.copilot.fleet-control/.default"],
    ["prod-gcp", "api://prod-gcp.copilot.fleet-control/.default"],
  ])("uses the fleet-control URL and token audience for %s", async (cluster, audience) => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fleet-control");
    vi.stubEnv("NAIS_CLUSTER_NAME", cluster);
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "http://texas/exchange");
    vi.stubEnv("NAIS_TOKEN_INTROSPECTION_ENDPOINT", "http://texas/introspect");
    const fetch = vi.fn<(url: string, init?: RequestInit) => Promise<Response>>(async (url) =>
      url === "http://texas/exchange" ? json({ access_token: "obo" }) : json({ name: "A123456", teams: ["t"] })
    );
    vi.stubGlobal("fetch", fetch);

    expect(fleetTarget(cluster)).toEqual({ url: "http://fleet-control", audience });
    await expect(fleetApi.whoami()).resolves.toEqual({ name: "A123456", teams: ["t"] });
    const exchange = JSON.parse(String(fetch.mock.calls[0]![1]!.body));
    expect(exchange).toMatchObject({
      target: audience,
      user_token: "user-token",
    });
    expect(fetch.mock.calls[1][0]).toBe("http://fleet-control/apis/fleet.nav.no/v1alpha1/whoami");
    expect(fetch.mock.calls[1][1]).toMatchObject({ headers: { Authorization: "Bearer obo" }, redirect: "error" });
  });

  it.each(["staging", "", undefined, "constructor"])("rejects fleet requests for cluster %j", async (cluster) => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fleet-control");
    vi.stubEnv("NAIS_CLUSTER_NAME", cluster);
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "http://texas/exchange");
    const fetch = vi.fn();
    vi.stubGlobal("fetch", fetch);

    expect(() => fleetTarget(cluster)).toThrow(new FleetControlError(503));
    await expect(fleetApi.whoami()).rejects.toMatchObject({ status: 503 });
    expect(fetch).not.toHaveBeenCalled();
  });

  it("rejects a URL that differs from the cluster's fleet target before exchanging the token", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://other-fleet-control");
    vi.stubEnv("NAIS_CLUSTER_NAME", "prod-gcp");
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "http://texas/exchange");
    const fetch = vi.fn();
    vi.stubGlobal("fetch", fetch);

    await expect(fleetApi.whoami()).rejects.toMatchObject({ status: 503 });
    expect(fetch).not.toHaveBeenCalled();
  });

  it.each([200, 409])("cancels a %i response body over 1 MiB", async (status) => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    const cancel = vi.fn();
    const body = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(new Uint8Array(1024 * 1024));
        controller.enqueue(new Uint8Array(1));
      },
      cancel,
    });
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(body, { status })));

    await expect(fleetApi.whoami()).rejects.toMatchObject({ status: 502 });
    expect(cancel).toHaveBeenCalledOnce();
  });

  it.each([200, 409])("aborts a stalled %i response body after 10 seconds", async (status) => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    const fetch = vi.fn(async (_url: string, { signal }: RequestInit) => {
      const body = new ReadableStream<Uint8Array>({
        start(controller) {
          signal?.addEventListener("abort", () => controller.error(signal.reason), { once: true });
        },
      });
      return new Response(body, { status });
    });
    vi.stubGlobal("fetch", fetch);
    vi.useFakeTimers();
    try {
      const result = expect(fleetApi.whoami()).rejects.toThrow("fleet-control timed out");
      const signal = fetch.mock.calls[0][1].signal;
      await vi.advanceTimersByTimeAsync(9999);
      expect(signal?.aborted).toBe(false);
      await vi.advanceTimersByTimeAsync(1);
      expect(signal?.aborted).toBe(true);
      await result;
    } finally {
      vi.useRealTimers();
    }
  });

  it("refuses names that are not DNS labels before any fetch", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    const fetch = vi.fn<(url: string) => Promise<Response>>(async () => json({ items: [] }));
    vi.stubGlobal("fetch", fetch);
    for (const bad of ["a/b", "..", "%2e%2e", "A", "-a", "a".repeat(64), ""]) {
      await expect(Promise.resolve().then(() => fleetApi.history("mcpservers", bad, "docs"))).rejects.toMatchObject({
        status: 404,
      });
      await expect(Promise.resolve().then(() => fleetApi.agent("team-a", bad))).rejects.toMatchObject({ status: 404 });
    }
    expect(fetch).not.toHaveBeenCalled();
    await fleetApi.history("mcpservers", "team-a", "docs");
    expect(fetch.mock.calls[0]![0]).toBe(
      "http://fc/apis/fleet.nav.no/v1alpha1/namespaces/team-a/mcpservers/docs/history"
    );
  });

  it("maps errors: 401 logs in, 404 is not found, 403 forbidden, the rest unavailable", async () => {
    expect(() => fleetProblem(new FleetControlError(401))).toThrow("NEXT_REDIRECT /oauth2/login");
    expect(() => fleetProblem(new FleetControlError(404))).toThrow("NEXT_NOT_FOUND");
    expect(fleetProblem(new FleetControlError(403))).toBe("forbidden");
    expect(fleetProblem(new FleetControlError(409))).toBe("conflict");
    expect(fleetProblem(new FleetControlError(503))).toBe("unavailable");
    expect(fleetProblem(new Error("timed out"))).toBe("unavailable");
  });

  it("turns a failed response into a problem", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => json({}, 503))
    );
    await expect(fleetLoad(fleetApi.whoami)).resolves.toEqual({ problem: "unavailable" });
  });

  it("reads reason from a metav1.Status body and maps Conflict", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    vi.stubGlobal("fetch", fakeFleetControl());
    const err = await fleetApi.createServer("team-a", "svc", {}).catch((e: unknown) => e);
    expect(err).toMatchObject({ status: 409, reason: "AlreadyExists", detail: 'mcpservers "svc" already exists' });
    expect(fleetProblem(err)).toBe("conflict");
  });

  it("reads the lists the pages show from the fake fleet-control", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    vi.stubGlobal("fetch", fakeFleetControl());
    const servers = await fleetApi.servers("team-a");
    expect(servers.items[0].status.publishedGeneration).toBe(1);
    const agents = await fleetApi.agents("team-c");
    expect(agents.items[0].status.grants?.[0].granted).toBe(true);
  });

  const srv = (name: string) => ({ metadata: { namespace: "team-a", name }, status: {} });

  it("follows metadata.continue so a paged server list is read whole", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    const fetch = vi.fn<(url: string) => Promise<Response>>(async (url) =>
      url.includes("continue=c%2F1")
        ? json({ items: [srv("b")] })
        : json({ items: [srv("a")], metadata: { continue: "c/1" } })
    );
    vi.stubGlobal("fetch", fetch);
    await expect(fleetApi.allServers()).resolves.toEqual({ items: [srv("a"), srv("b")] });
    expect(fetch.mock.calls.map((c) => c[0])).toEqual([
      "http://fc/apis/fleet.nav.no/v1alpha1/mcpservers?all=true",
      "http://fc/apis/fleet.nav.no/v1alpha1/mcpservers?all=true&continue=c%2F1",
    ]);
  });

  it.each([
    ["history", () => fleetApi.history("mcpservers", "team-a", "svc"), { at: "x", action: "a" }],
    ["runtime bindings", () => fleetApi.runtimeBindings(), srv("rt")],
    ["apps", () => fleetApi.apps("team-a"), { name: "app", environment: "dev-gcp" }],
    [
      "kill switches",
      () => fleetApi.killSwitches(),
      {
        metadata: { name: "team", namespace: "team-a" },
        status: { engaged: true, reason: "r", setAt: "x", setByOperator: true },
      },
    ],
  ] as const)("reads every page of %s", async (_, call, item) => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    const fetch = vi.fn<(url: string) => Promise<Response>>(async (url) =>
      url.includes("continue=c1")
        ? json({ kind: "KillSwitchList", items: [item] })
        : json({ kind: "KillSwitchList", items: [item], metadata: { continue: "c1" } })
    );
    vi.stubGlobal("fetch", fetch);
    expect((await call()).items).toHaveLength(2);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("refuses a page whose continue is not a string, so a partial list never reads as whole", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => json({ kind: "KillSwitchList", items: [], metadata: { continue: 1 } }))
    );
    await expect(fleetApi.killSwitches()).rejects.toBeInstanceOf(FleetControlError);
    await expect(fleetApi.agents("team-a")).rejects.toBeInstanceOf(FleetControlError);
  });

  it("reads past 100 pages and stops on a repeated cursor", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    let calls = 0;
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => json({ items: [], metadata: { continue: calls++ < 120 ? `c${calls}` : "" } }))
    );
    await expect(fleetApi.servers("team-a")).resolves.toEqual({ items: [] });
    expect(calls).toBe(121);
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => json({ items: [], metadata: { continue: "same" } }))
    );
    await expect(fleetApi.servers("team-a")).rejects.toMatchObject({ status: 503 });
  });

  const wb = (name: string) => ({
    metadata: { namespace: "team-a", name },
    spec: { profileRef: { name: "agent" }, workloads: [{ cluster: "dev-gcp", namespace: "team-a", app: name }] },
    status: {},
  });

  it("reads team copilot's App-tilgang queue page by page, and stops on a repeated cursor", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    const fetch = vi.fn<(url: string) => Promise<Response>>(async (url) =>
      url.includes("continue=c2")
        ? json({ items: [wb("c")] })
        : url.includes("continue=c1")
          ? json({ items: [wb("b")], metadata: { continue: "c2" } })
          : json({ items: [wb("a")], metadata: { continue: "c1" } })
    );
    vi.stubGlobal("fetch", fetch);
    const list = await fleetApi.bindingQueue();
    expect(list.items.map((b) => b.metadata.name)).toEqual(["a", "b", "c"]);
    expect(fetch.mock.calls.map((c) => c[0])).toEqual([
      "http://fc/apis/fleet.nav.no/v1alpha1/workloadbindings",
      "http://fc/apis/fleet.nav.no/v1alpha1/workloadbindings?continue=c1",
      "http://fc/apis/fleet.nav.no/v1alpha1/workloadbindings?continue=c2",
    ]);
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => json({ items: [wb("a")], metadata: { continue: "same" } }))
    );
    await expect(fleetApi.bindingQueue()).rejects.toMatchObject({ status: 503 });
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => json({ items: [{ metadata: { namespace: "team-a", name: "x" } }] }))
    );
    await expect(fleetApi.bindingQueue()).rejects.toMatchObject({ status: 502 });
  });

  it("reads team copilot's agent profile queue with ?continue=, tolerates unknown fields, stops on a repeated cursor", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    const ap = (name: string) => ({
      metadata: { namespace: "team-a", name },
      spec: { principal: "Autonomous", quota: { requestsPerMinute: 1, dailyCalls: 1 } },
      status: { pending: { generation: 2 }, futureField: true },
      extra: 1,
    });
    const fetch = vi.fn<(url: string) => Promise<Response>>(async (url) =>
      url.includes("continue=c1")
        ? json({ items: [ap("b")] })
        : json({ items: [ap("a")], metadata: { continue: "c1" } })
    );
    vi.stubGlobal("fetch", fetch);
    const list = await fleetApi.operatorQueue();
    expect(list.items.map((p) => p.metadata.name)).toEqual(["a", "b"]);
    expect(fetch.mock.calls.map((c) => c[0])).toEqual([
      "http://fc/apis/fleet.nav.no/v1alpha1/agentprofiles?awaitingOperatorApproval=true",
      "http://fc/apis/fleet.nav.no/v1alpha1/agentprofiles?awaitingOperatorApproval=true&continue=c1",
    ]);
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => json({ items: [ap("a")], metadata: { continue: "same" } }))
    );
    await expect(fleetApi.operatorQueue()).rejects.toMatchObject({ status: 503 });
  });

  it("only HTTP 409 is a conflict, whatever the Status reason says", () => {
    expect(fleetProblem(new FleetControlError(403, "Conflict"))).toBe("forbidden");
    expect(fleetProblem(new FleetControlError(503, "Conflict"))).toBe("unavailable");
  });
});

describe("killSwitchList", () => {
  const active = {
    metadata: { name: "global" },
    status: { engaged: true, reason: "r", setBy: { kind: "User", team: "copilot" }, setAt: "x", setByOperator: true },
  };
  const list = (...items: unknown[]) => ({ kind: "KillSwitchList", items });
  it("passes a well-formed list", () => {
    const team = { ...active, metadata: { name: "team", namespace: "global" } };
    const ci = { ...active, metadata: { name: "ci" } };
    expect(killSwitchList(list(active, team, ci)).items).toEqual([active, team, ci]);
  });
  it.each([
    ["another kind", { kind: "MCPServerList", items: [] }],
    ["no items", { kind: "KillSwitchList" }],
    ["an unknown name", list({ ...active, metadata: { name: "cix" } })],
    ["a ci switch with a namespace", list({ ...active, metadata: { name: "ci", namespace: "team-a" } })],
    ["a team without namespace", list({ ...active, metadata: { name: "team" } })],
    ["a global switch with a namespace", list({ ...active, metadata: { name: "global", namespace: "team-a" } })],
    ["a switch that is off", list({ ...active, status: { ...active.status, engaged: false } })],
    ["metadata that is not an object", { ...list(active), metadata: "invalid" }],
    ["no setByOperator", list({ ...active, status: { ...active.status, setByOperator: undefined } })],
    ["null", null],
    ["a malformed field", list({ ...active, status: { ...active.status, reason: {} } })],
  ])("treats %s as unavailable, never as off", (_, data) => {
    expect(() => killSwitchList(data)).toThrow(FleetControlError);
  });
});
