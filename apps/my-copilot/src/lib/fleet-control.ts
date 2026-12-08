/**
 * Read client for fleet-control's admin API (apps/fleet-control, #2736). Every
 * call carries the person's OBO token, and fleet-control decides per team what
 * the person sees. The /fleet pages exist only where FLEET_CONTROL_URL is set.
 */
import { notFound, redirect } from "next/navigation";
import { exchangeTokenForAudience, isLocalDev } from "@/lib/backend-api";
import { getUserToken } from "@/lib/auth";
import { isName } from "@/lib/fleet-names";
import { FLEET_TARGETS, isEnvironment } from "@/lib/fleet-v1/env";
import { decodeAgentProfile, decodeList, decodeMCPServer } from "@/lib/fleet/decode";
import { BodyTooLarge, readCapped } from "@/lib/read-capped";

export type Me = { name: string; teams: string[] };

// v1alpha1 shapes (fleet-control apis*.go). Empty fields are left out, and
// enum-like strings stay string so an unknown value never breaks the page.
type Metadata = {
  name: string;
  namespace: string;
  resourceVersion?: string;
  generation?: number;
  labels?: Record<string, string>;
  annotations?: Record<string, string>;
};
export type Condition = { type: string; status: string; reason: string; message?: string; lastTransitionTime?: string };
// name is the NAVident; displayName is the person's name, absent on older rows.
type Actor = { kind?: string; name: string; displayName?: string };
export type ServerRef = { group: string; kind: string; namespace: string; name: string };

export type MCPServerSpec = {
  dataCategory?: string;
  upstream?: { app: string; url: string };
  allowedTools?: string[];
  // Markdown from the owner team. Untrusted: render without raw HTML (ServerReadme).
  readme?: string;
  tools?: { name: string; description?: string }[];
  // read, propose or write; a tool without a level is write (#2968).
  defaultRisk?: string;
  toolRisk?: Record<string, string>;
  rosRef?: string;
  registry?: RegistryEntry;
};

/** The registry entry's fields the form edits; fleet-control keeps the rest (version, status, ...). */
export type RegistryEntry = {
  name?: string;
  title?: string;
  description?: string;
  version?: string;
  websiteUrl?: string;
  repository?: { url?: string; source?: string };
  tags?: string[];
  remotes?: { type?: string; url?: string }[];
};

export type MCPServer = {
  metadata: Metadata;
  spec?: MCPServerSpec;
  status: {
    publishedGeneration?: number;
    route?: { path: string };
    submittedBy?: Actor;
    approvedBy?: Actor;
    approvedAt?: string;
    // spec and contentHash are for the owner team only; approval sends contentHash back.
    pending?: {
      generation: number;
      contentHash?: string;
      spec?: MCPServerSpec;
      submittedBy?: Actor;
      // After this the version can no longer be approved (#2731).
      expiresAt?: string;
    };
    conditions?: Condition[];
  };
};

export type Generation = { spec?: MCPServerSpec; submitted: boolean; approved: boolean; imported: boolean } | null;

export type AgentProfileSpec = {
  identity: { app: string; cluster: string };
  mode: string;
  grants?: { serverRef: ServerRef; allowedTools: string[]; maxRisk: string }[];
  quota: { maxInFlight: number; requestsPerMinute: number; dailyCallsPerUser: number; dailyCalls: number };
  dpia?: { owner: string; reference: string };
};

export type AgentProfile = {
  metadata: Metadata;
  spec: AgentProfileSpec;
  status: {
    expiresAt?: string;
    // The pending draft has no person as submitter, so nobody can approve it.
    needsResubmit?: boolean;
    // spec here is for the owner team only; status.grants describe this generation.
    // contentHash is the whole generation's hash that team approval sends back (#3583).
    pending?: { generation: number; spec?: AgentProfileSpec; contentHash?: string; submittedBy?: Actor };
    grants?: {
      serverRef: ServerRef;
      granted: boolean;
      grantedBy?: Actor;
      grantedAt?: string;
      reason?: string;
      // The hash «gi tilgang» sends back for this grant.
      contentHash?: string;
    }[];
    // Another member of the profile's team who approved it (#3583); owner team only.
    teamApprovedBy?: Actor;
    teamApprovedAt?: string;
    conditions?: Condition[];
  };
};

/** A Nais application from the Console API, via fleet-control. */
export type TeamApp = { name: string; environment: string };

export type List<T> = { items: T[]; metadata?: { continue?: string } };

/** A published MCP server as every team may see it (fleet-control CatalogEntry): no upstream, readme or actors. */
export type CatalogEntry = {
  metadata: Metadata;
  spec: Pick<MCPServerSpec, "dataCategory" | "allowedTools" | "registry" | "tools">;
  status: {
    publishedGeneration: number;
    route?: { path: string };
    approvedAt?: string;
    /** Live agent profiles with access, by name only. Only on the single entry. */
    consumers?: { namespace: string; name: string }[];
  };
};

export type AuditEvent = {
  at: string;
  actor: Actor;
  action: string;
  generation?: number;
  /** Per action: rolled_back has from and reason, revoked has reason. */
  detail?: { from?: number; reason?: string };
};

/** An active job kill switch. scope is "global" or "team:<name>"; no row means off. */
export type KillSwitch = { scope: string; reason: string; setBy: string; setAt: string; setByOperator: boolean };

const SCOPE = /^(global|team:[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)$/;

/** Checks the list's shape: anything else is unavailable, never an empty list that reads as «off». */
export function killSwitchList(data: unknown): List<KillSwitch> {
  const d = data as { kind?: unknown; items?: unknown } | null;
  const ok =
    d?.kind === "KillSwitchList" &&
    Array.isArray(d.items) &&
    d.items.every(
      (i: Partial<KillSwitch> | null) =>
        typeof i?.scope === "string" &&
        SCOPE.test(i.scope) &&
        typeof i.reason === "string" &&
        typeof i.setBy === "string" &&
        typeof i.setAt === "string" &&
        typeof i.setByOperator === "boolean"
    );
  if (!ok) throw new FleetControlError(502);
  return { items: d.items as KillSwitch[] };
}

/** Which teams' jobs a fleet-runtime client may claim (fleet-control runtimebinding.go, #3603). phase: proposed, approved or revoked. */
export type RuntimeBinding = {
  metadata: { name: string; generation: number; creationTimestamp?: string };
  spec: { clientID: string; teams: string[] };
  status: { phase: string; proposedBy: Actor; decidedBy?: Actor; decidedAt?: string };
};

/** What a page shows instead of data: no access, or fleet-control is unavailable. */
export type FleetProblem = "forbidden" | "conflict" | "unavailable";

export class FleetControlError extends Error {
  /** reason from fleet-control's metav1.Status body, when it sent one. */
  constructor(
    public readonly status: number,
    public readonly reason?: string,
    public readonly detail?: string,
    /** details.causes[].field from the Status body, for per-field messages. */
    public readonly fields: string[] = []
  ) {
    super(`fleet-control error (${status}${reason ? ` ${reason}` : ""})`);
    this.name = "FleetControlError";
  }
}

// Prod-only read-only diagnostic against dev fleet-control (#3321). Hardcoded so prod tokens never leave for dev.
const DEV_PROBE = {
  cluster: "prod-gcp",
  url: FLEET_TARGETS["dev-gcp"].remoteUrl,
  audience: FLEET_TARGETS["dev-gcp"].audience,
  path: "/apis/fleet.nav.no/v1alpha1/whoami",
} as const;
const DEV_PROBE_MAX_BYTES = 16 * 1024;
const DEV_PROBE_TIMEOUT_MS = 2000;
const NAV_IDENT = /^[A-Z][0-9]{6}$/;

export function fleetTarget(environment: string | undefined) {
  if (!isEnvironment(environment)) throw new FleetControlError(503);
  const { url, audience } = FLEET_TARGETS[environment];
  return { url, audience };
}

type DevWhoamiResult =
  { state: "ok"; status: number; ident: string; teams: number } | { state: "unavailable"; status?: number };

async function runFleetDevWhoami(signal: AbortSignal): Promise<DevWhoamiResult> {
  let obo: string;
  try {
    const token = await getUserToken();
    if (!token) return { state: "unavailable", status: 401 };
    obo = await exchangeTokenForAudience(token, DEV_PROBE.audience);
  } catch {
    return { state: "unavailable" };
  }
  // A late exchange must not start the dev call after the deadline has passed.
  if (signal.aborted) return { state: "unavailable" };
  try {
    const res = await fetch(`${DEV_PROBE.url}${DEV_PROBE.path}`, {
      method: "GET",
      headers: { Accept: "application/json", Authorization: `Bearer ${obo}` },
      cache: "no-store",
      redirect: "error",
      signal,
    });
    if (!res.ok) {
      void res.body?.cancel().catch(() => {});
      return { state: "unavailable", status: res.status };
    }
    const data: unknown = JSON.parse(await readCapped(res, DEV_PROBE_MAX_BYTES));
    if (!data || typeof data !== "object" || Array.isArray(data)) return { state: "unavailable" };
    const { name, teams } = data as { name?: unknown; teams?: unknown };
    if (typeof name !== "string" || !NAV_IDENT.test(name)) return { state: "unavailable" };
    if (!Array.isArray(teams) || !teams.every((t) => typeof t === "string")) return { state: "unavailable" };
    return { state: "ok", status: res.status, ident: name, teams: teams.length };
  } catch {
    return { state: "unavailable" };
  }
}

export async function fleetDevWhoami(): Promise<DevWhoamiResult> {
  if (process.env.NAIS_CLUSTER_NAME !== DEV_PROBE.cluster || process.env.FLEET_DEV_PROBE !== "true") {
    return { state: "unavailable" };
  }
  // One deadline for the exchange, the call and the body.
  const deadline = new AbortController();
  const timer = setTimeout(() => deadline.abort(), DEV_PROBE_TIMEOUT_MS);
  try {
    return await Promise.race([
      runFleetDevWhoami(deadline.signal),
      new Promise<DevWhoamiResult>((resolve) => {
        deadline.signal.addEventListener("abort", () => resolve({ state: "unavailable" }), { once: true });
      }),
    ]);
  } finally {
    clearTimeout(timer);
    deadline.abort();
  }
}

/** The pages are 404 unless FLEET_CONTROL_URL is set. */
export function requireFleet(): string {
  const url = process.env.FLEET_CONTROL_URL;
  if (!url) notFound();
  return url;
}

export async function fleetGet<T>(
  path: string,
  method = "GET",
  body?: unknown,
  decode?: (value: unknown) => T | null
): Promise<T> {
  let url = requireFleet();
  const headers: Record<string, string> = { Accept: "application/json" };
  if (body !== undefined) headers["Content-Type"] = "application/json";
  if (!isLocalDev()) {
    const target = fleetTarget(process.env.NAIS_CLUSTER_NAME);
    if (url !== target.url) throw new FleetControlError(503);
    url = target.url;
    const token = await getUserToken();
    if (!token) throw new FleetControlError(401);
    headers.Authorization = `Bearer ${await exchangeTokenForAudience(token, target.audience)}`;
  }
  const controller = new AbortController();
  const timeoutId = setTimeout(() => controller.abort(), 10000);
  let res: Response | undefined;
  let data: unknown = null;
  try {
    res = await fetch(`${url}${path}`, {
      method,
      headers,
      cache: "no-store",
      redirect: "error",
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: controller.signal,
    });
    data = JSON.parse(await readCapped(res));
  } catch (err) {
    if (controller.signal.aborted || (err instanceof Error && err.name === "AbortError")) {
      throw new Error("fleet-control timed out");
    }
    if (err instanceof BodyTooLarge) throw new FleetControlError(502);
    if (!res || res.ok || err instanceof FleetControlError) throw err;
  } finally {
    clearTimeout(timeoutId);
  }
  if (!res.ok) throw fleetStatusError(res.status, data);
  if (!decode) return data as T; // shortcut: resources without a decoder are trusted, add one in fleet/decode.ts when a page reads more
  const decoded = decode(data);
  if (decoded === null) throw new FleetControlError(502);
  return decoded;
}

export function fleetStatusError(status: number, data: unknown): FleetControlError {
  const st = data as {
    kind?: string;
    reason?: unknown;
    message?: unknown;
    details?: { causes?: unknown };
  } | null;
  const isStatus = st?.kind === "Status";
  const reason = isStatus && typeof st.reason === "string" ? st.reason : undefined;
  const detail = isStatus && typeof st.message === "string" ? st.message.slice(0, 300) : undefined;
  const causes = isStatus && Array.isArray(st.details?.causes) ? (st.details.causes as unknown[]) : [];
  const fields = causes.flatMap((c) =>
    c && typeof c === "object" && typeof (c as { field?: unknown }).field === "string"
      ? [(c as { field: string }).field]
      : []
  );
  return new FleetControlError(status, reason, detail, fields);
}

/**
 * Turns a failed call into what the page does: 401 logs in again, 404 is
 * «Fant ikke siden», 403, 409 (a stale resourceVersion) and everything else
 * (503, timeouts) become an Alert. Only the status code decides.
 */
export function fleetProblem(err: unknown): FleetProblem {
  const fce = err instanceof FleetControlError ? err : null;
  const status = fce?.status ?? 0;
  if (status === 401) redirect("/oauth2/login");
  if (status === 404) notFound();
  if (status === 403) return "forbidden";
  return status === 409 ? "conflict" : "unavailable";
}

/** Runs the calls and returns their data, or the problem that stops the page. */
export async function fleetLoad<T>(load: () => Promise<T>): Promise<{ data: T } | { problem: FleetProblem }> {
  try {
    return { data: await load() };
  } catch (err) {
    return { problem: fleetProblem(err) };
  }
}

const seg = (s: string) => {
  if (!isName(s)) throw new FleetControlError(404);
  return s;
};
export const API = "/apis/fleet.nav.no/v1alpha1";
const ns = (namespace: string) => `${API}/namespaces/${seg(namespace)}`;

// fleet-control pages MCP server lists (50 by default); follow metadata.continue so no page is silently dropped.
async function fleetServerList(path: string): Promise<List<MCPServer>> {
  const items: MCPServer[] = [];
  const seen = new Set<string>();
  let cursor = "";
  for (;;) {
    const query = cursor ? `${path.includes("?") ? "&" : "?"}cursor=${encodeURIComponent(cursor)}` : "";
    const list = await fleetGet(`${path}${query}`, "GET", undefined, serverList);
    items.push(...list.items);
    cursor = list.metadata?.continue ?? "";
    if (!cursor) return { items };
    if (seen.has(cursor)) throw new FleetControlError(503); // a backend that repeats a cursor would loop forever
    seen.add(cursor);
  }
}

const serverList = decodeList(decodeMCPServer);
const agentList = decodeList(decodeAgentProfile);

// Only /apis: the old /admin/v1 routes are never a fallback (#2748).
export const fleetApi = {
  whoami: () => fleetGet<Me>(`${API}/whoami`),
  apps: (namespace: string) => fleetGet<List<TeamApp>>(`${ns(namespace)}/apps`),
  // The caller's teams' servers; for the platform team also every namespace with a pending version (#3071).
  myServers: () => fleetServerList(`${API}/mcpservers`),
  // Platform team only: every namespace's servers, not just its own (#3289).
  allServers: () => fleetServerList(`${API}/mcpservers?all=true`),
  servers: (namespace: string) => fleetServerList(`${ns(namespace)}/mcpservers`),
  server: (namespace: string, name: string) =>
    fleetGet(`${ns(namespace)}/mcpservers/${seg(name)}`, "GET", undefined, decodeMCPServer),
  serverGeneration: (namespace: string, name: string, n: number) =>
    // No decoder: fleet-control has no golden for a generation snapshot yet.
    fleetGet<MCPServer>(`${ns(namespace)}/mcpservers/${seg(name)}/generations/${n}`),
  catalog: () => fleetGet<List<CatalogEntry>>(`${API}/mcpservercatalogentries`),
  catalogEntry: (namespace: string, name: string) =>
    fleetGet<CatalogEntry>(`${ns(namespace)}/mcpservercatalogentries/${seg(name)}`),
  agents: (namespace: string) => fleetGet(`${ns(namespace)}/agentprofiles`, "GET", undefined, agentList),
  agent: (namespace: string, name: string) =>
    fleetGet(`${ns(namespace)}/agentprofiles/${seg(name)}`, "GET", undefined, decodeAgentProfile),
  pending: () => fleetGet(`${API}/agentprofiles?awaitingApprovalBy=me`, "GET", undefined, agentList),
  history: (kind: "mcpservers" | "agentprofiles", namespace: string, name: string) =>
    fleetGet<List<AuditEvent>>(`${ns(namespace)}/${kind}/${seg(name)}/history`),
  createServer: (namespace: string, name: string, spec: MCPServerSpec) =>
    fleetGet<MCPServer>(`${ns(namespace)}/mcpservers`, "POST", {
      apiVersion: "fleet.nav.no/v1alpha1",
      kind: "MCPServer",
      metadata: { namespace: seg(namespace), name: seg(name) },
      spec,
    }),
  approveServer: (namespace: string, name: string, generation: number, contentHash: string) =>
    fleetGet<MCPServer>(`${ns(namespace)}/mcpservers/${seg(name)}/approval`, "POST", { generation, contentHash }),
  // generation: the published one the user saw; fleet-control answers 409 if it has changed since.
  revokeServer: (namespace: string, name: string, reason: string, block: boolean, generation?: number) =>
    fleetGet<MCPServer>(`${ns(namespace)}/mcpservers/${seg(name)}/revocation`, "POST", { reason, block, generation }),
  // Owner team only; fleet-control decides whether toGeneration may be used again (#3071).
  rollbackServer: (namespace: string, name: string, fromGeneration: number, toGeneration: number, reason: string) =>
    fleetGet<MCPServer>(`${ns(namespace)}/mcpservers/${seg(name)}/rollback`, "POST", {
      fromGeneration,
      toGeneration,
      reason,
    }),
  // A new generation; it waits for a second person like the first one did.
  updateServer: (
    namespace: string,
    name: string,
    resourceVersion: string,
    spec: MCPServerSpec,
    { labels, annotations }: Pick<Metadata, "labels" | "annotations">
  ) =>
    fleetGet<MCPServer>(`${ns(namespace)}/mcpservers/${seg(name)}`, "PUT", {
      apiVersion: "fleet.nav.no/v1alpha1",
      kind: "MCPServer",
      metadata: { namespace: seg(namespace), name: seg(name), resourceVersion, labels, annotations },
      spec,
    }),
  grantAccess: (namespace: string, name: string, generation: number, serverRef: ServerRef, contentHash: string) =>
    fleetGet<AgentProfile>(`${ns(namespace)}/agentprofiles/${seg(name)}/approval`, "POST", {
      generation,
      serverRef: { ...serverRef, namespace: seg(serverRef.namespace), name: seg(serverRef.name) },
      contentHash,
    }),
  /** Team approval (#3583): no serverRef, the generation and hash the approver saw. */
  approveProfile: (namespace: string, name: string, generation: number, contentHash: string) =>
    fleetGet<AgentProfile>(`${ns(namespace)}/agentprofiles/${seg(name)}/approval`, "POST", { generation, contentHash }),
  /** The operator group's whole view of a profile that waits for app approval (#3674); 403 outside the group, 404 when nothing waits. */
  appApproval: (namespace: string, name: string) =>
    fleetGet(`${ns(namespace)}/agentprofiles/${seg(name)}/appapproval`, "GET", undefined, decodeAgentProfile),
  approveApp: (namespace: string, name: string, generation: number, contentHash: string) =>
    fleetGet<AgentProfile>(`${ns(namespace)}/agentprofiles/${seg(name)}/appapproval`, "POST", {
      generation,
      contentHash,
    }),
  /** The operator group only (groups claim in the token, no Console lookup). */
  killSwitches: () => fleetGet<unknown>(`${API}/killswitches`).then(killSwitchList),
  runtimeBindings: () => fleetGet<List<RuntimeBinding>>(`${API}/runtimebindings`),
  /** The client id is the name, as for the bindings fleet-control seeds from the manifest. */
  proposeRuntimeBinding: (clientID: string, teams: string[]) =>
    fleetGet<RuntimeBinding>(`${API}/runtimebindings`, "POST", {
      apiVersion: "fleet.nav.no/v1alpha1",
      kind: "RuntimeBinding",
      metadata: { name: seg(clientID) },
      spec: { clientID, teams },
    }),
  /** generation: the one the approver saw; fleet-control answers 409 GenerationNotPending if it has changed. */
  approveRuntimeBinding: (name: string, generation: number) =>
    fleetGet<RuntimeBinding>(`${API}/runtimebindings/${seg(name)}/approval`, "POST", { generation }),
  revokeRuntimeBinding: (name: string) =>
    fleetGet<RuntimeBinding>(`${API}/runtimebindings/${seg(name)}/revocation`, "POST", {}),
  /** engage never takes a resourceVersion: a stop must not fail on a stale page. */
  setKillSwitch: (team: string | null, verb: "engage" | "release", reason: string) =>
    fleetGet<List<KillSwitch>>(
      `${team === null ? API : ns(team)}/killswitches/${team === null ? "global" : "team"}/${verb}`,
      "POST",
      {
        reason,
      }
    ),
};
