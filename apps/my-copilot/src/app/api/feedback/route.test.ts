import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/auth", () => ({
  getUser: vi.fn(),
  getUserToken: vi.fn(),
}));

import { getUser, getUserToken } from "@/lib/auth";
import { POST } from "./route";

afterEach(() => {
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const postReq = (body: unknown) =>
  new Request("https://ki-utvikling.nav.no/api/feedback", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: typeof body === "string" ? body : JSON.stringify(body),
  });

describe("POST /api/feedback", () => {
  it("forwards with OBO token when logged in", async () => {
    vi.stubEnv("NAIS_CLUSTER_NAME", "prod-gcp");
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "http://texas.invalid/exchange");
    vi.mocked(getUser).mockResolvedValue({
      firstName: "Ola",
      lastName: "Nordmann",
      email: "ola@nav.no",
      groups: [],
    });
    vi.mocked(getUserToken).mockResolvedValue("user-jwt");

    const fetchMock = vi.fn(async (url: string) => {
      if (url === "http://texas.invalid/exchange") {
        return Response.json({
          access_token: "obo-jwt",
          issued_token_type: "jwt",
          token_type: "Bearer",
          expires_in: 60,
        });
      }
      return Response.json({ ok: true });
    });
    vi.stubGlobal("fetch", fetchMock);

    const res = await POST(postReq({ page: "/min-side/budsjett", item: "opus", useful: true }));
    expect(res.status).toBe(200);
    expect(await res.json()).toEqual({ ok: true });

    expect(fetchMock).toHaveBeenCalledTimes(2);
    expect(fetchMock).toHaveBeenNthCalledWith(
      1,
      "http://texas.invalid/exchange",
      expect.objectContaining({
        method: "POST",
        body: JSON.stringify({
          identity_provider: "entra_id",
          target: "api://prod-gcp.copilot.copilot-api/.default",
          user_token: "user-jwt",
        }),
      })
    );
    expect(fetchMock).toHaveBeenNthCalledWith(
      2,
      "http://copilot-api/api/v1/feedback",
      expect.objectContaining({
        method: "POST",
        headers: expect.objectContaining({
          "Content-Type": "application/json",
          Authorization: "Bearer obo-jwt",
        }),
        body: JSON.stringify({ page: "/min-side/budsjett", item: "opus", useful: true }),
      })
    );
  });

  it("forwards anonymously without Authorization header when not logged in", async () => {
    vi.stubEnv("NAIS_CLUSTER_NAME", "prod-gcp");
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "http://texas.invalid/exchange");
    vi.mocked(getUser).mockResolvedValue(null);
    vi.mocked(getUserToken).mockResolvedValue("forged-header-token");

    const fetchMock = vi.fn().mockResolvedValue(Response.json({ ok: true }));
    vi.stubGlobal("fetch", fetchMock);

    const res = await POST(postReq({ page: "/retningslinjer", useful: false }));
    expect(res.status).toBe(200);
    expect(await res.json()).toEqual({ ok: true });

    expect(fetchMock).toHaveBeenCalledTimes(1);
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe("http://copilot-api/api/v1/feedback");
    expect(init.method).toBe("POST");
    expect(init.body).toBe(JSON.stringify({ page: "/retningslinjer", item: "", useful: false }));
    expect((init.headers as Record<string, string>).Authorization).toBeUndefined();
  });

  it.each([
    ["malformed JSON", "{bad"],
    ["missing useful", { page: "/retningslinjer" }],
    ["non-boolean useful", { page: "/retningslinjer", useful: "yes" }],
    ["non-string page", { page: 123, useful: true }],
    ["non-string item", { page: "/retningslinjer", item: 42, useful: true }],
  ])("rejects %s with 400 without calling backend", async (_name, body) => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);

    const res = await POST(postReq(body));
    expect(res.status).toBe(400);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it.each([
    [400, "invalid_request"],
    [429, "rate_limited"],
    [503, "service_unavailable"],
  ])("passes through backend %i (%s)", async (status, code) => {
    vi.mocked(getUser).mockResolvedValue(null);
    vi.stubGlobal(
      "fetch",
      vi
        .fn()
        .mockResolvedValue(
          new Response(JSON.stringify({ type: `https://copilot-api.nav.no/errors/${code}` }), { status })
        )
    );

    const res = await POST(postReq({ page: "/retningslinjer", useful: true }));
    expect(res.status).toBe(status);
    expect(await res.json()).toEqual({ error: code });
  });
});
