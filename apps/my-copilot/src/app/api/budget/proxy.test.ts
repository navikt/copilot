import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const { warn } = vi.hoisted(() => ({ warn: vi.fn() }));
vi.mock("@/lib/logger", () => ({ getLoggerWithTraceContext: () => ({ info: vi.fn(), warn, error: vi.fn() }) }));
vi.mock("@/lib/auth", () => ({
  getUser: vi.fn(async () => ({ name: "Kari Nordmann", email: "kari@nav.no", NAVident: "Z123456" })),
  getUserToken: vi.fn(async () => "t"),
}));
import { GET as getOptions } from "./options/route";
import { GET as getProfile, PUT as putProfile } from "./profile/route";
import { budgetProxy } from "./proxy";

beforeEach(() => {
  vi.stubEnv("NAIS_CLUSTER_NAME", "");
  vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "");
});

afterEach(() => {
  vi.clearAllMocks();
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
});

describe.each([
  ["GET /options", getOptions],
  ["GET /profile", getProfile],
  ["PUT /profile", () => putProfile(new Request("http://x/api/budget/profile", { method: "PUT", body: "{}" }))],
])("%s", (_route, request) => {
  it("keeps a 403 when the backend body disconnects", async () => {
    const body = new ReadableStream({ start: (controller) => controller.error(new TypeError("socket closed")) });
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(body, { status: 403 })));

    const res = await request();
    expect(res.status).toBe(403);
    expect(await res.json()).toEqual({ error: "request_failed" });
    expect(warn).not.toHaveBeenCalled();
  });

  it("passes through a 503 with a foreign problem type", async () => {
    const response = Response.json({ type: "https://gateway.example/errors/unavailable" }, { status: 503 });
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response));

    const res = await request();
    expect(res.status).toBe(503);
    expect(await res.json()).toEqual({ error: "unavailable" });
  });

  it("returns 502 failed after a transport error", async () => {
    vi.stubGlobal("fetch", vi.fn().mockRejectedValue(new TypeError("fetch failed")));

    const res = await request();
    expect(res.status).toBe(502);
    expect(await res.json()).toEqual({ error: "failed" });
  });
});

describe("budgetProxy logging", () => {
  it.each([
    [
      Response.json({ type: "https://copilot-api.nav.no/errors/budget_writes_unavailable" }, { status: 503 }),
      503,
      { error: "budget_writes_unavailable" },
    ],
    [new Response(null, { status: 500 }), 502, { error: "failed" }],
    [new TypeError("fetch failed"), 502, { error: "failed" }],
  ])("warns on %s without user data, response unchanged", async (result, status, body) => {
    const fetch = vi.fn();
    vi.stubGlobal("fetch", result instanceof Error ? fetch.mockRejectedValue(result) : fetch.mockResolvedValue(result));
    const res = await budgetProxy("/profile");
    expect(res.status).toBe(status);
    expect(await res.json()).toEqual(body);
    expect(warn).toHaveBeenCalledOnce();
    const logged = JSON.stringify(warn.mock.calls[0], (_k, v) => (v instanceof Error ? v.message : v));
    expect(logged).toContain("/profile");
    expect(logged).not.toMatch(/Kari|kari@nav\.no|Z123456/);
  });

  it("does not warn on 4xx", async () => {
    const response = Response.json({ type: "https://copilot-api.nav.no/errors/cap_reached" }, { status: 409 });
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(response));
    expect((await budgetProxy("/raises", { method: "POST" })).status).toBe(409);
    expect(warn).not.toHaveBeenCalled();
  });
});
