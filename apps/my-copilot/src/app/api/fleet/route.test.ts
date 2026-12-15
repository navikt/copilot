import { readFileSync } from "node:fs";
import { join } from "node:path";
import { vi } from "vitest";

vi.mock("next/headers", () => ({ headers: vi.fn(async () => new Headers()) }));
vi.mock("next/navigation", () => ({
  notFound: vi.fn(() => {
    throw new Error("NEXT_NOT_FOUND");
  }),
  redirect: vi.fn((to: string) => {
    throw new Error(`NEXT_REDIRECT ${to}`);
  }),
}));

const auth = { user: { name: "A123456" } as unknown, token: "t" as string | null };
vi.mock("@/lib/auth", () => ({ getUser: vi.fn(async () => auth.user), getUserToken: vi.fn(async () => auth.token) }));

import { POST } from "./route";

const SAME = { origin: "https://my.nav.no", host: "my.nav.no" };
const post = (body: unknown, headers: Record<string, string> = SAME) =>
  // A plain object: undici's Request drops Origin and Host.
  POST({ headers: new Headers(headers), json: async () => body } as unknown as Request);

describe("POST /api/fleet", () => {
  let fetch: ReturnType<typeof vi.fn>;
  beforeEach(() => {
    vi.unstubAllEnvs();
    vi.stubEnv("NODE_ENV", "development");
    vi.stubEnv("FLEET_CONTROL_URL", "http://fc");
    fetch = vi.fn(async () => new Response("{}"));
    vi.stubGlobal("fetch", fetch);
    auth.user = { name: "A123456" };
    auth.token = "t";
  });

  it.each([
    ["no introspected user", () => (auth.user = null)],
    ["no token", () => (auth.token = null)],
  ])("is 401 with %s, before any call", async (_, unset) => {
    unset();
    const res = await post({ action: "revoke", namespace: "team-a", name: "docs", reason: "x" });
    expect(res.status).toBe(401);
    expect(fetch).not.toHaveBeenCalled();
  });

  it.each([
    ["no Origin", { host: "my.nav.no" }],
    ["another site", { origin: "https://evil.example", host: "my.nav.no" }],
    ["a garbled Origin", { origin: "null", host: "my.nav.no" }],
  ])("refuses a request with %s before any call", async (_, headers) => {
    const res = await post({ action: "revoke", namespace: "team-a", name: "docs", reason: "x" }, headers);
    expect(res.status).toBe(403);
    expect(fetch).not.toHaveBeenCalled();
  });

  // Each limit counts characters, as fleet-control does.
  it.each([
    ["revoke", { action: "revoke", namespace: "team-a", name: "docs" }, 500],
    ["rollback", { action: "rollback", namespace: "team-a", name: "docs", fromGeneration: "2", generation: "1" }, 500],
    ["wbRevoke", { action: "wbRevoke", namespace: "team-a", name: "app" }, 500],
    ["kill switch", { action: "engage", namespace: "" }, 500],
  ])("takes a %s reason of up to the fleet-control limit in ø", async (_, body, max) => {
    expect((await post({ ...body, reason: "ø".repeat(max + 1) })).status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
    await post({ ...body, reason: "ø".repeat(max) });
    expect(JSON.parse(fetch.mock.calls[0][1].body).reason).toBe("ø".repeat(max));
  });

  it("is 404 without FLEET_CONTROL_URL", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "");
    await expect(post({})).rejects.toThrow("NEXT_NOT_FOUND");
  });

  it("approves a runtime binding with the generation from the form, without refetching", async () => {
    const res = await post({ action: "bindingApprove", clientID: "abc-1", generation: "3" });
    await expect(res.json()).resolves.toEqual({ href: "/fleet/runtime" });
    expect(fetch).toHaveBeenCalledTimes(1);
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("http://fc/apis/fleet.nav.no/v1alpha1/runtimebindings/abc-1/approval");
    expect(JSON.parse(init.body)).toEqual({ generation: 3 });
    expect((await post({ action: "bindingApprove", clientID: "abc-1", generation: "" })).status).toBe(400);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it.each(["../x", "ABC-1", ""])("refuses runtime binding client id %j before any call", async (clientID) => {
    for (const action of ["bindingPropose", "bindingApprove", "bindingRevoke"])
      expect((await post({ action, clientID, teams: "team-a", generation: "1" })).status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });

  it("refuses a generation beyond a safe integer before any call", async () => {
    expect((await post({ action: "bindingApprove", clientID: "abc-1", generation: "9007199254740993" })).status).toBe(
      400
    );
    expect(fetch).not.toHaveBeenCalled();
  });

  it("proposes a runtime binding with the client id as name and revokes with an empty body", async () => {
    await post({ action: "bindingPropose", clientID: "abc-1", teams: "team-a, team-b" });
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toMatchObject({
      metadata: { name: "abc-1" },
      spec: { clientID: "abc-1", teams: ["team-a", "team-b"] },
    });
    await post({ action: "bindingRevoke", clientID: "abc-1" });
    expect(fetch.mock.calls[1][0]).toBe("http://fc/apis/fleet.nav.no/v1alpha1/runtimebindings/abc-1/revocation");
    expect(JSON.parse(fetch.mock.calls[1][1].body)).toEqual({});
    expect((await post({ action: "bindingPropose", clientID: "abc-1", teams: "Team A" })).status).toBe(400);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it.each([
    [403, "SelfApproval", /En annen på team copilot må godkjenne/],
    [403, "NotOperatorTeam", /Bare team copilot/],
    [403, "ApproverNoOid", /objekt-ID/],
    [409, "GenerationNotPending", /Last inn siden på nytt og se over/],
    [409, "GenerationRevoked", /allerede fjernet/],
    [409, "AlreadyExists", /før du foreslår en endring/],
    [409, "ClientIDInUse", /har allerede en Runtime-tilgang/],
    [422, "UnknownClient", /kjenner ikke denne klient-ID-en/],
    [404, "NotFound", /Fant ikke tilgangen/],
  ])("maps a runtime binding %i %s to Norwegian", async (code, reason, text) => {
    fetch.mockResolvedValueOnce(
      new Response(JSON.stringify({ kind: "Status", code, reason, message: "english" }), { status: code })
    );
    const res = await post({ action: "bindingApprove", clientID: "abc-1", generation: "2" });
    expect(res.status).toBe(code);
    expect((await res.json()).error).toMatch(text);
  });

  it("engages the global kill switch with the reason, never a resourceVersion", async () => {
    const res = await post({ action: "engage", namespace: "", reason: "incident" });
    await expect(res.json()).resolves.toEqual({ href: "/fleet/pause" });
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("http://fc/apis/fleet.nav.no/v1alpha1/killswitches/global/engage");
    expect(JSON.parse(init.body)).toEqual({ reason: "incident" });
  });

  it("releases a team switch, and refuses a bad team or no reason before any call", async () => {
    expect((await post({ action: "release", namespace: "Team A", reason: "x" })).status).toBe(400);
    // A missing or blank team must never become the global switch.
    expect((await post({ action: "engage", reason: "x" })).status).toBe(400);
    expect((await post({ action: "engage", namespace: " ", reason: "x" })).status).toBe(400);
    expect((await post({ action: "engage", namespace: 1, reason: "x" })).status).toBe(400);
    expect((await post({ action: "engage", namespace: "", reason: "ø".repeat(501) })).status).toBe(400);
    // The kill switch counts characters, not bytes: 501 ASCII characters are too many.
    expect((await post({ action: "engage", namespace: "", reason: "a".repeat(501) })).status).toBe(400);
    expect((await post({ action: "release", namespace: "team-a", reason: " " })).status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
    await post({ action: "release", namespace: "team-a", reason: "over" });
    expect(fetch.mock.calls[0][0]).toBe(
      "http://fc/apis/fleet.nav.no/v1alpha1/namespaces/team-a/killswitches/team/release"
    );
    // 500 ASCII characters passed before the limit counted characters, and still do.
    expect((await post({ action: "engage", namespace: "team-a", reason: "a".repeat(500) })).status).not.toBe(400);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("engages and releases the Git deploy switch, and refuses any other scope before any call", async () => {
    expect((await post({ action: "engage", namespace: "", scope: "global", reason: "x" })).status).toBe(400);
    expect((await post({ action: "engage", namespace: "", scope: "", reason: "x" })).status).toBe(400);
    expect((await post({ action: "engage", namespace: "team-a", scope: "ci", reason: "x" })).status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
    await post({ action: "engage", namespace: "", scope: "ci", reason: "x" });
    await post({ action: "release", namespace: "", scope: "ci", reason: "x" });
    expect(fetch.mock.calls.map((c) => c[0])).toEqual([
      "http://fc/apis/fleet.nav.no/v1alpha1/killswitches/ci/engage",
      "http://fc/apis/fleet.nav.no/v1alpha1/killswitches/ci/release",
    ]);
  });

  it("says only the operator group may use the kill switch on 403", async () => {
    fetch.mockResolvedValueOnce(
      new Response(JSON.stringify({ kind: "Status", reason: "NotOperatorTeam" }), { status: 403 })
    );
    const res = await post({ action: "engage", namespace: "", reason: "x" });
    expect(res.status).toBe(403);
    await expect(res.json()).resolves.toMatchObject({ error: "Bare team copilot kan bruke pausen." });
  });

  it("approves with the generation and content hash, and answers with the page", async () => {
    const res = await post({
      action: "approve",
      namespace: "team-a",
      name: "docs",
      generation: "3",
      contentHash: "h3",
    });
    await expect(res.json()).resolves.toEqual({ href: "/fleet/mcp-servere/team-a/docs" });
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("http://fc/apis/fleet.nav.no/v1alpha1/namespaces/team-a/mcpservers/docs/approval");
    expect(init.method).toBe("POST");
    expect(JSON.parse(init.body)).toEqual({ generation: 3, contentHash: "h3" });
  });

  it("rolls back with from, to and the reason, and maps fleet-control's refusal", async () => {
    const body = { action: "rollback", namespace: "team-a", name: "docs", fromGeneration: "2", generation: "1" };
    expect((await post({ ...body, reason: " " })).status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
    const res = await post({ ...body, reason: "feil i v2" });
    await expect(res.json()).resolves.toEqual({ href: "/fleet/mcp-servere/team-a/docs" });
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("http://fc/apis/fleet.nav.no/v1alpha1/namespaces/team-a/mcpservers/docs/rollback");
    expect(init.method).toBe("POST");
    expect(JSON.parse(init.body)).toEqual({ fromGeneration: 2, toGeneration: 1, reason: "feil i v2" });
    fetch.mockResolvedValueOnce(
      new Response(JSON.stringify({ kind: "Status", reason: "RollbackTargetNotApproved", message: "x" }), {
        status: 409,
      })
    );
    const refused = await post({ ...body, reason: "feil i v2" });
    expect(refused.status).toBe(409);
    await expect(refused.json()).resolves.toMatchObject({
      error: expect.stringMatching(/^Team copilot har ikke godkjent versjon 1\./),
    });
  });

  const spec = (over: Record<string, unknown> = {}) => ({
    dataCategory: "Intern",
    upstream: { app: "docs-app", url: "http://docs-app/mcp" },
    allowedTools: ["search", "read"],
    ...over,
  });

  it("registers an MCP server as a v1alpha1 resource, with risk and tool docs", async () => {
    const full = spec({
      tools: [{ name: "search", description: "Søker" }],
      defaultRisk: "read",
      toolRisk: { read: "propose" },
      rosRef: "https://ros.example/1",
    });
    const res = await post({ action: "register", namespace: "team-a", name: "docs", spec: full });
    expect(res.status).toBe(200);
    // Register and edit open the MCP server page with the «sendt til godkjenning» receipt; approve does not (below).
    await expect(res.clone().json()).resolves.toEqual({ href: "/fleet/mcp-servere/team-a/docs?sendt=1" });
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({
      apiVersion: "fleet.nav.no/v1alpha1",
      kind: "MCPServer",
      metadata: { namespace: "team-a", name: "docs" },
      spec: full,
    });
  });

  it("sends the readme untrimmed, and refuses one over 64 KiB", async () => {
    const base = { action: "register", namespace: "team-a", name: "docs" };
    const readme = "    kode\n\n# Docs\n";
    expect((await post({ ...base, spec: spec({ readme }) })).status).toBe(200);
    expect(JSON.parse(fetch.mock.calls[0][1].body).spec.readme).toBe(readme);
    expect((await post({ ...base, spec: spec({ readme: "æ".repeat(32 * 1024 + 1) }) })).status).toBe(400);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it("refuses names that are not DNS labels before any call", async () => {
    for (const bad of [
      { namespace: "../admin", name: "docs", spec: spec() },
      { namespace: "team-a", name: "docs", spec: spec({ upstream: { app: "A/b", url: "http://x/mcp" } }) },
    ]) {
      const res = await post({ action: "register", ...bad });
      expect(res.status).toBe(400);
    }
    expect(fetch).not.toHaveBeenCalled();
  });

  it.each([
    ["no spec", undefined],
    ["no tools", spec({ allowedTools: [] })],
    ["tool outside the gateway charset", spec({ allowedTools: ["søk"] })],
    ["tool with a slash", spec({ allowedTools: ["a/b"] })],
    ["duplicate tool", spec({ allowedTools: ["a", "a"] })],
    ["too many tools", spec({ allowedTools: Array.from({ length: 257 }, (_, i) => `t${i}`) })],
    ["unknown defaultRisk", spec({ defaultRisk: "admin" })],
    ["toolRisk for a tool not allowed", spec({ toolRisk: { other: "read" } })],
    ["unknown toolRisk", spec({ toolRisk: { search: "root" } })],
    ["tool doc for a tool not allowed", spec({ tools: [{ name: "other" }] })],
  ])("refuses a spec with %s before any call", async (_, bad) => {
    const res = await post({ action: "register", namespace: "team-a", name: "docs", spec: bad });
    expect(res.status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });

  it("sends the published generation the user saw with a revoke", async () => {
    fetch.mockResolvedValueOnce(new Response("{}", { status: 200 }));
    await post({ action: "revoke", namespace: "team-a", name: "docs", reason: "x", generation: "3" });
    fetch.mockResolvedValueOnce(new Response("{}", { status: 200 }));
    await post({ action: "revoke", namespace: "team-a", name: "docs", reason: "x", generation: 3 });
    expect(
      fetch.mock.calls
        .filter(([url]) => String(url).endsWith("/revocation"))
        .map(([, init]) => JSON.parse(init.body).generation)
    ).toEqual([3, 3]);
    const sent = fetch.mock.calls.find(([url]) => String(url).endsWith("/revocation"));
    expect(JSON.parse(sent![1].body)).toEqual({ reason: "x", block: false, generation: 3 });
    fetch.mockClear();
    fetch.mockResolvedValueOnce(new Response("{}", { status: 200 }));
    await post({ action: "revoke", namespace: "team-a", name: "docs", reason: "x", generation: "" });
    const none = fetch.mock.calls.find(([url]) => String(url).endsWith("/revocation"));
    expect(JSON.parse(none![1].body)).not.toHaveProperty("generation");
  });

  it.each([
    ["null", null],
    ["array", [3]],
    ["object", {}],
    ["boolean", true],
    ["garbage", "3x"],
    ["negative", "-3"],
    ["negative number", -3],
    ["fraction", 1.5],
    ["overflow", "9".repeat(400)],
    ["unsafe", "9007199254740993"],
  ] as [string, unknown][])("refuses a %s generation instead of revoking unconditionally", async (_, generation) => {
    fetch.mockClear();
    const res = await post({ action: "revoke", namespace: "team-a", name: "docs", reason: "x", generation });
    expect(res.status).toBe(400);
    expect(fetch.mock.calls.some(([url]) => String(url).endsWith("/revocation"))).toBe(false);
  });

  it("treats only 409 as a conflict and shows fleet-control's message on 422", async () => {
    const body = { action: "revoke", namespace: "team-a", name: "docs", reason: "lekker data" };
    fetch.mockResolvedValueOnce(new Response("{}", { status: 409 }));
    let res = await post(body);
    expect(res.status).toBe(409);
    fetch.mockResolvedValueOnce(new Response("{}", { status: 500 }));
    res = await post(body);
    expect(res.status).toBe(502);
    await expect(res.json()).resolves.toEqual({ error: expect.stringMatching(/får ikke kontakt/) });
    fetch.mockResolvedValueOnce(
      new Response(JSON.stringify({ kind: "Status", reason: "Invalid", message: "spec.dataCategory must be one of" }), {
        status: 422,
      })
    );
    res = await post(body);
    await expect(res.json()).resolves.toEqual({
      error: "Fleet godtok ikke endringen. Sjekk feltene og prøv igjen.",
      detail: "spec.dataCategory must be one of",
    });
    fetch.mockResolvedValueOnce(new Response("{}", { status: 404 }));
    res = await post(body);
    await expect(res.json()).resolves.toEqual({ error: "Fant ikke MCP-serveren, eller du har ikke tilgang." });
  });

  const status = (code: number, reason: string, message: string, fields: string[] = []) =>
    new Response(
      JSON.stringify({
        kind: "Status",
        code,
        reason,
        message,
        details: { causes: fields.map((field) => ({ field, reason: "FieldValueInvalid", message })) },
      }),
      { status: code }
    );
  const register = {
    action: "register",
    namespace: "team-a",
    name: "docs",
    spec: { dataCategory: "Intern", upstream: { app: "docs", url: "x" }, allowedTools: ["search"] },
  };
  // The edit page sends the whole spec, like the wizard.
  const editForm = { ...register, action: "edit" };
  const approve = { action: "approve", namespace: "team-a", name: "docs", generation: "3", contentHash: "h3" };

  it("tells a taken name apart from a conflicting edit", async () => {
    fetch.mockResolvedValueOnce(status(409, "AlreadyExists", 'mcpservers "docs" already exists'));
    await expect((await post(register)).json()).resolves.toMatchObject({
      error:
        "Det finnes allerede en MCP-server som heter docs i team-a. Velg et annet navn, eller åpne den som finnes.",
    });
    fetch.mockResolvedValueOnce(
      status(409, "GenerationNotPending", "generation 3 is not the one awaiting approval", ["generation"])
    );
    await expect((await post(approve)).json()).resolves.toMatchObject({ error: expect.stringMatching(/Noen andre/) });
  });

  it("maps a 403 by its reason, and others to how to get access", async () => {
    fetch.mockResolvedValueOnce(status(403, "SubmitterNotPerson", "reworded"));
    await expect((await post(approve)).json()).resolves.toMatchObject({
      error: "Ingen person sendte inn versjon 3. Noen på team-a må sende den inn på nytt.",
    });
    fetch.mockResolvedValueOnce(status(403, "ApproverNoOid", "reworded"));
    await expect((await post(approve)).json()).resolves.toMatchObject({ error: expect.stringMatching(/Logg ut/) });
    fetch.mockResolvedValueOnce(status(403, "NotPlatformTeam", "the approver has no object id"));
    await expect((await post(approve)).json()).resolves.toMatchObject({
      error: "Team copilot godkjenner MCP-servere. Versjon 3 venter på dem.",
    });
    fetch.mockResolvedValueOnce(status(403, "Forbidden", "not a member"));
    await expect((await post(approve)).json()).resolves.toMatchObject({ error: expect.stringMatching(/Nais Console/) });
  });

  it("reads only the reason, never the message (#3086)", async () => {
    fetch.mockResolvedValueOnce(status(403, "Forbidden", "the approver has no object id"));
    await expect((await post(approve)).json()).resolves.toMatchObject({ error: expect.stringMatching(/Nais Console/) });
  });

  it("matches only reasons fleet-control defines", () => {
    const pinned: string[] = JSON.parse(
      readFileSync(join(__dirname, "../../../../../fleet-control/internal/api/reasons.json"), "utf8")
    );
    const used = [
      ...readFileSync(join(__dirname, "../../../lib/fleet/errors.ts"), "utf8").matchAll(/reason === "(\w+)"/g),
    ].map((m) => m[1]);
    expect(used.length).toBeGreaterThan(0);
    for (const r of used) if (r !== "Forbidden") expect(pinned).toContain(r);
  });

  it("marks the field from details.causes, and falls back to the detail for unknown fields", async () => {
    fetch.mockResolvedValueOnce(
      status(422, "Invalid", "host must be docs.team-a or docs.team-a.svc.cluster.local", ["spec.upstream.url"])
    );
    let out = await (await post(register)).json();
    expect(out.fields.url).toMatch(/intern(e)? URL/i);
    expect(out.detail).toBeUndefined();
    fetch.mockResolvedValueOnce(
      status(422, "Invalid", "StrengtFortrolig needs its own risk assessment and approval first", ["spec.dataCategory"])
    );
    out = await (await post(register)).json();
    expect(out.fields.dataCategory).toMatch(/Strengt fortrolig/);
    fetch.mockResolvedValueOnce(status(422, "Invalid", "MCP-serveren har skriveverktøy", ["spec.rosRef"]));
    out = await (await post(register)).json();
    expect(out.fields.rosRef).toMatch(/ROS/);
    fetch.mockResolvedValueOnce(status(422, "Invalid", "spec is odd", ["spec"]));
    out = await (await post(register)).json();
    expect(out).toEqual({ error: "Fleet godtok ikke endringen. Sjekk feltene og prøv igjen.", detail: "spec is odd" });
  });

  it("needs a reason to revoke, and a known action", async () => {
    expect((await post({ action: "revoke", namespace: "team-a", name: "docs", reason: " " })).status).toBe(400);
    expect((await post({ action: "delete", namespace: "team-a", name: "docs" })).status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });

  it("needs a data category, and sends none by default", async () => {
    fetch.mockResolvedValueOnce(Response.json(current));
    expect(
      (await post({ ...editForm, resourceVersion: "7", spec: { ...register.spec, dataCategory: "" } })).status
    ).toBe(400);
    expect((await post({ ...register, spec: { ...register.spec, dataCategory: undefined } })).status).toBe(400);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it("edits with PUT and the resourceVersion, which makes a new version", async () => {
    const labels = { managed: "held" };
    const annotations = { owner: "held" };
    fetch.mockResolvedValueOnce(Response.json({ ...current, metadata: { ...current.metadata, labels, annotations } }));
    const res = await post({
      ...editForm,
      resourceVersion: "6",
      metadata: { labels: { managed: "client", extra: "client" }, annotations: { owner: "client", extra: "client" } },
      spec: { ...register.spec, allowedTools: ["search", "read"] },
    });
    await expect(res.json()).resolves.toEqual({ href: "/fleet/mcp-servere/team-a/docs?sendt=1" });
    const [url, init] = fetch.mock.calls[1];
    expect(url).toBe("http://fc/apis/fleet.nav.no/v1alpha1/namespaces/team-a/mcpservers/docs");
    expect(init.method).toBe("PUT");
    const body = JSON.parse(init.body);
    expect(body.metadata).toEqual({ namespace: "team-a", name: "docs", resourceVersion: "6", labels, annotations });
    expect(body.spec).toMatchObject({ allowedTools: ["search", "read"], dataCategory: "Intern" });
    expect((await post(editForm)).status).toBe(400);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  // What fleet-control holds: fields the edit form does not show must survive an edit.
  const current = {
    metadata: { namespace: "team-a", name: "docs", resourceVersion: "7" },
    spec: {
      dataCategory: "Intern",
      upstream: { app: "docs", url: "x" },
      allowedTools: ["search", "read"],
      readme: "old",
      tools: [
        { name: "search", description: "Søk" },
        { name: "read", description: "Les" },
      ],
      defaultRisk: "read",
      toolRisk: { search: "read", read: "propose" },
      rosRef: "ROS-1",
      registry: { version: "1.0.0" },
    },
    status: {},
  };
  const editTo = async (spec: Record<string, unknown>) => {
    fetch.mockResolvedValueOnce(Response.json(current));
    const res = await post({ ...editForm, resourceVersion: "7", spec });
    expect(res.status).toBe(200);
    const [url, init] = fetch.mock.calls[1];
    expect(url).toBe("http://fc/apis/fleet.nav.no/v1alpha1/namespaces/team-a/mcpservers/docs");
    expect(init.method).toBe("PUT");
    return JSON.parse(init.body).spec;
  };

  const gw = "https://fleet-gateway.{{domain_internal}}/mcp/team-a/docs";
  const entry = {
    name: "no.nav.team-a/docs",
    description: "Dokumenter.",
    remotes: [{ type: "streamable-http", url: gw }],
  };

  const external = {
    dataCategory: "Intern",
    registry: {
      name: "com.figma/figma-mcp",
      description: "Designkontekst.",
      remotes: [{ type: "sse", url: "https://mcp.figma.com/mcp", headers: [{ name: "X-Test" }] }],
      version: "2.0.0",
      status: "active",
      tags: [],
    },
    rosRef: "held-ros",
  };
  const externalEdit = (spec: Record<string, unknown>, pending = false) => {
    fetch.mockResolvedValueOnce(
      Response.json(
        pending
          ? { ...current, status: { pending: { generation: 3, spec: external } } }
          : { ...current, spec: external }
      )
    );
    return post({ action: "edit", namespace: "copilot", name: "figma-mcp", resourceVersion: "7", spec });
  };

  it.each([
    { upstream: { app: "docs", url: "http://docs" }, allowedTools: ["search"] },
    { upstream: { app: "docs", url: "http://docs" } },
    { allowedTools: [] },
    { tools: [] },
    { toolRisk: {} },
    { defaultRisk: null },
  ])("rejects route and tool fields %j based on the held pending spec", async (fields) => {
    const res = await externalEdit({ ...external, ...fields }, true);
    expect(res.status).toBe(400);
    expect(await res.json()).toMatchObject({ error: expect.stringMatching(/^En MCP-server uten URL/) });
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it("rejects an edit without upstream when the held spec has a route", async () => {
    fetch.mockResolvedValueOnce(Response.json(current));
    const res = await post({ ...editForm, resourceVersion: "7", spec: external });
    expect(res.status).toBe(400);
    expect(await res.json()).toMatchObject({ error: expect.stringMatching(/^App må/) });
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it("edits a registry-only server without adding a gateway address and keeps held metadata", async () => {
    const res = await externalEdit({
      dataCategory: "Intern",
      readme: "Ny veiledning.",
      rosRef: "client-ros",
      registry: { ...external.registry, title: "Figma", status: "deprecated", version: "9.9.9" },
    });
    expect(res.status).toBe(200);
    const [url, init] = fetch.mock.calls[1];
    expect(url).toContain("/namespaces/copilot/mcpservers/figma-mcp");
    expect(init.method).toBe("PUT");
    expect(JSON.parse(init.body).spec).toEqual({
      ...external,
      readme: "Ny veiledning.",
      rosRef: "client-ros",
      registry: { ...external.registry, title: "Figma" },
    });
  });

  // The external wizard (design v2, E): a register without upstream.
  const externalNew = {
    dataCategory: "Intern",
    rosRef: "https://ros.example/42",
    auth: { method: "oauth", note: " Logg inn med Entra. " },
    registry: {
      name: "com.figma/figma-mcp",
      description: "Designkontekst.",
      remotes: [{ url: "https://mcp.figma.com/mcp" }],
    },
  };
  const registerExternal = (spec: Record<string, unknown>) =>
    post({ action: "register", namespace: "team-a", name: "figma-mcp", spec });

  it("registers an external server without upstream, with auth and ROS", async () => {
    const res = await registerExternal(externalNew);
    expect(res.status).toBe(200);
    const [url, init] = fetch.mock.calls[0];
    expect(url).toContain("/namespaces/team-a/mcpservers");
    expect(init.method).toBe("POST");
    const spec = JSON.parse(init.body).spec;
    expect(spec).not.toHaveProperty("upstream");
    expect(spec).toMatchObject({
      dataCategory: "Intern",
      rosRef: "https://ros.example/42",
      auth: { method: "oauth", note: "Logg inn med Entra." },
      registry: {
        name: "com.figma/figma-mcp",
        remotes: [{ type: "streamable-http", url: "https://mcp.figma.com/mcp" }],
      },
    });
  });

  it("requires a sign-in method for a new external server, as the wizard does", async () => {
    const { auth: _, ...rest } = externalNew;
    const res = await registerExternal(rest);
    expect(res.status).toBe(400);
    expect((await res.json()).error).toMatch(/logger inn/);
    expect(fetch).not.toHaveBeenCalled();
  });

  it.each([
    ["no ROS", { rosRef: "" }, /ROS/],
    ["no data category", { dataCategory: "" }, /datakategori/],
    ["no URL", { registry: { ...externalNew.registry, remotes: [] } }, /minst én URL/],
    [
      "a gateway URL",
      { registry: { ...externalNew.registry, remotes: [{ url: "https://fleet-gateway.intern.nav.no/mcp/a/b" }] } },
      /fleet-gateway/,
    ],
    [
      "an http URL",
      { registry: { ...externalNew.registry, remotes: [{ url: "http://localhost:3000/mcp" }] } },
      /https/,
    ],
    ["an unknown auth method", { auth: { method: "basic" } }, /logger inn/],
    ["a tab in the auth note", { auth: { method: "pat", note: "a\tb" } }, /kontrolltegn/],
  ])("refuses an external register with %s before any call", async (_, patch, error) => {
    const res = await registerExternal({ ...externalNew, ...patch });
    expect(res.status).toBe(400);
    expect((await res.json()).error).toMatch(error);
    expect(fetch).not.toHaveBeenCalled();
  });

  it("keeps the held auth when an older edit form sends none, and sends a changed one", async () => {
    const held = { ...external, auth: { method: "pat", note: "Les-token." } };
    fetch.mockResolvedValueOnce(Response.json({ ...current, spec: held }));
    const edit = { action: "edit", namespace: "copilot", name: "figma-mcp", resourceVersion: "7" };
    await post({ ...edit, spec: { dataCategory: "Fortrolig", registry: external.registry } });
    expect(JSON.parse(fetch.mock.calls[1][1].body).spec).toMatchObject({ dataCategory: "Fortrolig", auth: held.auth });
    fetch.mockResolvedValueOnce(Response.json({ ...current, spec: held }));
    await post({ ...edit, spec: { dataCategory: "Intern", auth: { method: "oauth" }, registry: external.registry } });
    expect(JSON.parse(fetch.mock.calls[3][1].body).spec.auth).toEqual({ method: "oauth" });
  });

  it("links RemoteURLTaken to the server that has the URL, and only to a Fleet page", async () => {
    const taken = (by: string) =>
      status(
        409,
        "RemoteURLTaken",
        `remote https://mcp.figma.com/mcp is already published by MCP server ${by}; use that entry or ask its team`,
        ["spec.registry.remotes"]
      );
    fetch.mockResolvedValueOnce(taken("team-b/figma"));
    let body = await (await registerExternal(externalNew)).json();
    expect(body.error).toMatch(/publiserer allerede/);
    expect(body.existing).toBe("/fleet/mcp-servere/team-b/figma");
    fetch.mockResolvedValueOnce(taken("../evil/x"));
    body = await (await registerExternal(externalNew)).json();
    expect(body).not.toHaveProperty("existing");
    // The submitter's URL comes first in the text and may hold a fake match.
    fetch.mockResolvedValueOnce(
      status(
        409,
        "RemoteURLTaken",
        "remote https://x.example/a is already published by MCP server team-c/fake;b is already published by MCP server team-b/figma; use that entry or ask its team",
        ["spec.registry.remotes"]
      )
    );
    body = await (await registerExternal(externalNew)).json();
    expect(body.existing).toBe("/fleet/mcp-servere/team-b/figma");
  });

  it.each([
    ["spec.registry.packages", "", /bare publisere/],
    ["spec.registry.remotes[0].headers[0].value", "extraRemotes", /aldri en verdi/],
    ["spec.auth.note", "authNote", /512/],
  ])("explains the remote-only refusal %s in Norwegian", async (field, key, text) => {
    fetch.mockResolvedValueOnce(status(422, "Invalid", "x", [field]));
    const body = await (await registerExternal(externalNew)).json();
    expect(key ? body.fields[key] : body.error).toMatch(text);
  });

  it.each([
    {
      name: "com.microsoft/playwright-mcp",
      packages: [{ registryType: "npm", identifier: "@playwright/mcp", transport: { type: "stdio" } }],
    },
    {
      name: "io.github.nais/nais-mcp",
      remotes: [],
      _meta: { "io.github.navikt/broker": { v: 1, credential: "nais-keychain" } },
    },
  ])("edits $name without inventing a remote or changing its transport", async (transport) => {
    const name = transport.name.split("/")[1];
    const registry = { ...transport, description: "Gammel tekst.", version: "2.0.0" };
    fetch.mockResolvedValueOnce(
      Response.json({
        ...current,
        metadata: { ...current.metadata, namespace: "copilot", name },
        status: { pending: { generation: 3, spec: { dataCategory: "Intern", registry } } },
      })
    );
    const res = await post({
      action: "edit",
      namespace: "copilot",
      name,
      resourceVersion: "7",
      spec: { dataCategory: "Intern", registry: { name: registry.name, description: "Ny tekst.", remotes: [] } },
    });
    expect(res.status).toBe(200);
    const [, init] = fetch.mock.calls[1];
    expect(init.method).toBe("PUT");
    expect(JSON.parse(init.body).spec.registry).toEqual({ ...registry, description: "Ny tekst." });
  });

  it("allows a team to change the registry prefix while keeping its resource name", async () => {
    const registry = { ...external.registry, name: "no.nav.team-a/team-a" };
    fetch.mockResolvedValueOnce(
      Response.json({ ...current, metadata: { ...current.metadata, name: "team-a" }, spec: { ...external, registry } })
    );
    const res = await post({
      ...editForm,
      name: "team-a",
      resourceVersion: "7",
      spec: { ...external, registry: { ...registry, name: "io.github.navikt/Team-A" } },
    });
    expect(res.status).toBe(200);
    const [, init] = fetch.mock.calls[1];
    expect(init.method).toBe("PUT");
    expect(JSON.parse(init.body).spec.registry.name).toBe("io.github.navikt/Team-A");
  });

  it("rejects a registry name that maps to a different resource", async () => {
    const res = await externalEdit({ ...external, registry: { ...external.registry, name: "no.nav.copilot/other" } });
    expect(res.status).toBe(400);
    const { error } = await res.json();
    expect(error).toContain("figma-mcp");
    expect(error).toContain("no.nav.copilot/");
    expect(error).not.toContain("io.github.navikt/copilot");
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["dataCategory", "Ukjent", "Velg en datakategori."],
    ["readme", "å".repeat(32769), "Beskrivelsen kan være høyst 64 KiB."],
  ])("rejects invalid registry-only %s before PUT", async (field, value, error) => {
    const res = await externalEdit({ ...external, [field]: value });
    expect(res.status).toBe(400);
    expect(await res.json()).toEqual({ error });
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it.each([
    gw,
    "https://fleet-gateway.intern.nav.no/mcp/team-a/docs",
    "https://fleet-gateway.intern.dev.nav.no./mcp/team-a/docs",
  ])("rejects a gateway address %s for a registry-only server", async (url) => {
    const res = await externalEdit({ ...external, registry: { ...external.registry, remotes: [{ url }] } });
    expect(res.status).toBe(400);
    expect(await res.json()).toEqual({
      error: "En URL via fleet-gateway krever at MCP-serveren kjører gjennom Fleet.",
    });
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it.each([null, undefined, { ...external.registry, name: " " }, { ...external.registry, name: undefined }])(
    "refuses removal of the only registry entry by sending %j",
    async (registry) => {
      const res = await externalEdit({ ...external, registry });
      expect(res.status).toBe(400);
      expect(await res.json()).toEqual({
        error:
          "En MCP-server uten URL i fleet-gateway må ha en oppføring i registeret. Bruk «Avpubliser» for å fjerne den.",
      });
      expect(fetch).toHaveBeenCalledTimes(1);
    }
  );

  it("requires at least one address for a registry-only server", async () => {
    const res = await externalEdit({ ...external, registry: { ...external.registry, remotes: [] } });
    expect(res.status).toBe(400);
    expect(await res.json()).toEqual({ error: "Skriv minst én URL." });
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it("leaves the held registry entry alone when the form sends none", async () => {
    expect(await editTo({ ...current.spec, readme: "new", registry: undefined })).toEqual({
      ...current.spec,
      readme: "new",
    });
  });

  it("removes the held registry entry on an explicit null", async () => {
    expect((await editTo({ ...current.spec, registry: null })).registry).toBeUndefined();
  });

  it("keeps held repository subfolder and remote objects when the form's values are unchanged", async () => {
    const held = {
      ...entry,
      version: "1.0.0",
      repository: { url: "https://github.com/a/b", source: "github", subfolder: "apps/docs" },
      remotes: [
        { type: "streamable-http", url: gw },
        { type: "sse", url: "https://x.example.com/mcp", headers: [{ name: "X-Test" }] },
      ],
    };
    fetch.mockResolvedValueOnce(Response.json({ ...current, spec: { ...current.spec, registry: held } }));
    const form = {
      ...entry,
      repository: { url: "https://github.com/a/b" },
      remotes: [{ url: "https://x.example.com/mcp" }],
    };
    expect((await post({ ...editForm, resourceVersion: "7", spec: { ...current.spec, registry: form } })).status).toBe(
      200
    );
    expect(JSON.parse(fetch.mock.calls[1][1].body).spec.registry).toEqual(held);
  });

  it("builds the registry entry from the validated fields: keeps what the form does not edit, never the client's version or gateway address", async () => {
    const sent = {
      ...entry,
      version: "9.9.9",
      status: "deprecated",
      title: " Docs ",
      tags: ["a-b"],
      remotes: [
        { type: "streamable-http", url: "https://fleet-gateway.{{domain_internal}}/mcp/team-b/evil" },
        { type: "sse", url: "https://x.example.com/mcp" },
      ],
    };
    fetch.mockResolvedValueOnce(
      Response.json({
        ...current,
        spec: { ...current.spec, registry: { version: "1.2.0", status: "active", title: "Gammel", tags: ["x"] } },
      })
    );
    const res = await post({ ...editForm, resourceVersion: "7", spec: { ...current.spec, registry: sent } });
    expect(res.status).toBe(200);
    expect(JSON.parse(fetch.mock.calls[1][1].body).spec.registry).toEqual({
      name: "no.nav.team-a/docs",
      title: "Docs",
      description: "Dokumenter.",
      tags: ["a-b"],
      version: "1.2.0",
      status: "active",
      remotes: [
        { type: "streamable-http", url: gw },
        { type: "streamable-http", url: "https://x.example.com/mcp" },
      ],
    });
  });

  it("keeps the held remote list when the addresses are unchanged, even in another order or with the same address twice", async () => {
    const held = {
      ...entry,
      version: "1.0.0",
      remotes: [
        { type: "sse", url: "https://x.example.com/mcp" },
        { type: "streamable-http", url: gw },
        { type: "streamable-http", url: "https://x.example.com/mcp" },
      ],
    };
    fetch.mockResolvedValueOnce(Response.json({ ...current, spec: { ...current.spec, registry: held } }));
    const form = { ...entry, remotes: [{ url: "https://x.example.com/mcp" }] };
    expect((await post({ ...editForm, resourceVersion: "7", spec: { ...current.spec, registry: form } })).status).toBe(
      200
    );
    expect(JSON.parse(fetch.mock.calls[1][1].body).spec.registry.remotes).toEqual(held.remotes);
  });

  it("adding an address keeps the retained remotes as held, and builds only the new one", async () => {
    const sse = { type: "sse", url: "https://x.example.com/mcp", headers: [{ name: "X-Test" }] };
    const held = { ...entry, version: "1.0.0", remotes: [sse, { type: "streamable-http", url: gw }] };
    fetch.mockResolvedValueOnce(Response.json({ ...current, spec: { ...current.spec, registry: held } }));
    const form = { ...entry, remotes: [{ url: sse.url }, { url: "https://y.example.com/mcp" }] };
    expect((await post({ ...editForm, resourceVersion: "7", spec: { ...current.spec, registry: form } })).status).toBe(
      200
    );
    expect(JSON.parse(fetch.mock.calls[1][1].body).spec.registry.remotes).toEqual([
      sse,
      { type: "streamable-http", url: gw },
      { type: "streamable-http", url: "https://y.example.com/mcp" },
    ]);
  });

  it.each([{ remotes: "x" }, { tags: "x" }])(
    "refuses a wrongly typed field %j instead of clearing it",
    async (over) => {
      fetch.mockResolvedValueOnce(Response.json(current));
      expect(
        (await post({ ...editForm, resourceVersion: "7", spec: { ...current.spec, registry: { ...entry, ...over } } }))
          .status
      ).toBe(400);
      expect(fetch).toHaveBeenCalledTimes(1);
    }
  );

  it("refuses a new loopback address, and a remote without a string url", async () => {
    const post400 = async (remotes: unknown[]) => {
      fetch.mockResolvedValueOnce(Response.json(current));
      return (
        await post({ ...editForm, resourceVersion: "7", spec: { ...current.spec, registry: { ...entry, remotes } } })
      ).status;
    };
    expect(await post400([{ url: 42 }])).toBe(400);
    expect(await post400([{ url: "HTTP://localhost:3000/mcp" }])).toBe(400);
    expect(fetch.mock.calls.map(([, init]) => init.method)).toEqual(["GET", "GET"]);
  });

  it("refuses a registry object without a name instead of treating it as a removal", async () => {
    fetch.mockResolvedValueOnce(Response.json(current));
    expect((await post({ ...editForm, resourceVersion: "7", spec: { ...current.spec, registry: {} } })).status).toBe(
      400
    );
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it.each([
    ["a description over 100 characters", { description: "x".repeat(101) }],
    ["an http website", { websiteUrl: "http://x.example.com" }],
    ["a bad tag", { tags: ["Bad Tag"] }],
    ["a name without a slash", { name: "docs" }],
    ["a remote that is not https", { remotes: [{ url: "http://x.example.com" }] }],
    ["a registry that is not an object", "x"],
    ["a remote on another port", { remotes: [{ url: "https://x.example.com:8443/mcp" }] }],
  ])("refuses %s before updating fleet-control", async (_, over) => {
    fetch.mockResolvedValueOnce(Response.json(current));
    const registry = typeof over === "string" ? over : { ...entry, ...over };
    expect((await post({ ...editForm, resourceVersion: "7", spec: { ...current.spec, registry } })).status).toBe(400);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it("refuses a bad app name or a risk level for a tool that is not allowed, before updating fleet-control", async () => {
    fetch.mockImplementation(() => Promise.resolve(Response.json(current)));
    const bad = (spec: Record<string, unknown>) => post({ ...editForm, resourceVersion: "7", spec });
    expect((await bad({ ...register.spec, upstream: { app: "Bad_App", url: "x" } })).status).toBe(400);
    expect((await bad({ ...register.spec, toolRisk: { other: "read" } })).status).toBe(400);
    expect(fetch.mock.calls.map(([, init]) => init.method)).toEqual(["GET", "GET"]);
  });

  const grant = {
    action: "grant",
    namespace: "team-b",
    name: "agent",
    serverNamespace: "team-a",
    serverName: "docs",
    generation: "2",
    contentHash: "g2",
  };

  it("gives access with a typed server ref, and opens the agent profile", async () => {
    const res = await post(grant);
    await expect(res.json()).resolves.toEqual({ href: "/fleet/agenter/team-b/agent" });
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("http://fc/apis/fleet.nav.no/v1alpha1/namespaces/team-b/agentprofiles/agent/approval");
    expect(JSON.parse(init.body)).toEqual({
      generation: 2,
      serverRef: { group: "fleet.nav.no", kind: "MCPServer", namespace: "team-a", name: "docs" },
      contentHash: "g2",
    });
  });

  it("maps grant errors to the MCP server's team", async () => {
    fetch.mockResolvedValueOnce(status(403, "SelfApproval", "reworded"));
    await expect((await post(grant)).json()).resolves.toMatchObject({
      error: "Du sendte inn agentprofilen selv. En annen på team-a må godkjenne tilgangen.",
    });
    fetch.mockResolvedValueOnce(status(403, "Forbidden", "only the owner team of MCP server team-a/docs can act"));
    await expect((await post(grant)).json()).resolves.toMatchObject({ error: expect.stringMatching(/team-a/) });
    fetch.mockResolvedValueOnce(status(404, "NotFound", "not found"));
    await expect((await post(grant)).json()).resolves.toMatchObject({ error: expect.stringMatching(/agentprofilen/) });
    expect((await post({ ...grant, serverName: "../x" })).status).toBe(400);
  });

  const opApprove = {
    action: "profileOperatorApprove",
    namespace: "team-a",
    name: "agent",
    generation: "3",
    contentHash: "h3",
  };

  it("has no team approval of a profile any more (F180)", async () => {
    expect((await post({ ...opApprove, action: "teamApprove" })).status).toBe(400);
    expect(fetch).not.toHaveBeenCalled();
  });

  it("approves for team copilot with the generation and hash the page showed", async () => {
    await expect((await post(opApprove)).json()).resolves.toEqual({ href: "/fleet/app-tilgang" });
    const [url, init] = fetch.mock.calls[0];
    expect(url).toBe("http://fc/apis/fleet.nav.no/v1alpha1/namespaces/team-a/agentprofiles/agent/operatorapproval");
    expect(JSON.parse(init.body)).toEqual({ generation: 3, contentHash: "h3" });
    expect((await post({ ...opApprove, contentHash: "" })).status).toBe(400);
    expect((await post({ ...opApprove, generation: "0" })).status).toBe(400);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it.each([
    [409, "GenerationNotPending", "Versjon 3 er endret eller allerede godkjent. Last inn siden på nytt."],
    [409, "OperatorApprovalNotNeeded", "Endringen trenger ikke godkjenning fra team copilot."],
    [403, "SelfApproval", "Du sendte inn versjon 3. En annen på team copilot må godkjenne den."],
    [403, "NotOperatorTeam", "Bare team copilot kan godkjenne dette."],
    [404, "NotFound", "Agentprofilen venter ikke lenger på team copilot. Last inn siden på nytt."],
    [418, "SomethingNew", "Vi får ikke kontakt med Fleet akkurat nå. Prøv igjen om litt."],
  ])("maps team copilot approval %i %s", async (code, reason, error) => {
    fetch.mockResolvedValueOnce(status(code, reason, "x"));
    const res = await post(opApprove);
    await expect(res.json()).resolves.toMatchObject({ error });
  });

  const wbApprove = { ...opApprove, action: "wbOperatorApprove", name: "app" };
  const WB = "http://fc/apis/fleet.nav.no/v1alpha1/namespaces/team-a/workloadbindings/app";

  it("approves App-tilgang with the generation and hash the page showed, never refetched", async () => {
    await expect((await post(wbApprove)).json()).resolves.toEqual({ href: "/fleet/app-tilgang" });
    expect(fetch.mock.calls.map((c) => c[0])).toEqual([`${WB}/operatorapproval`]);
    for (const [, init] of fetch.mock.calls)
      expect(JSON.parse(init.body)).toEqual({ generation: 3, contentHash: "h3" });
    expect((await post({ ...wbApprove, contentHash: "" })).status).toBe(400);
    for (const generation of ["", "0", "1.5", undefined])
      expect((await post({ ...wbApprove, generation })).status).toBe(400);
    expect(fetch).toHaveBeenCalledTimes(1);
    // The team's own approval route is gone (F180): the action is refused before any call.
    expect((await post({ ...wbApprove, action: "wbApprove" })).status).toBe(400);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  const wbSubmit = {
    action: "wbSubmit",
    namespace: "team-a",
    name: "app",
    profile: "agent",
    workloads: ["dev-gcp/web", "prod-gcp/web"],
  };

  it("submits App-tilgang in the team's namespace, and edits with the loaded resourceVersion", async () => {
    await expect((await post(wbSubmit)).json()).resolves.toEqual({ href: "/fleet/app-tilgang/team-a/app" });
    await post({ ...wbSubmit, workloads: "dev-gcp/web", edit: "true", resourceVersion: "7" });
    const [[u1, i1], [u2, i2]] = fetch.mock.calls;
    expect([u1, i1.method, u2, i2.method]).toEqual([WB.replace("/app", ""), "POST", WB, "PUT"]);
    expect(JSON.parse(i1.body).spec).toEqual({
      profileRef: { name: "agent" },
      workloads: [
        { cluster: "dev-gcp", namespace: "team-a", app: "web" },
        { cluster: "prod-gcp", namespace: "team-a", app: "web" },
      ],
    });
    expect(JSON.parse(i2.body).metadata.resourceVersion).toBe("7");
    for (const bad of [
      { workloads: [] },
      { workloads: ["dev-gcp/web", "dev-gcp/web"] },
      { workloads: ["team-b/x/web"] },
      { workloads: Array.from({ length: 21 }, (_, i) => `dev-gcp/a${i}`) },
      { profile: "" },
      { edit: "true", resourceVersion: "" },
      { name: "ny" },
    ])
      expect((await post({ ...wbSubmit, ...bad })).status).toBe(400);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it("revokes App-tilgang with the reason", async () => {
    await post({ action: "wbRevoke", namespace: "team-a", name: "app", reason: "ikke i bruk" });
    expect(fetch.mock.calls[0][0]).toBe(`${WB}/revocation`);
    expect(JSON.parse(fetch.mock.calls[0][1].body)).toEqual({ reason: "ikke i bruk" });
  });

  it.each([
    [409, "ContentHashMismatch", "App-tilgangen er endret siden du åpnet siden."],
    [409, "GenerationNotPending", "Versjonen er endret eller allerede godkjent av en annen."],
    [409, "ClientIDChanged", "Klient-ID-en til en av appene er endret siden versjon 3 ble sendt inn."],
    [409, "WorkloadInUse", "En av appene har allerede App-tilgang med en annen agentprofil."],
    [409, "AppAlreadyKnown", "så team copilot trenger ikke godkjenne."],
    [403, "SelfApproval", "Du sendte inn versjon 3. En annen på team copilot må godkjenne den."],
    [403, "SomethingNew", "Bare team copilot kan godkjenne dette."],
    [409, "SomethingNew", "Noen andre har endret App-tilgangen. Last inn siden på nytt."],
    [500, "SomethingNew", "Vi får ikke kontakt med Fleet akkurat nå."],
  ])("maps App-tilgang approval %i %s, never the raw reason", async (code, reason, error) => {
    fetch.mockResolvedValueOnce(status(code, reason, "x"));
    const res = await post(wbApprove);
    const body = await res.json();
    expect(body.error).toContain(error);
    expect(body.error).not.toContain("SomethingNew");
  });

  it("maps a failed edit: stale resourceVersion is a conflict, a bad field is marked", async () => {
    const edit = { ...editForm, resourceVersion: "7" };
    fetch.mockResolvedValueOnce(Response.json(current));
    fetch.mockResolvedValueOnce(
      status(409, "StaleResourceVersion", "resourceVersion is stale", ["metadata.resourceVersion"])
    );
    let res = await post(edit);
    expect(res.status).toBe(409);
    await expect(res.json()).resolves.toMatchObject({ error: expect.stringMatching(/Noen andre har endret/) });
    fetch.mockResolvedValueOnce(Response.json(current));
    fetch.mockResolvedValueOnce(status(409, "RegistryNameTaken", "taken", ["spec.registry.name"]));
    await expect((await post(edit)).json()).resolves.toMatchObject({
      error: "Registernavnet er allerede i bruk av en annen MCP-server.",
    });
    fetch.mockResolvedValueOnce(Response.json(current));
    fetch.mockResolvedValueOnce(status(409, "OverTeamBudget", "routes of team team-a would be too big"));
    await expect((await post(edit)).json()).resolves.toMatchObject({
      error: expect.stringContaining("(OverTeamBudget)"),
    });
    fetch.mockResolvedValueOnce(Response.json(current));
    fetch.mockResolvedValueOnce(status(422, "Invalid", "tools must be unique", ["spec.allowedTools"]));
    res = await post(edit);
    expect(res.status).toBe(422);
    expect((await res.json()).fields.tools).toMatch(/verktøy/i);
  });

  describe("refuses a generation that is not a version number, or an empty hash", () => {
    const forms = {
      approve: { action: "approve", namespace: "team-a", name: "docs", generation: "3", contentHash: "h3" },
      grant: {
        action: "grant",
        namespace: "team-b",
        name: "agent",
        serverNamespace: "team-a",
        serverName: "docs",
        generation: "2",
        contentHash: "g2",
      },
      rollback: {
        action: "rollback",
        namespace: "team-a",
        name: "docs",
        fromGeneration: "2",
        generation: "1",
        reason: "r",
      },
    };
    it.each(
      Object.entries(forms).flatMap(([action, form]) =>
        [
          ...(["", "0", "abc", null, false, true] as unknown[]).map((generation) => ({ ...form, generation })),
          action === "rollback" ? { ...form, fromGeneration: "" } : { ...form, contentHash: "" },
        ].map((body): [string, unknown] => [action, body])
      )
    )("%s: %j", async (_, body) => {
      const res = await post(body);
      expect(res.status).toBe(400);
      await expect(res.json()).resolves.toMatchObject({ error: "Noe er galt med skjemaet. Last inn siden på nytt." });
      expect(fetch).not.toHaveBeenCalled();
    });
  });
});
