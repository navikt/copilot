import { redirect } from "next/navigation";
import type { MCPServer } from "@/lib/fleet-control";
import { devApiEnabled, localEnvironment, visibleEnvironments, type Environment } from "./env";
import { FleetV1Error } from "./errors";
import { identity } from "./identity";
import { fleetV1, readTeamApps } from "./service";

export type EnvironmentServer =
  { state: "ok"; server: MCPServer; precondition?: string } | { state: "notFound" } | { state: "unavailable" };

const unavailable = { state: "unavailable" } as const;
const strings = (v: unknown) => v === undefined || (Array.isArray(v) && v.every((x) => typeof x === "string"));
const object = (v: unknown) => v === undefined || (!!v && typeof v === "object" && !Array.isArray(v));

export async function environmentsForCaller() {
  if (localEnvironment() !== "prod-gcp" || !devApiEnabled()) return visibleEnvironments(undefined);
  try {
    return visibleEnvironments((await identity()).sub);
  } catch (error) {
    if (!(error instanceof FleetV1Error) || error.status !== 401) throw error;
    return visibleEnvironments(undefined);
  }
}

/**
 * The team's servers in dev, for the overview when the caller can see both planes.
 * null means dev did not answer; the list is read through the same service as the server page.
 * shortcut: at most 20 pages of 200, then null; the list is not filtered per team upstream.
 */
export async function loadDevServers(team: string): Promise<MCPServer[] | null> {
  const found: MCPServer[] = [];
  let cursor: string | undefined;
  try {
    for (let page = 0; page < 20; page++) {
      const query = new URLSearchParams({ environment: "dev-gcp", limit: "200", ...(cursor && { cursor }) });
      const response = await fleetV1(new Request(`http://fleet.internal/api/fleet/v1/mcpservers?${query}`));
      const body = (await response.json()) as {
        results?: { environment?: string; state?: string; nextCursor?: string }[];
        items?: { data?: { environment?: string; team?: string; name?: string; spec?: object; status?: object } }[];
      };
      const result = body.results?.find((r) => r.environment === "dev-gcp");
      if (body.results?.length !== 1 || result?.state !== "ok") return null;
      for (const { data } of body.items ?? []) {
        if (data?.team !== team) continue;
        if (!data.name || !data.status || !readableSpec(data.spec as Record<string, unknown> | undefined)) return null;
        found.push({
          metadata: { namespace: team, name: data.name },
          spec: data.spec,
          status: data.status,
        } as MCPServer);
      }
      cursor = result.nextCursor;
      if (!cursor) return found;
    }
    return null;
  } catch {
    return null;
  }
}

export function loadEnvironmentApps(env: Environment, team: string) {
  return readTeamApps(env, team).catch(() => null);
}

/** The spec fields the page and the edit form read; a mixed-version controller must not crash the render. */
const text = (v: unknown) => v === undefined || typeof v === "string";
function readableSpec(spec: Record<string, unknown> | undefined) {
  if (!spec) return true;
  const { allowedTools, tools, toolRisk, upstream, registry, readme, dataCategory, rosRef, defaultRisk } = spec;
  return (
    [readme, dataCategory, rosRef, defaultRisk].every(text) &&
    (!object(upstream) ||
      !upstream ||
      (text((upstream as Record<string, unknown>).app) && text((upstream as Record<string, unknown>).url))) &&
    strings(allowedTools) &&
    (tools === undefined ||
      (Array.isArray(tools) && tools.every((t) => object(t) && typeof t?.name === "string" && text(t?.description)))) &&
    object(toolRisk) &&
    object(upstream) &&
    object(registry)
  );
}

/**
 * One environment's view of one server, read through the shared /api/fleet/v1 service.
 * 404 (not there, or not yours) and unavailable stay apart; a malformed answer is unavailable.
 * The section's budget covers sign-in and the call: 2 s for another environment, 10 s for this one.
 */
export async function loadEnvironmentServer(env: Environment, team: string, name: string): Promise<EnvironmentServer> {
  const url = `http://fleet.internal/api/fleet/v1/mcpservers/${team}/${name}?environment=${env}`;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let response: Response;
  try {
    response = await Promise.race([
      fleetV1(new Request(url), { team, name }),
      new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new Error("deadline")), env === localEnvironment() ? 10_000 : 2000);
      }),
    ]);
  } catch {
    return unavailable;
  } finally {
    clearTimeout(timer);
  }
  // A signed-out person logs in again, as on every other /fleet page; it is not an environment outage.
  if (response.status === 401) redirect("/oauth2/login");
  try {
    const body = (await response.json()) as {
      results?: { environment?: string; state?: string }[];
      items?: {
        data?: { environment?: string; spec?: Record<string, unknown>; status?: object; precondition?: string };
      }[];
    };
    const result = body.results?.find((r) => r.environment === env);
    if (body.results?.length !== 1 || !result) return unavailable;
    if (result.state === "notFound") return { state: "notFound" };
    const data = body.items?.[0]?.data;
    if (result.state !== "ok" || body.items?.length !== 1 || !data || data.environment !== env || !data.status) {
      return unavailable;
    }
    const pending = (data.status as { pending?: { spec?: Record<string, unknown> } }).pending?.spec;
    if (!readableSpec(data.spec) || !readableSpec(pending)) return unavailable;
    const server = { metadata: { namespace: team, name }, spec: data.spec, status: data.status } as MCPServer;
    return { state: "ok", server, ...(data.precondition && { precondition: data.precondition }) };
  } catch {
    return unavailable;
  }
}
