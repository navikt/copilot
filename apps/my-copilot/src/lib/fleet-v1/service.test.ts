// @vitest-environment node
import { readFileSync } from "node:fs";
import { NextRequest } from "next/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { GET as list, POST as create } from "@/app/api/fleet/v1/mcpservers/route";
import { GET as detail } from "@/app/api/fleet/v1/mcpservers/[team]/[name]/route";
import { MAX_BODY_BYTES } from "@/lib/read-capped";
import { audience, devHost, fakeFleetV1Backends, localHost, privateText, texas } from "@/test/fake-fleet-v1-backends";
import { proxy } from "@/proxy";
import { loadEnvironmentApps } from "./page";
import { identity, sha256 } from "./identity";
import { fleetV1, readTeamApps } from "./service";

// shortcut: the service's PUT branch has no route since one save path (PRD 1) and is tested directly, delete with fleet-v1 (PRD 6).
const replace = async (request: Request, { params }: { params: Promise<{ team: string; name: string }> }) =>
  fleetV1(request, await params);

vi.mock("next/headers", () => ({ headers: async () => new Headers({ Authorization: "Bearer user-token" }) }));

const endpoint = "https://example.test/api/fleet/v1/mcpservers";
const context = (team = "team-a", name = "svc") => ({ params: Promise.resolve({ team, name }) });
const detailReq = (query = "") => new Request(`${endpoint}/team-a/svc${query}`);
const listReq = (query = "") => new Request(`${endpoint}${query}`);
const spec = { dataCategory: "Intern", readme: "changed" };
const loopback = { type: "streamable-http", url: "http://localhost:3000/mcp" };
const keys = `new=${Buffer.alloc(32, 1).toString("base64")}`;
const malformedStatuses = Object.entries({
  "conditions object": { conditions: {} },
  "condition scalar": { conditions: ["Ready"] },
  "pending array": { pending: [] },
  "route scalar": { route: "/svc" },
  "route path number": { route: { path: 7 } },
  "pending spec array": { pending: { generation: 1, spec: [] } },
  "published generation string": { publishedGeneration: "1" },
});

function mutation(method: "PUT" | "POST", body: object, key?: string, origin = "https://example.test") {
  return new Request(method === "PUT" ? `${endpoint}/team-a/svc` : endpoint, {
    method,
    headers: { origin, host: "example.test", ...(key !== undefined && { "Idempotency-Key": key }) },
    body: JSON.stringify(body),
  });
}

async function error(response: Response, status: number, code: string) {
  expect(response.status).toBe(status);
  expect(await response.json()).toMatchObject({ error: { code } });
}

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllEnvs();
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

it("distinguishes the reference envelope states from the adapter's read states", () => {
  const contract = readFileSync(new URL("../../../docs/fleet-v1-contract.md", import.meta.url), "utf8");
  const views = contract.split("## 3b. Views")[1]?.split("\n## ")[0];
  const envelope = contract.split("## 4. 503 rule and envelope")[1]?.split("\n## ")[0];
  expect(views).not.toContain("returns the controller's 403/404 unchanged");
  expect(envelope).toContain(
    "The reference envelope defines four states: `ok`, `notFound`, `forbidden`, and `unavailable`."
  );
  expect(envelope).toMatch(
    /The my-copilot adapter produces only `ok`, `notFound` \(controller `404`\), and `unavailable` \(controller `403` or failure\)/
  );
});

it("documents receiver idempotency as implemented", () => {
  const contract = readFileSync(new URL("../../../docs/fleet-v1-contract.md", import.meta.url), "utf8");
  const idempotency = contract.split("**Idempotency-Key (ADR 0002, 4 December 2026).**")[1]?.split("\n")[0];
  expect(idempotency).toContain("The receiver stores it");
  expect(idempotency).not.toContain("Not built yet");
});

describe.each(["prod-gcp", "dev-gcp"] as const)("with %s local", (cluster) => {
  let fake: ReturnType<typeof fakeFleetV1Backends>;
  const query = `?environment=${cluster}`;
  const other = cluster === "prod-gcp" ? "dev-gcp" : "prod-gcp";

  beforeEach(() => {
    fake = fakeFleetV1Backends(cluster);
    vi.stubGlobal("fetch", fake.fetch);
    vi.stubEnv("FLEET_CONTROL_URL", localHost);
    vi.stubEnv("NAIS_CLUSTER_NAME", cluster);
    vi.stubEnv("NAIS_TOKEN_INTROSPECTION_ENDPOINT", `${texas}/introspect`);
    vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", `${texas}/exchange`);
    vi.stubEnv("FLEET_DEV_API_ENABLED", "true");
    vi.stubEnv("FLEET_DEV_API_SUBS", sha256(fake.principal.oid!));
    vi.stubEnv("FLEET_V1_KEYS", keys);
  });

  async function handle() {
    const response = await detail(detailReq(query), context());
    expect(response.status).toBe(200);
    const item = (await response.json()).items[0].data;
    expect(item.precondition).toMatch(/^new\./);
    return item.precondition as string;
  }

  it("routes each mixed-version controller token only to its target host", async () => {
    const response = await list(listReq());
    expect(response.status).toBe(200);
    const body = await response.json();
    const envs = cluster === "prod-gcp" ? ["dev-gcp", "prod-gcp"] : ["dev-gcp"];
    expect(body.items.map((item: { environment: string }) => item.environment)).toEqual(envs.flatMap((e) => [e, e]));
    expect(body.complete).toBe(cluster === "prod-gcp");
    if (cluster === "dev-gcp") {
      expect(body.results).toContainEqual({
        environment: "prod-gcp",
        state: "unavailable",
        error: { code: "dependency_unavailable" },
      });
    }
    for (const call of fake.calls) {
      expect(call.authorization).toBe(`Bearer ${audience(call.url.startsWith(devHost) ? "dev-gcp" : cluster)}`);
    }
    expect(fake.calls.some((c) => c.url.startsWith(devHost))).toBe(cluster === "prod-gcp");
    expect(fake.exchanges).toEqual(expect.arrayContaining(envs.map((e) => audience(e as typeof cluster))));
  });

  it("rejects any environment outside the enum before exchanging", async () => {
    await error(await list(listReq("?environment=__proto__")), 400, "invalid_environment");
    expect(fake.exchanges).toEqual([]);
  });

  it("rejects omitted write environment before exchanging", async () => {
    await error(await create(mutation("POST", { team: "team-a", name: "new", spec })), 400, "invalid_environment");
    expect(fake.exchanges).toEqual([]);
  });

  it("requires oid even when the introspected token has an email", async () => {
    delete fake.principal.oid;
    await error(await list(listReq()), 401, "invalid_credentials");
    expect(fake.exchanges).toEqual([]);
  });

  it("checks same-origin writes before exchanging", async () => {
    await error(
      await create(mutation("POST", { environment: cluster }, undefined, "https://other.test")),
      403,
      "forbidden"
    );
    expect(fake.exchanges).toEqual([]);
    await error(
      await create(mutation("POST", { environment: cluster }, undefined, "http://example.test")),
      403,
      "forbidden"
    );
    expect(fake.exchanges).toEqual([]);
  });

  it("disables v1 handlers and proxy when FLEET_CONTROL_URL is unset", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", undefined);
    await error(await list(listReq()), 404, "not_found");
    await error(await proxy(new NextRequest(endpoint)), 404, "not_found");
    expect(fake.fetch).not.toHaveBeenCalled();
  });

  it("rejects a configured URL that differs from the fixed local target before exchanging or calling", async () => {
    vi.stubEnv("FLEET_CONTROL_URL", "http://other-controller");
    await error(await list(listReq(query)), 503, "dependency_unavailable");
    expect(fake.exchanges).toEqual([]);
    expect(fake.calls).toEqual([]);
  });

  it("guards the v1 API at the proxy without a login redirect", async () => {
    const response = await proxy(new NextRequest(endpoint));
    expect(response.headers.has("location")).toBe(false);
    await error(response, 401, "invalid_credentials");
  });

  it("omits edit handles when the controller returns specs to a non-owner", async () => {
    fake.local.teams = ["copilot"];
    const { items } = await (await detail(detailReq(query), context())).json();
    expect(items[0].data.spec).toEqual(fake.local.servers[0].spec);
    expect(items[0].data).not.toHaveProperty("precondition");
  });

  it("keeps resourceVersion out of public views", async () => {
    const response = await detail(detailReq(query), context());
    expect(await response.text()).not.toMatch(/resourceVersion|private-revision/);
  });

  it.each([undefined, "", "bad-key"])("refuses PUT and omits handles with an invalid key set (%s)", async (value) => {
    const precondition = await handle();
    vi.stubEnv("FLEET_V1_KEYS", value);
    const response = await detail(detailReq(query), context());
    expect(response.status).toBe(200);
    expect((await response.json()).items[0].data).not.toHaveProperty("precondition");
    fake.exchanges.length = 0;
    await error(
      await replace(mutation("PUT", { environment: cluster, spec, precondition }), context()),
      503,
      "dependency_unavailable"
    );
    expect(fake.exchanges).toEqual([]);
  });

  it.each([...(cluster === "prod-gcp" ? ["environment"] : []), "team", "name", "user"])(
    "rejects handle replay with a different %s before exchanging",
    async (field) => {
      const precondition = await handle();
      if (field === "user") fake.principal.oid = "different-person-same-email";
      fake.exchanges.length = 0;
      const response = await replace(
        mutation("PUT", { environment: field === "environment" ? other : cluster, spec, precondition }),
        context(field === "team" ? "team-b" : "team-a", field === "name" ? "zzz" : "svc")
      );
      await error(response, 409, "action_scope_mismatch");
      expect(fake.exchanges).toEqual([]);
    }
  );

  it("rejects an expired edit handle for the correct scope", async () => {
    vi.useFakeTimers();
    const precondition = await handle();
    vi.setSystemTime(Date.now() + 900_000);
    fake.exchanges.length = 0;
    await error(
      await replace(mutation("PUT", { environment: cluster, spec, precondition }), context()),
      409,
      "stale_precondition"
    );
    expect(fake.exchanges).toEqual([]);
  });

  describe("keyed PUT retry", () => {
    const puts = () => fake.calls.filter((c) => c.method === "PUT");
    const writes = () => puts().filter((c) => !new Headers(c.init?.headers).has("Idempotency-Replay-Only"));
    const put = async (extra: object, key = "retry-1", pre?: string) =>
      replace(mutation("PUT", { environment: cluster, spec, precondition: pre, ...extra }, key), context());

    it("replays the original answer after an expired handle and an intervening edit, without a read or a write", async () => {
      vi.useFakeTimers();
      const precondition = await handle();
      const first = await put({}, "retry-1", precondition);
      expect(first.status).toBe(200);
      const original = await first.json();
      const savedSpec = original.items[0].data.spec;
      expect(savedSpec.readme).toBe(spec.readme);
      fake.local.servers[0].metadata.resourceVersion = "edited-meanwhile";
      Object.assign(fake.local.servers[0].spec, { readme: "edited meanwhile" });
      vi.setSystemTime(Date.now() + 900_000);
      fake.calls.length = 0;
      const replay = await put({}, "retry-1", precondition);
      expect(replay.status).toBe(200);
      expect((await replay.json()).items[0].data.spec).toEqual(savedSpec);
      expect(fake.calls.map((c) => c.method)).toEqual(["PUT"]);
      const headers = new Headers(fake.calls[0].init?.headers);
      expect(headers.get("Idempotency-Replay-Only")).toBe("true");
      expect(headers.get("Idempotency-Request-Hash")).toMatch(/^[0-9a-f]{64}$/);
      expect(fake.calls[0].init?.body).toBe("{}");
    });

    it("answers a live-handle retry from the stored key before any state-dependent step", async () => {
      const precondition = await handle();
      await put({}, "retry-1", precondition);
      fake.local.servers[0].metadata.resourceVersion = "edited-meanwhile";
      fake.calls.length = 0;
      expect((await put({}, "retry-1", precondition)).status).toBe(200);
      expect(fake.calls.map((c) => c.method)).toEqual(["PUT"]);
      expect(writes()).toHaveLength(0);
    });

    it("returns a stored 409 as final, with no read and no second write", async () => {
      const precondition = await handle();
      fake.local.servers[0].metadata.resourceVersion = "edited-before-write";
      await error(await put({}, "retry-1", precondition), 409, "stale_precondition");
      fake.calls.length = 0;
      await error(await put({}, "retry-1", precondition), 409, "stale_precondition");
      expect(fake.calls.map((c) => c.method)).toEqual(["PUT"]);
    });

    it("does not call a failed replay probe a lost write", async () => {
      const precondition = await handle();
      const original = fake.fetch.getMockImplementation()!;
      fake.fetch.mockImplementation(async (input, init) => {
        if (new Headers(init?.headers).has("Idempotency-Replay-Only")) throw new TypeError("connection refused");
        return original(input, init);
      });
      await error(await put({}, "retry-1", precondition), 503, "dependency_unavailable");
    });

    it("gives the idempotency-key cause for another request under the same key, and writes nothing", async () => {
      const precondition = await handle();
      await put({}, "retry-1", precondition);
      fake.calls.length = 0;
      const response = await put({ spec: { ...spec, readme: "other" } }, "retry-1", precondition);
      expect(response.status).toBe(400);
      expect(await response.json()).toEqual({
        error: { code: "invalid_request", causes: [{ field: "idempotency-key", code: "invalid_request" }] },
      });
      expect(writes()).toHaveLength(0);
    });

    it("treats a probe 409 other than StaleResourceVersion as final, with no read or write", async () => {
      const precondition = await handle();
      fake.calls.length = 0;
      fake.local.mode = "probe-conflict";
      const response = await put({}, "retry-2", precondition);
      expect(response.ok).toBe(false);
      expect(fake.calls).toHaveLength(1);
    });

    it("treats reordered spec properties as the same request", async () => {
      const precondition = await handle();
      await put({}, "retry-1", precondition);
      fake.calls.length = 0;
      const reordered = { readme: spec.readme, dataCategory: spec.dataCategory };
      expect((await put({ spec: reordered }, "retry-1", precondition)).status).toBe(200);
      expect(writes()).toHaveLength(0);
    });

    it("maps a missing stored key to stale_precondition for an expired handle, with no write", async () => {
      vi.useFakeTimers();
      const precondition = await handle();
      vi.setSystemTime(Date.now() + 900_000);
      fake.calls.length = 0;
      await error(await put({}, "retry-1", precondition), 409, "stale_precondition");
      expect(fake.calls.map((c) => c.method)).toEqual(["PUT"]);
      expect(writes()).toHaveLength(0);
    });

    it("refuses a write when the handle expires during the reads before it", async () => {
      vi.useFakeTimers();
      const precondition = await handle();
      const original = fake.fetch.getMockImplementation()!;
      fake.fetch.mockImplementation(async (input, init) => {
        const response = await original(input, init);
        if (init?.method === "GET" && new URL(input).pathname.endsWith("/svc")) vi.setSystemTime(Date.now() + 900_000);
        return response;
      });
      await error(await put({}, "retry-1", precondition), 409, "stale_precondition");
      expect(writes()).toHaveLength(0);
    });

    it("still refuses a foreign expired handle before any call", async () => {
      vi.useFakeTimers();
      const precondition = await handle();
      vi.setSystemTime(Date.now() + 900_000);
      fake.principal.oid = "someone-else";
      fake.exchanges.length = 0;
      await error(await put({}, "retry-1", precondition), 409, "action_scope_mismatch");
      expect(fake.exchanges).toEqual([]);
    });

    it("sends no request hash without a key, and none on create", async () => {
      const precondition = await handle();
      await replace(mutation("PUT", { environment: cluster, spec, precondition }), context());
      await create(mutation("POST", { environment: cluster, team: "team-a", name: "new", spec }, "k1"));
      expect(
        fake.calls
          .filter((c) => c.method !== "GET")
          .map((c) => new Headers(c.init?.headers).has("Idempotency-Request-Hash"))
      ).toEqual([false, false]);
    });
  });

  it("folds controller read 404 into notFound without error text", async () => {
    fake.local.mode = "404";
    const response = await detail(detailReq(query), context());
    expect(response.status).toBe(404);
    expect(await response.json()).toEqual({
      items: [],
      results: [{ environment: cluster, state: "notFound" }],
      complete: true,
      error: { code: "not_found" },
    });
    const listing = await list(listReq(query));
    expect(listing.status).toBe(200);
    expect(await listing.json()).toEqual({
      items: [],
      results: [{ environment: cluster, state: "notFound" }],
      complete: true,
    });
  });

  it("reports a controller read 403 as unavailable and incomplete", async () => {
    fake.local.mode = "403";
    for (const response of [await detail(detailReq(query), context()), await list(listReq(query))]) {
      expect(response.status).toBe(503);
      expect(await response.json()).toEqual({
        items: [],
        results: [{ environment: cluster, state: "unavailable", error: { code: "dependency_unavailable" } }],
        complete: false,
        error: { code: "dependency_unavailable" },
      });
    }
  });

  it("drops an item with another environment tag and isolates the failure", async () => {
    fake.local.mode = "bad-env";
    const response = await list(listReq());
    expect(response.status).toBe(cluster === "prod-gcp" ? 200 : 503);
    const body = await response.json();
    expect(body.items.every((item: { environment: string }) => item.environment !== cluster)).toBe(true);
    expect(body.results).toContainEqual({
      environment: cluster,
      state: "unavailable",
      error: { code: "dependency_unavailable" },
    });
  });

  it.each(malformedStatuses)("marks the read environment unavailable for a malformed %s", async (_, status) => {
    Object.assign(fake.local.servers[0], { status });
    for (const response of [await detail(detailReq(query), context()), await list(listReq(query))]) {
      expect(response.status).toBe(503);
      expect(await response.json()).toMatchObject({
        items: [],
        results: [{ environment: cluster, state: "unavailable", error: { code: "dependency_unavailable" } }],
      });
    }
  });

  it("returns 503 when neither environment can answer", async () => {
    fake.local.mode = fake.remote.mode = "down";
    const response = await list(listReq());
    expect(response.status).toBe(503);
    expect((await response.json()).results.map((r: { state: string }) => r.state)).toEqual([
      "unavailable",
      "unavailable",
    ]);
  });

  it("gives detail unavailable precedence over notFound without leaking existence", async () => {
    fake.local.mode = "404";
    fake.remote.mode = "down";
    await error(await detail(detailReq(), context()), 503, "dependency_unavailable");
  });

  it("fails closed on an unknown controller reason without forwarding its message", async () => {
    fake.local.mode = "unknown";
    const response = await create(mutation("POST", { environment: cluster, team: "team-a", name: "new", spec }));
    expect(response.status).toBe(503);
    const text = await response.text();
    expect(JSON.parse(text)).toEqual({ error: { code: "dependency_unavailable" } });
    expect(text).not.toContain(privateText);
    expect(text).not.toContain("FutureReason");
  });

  it("refuses controller redirects", async () => {
    fake.local.mode = "redirect";
    await error(await detail(detailReq(query), context()), 503, "dependency_unavailable");
    expect(fake.calls[0].init?.redirect).toBe("error");
  });

  it("caps streamed backend bytes even with a small Content-Length", async () => {
    fake.local.mode = "oversize";
    const response = await list(listReq(query));
    expect(response.status).toBe(503);
    expect(await response.json()).toMatchObject({
      results: [{ state: "unavailable", error: { code: "item_too_large" } }],
    });
  });

  it("caps streamed request bytes before exchange", async () => {
    await error(
      await create(mutation("POST", { environment: cluster, spec: { readme: "x".repeat(1 << 20) } })),
      413,
      "request_too_large"
    );
    expect(fake.exchanges).toEqual([]);
  });

  it("bounds list pages and seals the controller continuation", async () => {
    const response = await list(listReq(`${query}&limit=1`));
    const page = await response.json();
    expect(page.items.map(({ data }: { data: { name: string } }) => data.name)).toEqual(["svc"]);
    expect(page.complete).toBe(false);
    const next = page.results[0].nextCursor;
    expect(next).toMatch(/^new\./);
    const resumed = await list(listReq(`${query}&limit=1&cursor=${next}`));
    const last = await resumed.json();
    expect(last.items.map(({ data }: { data: { name: string } }) => data.name)).toEqual(["zzz"]);
    expect(last.complete).toBe(true);
  });

  it.each([true, false])("fits a single near-limit item with complete=%s", async (complete) => {
    if (complete) fake.local.servers.length = 1;
    const request = listReq(`${query}&limit=1`);
    const first = fake.local.servers[0];
    Object.assign(first.spec, { readme: "" });
    const baseline = await (await list(request)).text();
    const padding = MAX_BODY_BYTES - Buffer.byteLength(baseline);
    Object.assign(first.spec, { readme: "x".repeat(padding) });

    const response = await list(request);
    expect(response.status).toBe(200);
    const text = await response.text();
    expect(Buffer.byteLength(text)).toBe(MAX_BODY_BYTES);
    expect(JSON.parse(text)).toMatchObject({
      items: [{ data: { name: "svc" } }],
      results: [{ environment: cluster, state: "ok" }],
      complete,
    });

    Object.assign(first.spec, { readme: "x".repeat(padding + 1) });
    const oversized = await list(request);
    expect(oversized.status).toBe(503);
    expect(await oversized.json()).toMatchObject({
      results: [{ state: "unavailable", error: { code: "item_too_large" } }],
    });
  });

  it("caps the public detail response at exactly 1 MiB, including its edit handle", async () => {
    const first = fake.local.servers[0];
    Object.assign(first.spec, { readme: "æ" });
    const request = detailReq(query);
    const baseline = await (await detail(request, context())).text();
    expect(JSON.parse(baseline).items[0].data.precondition).toMatch(/^new\./);
    const padding = MAX_BODY_BYTES - Buffer.byteLength(baseline);
    Object.assign(first.spec, { readme: "æ" + "x".repeat(padding) });

    const fits = await detail(request, context());
    expect(fits.status).toBe(200);
    expect((await fits.arrayBuffer()).byteLength).toBe(MAX_BODY_BYTES);

    Object.assign(first.spec, { readme: "æ" + "x".repeat(padding + 1) });
    expect(Buffer.byteLength(JSON.stringify(first))).toBeLessThan(MAX_BODY_BYTES);
    const oversized = await detail(request, context());
    expect(oversized.status).toBe(503);
    expect(await oversized.json()).toMatchObject({
      items: [],
      results: [{ environment: cluster, state: "unavailable", error: { code: "item_too_large" } }],
      complete: false,
    });
  });

  it("keeps a near-limit page with a sealed cursor under 1 MiB", async () => {
    const [first, second] = fake.local.servers;
    fake.local.servers.push({ ...second, metadata: { ...second.metadata, name: "zzzz" }, spec: { ...second.spec } });
    const request = `${query}&limit=2`;
    const baseline = await (await list(listReq(request))).json();
    const padding = MAX_BODY_BYTES - Buffer.byteLength(JSON.stringify(baseline.items)) - 50;
    Object.assign(first.spec, { readme: "x".repeat(Math.floor(padding / 2)) });
    Object.assign(second.spec, { readme: "x".repeat(Math.floor(padding / 2)) });

    const response = await list(listReq(request));
    expect(response.status).toBe(200);
    const text = await response.text();
    expect(Buffer.byteLength(text)).toBeLessThan(MAX_BODY_BYTES);
    const page = JSON.parse(text);
    expect(page.items.map(({ data }: { data: { name: string } }) => data.name)).toEqual(["svc"]);
    expect(page.complete).toBe(false);
    const cursor = page.results[0].nextCursor;
    expect(cursor).toMatch(/^new\./);

    const resumed = await list(listReq(`${request}&cursor=${cursor}`));
    const nextPage = await resumed.json();
    expect(nextPage.items.map(({ data }: { data: { name: string } }) => data.name)).toEqual(["zzz", "zzzz"]);
    expect(nextPage.complete).toBe(true);
  });

  it.each([
    ["", "50"],
    ["&limit=201", "200"],
  ])("uses the required controller page bounds for %s", async (suffix, limit) => {
    await list(listReq(query + suffix));
    expect(new URL(fake.calls[0].url).searchParams.get("limit")).toBe(limit);
  });

  it("rejects a malformed supplied idempotency key before exchange", async () => {
    await error(
      await create(mutation("POST", { environment: cluster, team: "team-a", name: "new", spec }, "one,two")),
      400,
      "invalid_request"
    );
    expect(fake.exchanges).toEqual([]);
  });

  it.each([
    ["POST", "idempotency"],
    ["PUT", "idempotency"],
    ["POST", "idempotency-400"],
    ["PUT", "idempotency-400"],
  ] as const)("passes through only the idempotency-key cause for %s (%s)", async (method, mode) => {
    const precondition = method === "PUT" ? await handle() : undefined;
    fake.local.mode = mode;
    const request = mutation(
      method,
      { environment: cluster, team: "team-a", name: "svc", spec, precondition },
      "idem_1"
    );
    const response = method === "PUT" ? await replace(request, context()) : await create(request);
    expect(response.status).toBe(400);
    expect(await response.json()).toEqual({
      error: { code: "invalid_request", causes: [{ field: "idempotency-key", code: "invalid_request" }] },
    });
    expect(new Headers(fake.calls.find((c) => c.method === method)?.init?.headers).get("Idempotency-Key")).toBe(
      "idem_1"
    );
  });

  it("fails closed when an idempotency-key cause comes with an unmapped reason", async () => {
    fake.local.mode = "idempotency-unmapped";
    const request = mutation("POST", { environment: cluster, team: "team-a", name: "new", spec }, "idem_1");
    await error(await create(request), 503, "dependency_unavailable");
  });

  it("serves HEAD as a read and rejects other methods without writing or exchanging", async () => {
    const head = await list(new Request(`${endpoint}${query}`, { method: "HEAD" }));
    expect(head.status).toBe(200);
    expect(fake.calls.every((c) => c.method === "GET")).toBe(true);
    fake.exchanges.length = 0;
    const put = await create(mutation("PUT", { environment: cluster, team: "team-a", name: "new", spec }));
    await error(put, 400, "invalid_request");
    expect(fake.exchanges).toEqual([]);
  });

  it("marks the environment unavailable for a non-object list metadata", async () => {
    fake.local.mode = "bad-metadata";
    const response = await list(listReq(query));
    expect(response.status).toBe(503);
    expect(await response.json()).toMatchObject({ complete: false, results: [{ state: "unavailable" }] });
  });

  it("marks the environment unavailable for a malformed registry in the controller response", async () => {
    Object.assign(fake.local.servers[0], { spec: { dataCategory: "Intern", registry: { remotes: [{ url: 1 }] } } });
    const response = await detail(detailReq(query), context());
    expect(response.status).toBe(503);
    expect(await response.json()).toMatchObject({ results: [{ state: "unavailable" }] });
  });

  it("documents not_enabled and the manifest wiring of the switch", () => {
    expect(readFileSync(new URL("../../../README.md", import.meta.url), "utf8")).toContain("not_enabled");
    expect(readFileSync(new URL("../../../docs/fleet-v1-contract.md", import.meta.url), "utf8")).toContain(
      "not_enabled"
    );
  });

  it.each(["labels", "annotations", "registry"] as const)("preserves held %s on PUT", async (field) => {
    const precondition = await handle();
    const held = fake.local.servers[0];
    fake.calls.length = 0;
    const response = await replace(mutation("PUT", { environment: cluster, spec, precondition }), context());
    expect(response.status).toBe(200);
    expect(fake.calls.map((c) => c.method)).toEqual(["GET", "PUT"]);
    const sent = JSON.parse(String(fake.calls[1].init?.body));
    expect(field === "registry" ? sent.spec.registry : sent.metadata[field]).toEqual(
      field === "registry" ? held.spec.registry : held.metadata[field]
    );
    expect((await response.json()).results).toEqual([{ environment: cluster, state: "ok" }]);
  });

  describe.each(["POST", "PUT"] as const)("loopback remotes on %s", (method) => {
    it.each([
      { url: loopback.url, tools: undefined },
      { url: loopback.url, tools: [] },
      { url: "http://localhost./mcp", tools: [] },
    ])("rejects a new loopback without declared tools (%j) before writing", async ({ url, tools }) => {
      const precondition = method === "PUT" ? await handle() : undefined;
      fake.calls.length = 0;
      const request = mutation(method, {
        environment: cluster,
        team: "team-a",
        name: "svc",
        precondition,
        spec: { ...spec, tools, registry: { remotes: [{ ...loopback, url }] } },
      });
      const response = method === "PUT" ? await replace(request, context()) : await create(request);
      expect(response.status).toBe(422);
      expect(await response.json()).toEqual({
        error: { code: "invalid_spec", causes: [{ field: "spec.registry.remotes", code: "invalid_spec" }] },
      });
      expect(fake.calls.map((call) => call.method)).toEqual(method === "PUT" ? ["GET"] : []);
    });

    it("allows a new loopback with declared tools", async () => {
      const precondition = method === "PUT" ? await handle() : undefined;
      const request = mutation(method, {
        environment: cluster,
        team: "team-a",
        name: "svc",
        precondition,
        spec: { ...spec, tools: [{ name: "read" }], registry: { remotes: [loopback] } },
      });
      const response = method === "PUT" ? await replace(request, context()) : await create(request);
      expect(response.status).toBe(method === "PUT" ? 200 : 201);
      expect(JSON.parse(String(fake.calls.at(-1)?.init?.body)).spec.registry.remotes).toEqual([loopback]);
    });
  });

  it("allows a held loopback without tools in the merged registry on PUT", async () => {
    Object.assign(fake.local.servers[0].spec.registry, { remotes: [loopback] });
    const precondition = await handle();
    const request = mutation("PUT", {
      environment: cluster,
      spec: { ...spec, registry: { title: "Updated" } },
      precondition,
    });
    expect((await replace(request, context())).status).toBe(200);
    expect(JSON.parse(String(fake.calls.at(-1)?.init?.body)).spec.registry.remotes).toEqual([loopback]);
  });

  // Gap 2 (queue A): null clears a held field, null as the entry removes it; an omitted field is kept.
  it("clears a held registry field sent as null, and removes an entry sent as null, on PUT", async () => {
    Object.assign(fake.local.servers[0].spec.registry, { title: "Held", websiteUrl: "https://x.example.com" });
    let precondition = await handle();
    expect(
      (
        await replace(
          mutation("PUT", { environment: cluster, spec: { ...spec, registry: { websiteUrl: null } }, precondition }),
          context()
        )
      ).status
    ).toBe(200);
    const sent = JSON.parse(String(fake.calls.at(-1)?.init?.body)).spec.registry;
    expect(sent).not.toHaveProperty("websiteUrl");
    expect(sent.title).toBe("Held");
    precondition = await handle();
    expect(
      (
        await replace(
          mutation("PUT", { environment: cluster, spec: { ...spec, registry: null }, precondition }),
          context()
        )
      ).status
    ).toBe(200);
    expect(JSON.parse(String(fake.calls.at(-1)?.init?.body)).spec).not.toHaveProperty("registry");
  });

  it("never forwards a null registry field on POST", async () => {
    const res = await create(
      mutation("POST", {
        environment: cluster,
        team: "team-a",
        name: "fresh",
        spec: { ...spec, registry: { name: "no.nav.team-a/fresh", description: "d", title: null } },
      })
    );
    expect(res.status).toBe(201);
    expect(JSON.parse(String(fake.calls.at(-1)?.init?.body)).spec.registry).not.toHaveProperty("title");
  });

  it("lets a submitted registry version win over the held one on PUT", async () => {
    const precondition = await handle();
    fake.calls.length = 0;
    const held = fake.local.servers[0].spec.registry;
    const response = await replace(
      mutation("PUT", {
        environment: cluster,
        spec: { ...spec, registry: { ...held, version: "9.9.9" } },
        precondition,
      }),
      context()
    );
    expect(response.status).toBe(200);
    expect(JSON.parse(String(fake.calls[1].init?.body)).spec.registry.version).toBe("9.9.9");
  });

  it("keeps an explicit empty remotes list on PUT", async () => {
    const precondition = await handle();
    fake.calls.length = 0;
    const held = fake.local.servers[0].spec.registry;
    await replace(
      mutation("PUT", { environment: cluster, spec: { ...spec, registry: { ...held, remotes: [] } }, precondition }),
      context()
    );
    expect(JSON.parse(String(fake.calls[1].init?.body)).spec.registry.remotes).toEqual([]);
  });

  it.each([
    ["tags", "bad"],
    ["tags", [1]],
    ["title", 3],
    ["version", {}],
  ] as const)("marks the environment unavailable for a controller registry with %s %j", async (key, value) => {
    Object.assign(fake.local.servers[0], { spec: { dataCategory: "Intern", registry: { [key]: value } } });
    const response = await detail(detailReq(query), context());
    expect(response.status).toBe(503);
    expect(await response.json()).toMatchObject({ results: [{ state: "unavailable" }] });
  });

  it("sends the sealed revision to the controller rather than the revision from the reread", async () => {
    const precondition = await handle();
    fake.local.servers[0].metadata.resourceVersion = "new-revision";
    await error(
      await replace(mutation("PUT", { environment: cluster, spec, precondition }), context()),
      409,
      "stale_precondition"
    );
  });

  it("reports a lost write response without retrying or falling back", async () => {
    fake.local.mode = "lost-write";
    const response = await create(
      mutation("POST", { environment: cluster, team: "team-a", name: "new", spec }, "idem")
    );
    await error(response, 503, "write_outcome_unknown");
    expect(fake.calls).toHaveLength(1);
    expect(fake.calls[0].url).toMatch(/^http:\/\/fleet-control\//);
    expect(fake.local.servers.some((s) => s.metadata.name === "new")).toBe(true);
  });

  describe.each(["POST", "PUT"] as const)("unusable successful %s responses", (method) => {
    it("caps the public write response at exactly 1 MiB, including its edit handle", async () => {
      const precondition = method === "PUT" ? await handle() : undefined;
      const originalFetch = fake.fetch.getMockImplementation()!;
      let readme = "æ";
      let controllerBytes = 0;
      fake.fetch.mockImplementation(async (input, init) => {
        const response = await originalFetch(input, init);
        if (init?.method !== method || new URL(input).origin !== localHost || !response.ok) return response;
        const server = await response.json();
        server.metadata.resourceVersion = "private-revision";
        server.spec.readme = readme;
        const body = JSON.stringify(server);
        controllerBytes = Buffer.byteLength(body);
        return new Response(body, { status: response.status });
      });
      const send = () => {
        const request = mutation(method, { environment: cluster, team: "team-a", name: "svc", spec, precondition });
        return method === "PUT" ? replace(request, context()) : create(request);
      };
      const baseline = await (await send()).text();
      expect(JSON.parse(baseline).items[0].data.precondition).toMatch(/^new\./);
      const padding = MAX_BODY_BYTES - Buffer.byteLength(baseline);
      readme += "x".repeat(padding);
      const fits = await send();
      expect(fits.status).toBe(method === "PUT" ? 200 : 201);
      expect((await fits.arrayBuffer()).byteLength).toBe(MAX_BODY_BYTES);

      readme += "x";
      fake.calls.length = 0;
      await error(await send(), 503, "write_outcome_unknown");
      expect(controllerBytes).toBeLessThan(MAX_BODY_BYTES);
      expect(fake.calls.map((call) => call.method)).toEqual(method === "PUT" ? ["GET", "PUT"] : ["POST"]);
    });

    it.each([["oversized body", undefined], ["invalid server object", undefined], ...malformedStatuses] as const)(
      "reports unknown outcome for %s without retrying",
      async (caseName, status) => {
        const precondition = method === "PUT" ? await handle() : undefined;
        const name = method === "PUT" ? "svc" : "new";
        const originalFetch = fake.fetch.getMockImplementation()!;
        fake.fetch.mockImplementation(async (input, init) => {
          const response = await originalFetch(input, init);
          if (init?.method !== method || new URL(input).origin !== localHost || !response.ok) return response;
          if (status) return Response.json({ ...(await response.json()), status }, { status: response.status });
          const body = caseName === "oversized body" ? "x".repeat(MAX_BODY_BYTES + 1) : "{}";
          return new Response(body, { status: response.status });
        });
        fake.calls.length = 0;
        const request = mutation(method, { environment: cluster, team: "team-a", name, spec, precondition }, "idem");
        const response = method === "PUT" ? await replace(request, context()) : await create(request);
        await error(response, 503, "write_outcome_unknown");
        expect(fake.calls.map((call) => call.method)).toEqual(method === "PUT" ? ["PUT", "GET", "PUT"] : ["POST"]);
        expect(fake.local.servers.find((s) => s.metadata.name === name)?.spec).toMatchObject(spec);
      }
    );
  });

  it("passes only plain JSON values to the response serializer on all four routes", async () => {
    const serialize = vi.spyOn(Response, "json");
    const precondition = await handle();
    serialize.mockClear();
    await list(listReq(query));
    await detail(detailReq(query), context());
    await create(mutation("POST", { environment: cluster, team: "team-a", name: "new", spec }));
    await replace(mutation("PUT", { environment: cluster, spec, precondition }), context());
    const payloads = serialize.mock.calls.filter(([, init]) => new Headers(init?.headers).has("cache-control"));
    expect(payloads).toHaveLength(4);
    for (const [payload] of payloads) expect(payload).toStrictEqual(JSON.parse(JSON.stringify(payload)));
  });

  it("rejects a cursor for a different request query before exchange", async () => {
    const first = await list(listReq(`${query}&limit=1`));
    const cursor = (await first.json()).results[0].nextCursor;
    fake.exchanges.length = 0;
    await error(await list(listReq(`${query}&limit=2&cursor=${cursor}`)), 400, "invalid_cursor");
    expect(fake.exchanges).toEqual([]);
  });

  it.each(["GET", "POST"] as const)("sets the 10 second local deadline for %s", async (method) => {
    vi.useFakeTimers();
    fake.local.mode = "slow";
    fake.responseDelay = 11_000;
    const pending =
      method === "GET"
        ? detail(detailReq(query), context())
        : create(mutation("POST", { environment: cluster, team: "team-a", name: "new", spec }));
    await vi.advanceTimersByTimeAsync(9999);
    const signal = fake.calls[0].init?.signal;
    expect(signal?.aborted).toBe(false);
    await vi.advanceTimersByTimeAsync(1);
    expect(signal?.aborted).toBe(true);
    await error(await pending, 503, method === "POST" ? "write_outcome_unknown" : "dependency_unavailable");
    expect(fake.calls).toHaveLength(1);
  });

  if (cluster === "prod-gcp") {
    describe("the team app picker", () => {
      const load = () => loadEnvironmentApps("dev-gcp", "team-a");

      it("counts introspection in dev's 2 second app read budget", async () => {
        vi.useFakeTimers();
        vi.stubGlobal("fetch", async (input: string | URL, init?: RequestInit) => {
          if (String(input).endsWith("/introspect")) await new Promise((resolve) => setTimeout(resolve, 3000));
          return fake.fetch(input, init);
        });
        const result = vi.fn();
        const pending = load().then(result);
        await vi.advanceTimersByTimeAsync(1999);
        expect(result).not.toHaveBeenCalled();
        await vi.advanceTimersByTimeAsync(1);
        expect(result).toHaveBeenCalledExactlyOnceWith(null);
        await vi.advanceTimersByTimeAsync(1000);
        await pending;
        expect(fake.exchanges).toEqual([]);
        expect(fake.calls).toEqual([]);
      });

      it("sends the dev OBO token only to the dev app endpoint and returns only picker fields", async () => {
        fake.remote.apps.items = [{ name: "dev-app", environment: "dev-gcp", extra: privateText }];
        expect(await load()).toStrictEqual([{ name: "dev-app", environment: "dev-gcp" }]);
        expect(fake.exchanges).toEqual([audience("dev-gcp")]);
        expect(fake.calls).toEqual([
          expect.objectContaining({
            url: `${devHost}/apis/fleet.nav.no/v1alpha1/namespaces/team-a/apps`,
            method: "GET",
            authorization: `Bearer ${audience("dev-gcp")}`,
          }),
        ]);
      });

      it("reads every page of the team's apps", async () => {
        fake.remote.apps.next = [{ name: "second", environment: "dev-gcp" }];
        expect(await load()).toStrictEqual([
          { name: "dev-gcp-app", environment: "dev-gcp" },
          { name: "second", environment: "dev-gcp" },
        ]);
        expect(fake.calls.map((c) => c.url)).toEqual([
          `${devHost}/apis/fleet.nav.no/v1alpha1/namespaces/team-a/apps`,
          `${devHost}/apis/fleet.nav.no/v1alpha1/namespaces/team-a/apps?continue=p2`,
        ]);
      });

      it("does not exchange or call dev with the switch off", async () => {
        vi.stubEnv("FLEET_DEV_API_ENABLED", "false");
        expect(await load()).toBeNull();
        expect(fake.exchanges).toEqual([]);
        expect(fake.calls).toEqual([]);
      });

      it("does not load dev apps for a caller outside the allowlist", async () => {
        vi.stubEnv("FLEET_DEV_API_SUBS", sha256("another-person"));
        await expect(readTeamApps("dev-gcp", "team-a")).rejects.toMatchObject({ status: 503, code: "not_enabled" });
        expect(fake.exchanges).toEqual([]);
        expect(fake.calls).toEqual([]);
      });

      it("rejects an invalid namespace before exchanging or calling", async () => {
        expect(await loadEnvironmentApps("dev-gcp", "../team-a")).toBeNull();
        expect(fake.exchanges).toEqual([]);
        expect(fake.calls).toEqual([]);
      });

      it.each(["403", "redirect", "oversize", "bad-json"] as const)(
        "makes an app read unavailable on %s",
        async (mode) => {
          fake.remote.apps.mode = mode;
          expect(await load()).toBeNull();
          expect(fake.calls).toHaveLength(1);
        }
      );

      it("returns apps from multiple environments", async () => {
        const apps = [
          { name: "app", environment: "dev-gcp" },
          { name: "app", environment: "prod-gcp" },
        ];
        fake.remote.apps.items = apps;
        expect(await load()).toStrictEqual(apps);
      });

      it("makes the picker unavailable for an empty or invalid environment label", async () => {
        for (const environment of ["", "Bad/Env"]) {
          fake.remote.apps.items = [
            { name: "valid-app", environment: "dev-gcp" },
            { name: "app", environment },
          ];
          expect(await load(), `environment: ${JSON.stringify(environment)}`).toBeNull();
        }
      });

      it.each([
        ["non-array items", {}],
        ["a non-object item", [null]],
        ["a missing name", [{ environment: "dev-gcp" }]],
        ["a non-string name", [{ name: 7, environment: "dev-gcp" }]],
        ["an invalid name", [{ name: "Bad/App", environment: "dev-gcp" }]],
        ["a missing environment", [{ name: "app" }]],
        ["a non-string environment", [{ name: "app", environment: 7 }]],
      ])("rejects %s", async (_, items) => {
        fake.remote.apps.items = items;
        await expect(readTeamApps("dev-gcp", "team-a")).rejects.toMatchObject({
          status: 503,
          code: "dependency_unavailable",
        });
      });

      it("keeps a successful empty list distinct from 404", async () => {
        fake.remote.apps.items = [];
        expect(await load()).toStrictEqual([]);
        fake.remote.apps.mode = "404";
        expect(await load()).toBeNull();
      });

      it("counts time spent exchanging the token against the remote app body deadline", async () => {
        vi.useFakeTimers();
        fake.exchangeDelay = 1200;
        fake.responseDelay = 1200;
        fake.remote.apps.mode = "slow-body";
        const pending = load();
        await vi.advanceTimersByTimeAsync(1999);
        const signal = fake.calls[0].init?.signal;
        expect(signal?.aborted).toBe(false);
        await vi.advanceTimersByTimeAsync(1);
        expect(signal?.aborted).toBe(true);
        expect(await pending).toBeNull();
      });
    });

    it("reports unavailable when the caller switch is on but the dev receiver denies POST", async () => {
      fake.remote.mode = "receiver-off";
      const request = mutation("POST", { environment: "dev-gcp", team: "team-a", name: "new", spec });
      const response = await create(request);
      expect(fake.exchanges).toEqual([audience("dev-gcp")]);
      expect(fake.calls.map(({ url, method }) => [new URL(url).origin, method])).toEqual([[devHost, "POST"]]);
      expect(response.status).toBe(503);
      const text = await response.text();
      expect(text).not.toContain(privateText);
      expect(JSON.parse(text)).toEqual({ error: { code: "dependency_unavailable" } });
    });

    it("preserves and writes only the selected dev server when both controllers share name and revision", async () => {
      const { items } = await (await detail(detailReq(), context())).json();
      const dev = items.find((item: { environment: string }) => item.environment === "dev-gcp");
      fake.calls.length = 0;
      fake.exchanges.length = 0;
      const response = await replace(
        mutation("PUT", { environment: "dev-gcp", spec, precondition: dev.data.precondition }),
        context()
      );
      expect(response.status).toBe(200);
      expect(fake.calls.map(({ url, authorization, method }) => [new URL(url).origin, authorization, method])).toEqual([
        [devHost, `Bearer ${audience("dev-gcp")}`, "GET"],
        [devHost, `Bearer ${audience("dev-gcp")}`, "PUT"],
      ]);
      expect(fake.exchanges).toEqual([audience("dev-gcp")]);
      expect(fake.remote.servers[0].metadata.labels.label).toBe("dev-gcp");
      expect(fake.local.servers[0].metadata.labels.label).toBe("prod-gcp");
      expect((await response.json()).results).toEqual([{ environment: "dev-gcp", state: "ok" }]);
    });

    it("counts time already spent exchanging the dev token against the remote body deadline", async () => {
      vi.useFakeTimers();
      fake.exchangeDelay = 1200;
      fake.responseDelay = 1200;
      fake.remote.mode = "slow-body";
      const pending = detail(detailReq("?environment=dev-gcp"), context());
      await vi.advanceTimersByTimeAsync(1999);
      const signal = fake.calls[0].init?.signal;
      expect(signal?.aborted).toBe(false);
      await vi.advanceTimersByTimeAsync(1);
      expect(signal?.aborted).toBe(true);
      await error(await pending, 503, "dependency_unavailable");
    });

    it.each([undefined, "false", "TRUE", "junk"])("does not exchange or call dev with switch %s", async (value) => {
      vi.stubEnv("FLEET_DEV_API_ENABLED", value);
      const body = await (await list(listReq())).json();
      expect(body.results[0]).toEqual({ environment: "dev-gcp", state: "unavailable", error: { code: "not_enabled" } });
      expect(fake.exchanges).toEqual([audience("prod-gcp")]);
      expect(fake.calls.every((c) => c.url.startsWith(localHost))).toBe(true);
    });

    it.each([
      ["unset", () => undefined],
      ["empty", () => ""],
      ["malformed entry alongside a match", (sub: string) => `${sub},garbled`],
      ["64-character non-hex entry alongside a match", (sub: string) => `${sub},${"g".repeat(64)}`],
      ["uppercase entry alongside a match", (sub: string) => `${sub},${sub.toUpperCase()}`],
      ["short entry alongside a match", (sub: string) => `${sub},${sub.slice(0, -1)}`],
      ["empty entry alongside a match", (sub: string) => `${sub}, `],
      ["another user's sub", () => sha256("another-person")],
      [
        "a sub differing only in the last digit",
        (sub: string) => `${sub.slice(0, -1)}${sub.endsWith("0") ? "1" : "0"}`,
      ],
      ["a match embedded in a longer entry", (sub: string) => `f${sub}`],
      ["all as a list entry", (sub: string) => `all,${sub}`],
      ["all with surrounding whitespace", () => " all "],
    ])("denies dev reads with an allowlist that is %s", async (_, allowlist) => {
      vi.stubEnv("FLEET_DEV_API_SUBS", allowlist(sha256(fake.principal.oid!)));
      const response = await list(listReq("?environment=dev-gcp"));
      expect(response.status).toBe(503);
      expect((await response.json()).results).toEqual([
        { environment: "dev-gcp", state: "unavailable", error: { code: "not_enabled" } },
      ]);
      expect(fake.exchanges).toEqual([]);
      expect(fake.calls).toEqual([]);
    });

    it("derives sub as the lowercase SHA-256 hex digest of the oid", async () => {
      fake.principal.oid = "fleet-test-oid";
      expect((await identity()).sub).toBe("2f4d836b164dbc63264fd5d440e70bcc995c02b7d419af1e55dbb8083c65aadb");
    });

    it.each(["all", "list"])("allows an authenticated dev read with %s", async (mode) => {
      vi.stubEnv(
        "FLEET_DEV_API_SUBS",
        mode === "all" ? "all" : ` ${sha256("another-person")}, ${sha256(fake.principal.oid!)} `
      );
      expect((await detail(detailReq("?environment=dev-gcp"), context())).status).toBe(200);
      expect(fake.exchanges).toEqual([audience("dev-gcp")]);
    });

    it("denies dev writes after an allowed caller is removed from the allowlist", async () => {
      const read = await detail(detailReq("?environment=dev-gcp"), context());
      const precondition = (await read.json()).items[0].data.precondition;
      fake.exchanges.length = 0;
      fake.calls.length = 0;
      vi.stubEnv("FLEET_DEV_API_SUBS", sha256("another-person"));
      const body = { environment: "dev-gcp", team: "team-a", name: "svc", spec, precondition };
      await error(await create(mutation("POST", body)), 503, "not_enabled");
      await error(await replace(mutation("PUT", body), context()), 503, "not_enabled");
      expect(fake.exchanges).toEqual([]);
      expect(fake.calls).toEqual([]);
    });

    it("does not let all authorize a mock-user sub in prod", async () => {
      vi.stubEnv("FLEET_DEV_API_SUBS", "all");
      vi.stubEnv("NODE_ENV", "development");
      vi.stubEnv("NAIS_TOKEN_INTROSPECTION_ENDPOINT", undefined);
      vi.stubEnv("DEV_USER_OID", "dev-person");
      const response = await list(listReq("?environment=dev-gcp"));
      expect(response.status).toBe(503);
      expect((await response.json()).results).toEqual([
        { environment: "dev-gcp", state: "unavailable", error: { code: "not_enabled" } },
      ]);
      expect(fake.fetch).not.toHaveBeenCalled();
    });

    it("does not let all authorize a request without a sub", async () => {
      vi.stubEnv("FLEET_DEV_API_SUBS", "all");
      fake.principal.oid = undefined;
      await error(await list(listReq("?environment=dev-gcp")), 401, "invalid_credentials");
      expect(fake.exchanges).toEqual([]);
      expect(fake.calls).toEqual([]);
    });

    it.each(["exchange", "slow", "slow-body"] as const)(
      "applies one 2 second remote read budget to %s",
      async (stage) => {
        vi.useFakeTimers();
        if (stage === "exchange") fake.exchangeDelay = 5000;
        else fake.remote.mode = stage;
        let completed = false;
        const pending = detail(detailReq(), context()).then((response) => {
          completed = true;
          return response;
        });
        await vi.advanceTimersByTimeAsync(1999);
        expect(completed).toBe(false);
        expect(fake.calls.some((c) => c.url.startsWith(localHost))).toBe(true);
        await vi.advanceTimersByTimeAsync(1);
        expect(completed).toBe(true);
        const response = await pending;
        expect(response.status).toBe(200);
        expect((await response.json()).results.map((r: { state: string }) => r.state)).toEqual(["unavailable", "ok"]);
        if (stage === "exchange") expect(fake.calls.some((c) => c.url.startsWith(devHost))).toBe(false);
      }
    );
  } else {
    it.each([undefined, "dev-person"])("requires DEV_USER_OID in local mock-user mode: %s", async (oid) => {
      vi.stubEnv("NODE_ENV", "development");
      vi.stubEnv("NAIS_CLUSTER_NAME", undefined);
      vi.stubEnv("NAIS_TOKEN_EXCHANGE_ENDPOINT", undefined);
      vi.stubEnv("NAIS_TOKEN_INTROSPECTION_ENDPOINT", undefined);
      vi.stubEnv("DEV_USER_OID", oid);
      const response = await list(listReq(query));
      if (!oid) {
        await error(response, 401, "invalid_credentials");
        expect(fake.fetch).not.toHaveBeenCalled();
      } else {
        expect(response.status).toBe(200);
        expect(fake.calls[0].authorization).toBeNull();
      }
      expect(fake.exchanges).toEqual([]);
    });

    it("rejects explicit prod reads and writes from dev before exchanging or verifying a handle", async () => {
      const body = { environment: other, team: "team-a", name: "svc", spec, precondition: "invalid-handle" };
      await error(await list(listReq(`?environment=${other}`)), 400, "invalid_environment");
      await error(await detail(detailReq(`?environment=${other}`), context()), 400, "invalid_environment");
      await error(await create(mutation("POST", body)), 400, "invalid_environment");
      await error(await replace(mutation("PUT", body), context()), 400, "invalid_environment");
      expect(fake.exchanges).toEqual([]);
      expect(fake.calls).toEqual([]);
    });
  }
});
