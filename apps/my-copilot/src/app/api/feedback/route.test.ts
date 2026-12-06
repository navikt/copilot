import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/auth", () => ({
  getUser: vi.fn(),
  getUserToken: vi.fn(),
}));

import { getUser, getUserToken } from "@/lib/auth";
import { GET, POST } from "./route";

afterEach(() => {
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const postReq = (body: unknown, headers: Record<string, string> = {}) =>
  new Request("https://ki-utvikling.nav.no/api/feedback", {
    method: "POST",
    headers: { "Content-Type": "application/json", ...headers },
    body: typeof body === "string" ? body : JSON.stringify(body),
  });

it("reads public article totals and writes a reaction without consulting the session", async () => {
  const page = "/nyheter/april-2026";
  const totals = { "thumbs-up": 0, celebration: 0, thinking: 0, heart: 1 };
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce(Response.json(totals))
    .mockResolvedValueOnce(Response.json({ ok: true }));
  vi.stubGlobal("fetch", fetchMock);
  vi.mocked(getUser).mockClear();
  vi.mocked(getUserToken).mockClear();

  const res = await GET(new Request(`https://ki-utvikling.nav.no/api/feedback?${new URLSearchParams({ page })}`));
  expect(await res.json()).toEqual(totals);
  expect(res.headers.get("Cache-Control")).toBe("no-store");
  expect((await POST(postReq({ page, item: "reaction:heart", useful: true }))).status).toBe(200);
  expect(getUser).not.toHaveBeenCalled();
  expect(getUserToken).not.toHaveBeenCalled();
  expect(fetchMock).toHaveBeenNthCalledWith(
    1,
    `http://copilot-api/api/v1/feedback?${new URLSearchParams({ page })}`,
    expect.objectContaining({ headers: { "Content-Type": "application/json" } })
  );
  expect(fetchMock).toHaveBeenNthCalledWith(
    2,
    "http://copilot-api/api/v1/feedback",
    expect.objectContaining({ method: "POST", headers: { "Content-Type": "application/json" } })
  );
});

it("reads public tool counts without a session and forwards the read rate limit", async () => {
  const totals = { "agent:accessibility-agent": { useful: 1, notUseful: 0 } };
  const fetchMock = vi
    .fn()
    .mockResolvedValueOnce(Response.json(totals))
    .mockResolvedValueOnce(Response.json({ type: "https://ki-utvikling.nav.no/errors/rate_limited" }, { status: 429 }));
  vi.stubGlobal("fetch", fetchMock);
  vi.mocked(getUser).mockClear();

  const request = new Request("https://ki-utvikling.nav.no/api/feedback?page=%2Fverktoy");
  const response = await GET(request);
  expect(await response.json()).toEqual(totals);
  expect(response.headers.get("Cache-Control")).toBe("no-store");
  expect((await GET(request)).status).toBe(429);
  expect(fetchMock).toHaveBeenCalledWith(
    "http://copilot-api/api/v1/feedback?page=%2Fverktoy",
    expect.objectContaining({ headers: { "Content-Type": "application/json" } })
  );
  expect(getUser).not.toHaveBeenCalled();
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

    const res = await POST(
      postReq({ page: "/min-side/budsjett", item: "opus", useful: true }, { Authorization: "Bearer user-jwt" })
    );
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

  it("forwards anonymously without Authorization header when Authorization is absent", async () => {
    vi.stubEnv("NAIS_CLUSTER_NAME", "prod-gcp");
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "http://texas.invalid/exchange");
    vi.mocked(getUser).mockResolvedValue(null);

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

  it("returns 413 before JSON parsing or upstream call on an oversized streaming body without Content-Length", async () => {
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);
    vi.mocked(getUser).mockClear();

    let pulls = 0;
    const chunk = new Uint8Array(4096).fill(97); // 'a'
    const stream = new ReadableStream<Uint8Array>({
      pull(controller) {
        pulls++;
        if (pulls <= 10) {
          controller.enqueue(chunk);
        } else {
          controller.close();
        }
      },
    });
    const req = new Request("https://ki-utvikling.nav.no/api/feedback", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: stream,
      duplex: "half",
    } as RequestInit);
    expect(req.headers.get("content-length")).toBeNull();

    const res = await POST(req);
    expect(res.status).toBe(413);
    expect(pulls).toBeLessThan(10);
    expect(getUser).not.toHaveBeenCalled();
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("returns 401 instead of downgrading to anonymous when Authorization is present but introspection fails", async () => {
    vi.stubEnv("NAIS_CLUSTER_NAME", "prod-gcp");
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "http://texas.invalid/exchange");
    vi.mocked(getUser).mockResolvedValue(null);
    vi.mocked(getUserToken).mockResolvedValue("expired-jwt");

    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);

    const res = await POST(postReq({ page: "/retningslinjer", useful: true }, { Authorization: "Bearer expired-jwt" }));
    expect(res.status).toBe(401);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("returns 401 when Authorization header is present but empty", async () => {
    vi.mocked(getUser).mockResolvedValue(null);
    const fetchMock = vi.fn();
    vi.stubGlobal("fetch", fetchMock);

    const res = await POST(postReq({ page: "/retningslinjer", useful: true }, { Authorization: "" }));
    expect(res.status).toBe(401);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("returns 401 instead of downgrading when session exists but token exchange fails", async () => {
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
        return new Response("exchange failed", { status: 400 });
      }
      return Response.json({ ok: true });
    });
    vi.stubGlobal("fetch", fetchMock);

    const res = await POST(postReq({ page: "/retningslinjer", useful: true }, { Authorization: "Bearer user-jwt" }));
    expect(res.status).toBe(401);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith("http://texas.invalid/exchange", expect.anything());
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
