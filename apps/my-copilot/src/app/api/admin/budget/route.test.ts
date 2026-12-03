import { beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("@/lib/auth", () => ({ getUser: vi.fn(), getUserToken: vi.fn(), isAdmin: vi.fn() }));
vi.mock("@/lib/backend-api", async (orig) => ({
  ...(await orig<typeof import("@/lib/backend-api")>()),
  backendRequest: vi.fn(),
}));

import { getUserToken, isAdmin } from "@/lib/auth";
import { BackendApiError, backendRequest } from "@/lib/backend-api";
import { GET as raises } from "./raises/route";
import { GET as users } from "./users/route";
import { GET as freeText } from "./raises/[id]/free-text/route";

const id = "0b5c6f3e-1111-4222-8333-444455556666";
const text = () =>
  freeText(new Request(`http://x/api/admin/budget/raises/${id}/free-text`), { params: Promise.resolve({ id }) });

beforeEach(() => {
  vi.mocked(backendRequest).mockReset();
  vi.mocked(isAdmin).mockReturnValue(true);
  vi.mocked(getUserToken).mockResolvedValue("token");
});

describe("/api/admin/budget/*", () => {
  it("answers 404 to non-admins on every route without calling copilot-api", async () => {
    vi.mocked(isAdmin).mockReturnValue(false);
    const responses = await Promise.all([
      raises(new Request("http://x/api/admin/budget/raises")),
      users(new Request("http://x/api/admin/budget/users")),
      text(),
    ]);
    for (const res of responses) {
      expect(res.status).toBe(404);
      expect(res.headers.get("Cache-Control")).toBe("no-store");
    }
    expect(backendRequest).not.toHaveBeenCalled();
  });

  it("forwards only known filters, no-store", async () => {
    vi.mocked(backendRequest).mockResolvedValue({ raises: [] });
    const res = await raises(
      new Request("http://x/api/admin/budget/raises?month=2026-12&login=kari&status=failed&x=1&team=")
    );
    expect(res.status).toBe(200);
    expect(res.headers.get("Cache-Control")).toBe("no-store");
    expect(vi.mocked(backendRequest).mock.calls[0][0]).toBe(
      "/api/v1/admin/budget/raises?month=2026-12&login=kari&status=failed"
    );
  });

  it("forwards users with the month", async () => {
    vi.mocked(backendRequest).mockResolvedValue({ users: [] });
    await users(new Request("http://x/api/admin/budget/users?month=2026-11"));
    expect(vi.mocked(backendRequest).mock.calls[0][0]).toBe("/api/v1/admin/budget/users?month=2026-11");
  });

  it("answers 401 without a token", async () => {
    vi.mocked(getUserToken).mockResolvedValue(null);
    expect((await raises(new Request("http://x/api/admin/budget/raises"))).status).toBe(401);
  });

  it("passes the free text through on success", async () => {
    vi.mocked(backendRequest).mockResolvedValue({ id, freeText: "hei" });
    const res = await text();
    expect(vi.mocked(backendRequest).mock.calls[0][0]).toBe(`/api/v1/admin/budget/raises/${id}/free-text`);
    expect(await res.json()).toEqual({ id, freeText: "hei" });
  });

  it("returns 503 without text when the audit row cannot be written", async () => {
    vi.spyOn(console, "error").mockImplementation(() => {});
    vi.mocked(backendRequest).mockRejectedValue(new BackendApiError(503, "budget_writes_unavailable"));
    const res = await text();
    expect(res.status).toBe(503);
    expect(res.headers.get("Cache-Control")).toBe("no-store");
    expect(await res.json()).toEqual({ error: "budget_writes_unavailable" });
  });

  it("refuses a malformed id without calling copilot-api", async () => {
    const res = await freeText(new Request("http://x/"), { params: Promise.resolve({ id: "..%2Fusers" }) });
    expect(res.status).toBe(404);
    expect(res.headers.get("Cache-Control")).toBe("no-store");
    expect(backendRequest).not.toHaveBeenCalled();
  });

  it.each([400, 401, 404])("passes backend %i through", async (status) => {
    vi.mocked(backendRequest).mockRejectedValue(new BackendApiError(status, "x"));
    expect((await raises(new Request("http://x/api/admin/budget/raises"))).status).toBe(status);
  });
});
