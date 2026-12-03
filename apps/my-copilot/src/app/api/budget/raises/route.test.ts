import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/auth", () => ({ getUser: vi.fn(async () => ({ name: "a" })), getUserToken: vi.fn(async () => "t") }));
vi.mock("@/lib/backend-api", async (orig) => ({
  ...(await orig<typeof import("@/lib/backend-api")>()),
  backendRequest: vi.fn(),
}));

import { BackendApiError, backendRequest } from "@/lib/backend-api";
import { POST } from "./route";

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

const req = (body: unknown, key: string | null = "k1") =>
  new Request("http://x/api/budget/raises", {
    method: "POST",
    headers: key ? { "Idempotency-Key": key } : {},
    body: JSON.stringify(body),
  });

describe("POST /api/budget/raises", () => {
  it("forwards only the known fields and the idempotency key, never an amount", async () => {
    vi.mocked(backendRequest).mockResolvedValue({ budgetUsd: 300 });
    const res = await POST(
      req({ category: "koding", expectedValue: "spare_tid", amount: 5000, githubLogin: "kari", freeText: " " })
    );
    expect(res.status).toBe(201);
    const [path, , init] = vi.mocked(backendRequest).mock.calls[0];
    expect(path).toBe("/api/v1/copilot/budget/raises");
    expect(init?.headers).toEqual({ "Idempotency-Key": "k1" });
    expect(JSON.parse(init?.body as string)).toEqual({ category: "koding", expectedValue: "spare_tid" });
  });

  it("refuses a request without an idempotency key", async () => {
    expect((await POST(req({}, null))).status).toBe(400);
    expect(backendRequest).not.toHaveBeenCalled();
  });

  it("reports a backend fetch timeout as a pending raise", async () => {
    const actual = await vi.importActual<typeof import("@/lib/backend-api")>("@/lib/backend-api");
    vi.mocked(backendRequest).mockImplementationOnce(actual.backendRequest);
    vi.stubEnv("NAIS_CLUSTER_NAME", "");
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "");
    const aborted = vi.fn();
    vi.stubGlobal(
      "fetch",
      (_url: string, { signal }: RequestInit) =>
        new Promise((_resolve, reject) => {
          signal?.addEventListener(
            "abort",
            () => {
              aborted();
              reject(signal.reason);
            },
            { once: true }
          );
        })
    );
    vi.useFakeTimers();

    const response = POST(req({ category: "koding", expectedValue: "spare_tid" }));
    await vi.advanceTimersByTimeAsync(15_000);
    expect(aborted).not.toHaveBeenCalled();
    await vi.advanceTimersByTimeAsync(20_000);

    const res = await response;
    expect(res.status).toBe(502);
    expect(await res.json()).toEqual({ error: "github_error", raise: { status: "pending" } });
  });

  it.each([
    [409, "cap_reached"],
    [409, "not_open"],
    [409, "own_budget"],
    [503, "budget_writes_unavailable"],
    [502, "github_error"],
  ])("passes backend %i %s through", async (status, code) => {
    vi.mocked(backendRequest).mockRejectedValue(new BackendApiError(status, code));
    const res = await POST(req({ category: "koding", expectedValue: "spare_tid" }));
    expect(res.status).toBe(status);
    expect(await res.json()).toEqual({ error: code });
  });
});

describe("POST /api/budget/raises without a login", () => {
  it("answers 401 and calls nothing", async () => {
    const auth = await import("@/lib/auth");
    vi.mocked(auth.getUser).mockResolvedValueOnce(null);
    const res = await POST(req({ category: "koding", expectedValue: "spare_tid" }));
    expect(res.status).toBe(401);
    expect(backendRequest).not.toHaveBeenCalled();
  });
});

describe("POST /api/budget/raises, 5xx without a code", () => {
  it.each([502, 503])("answers 502 failed for a bare %i", async (status) => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    vi.mocked(backendRequest).mockRejectedValue(new BackendApiError(status));
    const res = await POST(req({ category: "koding", expectedValue: "spare_tid" }));
    expect(res.status).toBe(502);
    expect(await res.json()).toEqual({ error: "failed" });
  });
});
