import type { MCPServer } from "@/lib/fleet-control";
import { fleetV1 } from "./service";
import type { Environment } from "./env";

export type EnvironmentServer =
  { state: "ok"; server: MCPServer; precondition?: string } | { state: "notFound" } | { state: "unavailable" };

const unavailable = { state: "unavailable" } as const;

/**
 * One environment's view of one server, read through the shared /api/fleet/v1 service.
 * 404 (not there, or not yours) and unavailable stay apart; a malformed answer is unavailable.
 */
export async function loadEnvironmentServer(env: Environment, team: string, name: string): Promise<EnvironmentServer> {
  try {
    const url = `http://fleet.internal/api/fleet/v1/mcpservers/${team}/${name}?environment=${env}`;
    const body = (await (await fleetV1(new Request(url), { team, name })).json()) as {
      results?: { environment?: string; state?: string }[];
      items?: {
        environment?: string;
        data?: { environment?: string; spec?: object; status?: object; precondition?: string };
      }[];
    };
    const result = body.results?.find((r) => r.environment === env);
    if (body.results?.length !== 1 || !result) return unavailable;
    if (result.state === "notFound") return { state: "notFound" };
    const data = body.items?.[0]?.data;
    if (result.state !== "ok" || body.items?.length !== 1 || !data || data.environment !== env || !data.status) {
      return unavailable;
    }
    const server = { metadata: { namespace: team, name }, spec: data.spec, status: data.status } as MCPServer;
    return { state: "ok", server, ...(data.precondition && { precondition: data.precondition }) };
  } catch {
    return unavailable;
  }
}
