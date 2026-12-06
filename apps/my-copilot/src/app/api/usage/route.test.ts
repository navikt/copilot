import { beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/auth", () => ({ getUser: vi.fn(), getUserToken: vi.fn() }));
vi.mock("@/lib/backend-api", () => ({ backendRequest: vi.fn() }));

import { getUser, getUserToken } from "@/lib/auth";
import { backendRequest } from "@/lib/backend-api";
import { GET as credits } from "../credits/route";
import { GET as usage } from "./route";

beforeEach(() => {
  vi.resetAllMocks();
  vi.mocked(getUser).mockResolvedValue({ firstName: "", lastName: "", email: "", groups: [] });
  vi.mocked(getUserToken).mockResolvedValue("test-user-token");
});

describe.each([
  ["usage", usage, ""],
  ["credits", credits, "/daily-credits"],
] as const)("GET /api/%s", (name, get, suffix) => {
  const request = new Request(`https://example.test/api/${name}`);

  it("requests the backend's self lookup with the caller's token", async () => {
    vi.mocked(backendRequest).mockResolvedValue([]);
    expect((await get(request)).status).toBe(200);
    expect(backendRequest).toHaveBeenCalledExactlyOnceWith(
      `/api/v1/copilot/usage/user/%40me${suffix}?days=30`,
      "test-user-token"
    );
  });

  it("does not request usage without a signed-in user", async () => {
    vi.mocked(getUser).mockResolvedValue(null);
    expect((await get(request)).status).toBe(401);
    expect(backendRequest).not.toHaveBeenCalled();
  });

  it("does not request usage without a user token", async () => {
    vi.mocked(getUserToken).mockResolvedValue(null);
    expect((await get(request)).status).toBe(401);
    expect(backendRequest).not.toHaveBeenCalled();
  });
});
