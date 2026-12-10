import { vi } from "vitest";

vi.mock("next/headers", () => ({ headers: vi.fn(async () => new Headers()) }));
vi.mock("next/navigation", () => ({
  notFound: vi.fn(() => {
    throw new Error("NEXT_NOT_FOUND");
  }),
  redirect: vi.fn(),
}));
vi.mock("@/lib/auth", () => ({ getUser: vi.fn(async () => ({ name: "A" })), getUserToken: vi.fn(async () => "t") }));
const api = vi.hoisted(() => ({
  whoami: vi.fn(),
  createRepoBinding: vi.fn(),
  revokeRepoBinding: vi.fn(),
}));
vi.mock("@/lib/fleet-control", async (orig) => ({
  ...(await orig<typeof import("@/lib/fleet-control")>()),
  fleetApi: api,
}));

import { FleetControlError } from "@/lib/fleet-control";
import { POST } from "./route";

// Fake values only: the repo is public.
const GH = { id: 111, owner_id: 222, full_name: "navikt/demo", private: true, default_branch: "trunk" };
const SAME = { origin: "https://my.nav.no", host: "my.nav.no" };
const post = (body: unknown) => POST({ headers: new Headers(SAME), json: async () => body } as unknown as Request);
let gh: ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
  Object.values(api).forEach((f) => f.mockReset());
  api.whoami.mockResolvedValue({ name: "A", teams: ["team-a"] });
  gh = vi.fn(async () => Response.json(GH));
  vi.stubGlobal("fetch", gh);
});

describe("POST /api/fleet/repo-tilgang", () => {
  it("creates with the id from GitHub, never the client's, in the chosen team", async () => {
    const res = await post({ action: "create", team: "team-a", repository: "navikt/demo", repositoryID: 999 });
    expect(res.status).toBe(200);
    expect(gh.mock.calls[0][0]).toBe("http://copilot-api/api/v1/fleet/repos/navikt/demo");
    expect(gh.mock.calls[0][1].headers.Authorization).toBe("Bearer t");
    expect(api.createRepoBinding).toHaveBeenCalledWith("team-a", expect.stringMatching(/^demo-/), {
      repositoryID: 111,
      repositoryOwnerID: 222,
      namespace: "team-a",
      defaultBranch: "trunk",
    });
  });

  it("refuses a team the person is not in, before GitHub or fleet-control", async () => {
    const res = await post({ action: "create", team: "team-b", repository: "navikt/demo" });
    expect(res.status).toBe(403);
    expect(gh).not.toHaveBeenCalled();
    expect(api.createRepoBinding).not.toHaveBeenCalled();
    expect((await post({ action: "revoke", team: "team-b", name: "x", reason: "r" })).status).toBe(403);
    expect(api.revokeRepoBinding).not.toHaveBeenCalled();
  });

  it.each(["https://github.com/navikt/demo", "navikt/../x", "navikt/demo ", "navikt", "octocat/demo"])(
    "refuses %j before any GitHub call",
    async (repository) => {
      expect((await post({ action: "create", team: "team-a", repository })).status).toBe(400);
      expect(gh).not.toHaveBeenCalled();
    }
  );

  it.each([
    ["network error", () => Promise.reject(new Error("down")), 503],
    ["copilot-api 403", async () => new Response("{}", { status: 403 }), 503],
    ["GitHub unavailable", async () => new Response("{}", { status: 503 }), 503],
    ["bad shape", async () => Response.json({ id: "111" }), 503],
    ["not found", async () => new Response("{}", { status: 404 }), 404],
  ])("fails closed when GitHub gives %s", async (_, answer, status) => {
    gh.mockImplementation(answer);
    const res = await post({ action: "create", team: "team-a", repository: "navikt/demo" });
    expect(res.status).toBe(status);
    expect(api.createRepoBinding).not.toHaveBeenCalled();
  });

  it("revokes with a reason of 500 characters, refuses 501", async () => {
    expect((await post({ action: "revoke", team: "team-a", name: "demo-1", reason: "😀".repeat(500) })).status).toBe(
      200
    );
    expect(api.revokeRepoBinding).toHaveBeenCalledWith("team-a", "demo-1", "😀".repeat(500));
    expect((await post({ action: "revoke", team: "team-a", name: "demo-1", reason: "a".repeat(501) })).status).toBe(
      400
    );
    expect(api.revokeRepoBinding).toHaveBeenCalledTimes(1);
  });

  it("answers fleet-control errors in its own words, never the server's text", async () => {
    api.createRepoBinding.mockRejectedValue(new FleetControlError(409, "RepositoryAlreadyBound", "SERVER-SECRET"));
    let res = await post({ action: "create", team: "team-a", repository: "navikt/demo" });
    let text = await res.text();
    expect(res.status).toBe(409);
    expect(text).toContain("allerede tilgang");
    expect(text).not.toContain("SERVER-SECRET");
    api.createRepoBinding.mockRejectedValue(new FleetControlError(500, "X", "SERVER-SECRET"));
    res = await post({ action: "create", team: "team-a", repository: "navikt/demo" });
    text = await res.text();
    expect(res.status).toBe(503);
    expect(text).not.toContain("SERVER-SECRET");
  });
});

describe("fleet-control 400", () => {
  it("has its own message, not the unavailable one", async () => {
    api.revokeRepoBinding.mockRejectedValue(new FleetControlError(400, "ReasonRequired", "SERVER-SECRET"));
    const res = await post({ action: "revoke", team: "team-a", name: "demo-1", reason: "ok" });
    expect(res.status).toBe(400);
    expect(await res.text()).not.toContain("SERVER-SECRET");
  });
});
