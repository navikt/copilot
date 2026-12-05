import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/auth", () => ({ getUser: vi.fn(async () => ({ name: "a" })), getUserToken: vi.fn(async () => "t") }));
vi.mock("@/lib/backend-api", { spy: true });

import { backendRequest } from "@/lib/backend-api";
import { getUser, getUserToken } from "@/lib/auth";
import { GET, POST } from "./route";

beforeEach(() => {
  vi.stubEnv("NAIS_CLUSTER_NAME", "");
  vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "");
});

afterEach(() => {
  vi.clearAllMocks();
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

describe("GET /api/budget/raises", () => {
  it("uses only the user token and disables caching in both directions", async () => {
    const history = { raises: [{ freeText: "Fiktiv fritekst" }] };
    vi.mocked(getUserToken).mockResolvedValueOnce("user-token");
    vi.mocked(backendRequest).mockResolvedValueOnce(history);

    const res = await GET();
    expect(backendRequest).toHaveBeenCalledExactlyOnceWith("/api/v1/copilot/budget/raises", "user-token", {
      cache: "no-store",
    });
    expect(res.status).toBe(200);
    expect(res.headers.get("Cache-Control")).toBe("no-store");
    expect(await res.json()).toEqual(history);
  });

  it.each(["user", "user token"])("does not call the backend without a %s", async (missing) => {
    if (missing === "user") vi.mocked(getUser).mockResolvedValueOnce(null);
    else vi.mocked(getUserToken).mockResolvedValueOnce(null);
    const res = await GET();
    expect(res.status).toBe(401);
    expect(res.headers.get("Cache-Control")).toBe("no-store");
    expect(backendRequest).not.toHaveBeenCalled();
  });
});

describe("POST /api/budget/raises", () => {
  it("forwards the chosen amount and form fields, never the remaining budget or login", async () => {
    vi.mocked(backendRequest).mockResolvedValueOnce({ budgetUsd: 300 });
    const res = await POST(
      req({
        category: "koding",
        expectedValue: "spare_tid",
        amountUsd: 300,
        remainingCents: 0,
        githubLogin: "kari",
        freeText: " ",
      })
    );
    expect(res.status).toBe(201);
    const [path, , init] = vi.mocked(backendRequest).mock.calls[0];
    expect(path).toBe("/api/v1/copilot/budget/raises");
    expect(init?.headers).toEqual({ "Idempotency-Key": "k1" });
    expect(JSON.parse(init?.body as string)).toEqual({
      amountUsd: 300,
      category: "koding",
      expectedValue: "spare_tid",
    });
  });

  it("refuses a request without an idempotency key", async () => {
    expect((await POST(req({}, null))).status).toBe(400);
    expect(backendRequest).not.toHaveBeenCalled();
  });

  it("refuses a JSON null body without calling the backend", async () => {
    const res = await POST(req(null));
    expect(res.status).toBe(400);
    expect(await res.json()).toEqual({
      error: "invalid_request",
      reason: "Forespørselen må inneholde et JSON-objekt.",
    });
    expect(backendRequest).not.toHaveBeenCalled();
  });

  it("reports a backend fetch timeout as a pending raise", async () => {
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

  it.each(["before headers", "while reading the body"])(
    "reports an upstream disconnect %s as pending",
    async (when) => {
      const disconnect = new TypeError("fetch failed", { cause: new Error("socket closed") });
      const fetch = vi.fn();
      if (when === "before headers") {
        fetch.mockRejectedValue(disconnect);
      } else {
        const body = new ReadableStream({ start: (controller) => controller.error(disconnect) });
        fetch.mockResolvedValue(new Response(body, { status: 201 }));
      }
      vi.stubGlobal("fetch", fetch);

      const res = await POST(req({ category: "koding", expectedValue: "spare_tid" }));
      expect(fetch).toHaveBeenCalledOnce();
      expect(res.status).toBe(502);
      expect(await res.json()).toEqual({ error: "github_error", raise: { status: "pending" } });
    }
  );

  it("returns 403 when the backend rejects the raise and the body disconnects", async () => {
    const body = new ReadableStream({ start: (controller) => controller.error(new TypeError("socket closed")) });
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(body, { status: 403 })));

    const res = await POST(req({ category: "koding", expectedValue: "spare_tid" }));
    expect(res.status).toBe(403);
    expect(await res.json()).toEqual({ error: "request_failed" });
  });

  it("keeps a token exchange failure separate from a dispatched raise", async () => {
    vi.stubEnv("NAIS_CLUSTER_NAME", "test");
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "http://token-exchange");
    const fetch = vi.fn().mockRejectedValue(new TypeError("fetch failed"));
    vi.stubGlobal("fetch", fetch);

    const res = await POST(req({ category: "koding", expectedValue: "spare_tid" }));
    expect(fetch).toHaveBeenCalledOnce();
    expect(fetch).toHaveBeenCalledWith("http://token-exchange", expect.anything());
    expect(res.status).toBe(502);
    expect(await res.json()).toEqual({ error: "failed" });
  });

  it.each([
    [409, "cap_reached"],
    [409, "not_open"],
    [409, "own_budget"],
    [503, "budget_writes_unavailable"],
    [502, "github_error"],
    [504, "github_error"],
  ])("passes backend %i %s through", async (status, code) => {
    vi.stubGlobal(
      "fetch",
      vi.fn().mockResolvedValue(Response.json({ type: `https://copilot-api.nav.no/errors/${code}` }, { status }))
    );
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

describe("POST /api/budget/raises, gateway errors without a copilot-api problem", () => {
  it.each([
    [502, ""],
    [503, JSON.stringify({ type: "https://gateway.example/errors/unavailable" })],
    [504, "<h1>Gateway timeout</h1>"],
  ])("reports an unstructured %i as a pending raise", async (status, body) => {
    vi.stubGlobal("fetch", vi.fn().mockResolvedValue(new Response(body, { status })));
    const res = await POST(req({ category: "koding", expectedValue: "spare_tid" }));
    expect(res.status).toBe(502);
    expect(await res.json()).toEqual({ error: "github_error", raise: { status: "pending" } });
  });
});
