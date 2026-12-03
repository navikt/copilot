import { afterEach, expect, it, vi } from "vitest";
import { backendRequest } from "./backend-api";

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
