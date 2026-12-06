import { afterEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/auth", () => ({ getUser: vi.fn(async () => ({ name: "a" })), getUserToken: vi.fn(async () => "t") }));
vi.mock("@/lib/backend-api", async (orig) => ({
  ...(await orig<typeof import("@/lib/backend-api")>()),
  backendRequest: vi.fn(),
}));

import { BackendApiError, backendRequest } from "@/lib/backend-api";
import { GET } from "./route";

afterEach(() => vi.restoreAllMocks());

describe("GET /api/budget/global", () => {
  it("passes a backend 403 through and names the config to check", async () => {
    vi.mocked(backendRequest).mockRejectedValue(new BackendApiError(403));
    const err = vi.spyOn(console, "error").mockImplementation(() => {});
    const res = await GET();
    expect(res.status).toBe(403);
    expect(await res.json()).toEqual({ error: "forbidden" });
    expect(err).toHaveBeenCalledWith(expect.stringContaining("MY_COPILOT_CLIENT_ID"));
  });

  it("logs and returns 500 for other failures", async () => {
    vi.mocked(backendRequest).mockRejectedValue(new BackendApiError(502));
    const err = vi.spyOn(console, "error").mockImplementation(() => {});
    expect((await GET()).status).toBe(500);
    expect(err).toHaveBeenCalled();
  });
});
