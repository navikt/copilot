import { afterEach, describe, expect, it, vi } from "vitest";

const { warn } = vi.hoisted(() => ({ warn: vi.fn() }));
vi.mock("@/lib/logger", () => ({ getLoggerWithTraceContext: () => ({ info: vi.fn(), warn, error: vi.fn() }) }));
vi.mock("@/lib/auth", () => ({
  getUser: vi.fn(async () => ({ name: "Kari Nordmann", email: "kari@nav.no", NAVident: "Z123456" })),
  getUserToken: vi.fn(async () => "t"),
}));
vi.mock("@/lib/backend-api", async (orig) => ({
  ...(await orig<typeof import("@/lib/backend-api")>()),
  backendRequest: vi.fn(),
}));

import { BackendApiError, backendRequest } from "@/lib/backend-api";
import { budgetProxy } from "./proxy";

afterEach(() => {
  vi.clearAllMocks();
});

describe("budgetProxy logging", () => {
  it.each([
    [new BackendApiError(503, "budget_writes_unavailable"), 503, { error: "budget_writes_unavailable" }],
    [new BackendApiError(500), 502, { error: "failed" }],
    [new TypeError("fetch failed"), 502, { error: "failed" }],
  ])("warns on %s without user data, response unchanged", async (err, status, body) => {
    vi.mocked(backendRequest).mockRejectedValue(err);
    const res = await budgetProxy("/profile");
    expect(res.status).toBe(status);
    expect(await res.json()).toEqual(body);
    expect(warn).toHaveBeenCalledOnce();
    const logged = JSON.stringify(warn.mock.calls[0], (_k, v) => (v instanceof Error ? v.message : v));
    expect(logged).toContain("/profile");
    expect(logged).not.toMatch(/Kari|kari@nav\.no|Z123456/);
  });

  it("does not warn on 4xx", async () => {
    vi.mocked(backendRequest).mockRejectedValue(new BackendApiError(409, "cap_reached"));
    expect((await budgetProxy("/raises", { method: "POST" })).status).toBe(409);
    expect(warn).not.toHaveBeenCalled();
  });
});
