import { vi } from "vitest";
import type { Environment } from "@/lib/fleet-v1/env";

export const localHost = "http://fleet-control";
export const devHost = "https://fleet-control.intern.dev.nav.no";
export const texas = "http://texas.test";
export const audience = (env: Environment) => `api://${env}.copilot.fleet-control/.default`;
export const privateText = "controller-only message";

type Mode =
  | "ok"
  | "slow"
  | "slow-body"
  | "down"
  | "403"
  | "404"
  | "receiver-off"
  | "bad-env"
  | "unknown"
  | "lost-write"
  | "idempotency"
  | "idempotency-400"
  | "idempotency-unmapped"
  | "replay-miss"
  | "probe-conflict"
  | "bad-metadata"
  | "redirect"
  | "oversize";

function makeServer(env: Environment, name = "svc") {
  return {
    ...(env === "dev-gcp" && { environment: env }),
    kind: "MCPServer",
    metadata: {
      namespace: "team-a",
      name,
      resourceVersion: "private-revision",
      labels: { label: env },
      annotations: { annotation: env },
    },
    spec: { dataCategory: "Intern", registry: { name: "no.nav.team-a/svc", custom: env, version: "1" } },
    status: { publishedGeneration: 1 },
  };
}

function controller(env: Environment) {
  return {
    env,
    mode: "ok" as Mode,
    teams: ["team-a"],
    servers: [makeServer(env), makeServer(env, "zzz")],
    apps: {
      items: [{ name: `${env}-app`, environment: env }] as unknown,
      /** A second page, behind metadata.continue "p2". */
      next: undefined as unknown[] | undefined,
      mode: undefined as Mode | "bad-json" | undefined,
    },
    idem: new Map<string, { hash: string | null; result: unknown; status: number }>(),
  };
}

function sleep(ms: number, signal?: AbortSignal | null) {
  return new Promise<void>((resolve, reject) => {
    const timer = setTimeout(resolve, ms);
    signal?.addEventListener(
      "abort",
      () => {
        clearTimeout(timer);
        reject(signal.reason);
      },
      { once: true }
    );
  });
}

export function fakeFleetV1Backends(cluster: Environment) {
  const local = controller(cluster);
  const remote = controller("dev-gcp");
  const calls: { url: string; authorization: string | null; method: string; init?: RequestInit }[] = [];
  const exchanges: string[] = [];
  const principal: { oid?: string; preferred_username: string } = {
    oid: "person-1",
    preferred_username: "same@example.test",
  };
  const fake = {
    local,
    remote,
    calls,
    exchanges,
    principal,
    exchangeDelay: 0,
    responseDelay: 5000,
    fetch: vi.fn(async (input: string | URL, init?: RequestInit) => {
      const url = new URL(input);
      const method = init?.method ?? "GET";
      const authorization = new Headers(init?.headers).get("Authorization");
      if (url.origin === texas) {
        if (url.pathname === "/introspect") return Response.json({ active: true, ...principal });
        const { target } = JSON.parse(String(init?.body));
        exchanges.push(target);
        if (fake.exchangeDelay && target === audience("dev-gcp")) await sleep(fake.exchangeDelay, init?.signal);
        return Response.json({ access_token: target });
      }
      calls.push({ url: url.href, authorization, method, init });
      const backend = url.origin === localHost ? local : url.origin === devHost ? remote : undefined;
      if (!backend) throw new Error("unexpected host");
      const { env, servers, teams, apps } = backend;
      const appTeam = method === "GET" && /\/namespaces\/([^/]+)\/apps$/.exec(url.pathname)?.[1];
      const mode = (appTeam && apps.mode) || backend.mode;
      const secondPage = url.searchParams.get("continue") === "p2";
      const answer = !appTeam
        ? servers[0]
        : secondPage
          ? { items: apps.next }
          : { items: apps.items, ...(apps.next && { metadata: { continue: "p2" } }) };
      if (url.pathname.endsWith("/whoami")) return Response.json({ name: "A123456", teams });
      const status = (reason: string, status: number, field?: string) =>
        Response.json(
          {
            kind: "Status",
            reason,
            message: privateText,
            ...(field && { details: { causes: [{ field, reason: "FieldValueInvalid", message: privateText }] } }),
          },
          { status }
        );
      if (mode === "down") throw new TypeError("connection refused");
      if (mode === "slow") await sleep(fake.responseDelay, init?.signal);
      if (appTeam && (mode === "403" || mode === "404")) return Response.json(answer, { status: Number(mode) });
      if (mode === "403") return status("NotServerOwnerTeam", 403);
      if (mode === "receiver-off") return status("UnknownClient", 403);
      if (mode === "404") return status("NotFound", 404);
      if (mode === "unknown") return status("FutureReason", 409);
      if (mode === "redirect") {
        if (init?.redirect === "error") throw new TypeError("redirect refused");
        return Response.json(answer);
      }
      if (mode === "slow-body")
        return new Response(
          new ReadableStream({
            async start(stream) {
              await sleep(fake.responseDelay, init?.signal);
              stream.enqueue(Buffer.from(JSON.stringify(answer)));
              stream.close();
            },
          })
        );
      if (mode === "oversize") {
        const padding = "x".repeat(1 << 20);
        const large = { ...servers[0], spec: { readme: padding } };
        const payload = appTeam
          ? { items: [{ name: `${env}-app`, environment: env, padding }] }
          : url.pathname.endsWith("/mcpservers")
            ? { items: [large] }
            : large;
        return new Response(JSON.stringify(payload), {
          headers: { "content-length": "1" },
        });
      }
      if (appTeam) {
        if (!teams.includes(appTeam)) return status("NotFound", 404);
        return mode === "bad-json" ? new Response("{") : Response.json(answer);
      }
      if (method !== "GET") {
        const sent = new Headers(init?.headers);
        const idemKey = sent.get("Idempotency-Key") && `${method} ${url.pathname} ${sent.get("Idempotency-Key")}`;
        const stored = idemKey ? backend.idem.get(idemKey) : undefined;
        if (sent.get("Idempotency-Replay-Only")) {
          if (mode === "probe-conflict") return status("ProfileChanged", 409);
          if (!stored || mode === "replay-miss") return status("StaleResourceVersion", 409);
          if (stored.hash !== sent.get("Idempotency-Request-Hash")) return status("Conflict", 409, "idempotency-key");
          return Response.json(stored.result, { status: stored.status, headers: { "Idempotency-Replayed": "true" } });
        }
        if (mode === "idempotency") return status("Conflict", 409, "idempotency-key");
        if (mode === "idempotency-400") return status("BadRequest", 400, "idempotency-key");
        if (mode === "idempotency-unmapped") return status("FutureReason", 400, "idempotency-key");
        const { metadata, spec } = JSON.parse(String(init?.body));
        const result = { ...makeServer(env, metadata.name), metadata, spec };
        const index = servers.findIndex((s) => s.metadata.name === metadata.name);
        if (method === "PUT" && metadata.resourceVersion !== servers[index]?.metadata.resourceVersion) {
          const stale = status("StaleResourceVersion", 409);
          if (idemKey) {
            backend.idem.set(idemKey, {
              hash: sent.get("Idempotency-Request-Hash"),
              result: await stale.clone().json(),
              status: 409,
            });
          }
          return stale;
        }
        if (index === -1) servers.push(result);
        else servers[index] = result;
        const code = method === "POST" ? 201 : 200;
        if (idemKey) {
          backend.idem.set(idemKey, {
            hash: sent.get("Idempotency-Request-Hash"),
            result: structuredClone(result),
            status: code,
          });
        }
        if (mode === "lost-write") throw new TypeError("response lost");
        return Response.json(result, { status: code });
      }
      const item = (s: (typeof servers)[number]) =>
        mode === "bad-env" ? { ...s, environment: env === "dev-gcp" ? "prod-gcp" : "dev-gcp" } : s;
      if (url.pathname.endsWith("/mcpservers")) {
        const limit = Number(url.searchParams.get("limit"));
        const cursor = url.searchParams.get("continue");
        const after = cursor ? JSON.parse(Buffer.from(cursor, "base64url").toString()).name : "";
        const remaining = servers.filter((s) => s.metadata.name > after);
        const items = remaining.slice(0, limit).map(item);
        const last = items.at(-1)?.metadata;
        const next =
          last && remaining.length > limit
            ? Buffer.from(JSON.stringify({ ns: last.namespace, name: last.name })).toString("base64url")
            : undefined;
        if (mode === "bad-metadata") return Response.json({ items, metadata: "x" });
        return Response.json({ items, ...(next && { metadata: { continue: next } }) });
      }
      const hit = servers.find((s) => url.pathname.endsWith(`/${s.metadata.namespace}/mcpservers/${s.metadata.name}`));
      return hit ? Response.json(item(hit)) : status("NotFound", 404);
    }),
  };
  return fake;
}
