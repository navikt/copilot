import { exchangeTokenForAudience } from "@/lib/backend-api";
import {
  API,
  FleetControlError,
  fleetStatusError,
  type MCPServer,
  type RegistryEntry,
  type TeamApp,
} from "@/lib/fleet-control";
import { isName, isSameOrigin } from "@/lib/fleet-names";
import { CLEARABLE_REGISTRY_FIELDS, isRegistryOnly, mergeHeld, newLoopback } from "@/lib/fleet-wizard";
import { BodyTooLarge, MAX_BODY_BYTES, readCapped } from "@/lib/read-capped";
import { issueCursor, issueHandle, openCursor, readHandle, readKeys } from "./codec";
import { readEnvelope, type Answer } from "./envelope";
import { environments, isEnvironment, localEnvironment, targetFor, type Environment } from "./env";
import { FleetV1Error, mapControllerError, unavailable } from "./errors";
import { identity, sha256 } from "./identity";

const kind = "MCPServer";
const collection = `${API}/mcpservers`;
const teamCollection = (team: string) => `${API}/namespaces/${team}/mcpservers`;
const editScope = (env: Environment, team: string, name: string) => ({ env, kind, team, name, op: "edit" });
const jsonObject = (value: unknown): value is Record<string, unknown> =>
  !!value && typeof value === "object" && !Array.isArray(value);
const optionalString = (value: unknown) => value === undefined || typeof value === "string";
const clearable = (value: Record<string, unknown>) =>
  Object.fromEntries(
    Object.entries(value).filter(
      ([k, v]) => !(v === null && (CLEARABLE_REGISTRY_FIELDS as readonly string[]).includes(k))
    )
  );
const registryObject = (raw: unknown) => jsonObject(raw) && registryFields(clearable(raw));
const registryFields = (value: Record<string, unknown>) =>
  ["name", "title", "description", "version", "websiteUrl"].every((key) => optionalString(value[key])) &&
  (value.tags === undefined || (Array.isArray(value.tags) && value.tags.every((tag) => typeof tag === "string"))) &&
  (value.repository === undefined ||
    (jsonObject(value.repository) &&
      optionalString(value.repository.url) &&
      optionalString(value.repository.source))) &&
  (value.remotes === undefined ||
    (Array.isArray(value.remotes) &&
      value.remotes.every(
        (remote) => jsonObject(remote) && typeof remote.url === "string" && optionalString(remote.type)
      )));
const validName = (value: unknown): value is string => typeof value === "string" && isName(value);
const invalidRequest = () => new FleetV1Error(400, "invalid_request");
const notFound = () => new FleetV1Error(404, "not_found");
const writeOutcomeUnknown = () => new FleetV1Error(503, "write_outcome_unknown");
const pageItemBudget = MAX_BODY_BYTES - 8 * 1024;
type Context = Awaited<ReturnType<typeof identity>> & { keys: ReturnType<typeof readKeys>; localUrl: string };

function parseEnvironment(value: unknown): Environment {
  if (!isEnvironment(value) || (value === "prod-gcp" && process.env.NAIS_CLUSTER_NAME === "dev-gcp")) {
    throw new FleetV1Error(400, "invalid_environment");
  }
  return value;
}

type Mutation = {
  method: "POST" | "PUT";
  body: string;
  key: string | null;
  /** Hash of the client's own request, so a retry matches although the rebuilt controller body differs. */
  requestHash?: string;
  /** Answer from a stored key or refuse; never write. */
  replayOnly?: boolean;
};
/** A replay-only probe the controller answered with no stored key: not an answer, and no write was sent. */
class ReplayMiss extends Error {}
type Call = (path: string, write?: Mutation) => Promise<unknown>;
type Caller = Pick<Context, "localUrl" | "sub" | "token">;

async function dispatch<T>(
  ctx: Caller | Promise<Caller>,
  env: Environment,
  write: boolean,
  run: (call: Call) => Promise<T>
) {
  const remoteRead = !write && env === "dev-gcp" && localEnvironment() === "prod-gcp";
  const deadline = new AbortController();
  const { signal } = deadline;
  let sent = false;
  const timer = setTimeout(() => deadline.abort(), remoteRead ? 2000 : 10000);
  try {
    return await Promise.race([
      new Promise<never>((_, reject) => {
        signal.addEventListener("abort", () => reject(sent ? writeOutcomeUnknown() : unavailable()), { once: true });
      }),
      (async () => {
        const { localUrl, sub, token } = await ctx;
        signal.throwIfAborted();
        const { url, audience, unauthenticated } = targetFor(env, localUrl, sub);
        const headers = { Accept: "application/json" } as Record<string, string>;
        if (!unauthenticated) {
          const exchanged = await exchangeTokenForAudience(token, audience, signal);
          if (typeof exchanged !== "string" || !exchanged) throw unavailable();
          headers.Authorization = `Bearer ${exchanged}`;
        }
        return run(async (path, mutation) => {
          signal.throwIfAborted();
          if (mutation && !mutation.replayOnly) sent = true;
          let ok = false;
          try {
            const response = await fetch(`${url}${path}`, {
              method: mutation?.method ?? "GET",
              body: mutation?.body,
              headers: mutation
                ? {
                    ...headers,
                    "Content-Type": "application/json",
                    ...(mutation.key !== null && { "Idempotency-Key": mutation.key }),
                    ...(mutation.key !== null &&
                      mutation.requestHash && { "Idempotency-Request-Hash": mutation.requestHash }),
                    ...(mutation.key !== null && mutation.replayOnly && { "Idempotency-Replay-Only": "true" }),
                  }
                : headers,
              cache: "no-store",
              redirect: "error",
              signal,
            });
            ok = response.ok;
            if (
              mutation?.replayOnly &&
              response.status === 409 &&
              response.headers.get("Idempotency-Replayed") !== "true"
            ) {
              void response.body?.cancel().catch(() => {});
              throw new ReplayMiss();
            }
            if (!mutation && (response.status === 403 || response.status === 404)) {
              void response.body?.cancel().catch(() => {});
              throw response.status === 404 ? notFound() : unavailable();
            }
            const text = await readCapped(response);
            let data: unknown;
            try {
              data = JSON.parse(text);
            } catch (error) {
              if (response.ok) throw error;
            }
            if (!response.ok) throw fleetStatusError(response.status, data);
            return data;
          } catch (error) {
            if (error instanceof ReplayMiss) throw error;
            if (error instanceof BodyTooLarge) {
              if (ok && mutation) throw writeOutcomeUnknown();
              // The controller cuts list pages at item boundaries, but sends an oversized item alone.
              if (ok && !mutation && path !== `${API}/whoami`) throw new FleetV1Error(503, "item_too_large");
              throw unavailable();
            }
            if (error instanceof FleetControlError) {
              const mapped = mapControllerError(error);
              throw !mutation && mapped.code === "not_found" ? unavailable() : mapped;
            }
            if (error instanceof FleetV1Error) throw error;
            throw mutation && !mutation.replayOnly ? writeOutcomeUnknown() : unavailable();
          }
        });
      })(),
    ]);
  } finally {
    clearTimeout(timer);
    deadline.abort();
  }
}

function server(value: unknown, env: Environment, expected?: { team: string; name: string }, invalid = unavailable) {
  if (
    !jsonObject(value) ||
    ("environment" in value && value.environment !== env) ||
    ("kind" in value && value.kind !== kind) ||
    !jsonObject(value.metadata) ||
    !validName(value.metadata.namespace) ||
    !validName(value.metadata.name) ||
    !jsonObject(value.status) ||
    (value.status.conditions !== undefined &&
      (!Array.isArray(value.status.conditions) || !value.status.conditions.every(jsonObject))) ||
    (value.status.pending !== undefined && !jsonObject(value.status.pending)) ||
    (value.status.pending !== undefined &&
      value.status.pending.spec !== undefined &&
      !jsonObject(value.status.pending.spec)) ||
    (value.status.route !== undefined && !jsonObject(value.status.route)) ||
    (jsonObject(value.status.route) &&
      value.status.route.path !== undefined &&
      typeof value.status.route.path !== "string") ||
    (value.status.publishedGeneration !== undefined && !Number.isFinite(value.status.publishedGeneration)) ||
    (value.spec !== undefined && !jsonObject(value.spec)) ||
    (jsonObject(value.spec) && value.spec.registry !== undefined && !registryObject(value.spec.registry)) ||
    (jsonObject(value.status.pending) &&
      jsonObject(value.status.pending.spec) &&
      value.status.pending.spec.registry !== undefined &&
      !registryObject(value.status.pending.spec.registry)) ||
    (expected && (expected.team !== value.metadata.namespace || expected.name !== value.metadata.name))
  ) {
    throw invalid();
  }
  return value as MCPServer;
}

async function ownerTeams(ctx: Context, call: Call, servers: MCPServer[]) {
  if (!ctx.keys || !servers.some((s) => editableSpec(s) && s.metadata.resourceVersion)) return [];
  try {
    const me = await call(`${API}/whoami`);
    return jsonObject(me) && Array.isArray(me.teams) ? me.teams.filter(validName) : [];
  } catch {
    return [];
  }
}

const editableSpec = (s: MCPServer) => s.status.pending?.spec ?? s.spec;

function view(ctx: Context, environment: Environment, s: MCPServer, teams: string[]) {
  const { namespace: team, name, resourceVersion } = s.metadata;
  // Platform readers may also see drafts. Only the target controller's owner team can get a handle.
  const precondition =
    teams.includes(team) && jsonObject(editableSpec(s)) && typeof resourceVersion === "string" && resourceVersion
      ? issueHandle(ctx.keys, editScope(environment, team, name), ctx.sub, resourceVersion)
      : undefined;
  return {
    environment,
    data: { environment, team, name, spec: s.spec ?? {}, status: s.status, ...(precondition && { precondition }) },
  };
}

async function read(request: Request, ctx: Context, resource?: { team: string; name: string }) {
  const params = new URL(request.url).searchParams;
  const explicit = params.get("environment");
  const selected = explicit === null ? environments : [parseEnvironment(explicit)];
  const allowed = resource ? ["environment"] : ["environment", "limit", "cursor"];
  for (const key of params.keys()) {
    if (!allowed.includes(key) || params.getAll(key).length !== 1) throw invalidRequest();
  }
  if (resource && (!validName(resource.team) || !validName(resource.name))) throw notFound();
  const rawLimit = params.get("limit") ?? "50";
  if (!/^\d+$/.test(rawLimit) || Number(rawLimit) < 1) throw invalidRequest();
  const limit = Math.min(Number(rawLimit), 200);
  const query = sha256(`limit=${limit}`);
  const cursor = params.get("cursor");
  if (cursor !== null && explicit === null) throw new FleetV1Error(400, "invalid_cursor");
  const after = cursor === null ? undefined : openCursor(ctx.keys, cursor, selected[0], kind, query, ctx.sub);

  const answers = await Promise.all(
    selected.map(async (environment): Promise<Answer<ReturnType<typeof view>["data"]>> => {
      try {
        return await dispatch(ctx, environment, false, async (call) => {
          if (resource) {
            const s = server(await call(`${teamCollection(resource.team)}/${resource.name}`), environment, resource);
            const item = view(ctx, environment, s, await ownerTeams(ctx, call, [s]));
            const answer = { environment, state: "ok" as const, items: [item] };
            if (Buffer.byteLength(JSON.stringify(readEnvelope([answer], true).body)) > MAX_BODY_BYTES) {
              throw new FleetV1Error(503, "item_too_large");
            }
            return answer;
          }
          const params = new URLSearchParams({ limit: String(limit) });
          if (after) params.set("cursor", after);
          const page = await call(`${collection}?${params}`);
          if (
            !jsonObject(page) ||
            !Array.isArray(page.items) ||
            ("environment" in page && page.environment !== environment)
          )
            throw unavailable();
          const servers = page.items.map((item) => server(item, environment));
          const teams = await ownerTeams(ctx, call, servers.slice(0, limit));
          if (page.metadata !== undefined && !jsonObject(page.metadata)) throw unavailable();
          const continuation = jsonObject(page.metadata) ? page.metadata.continue : undefined;
          if (continuation !== undefined && typeof continuation !== "string") throw unavailable();
          let next = continuation;
          const items = [];
          let bytes = 0;
          for (const s of servers) {
            const item = view(ctx, environment, s, teams);
            const size = Buffer.byteLength(JSON.stringify(item)) + (items.length ? 1 : 0);
            const last = items.at(-1)?.data;
            if (last && (items.length === limit || bytes + size > pageItemBudget)) {
              // Use the controller's position when the public page fills before its page does.
              next = Buffer.from(JSON.stringify({ ns: last.team, name: last.name })).toString("base64url");
              break;
            }
            bytes += size;
            items.push(item);
          }
          if (next && (next === after || !items.length)) throw unavailable();
          const nextCursor = next ? issueCursor(ctx.keys, environment, kind, query, ctx.sub, next) : undefined;
          if (next && !nextCursor) throw unavailable();
          // A controller-supplied continuation can exceed the space reserved for the sealed cursor.
          const result = { environment, state: "ok" as const, ...(nextCursor && { nextCursor }) };
          const envelope = readEnvelope([result], false).body;
          if (bytes + Buffer.byteLength(JSON.stringify(envelope)) > MAX_BODY_BYTES) {
            if (items.length === 1) throw new FleetV1Error(503, "item_too_large");
            throw unavailable();
          }
          return { ...result, items };
        });
      } catch (error) {
        if (error instanceof FleetV1Error && error.code === "not_found") return { environment, state: "notFound" };
        return {
          environment,
          state: "unavailable",
          error: { code: error instanceof FleetV1Error ? error.code : unavailable().code },
        };
      }
    })
  );
  return readEnvelope(answers, !!resource);
}

/** JSON with sorted keys, so the order of the client's properties does not change the request hash. */
function canonical(value: unknown): string {
  if (Array.isArray(value)) return `[${value.map((v) => canonical(v ?? null)).join(",")}]`;
  if (jsonObject(value))
    return `{${Object.keys(value)
      .sort()
      .filter((k) => value[k] !== undefined)
      .map((k) => `${JSON.stringify(k)}:${canonical(value[k])}`)
      .join(",")}}`;
  return JSON.stringify(value) ?? "null";
}

async function write(request: Request, ctx: Context, resource?: { team: string; name: string }) {
  if (!isSameOrigin(request.headers)) throw new FleetV1Error(403, "forbidden");
  const key = request.headers.get("Idempotency-Key");
  if (key !== null && !/^[A-Za-z0-9._~-]{1,128}$/.test(key)) throw invalidRequest();
  let body: unknown;
  try {
    body = JSON.parse(await readCapped(request));
  } catch (error) {
    if (error instanceof BodyTooLarge) throw new FleetV1Error(413, "request_too_large");
    throw invalidRequest();
  }
  if (!jsonObject(body)) throw invalidRequest();
  const env = parseEnvironment(body.environment);
  const { team, name } = resource ?? body;
  if (!validName(team) || !validName(name)) throw invalidRequest();
  if (resource && (("team" in body && body.team !== team) || ("name" in body && body.name !== name)))
    throw invalidRequest();
  if (
    !jsonObject(body.spec) ||
    (body.spec.registry !== undefined && body.spec.registry !== null && !registryObject(body.spec.registry))
  ) {
    throw new FleetV1Error(422, "invalid_spec");
  }
  const spec = body.spec as NonNullable<MCPServer["spec"]>;
  if (resource && !ctx.keys) throw unavailable();
  const handle = resource ? readHandle(ctx.keys, body.precondition, editScope(env, team, name), ctx.sub) : undefined;
  const rev = handle?.rev;
  const stale = () => new FleetV1Error(409, "stale_precondition");
  if (handle?.expired() && key === null) throw stale();
  const path = resource ? `${teamCollection(team)}/${name}` : teamCollection(team);
  const finish = (s: MCPServer) => {
    // A successful write has already passed this controller's owner check.
    const envelope = readEnvelope([{ environment: env, state: "ok", items: [view(ctx, env, s, [team])] }], true);
    if (Buffer.byteLength(JSON.stringify(envelope.body)) > MAX_BODY_BYTES) throw writeOutcomeUnknown();
    return { ...envelope, status: resource ? 200 : 201 };
  };
  // Hashed before the spec is merged with held state, so the same client request gives the same hash.
  const requestHash = key !== null && resource ? sha256(canonical([env, team, name, rev, spec])) : undefined;
  return dispatch(ctx, env, true, async (call) => {
    if (requestHash) {
      // A stored answer for this exact key comes before any state-dependent work, with a live handle too.
      // A miss continues; a stored answer, a stored failure (409 included) or a 400 key mismatch is final.
      try {
        return finish(
          server(
            await call(path, { method: "PUT", key, body: "{}", requestHash, replayOnly: true }),
            env,
            { team, name },
            writeOutcomeUnknown
          )
        );
      } catch (error) {
        if (!(error instanceof ReplayMiss)) throw error;
      }
    }
    // An expired handle never authorises a write, however long the reads before it took.
    if (handle?.expired()) throw stale();
    const metadata: Partial<MCPServer["metadata"]> = { namespace: team, name };
    let held: RegistryEntry | undefined;
    if (resource) {
      const current = server(await call(path), env, { team, name });
      const { labels, annotations } = current.metadata;
      Object.assign(metadata, { resourceVersion: rev, labels, annotations });
      const heldSpec = editableSpec(current);
      held = heldSpec?.registry;
      // null removes the entry; a null field clears it (#3535 queue A, gap 2).
      const submitted = spec.registry as Record<string, unknown> | null | undefined;
      spec.registry =
        submitted === null
          ? undefined
          : submitted && held
            ? (clearable(mergeHeld(held, { ...held, ...submitted }, isRegistryOnly(heldSpec))) as RegistryEntry)
            : submitted
              ? (clearable(submitted) as RegistryEntry)
              : held;
    } else if (spec.registry !== undefined) {
      // POST: nothing is held, so null means no entry and a null field means no field.
      spec.registry =
        spec.registry === null ? undefined : (clearable(spec.registry as Record<string, unknown>) as RegistryEntry);
    }
    if (!(Array.isArray(spec.tools) && spec.tools.length) && newLoopback(spec.registry, held)) {
      throw new FleetV1Error(422, "invalid_spec", [{ field: "spec.registry.remotes", code: "invalid_spec" }]);
    }
    const body = JSON.stringify({ apiVersion: "fleet.nav.no/v1alpha1", kind, metadata, spec });
    if (Buffer.byteLength(body) > MAX_BODY_BYTES) throw new FleetV1Error(413, "request_too_large");
    if (handle?.expired()) throw stale();
    return finish(
      server(
        await call(path, { method: resource ? "PUT" : "POST", key, body, requestHash }),
        env,
        { team, name },
        writeOutcomeUnknown
      )
    );
  });
}

export async function readTeamApps(environment: Environment, team: string): Promise<TeamApp[]> {
  const localUrl = process.env.FLEET_CONTROL_URL;
  if (!localUrl || !validName(team)) throw unavailable();
  const caller = identity().then((principal) => ({ ...principal, localUrl }));
  return dispatch(caller, environment, false, async (call) => {
    const list = await call(`${API}/namespaces/${team}/apps`);
    if (!jsonObject(list) || !Array.isArray(list.items)) throw unavailable();
    return list.items.map((item: unknown) => {
      if (!jsonObject(item) || !validName(item.name) || !validName(item.environment)) throw unavailable();
      return { name: item.name, environment: item.environment };
    });
  });
}

export async function fleetV1(request: Request, resource?: { team: string; name: string }) {
  const localUrl = process.env.FLEET_CONTROL_URL;
  const headers = { "Cache-Control": "no-store" };
  try {
    if (!localUrl) throw notFound();
    const ctx = { ...(await identity()), keys: readKeys(), localUrl };
    const { method } = request;
    // Next.js serves HEAD through the GET handler; HEAD must read, never write.
    if (method !== "GET" && method !== "HEAD" && method !== (resource ? "PUT" : "POST")) throw invalidRequest();
    const result = await (method === "GET" || method === "HEAD"
      ? read(request, ctx, resource)
      : write(request, ctx, resource));
    return Response.json(result.body, { status: result.status, headers });
  } catch (error) {
    const problem = error instanceof FleetV1Error ? error : unavailable();
    return Response.json({ error: problem.body }, { status: problem.status, headers });
  }
}
