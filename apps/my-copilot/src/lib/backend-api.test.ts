import { afterEach, expect, it, vi } from "vitest";
import { backendRequest, exchangeTokenForAudience } from "./backend-api";

afterEach(() => {
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
});

it("preserves the original fetch error when write outcome tracking is omitted", async () => {
  vi.stubEnv("NAIS_CLUSTER_NAME", "");
  vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "");
  const originalError = new TypeError("fetch failed");
  vi.stubGlobal("fetch", vi.fn().mockRejectedValue(originalError));

  await expect(backendRequest("/api/v1/budget", "test-token")).rejects.toBe(originalError);
});

it("refuses redirects on token exchange", async () => {
  vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", "http://texas/exchange");
  const fetchMock = vi
    .fn<(input: RequestInfo | URL, init?: RequestInit) => Promise<Response>>()
    .mockResolvedValue(new Response(JSON.stringify({ access_token: "obo-token" }), { status: 200 }));
  vi.stubGlobal("fetch", fetchMock);

  await expect(exchangeTokenForAudience("user-token", "api://dev-gcp.copilot.fleet-control/.default")).resolves.toBe(
    "obo-token"
  );
  expect(fetchMock.mock.calls[0]?.[1]).toMatchObject({ redirect: "error" });
});
