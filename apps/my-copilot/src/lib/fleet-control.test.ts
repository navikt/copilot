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

import { headers } from "next/headers";
import { notFound, redirect } from "next/navigation";
import {
  FleetControlError,
  fleetApi,
  fleetDevWhoami,
  fleetLoad,
  fleetProblem,
  fleetTarget,
  killSwitchList,
} from "./fleet-control";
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
      url.includes("cursor=c%2F1")
        ? json({ items: [srv("b")] })
        : json({ items: [srv("a")], metadata: { continue: "c/1" } })
    );
    vi.stubGlobal("fetch", fetch);
    await expect(fleetApi.allServers()).resolves.toEqual({ items: [srv("a"), srv("b")] });
    expect(fetch.mock.calls.map((c) => c[0])).toEqual([
      "http://fc/apis/fleet.nav.no/v1alpha1/mcpservers?all=true",
      "http://fc/apis/fleet.nav.no/v1alpha1/mcpservers?all=true&cursor=c%2F1",
    ]);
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

  it("only HTTP 409 is a conflict, whatever the Status reason says", () => {
    expect(fleetProblem(new FleetControlError(403, "Conflict"))).toBe("forbidden");
    expect(fleetProblem(new FleetControlError(503, "Conflict"))).toBe("unavailable");
  });
});

describe("fleetDevWhoami", () => {
  const enableProbe = () => {
    vi.stubEnv("NAIS_CLUSTER_NAME", "prod-gcp");
    vi.stubEnv("FLEET_DEV_PROBE", "true");
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "http://texas/exchange");
  };

  const mockExchangeAndProbe = (probe: (url: string, init?: RequestInit) => Promise<Response>) => {
    const fetch = vi.fn<(url: string, init?: RequestInit) => Promise<Response>>(async (url, init) =>
      url === "http://texas/exchange" ? json({ access_token: "dev-obo" }) : probe(url, init)
    );
    vi.stubGlobal("fetch", fetch);
    return fetch;
  };

  beforeEach(() => {
    vi.clearAllMocks();
    vi.unstubAllEnvs();
    vi.unstubAllGlobals();
    vi.stubEnv("NAIS_CLUSTER_NAME", undefined);
    vi.stubEnv("FLEET_DEV_PROBE", undefined);
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", undefined);
    vi.stubEnv("FLEET_CONTROL_URL", undefined);
  });

  it("calls dev fleet-control whoami with dev audience, redirect:error and GET only", async () => {
    enableProbe();
    vi.stubEnv("FLEET_CONTROL_URL", "http://evil.example");
    const fetch = mockExchangeAndProbe(async () => json({ name: "A123456", teams: ["copilot", "team-a"] }));

    await expect(fleetDevWhoami()).resolves.toEqual({ state: "ok", status: 200, ident: "A123456", teams: 2 });

    expect(fetch).toHaveBeenCalledTimes(2);
    expect(JSON.parse(String(fetch.mock.calls[0]![1]!.body))).toMatchObject({
      target: "api://dev-gcp.copilot.fleet-control/.default",
      user_token: "user-token",
    });
    expect(fetch.mock.calls[1]![0]).toBe("https://fleet-control.intern.dev.nav.no/apis/fleet.nav.no/v1alpha1/whoami");
    const init = fetch.mock.calls[1]![1]!;
    expect(init).toMatchObject({
      method: "GET",
      cache: "no-store",
      redirect: "error",
      headers: { Accept: "application/json", Authorization: "Bearer dev-obo" },
    });
    expect(Object.keys(init.headers as Record<string, string>).sort()).toEqual(["Accept", "Authorization"]);
    expect(init.body).toBeUndefined();
  });

  it("returns unavailable without fetching dev when token exchange fails", async () => {
    enableProbe();
    const errorSpy = vi.spyOn(console, "error").mockImplementation(() => {});
    const fetch = vi.fn<(url: string, init?: RequestInit) => Promise<Response>>(async () => json({}, 500));
    vi.stubGlobal("fetch", fetch);

    try {
      await expect(fleetDevWhoami()).resolves.toEqual({ state: "unavailable" });
    } finally {
      errorSpy.mockRestore();
    }
    expect(fetch).toHaveBeenCalledTimes(1);
    expect(fetch.mock.calls[0]![0]).toBe("http://texas/exchange");
    expect(redirect).not.toHaveBeenCalled();
    expect(notFound).not.toHaveBeenCalled();
  });

  it("does not call dev when the exchange finishes after the deadline", async () => {
    enableProbe();
    const fetch = vi.fn<(url: string, init?: RequestInit) => Promise<Response>>(async (url) =>
      url === "http://texas/exchange"
        ? new Promise<Response>((resolve) => setTimeout(() => resolve(json({ access_token: "late" })), 2100))
        : json({ name: "A123456", teams: [] })
    );
    vi.stubGlobal("fetch", fetch);
    vi.useFakeTimers();
    try {
      const pending = fleetDevWhoami();
      await vi.advanceTimersByTimeAsync(2000);
      await expect(pending).resolves.toEqual({ state: "unavailable" });
      await vi.advanceTimersByTimeAsync(500);
      expect(fetch.mock.calls.map((c) => String(c[0]))).toEqual(["http://texas/exchange"]);
    } finally {
      vi.useRealTimers();
    }
  });

  it("returns unavailable after 2000 ms when token exchange stalls", async () => {
    enableProbe();
    const fetch = vi.fn<(url: string, init?: RequestInit) => Promise<Response>>(() => new Promise(() => {}));
    vi.stubGlobal("fetch", fetch);
    vi.useFakeTimers();
    try {
      let settled = false;
      const pending = fleetDevWhoami().then((res) => {
        settled = true;
        return res;
      });
      await vi.advanceTimersByTimeAsync(1999);
      expect(settled).toBe(false);
      await vi.advanceTimersByTimeAsync(1);
      await expect(pending).resolves.toEqual({ state: "unavailable" });
      expect(settled).toBe(true);
      expect(fetch).toHaveBeenCalledTimes(1);
      expect(fetch.mock.calls[0]![0]).toBe("http://texas/exchange");
    } finally {
      vi.useRealTimers();
    }
  });

  it.each([
    ["dev-gcp", "true"],
    [undefined, "true"],
    ["prod-gcp", ""],
    ["prod-gcp", "false"],
    ["prod-gcp", undefined],
  ])("is disabled when cluster=%j and FLEET_DEV_PROBE=%j without fetching", async (cluster, flag) => {
    vi.stubEnv("NAIS_CLUSTER_NAME", cluster);
    vi.stubEnv("FLEET_DEV_PROBE", flag);
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "http://texas/exchange");
    const fetch = vi.fn();
    vi.stubGlobal("fetch", fetch);

    await expect(fleetDevWhoami()).resolves.toEqual({ state: "unavailable" });
    expect(fetch).not.toHaveBeenCalled();
  });

  it("returns unavailable 401 without redirect or fetch when there is no user token", async () => {
    enableProbe();
    vi.mocked(headers).mockResolvedValueOnce(new Headers());
    const fetch = vi.fn();
    vi.stubGlobal("fetch", fetch);

    await expect(fleetDevWhoami()).resolves.toEqual({ state: "unavailable", status: 401 });
    expect(fetch).not.toHaveBeenCalled();
    expect(redirect).not.toHaveBeenCalled();
    expect(notFound).not.toHaveBeenCalled();
  });

  it.each([401, 403])("returns unavailable for %i without calling redirect or notFound", async (status) => {
    enableProbe();
    mockExchangeAndProbe(async () => json({ message: "denied" }, status));

    await expect(fleetDevWhoami()).resolves.toEqual({ state: "unavailable", status });
    expect(redirect).not.toHaveBeenCalled();
    expect(notFound).not.toHaveBeenCalled();
  });

  it("returns unavailable on redirect response or fetch rejection", async () => {
    enableProbe();
    mockExchangeAndProbe(async () => new Response(null, { status: 302, headers: { Location: "https://other" } }));
    await expect(fleetDevWhoami()).resolves.toEqual({ state: "unavailable", status: 302 });

    mockExchangeAndProbe(async () => Promise.reject(new TypeError("redirect mode is set to error")));
    await expect(fleetDevWhoami()).resolves.toEqual({ state: "unavailable" });
    expect(redirect).not.toHaveBeenCalled();
    expect(notFound).not.toHaveBeenCalled();
  });

  it("cancels and returns unavailable for a body over 16 KiB", async () => {
    enableProbe();
    const cancel = vi.fn();
    const body = new ReadableStream<Uint8Array>({
      start(controller) {
        controller.enqueue(new Uint8Array(16 * 1024));
        controller.enqueue(new Uint8Array(1));
      },
      cancel,
    });
    mockExchangeAndProbe(async () => new Response(body, { status: 200 }));

    await expect(fleetDevWhoami()).resolves.toEqual({ state: "unavailable" });
    expect(cancel).toHaveBeenCalledOnce();
  });

  it("aborts a stalled body within the 2000 ms timeout and returns unavailable", async () => {
    enableProbe();
    const fetch = mockExchangeAndProbe(async (_url, init) => {
      const signal = init?.signal;
      const body = new ReadableStream<Uint8Array>({
        start(controller) {
          signal?.addEventListener("abort", () => controller.error(signal.reason), { once: true });
        },
      });
      return new Response(body, { status: 200 });
    });
    vi.useFakeTimers();
    try {
      const pending = fleetDevWhoami();
      await vi.advanceTimersByTimeAsync(1999);
      const signal = fetch.mock.calls[1]?.[1]?.signal;
      expect(signal?.aborted).toBe(false);
      await vi.advanceTimersByTimeAsync(1);
      expect(signal?.aborted).toBe(true);
      await expect(pending).resolves.toEqual({ state: "unavailable" });
    } finally {
      vi.useRealTimers();
    }
  });

  it.each([
    { name: "not-an-ident", teams: ["copilot"] },
    { name: "a123456", teams: ["copilot"] },
    { name: "A12345", teams: ["copilot"] },
    { teams: ["copilot"] },
    { name: "A123456", teams: [123] },
    { name: "A123456" },
  ])("returns unavailable when response payload is invalid: %j", async (payload) => {
    enableProbe();
    mockExchangeAndProbe(async () => json(payload));

    await expect(fleetDevWhoami()).resolves.toEqual({ state: "unavailable" });
  });

  it("returns unavailable on invalid JSON", async () => {
    enableProbe();
    mockExchangeAndProbe(async () => new Response("not-json", { status: 200 }));

    await expect(fleetDevWhoami()).resolves.toEqual({ state: "unavailable" });
  });
});

describe("killSwitchList", () => {
  it("passes a well-formed list", () => {
    const items = [{ scope: "global", reason: "r", setBy: "A123456", setAt: "x", setByOperator: true }];
    expect(killSwitchList({ kind: "KillSwitchList", items }).items).toEqual(items);
  });
  it.each([
    ["another kind", { kind: "MCPServerList", items: [] }],
    ["no items", { kind: "KillSwitchList" }],
    ["an unknown scope", { kind: "KillSwitchList", items: [{ scope: "ci" }] }],
    ["a short scope", { kind: "KillSwitchList", items: [{ scope: "team:" }] }],
    ["null", null],
    [
      "a malformed field",
      { kind: "KillSwitchList", items: [{ scope: "global", reason: {}, setBy: "A", setAt: "x", setByOperator: true }] },
    ],
  ])("treats %s as unavailable, never as off", (_, data) => {
    expect(() => killSwitchList(data)).toThrow(FleetControlError);
  });
});
