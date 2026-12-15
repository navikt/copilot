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
import { decodeAgentProfile, decodeList, decodeMCPServer, decodeWorkloadBinding } from "@/lib/fleet/decode";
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
// A person has displayName (when known), team and self, never a NAVident; name is set only for an app or Fleet itself.
type Actor = { kind: string; name?: string; displayName?: string; team?: string; clientID?: string; self?: boolean };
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
  // F183: Open, ApproveWrites or ApproveAll (unset). Set by the owner team only.
  consumerAccess?: string;
  toolRisk?: Record<string, string>;
  rosRef?: string;
  registry?: RegistryEntry;
  // Only without upstream: how users sign in, for the approver. Not published. note is untrusted.
  auth?: { method: string; note?: string };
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
  remotes?: { type?: string; url?: string; headers?: { name?: string; description?: string; value?: string }[] }[];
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
  principal: string;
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
    // spec here is for the owner team only; status.grants describe this generation.
    // contentHash is the whole generation's hash that team approval sends back (#3583).
    pending?: { generation: number; spec?: AgentProfileSpec; contentHash?: string; submittedBy?: Actor };
    grants?: {
      serverRef: ServerRef;
      granted: boolean;
      grantedBy?: Actor;
      grantedAt?: string;
      // F183: Level or Consent. Level when the server's consumer access gave the grant, Consent when a person did.
      basis?: string;
      reason?: string;
      // The hash «gi tilgang» sends back for this grant.
      contentHash?: string;
    }[];
    awaitingOperatorApproval?: boolean;
    operatorApprovedBy?: Actor;
    conditions?: Condition[];
  };
};

/** A Nais application from the Console API, via fleet-control. */
export type TeamApp = { name: string; environment: string };

export type List<T> = { items: T[]; metadata?: { continue?: string } };

/** A published MCP server as every team may see it (fleet-control CatalogEntry): no upstream, readme or actors. */
export type CatalogEntry = {
  metadata: Metadata;
  /** consumerAccess: missing means ApproveAll (older fleet-control or the default). */
  spec: Pick<MCPServerSpec, "dataCategory" | "allowedTools" | "registry" | "tools" | "consumerAccess">;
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
  /** Absent on rows from before fleet-control recorded who acted. */
  actor?: Actor;
  action: string;
  generation?: number;
  /** Per action: rolled_back has from and reason, revoked has reason. */
  detail?: { from?: number; reason?: string };
};

/** One job kill switch: metadata.name "global", or "team" in the team's namespace. The list holds only engaged switches. */
export type KillSwitch = {
  metadata: { name: "global" | "ci" | "team"; namespace?: string };
  status: { engaged: boolean; reason?: string; setBy?: Actor; setAt?: string; setByOperator?: boolean };
};

const TEAM_NS = /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/;

/** Checks the list's shape: anything else is unavailable, never an empty list that reads as «off». */
export function killSwitchList(data: unknown): List<KillSwitch> {
  const d = data as { kind?: unknown; items?: unknown } | null;
  const ok =
    d?.kind === "KillSwitchList" &&
    Array.isArray(d.items) &&
    d.items.every((i: Partial<KillSwitch> | null) => {
      const m = i?.metadata;
      const st = i?.status;
      return (
        (((m?.name === "global" || m?.name === "ci") && m.namespace === undefined) ||
          (m?.name === "team" && typeof m.namespace === "string" && TEAM_NS.test(m.namespace))) &&
        st?.engaged === true &&
        typeof st.reason === "string" &&
        (st.setBy === undefined || (typeof st.setBy === "object" && typeof st.setBy?.kind === "string")) &&
        typeof st.setAt === "string" &&
        typeof st.setByOperator === "boolean"
      );
    });
  if (!ok) throw new FleetControlError(502);
  const md = (d as { metadata?: unknown }).metadata;
  if (md !== undefined && (md === null || typeof md !== "object" || Array.isArray(md)))
    throw new FleetControlError(502);
  const next = (md as { continue?: unknown } | undefined)?.continue;
  if (next !== undefined && typeof next !== "string") throw new FleetControlError(502);
  return { items: d.items as KillSwitch[], ...(typeof next === "string" && { metadata: { continue: next } }) };
}

/** Which teams' jobs a fleet-runtime client may claim (fleet-control runtimebinding.go, #3603). Conditions Approved, Revoked and Ready. */
export type RuntimeBinding = {
  metadata: { name: string; generation: number; creationTimestamp?: string };
  spec: { clientID: string; teams: string[] };
  status: { proposedBy: Actor; decidedBy?: Actor; decidedAt?: string; conditions?: Condition[] };
};

/** One Nais workload; the client id is fleet-control's lookup, only in status. */
export type WorkloadRef = { cluster: string; namespace: string; app: string };
export type BoundWorkload = WorkloadRef & { clientID: string };
export type WorkloadBindingSpec = { profileRef: { name: string }; workloads: WorkloadRef[] };

/** App-tilgang (fleet-control workloadbinding.go, #3762): which Nais apps may order agent jobs with an agent profile. */
export type WorkloadBinding = {
  metadata: Metadata;
  spec: WorkloadBindingSpec;
  status: {
    publishedGeneration?: number;
    pending?: {
      generation: number;
      contentHash?: string;
      submittedBy?: Actor;
      expiresAt?: string;
      spec?: WorkloadBindingSpec;
    };
    pendingWorkloads?: BoundWorkload[];
    operatorApprovedBy?: Actor;
    workloads?: BoundWorkload[];
    conditions?: Condition[];
  };
};

/** Repo-tilgang (fleet-control bindings.go, #3596): a GitHub repository, by id, locked to a team's namespace. */
export type RepositoryBinding = {
  metadata: Metadata & { creationTimestamp?: string };
  spec: { repositoryID: number; repositoryOwnerID: number; namespace: string; defaultBranch: string };
  status: { conditions?: Condition[]; declarationVerifiedAt?: string | null; revokedAt?: string };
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

export function fleetTarget(environment: string | undefined) {
  if (!isEnvironment(environment)) throw new FleetControlError(503);
  const { url, audience } = FLEET_TARGETS[environment];
  return { url, audience };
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

// fleet-control pages lists (50 by default); follow metadata.continue so no page is silently dropped.
async function fleetPaged<T>(path: string, decode: (v: unknown) => List<T> | null): Promise<List<T>> {
  const items: T[] = [];
  const seen = new Set<string>();
  let cursor = "";
  for (;;) {
    const query = cursor ? `${path.includes("?") ? "&" : "?"}continue=${encodeURIComponent(cursor)}` : "";
    const list = await fleetGet(`${path}${query}`, "GET", undefined, decode);
    items.push(...list.items);
    cursor = list.metadata?.continue ?? "";
    if (!cursor) return { items };
    if (seen.has(cursor)) throw new FleetControlError(503); // a backend that repeats a cursor would loop forever
    seen.add(cursor);
  }
}

const serverList = decodeList(decodeMCPServer);
const fleetServerList = (path: string) => fleetPaged(path, serverList);
const bindingList = decodeList(decodeWorkloadBinding);
const wb = (namespace: string, name: string) => `${ns(namespace)}/workloadbindings/${seg(name)}`;
const wbBody = (namespace: string, name: string, spec: WorkloadBindingSpec, resourceVersion?: string) => ({
  apiVersion: "fleet.nav.no/v1alpha1",
  kind: "WorkloadBinding",
  metadata: { namespace: seg(namespace), name: seg(name), ...(resourceVersion && { resourceVersion }) },
  spec,
});
const agentList = decodeList(decodeAgentProfile);
const rb = (namespace: string) => `${ns(namespace)}/repositorybindings`;
// Lists with no item decoder yet: the envelope is checked, the items are taken as they are.
const anyList = <T>() => decodeList<T>((v) => (v === null ? null : (v as T)));

// Only /apis: the old /admin/v1 routes are never a fallback (#2748).
export const fleetApi = {
  repoBindings: (namespace: string) => fleetPaged(rb(namespace), anyList<RepositoryBinding>()),
  repoBindingHistory: (namespace: string, name: string) =>
    fleetPaged(`${rb(namespace)}/${seg(name)}/history`, anyList<AuditEvent>()),
  createRepoBinding: (namespace: string, name: string, spec: RepositoryBinding["spec"]) =>
    fleetGet<RepositoryBinding>(rb(namespace), "POST", {
      apiVersion: "fleet.nav.no/v1alpha1",
      kind: "RepositoryBinding",
      metadata: { namespace: seg(namespace), name: seg(name) },
      spec,
    }),
  revokeRepoBinding: (namespace: string, name: string, reason: string) =>
    fleetGet<RepositoryBinding>(`${rb(namespace)}/${seg(name)}/revocation`, "POST", { reason }),
  whoami: () => fleetGet<Me>(`${API}/whoami`),
  apps: (namespace: string) => fleetPaged(`${ns(namespace)}/apps`, anyList<TeamApp>()),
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
  catalog: () => fleetPaged(`${API}/mcpservercatalogentries`, anyList<CatalogEntry>()),
  catalogEntry: (namespace: string, name: string) =>
    fleetGet<CatalogEntry>(`${ns(namespace)}/mcpservercatalogentries/${seg(name)}`),
  agents: (namespace: string) => fleetPaged(`${ns(namespace)}/agentprofiles`, agentList),
  agent: (namespace: string, name: string) =>
    fleetGet(`${ns(namespace)}/agentprofiles/${seg(name)}`, "GET", undefined, decodeAgentProfile),
  /** Team copilot's view; 403 outside the group, 404 unless the profile waits for team copilot. */
  operatorProfile: (namespace: string, name: string) =>
    fleetGet(`${ns(namespace)}/agentprofiles/${seg(name)}/operatorapproval`, "GET", undefined, decodeAgentProfile),
  approveProfileAsOperator: (namespace: string, name: string, generation: number, contentHash: string) =>
    fleetGet<AgentProfile>(`${ns(namespace)}/agentprofiles/${seg(name)}/operatorapproval`, "POST", {
      generation,
      contentHash,
    }),
  pending: () => fleetPaged(`${API}/agentprofiles?awaitingApprovalBy=me`, agentList),
  // Team copilot only.
  operatorQueue: () => fleetPaged(`${API}/agentprofiles?awaitingOperatorApproval=true`, agentList),
  history: (kind: "mcpservers" | "agentprofiles", namespace: string, name: string) =>
    fleetPaged(`${ns(namespace)}/${kind}/${seg(name)}/history`, anyList<AuditEvent>()),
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
  bindings: (namespace: string) => fleetPaged(`${ns(namespace)}/workloadbindings`, bindingList),
  binding: (namespace: string, name: string) => fleetGet(wb(namespace, name), "GET", undefined, decodeWorkloadBinding),
  bindingHistory: (namespace: string, name: string) =>
    fleetPaged(`${wb(namespace, name)}/history`, anyList<AuditEvent>()),
  createBinding: (namespace: string, name: string, spec: WorkloadBindingSpec) =>
    fleetGet<WorkloadBinding>(`${ns(namespace)}/workloadbindings`, "POST", wbBody(namespace, name, spec)),
  /** resourceVersion: the one the form loaded; fleet-control answers 409 if it has changed. */
  updateBinding: (namespace: string, name: string, resourceVersion: string, spec: WorkloadBindingSpec) =>
    fleetGet<WorkloadBinding>(wb(namespace, name), "PUT", wbBody(namespace, name, spec, resourceVersion)),
  revokeBinding: (namespace: string, name: string, reason: string) =>
    fleetGet<WorkloadBinding>(`${wb(namespace, name)}/revocation`, "POST", { reason }),
  /** Team copilot only: bindings waiting for it. */
  bindingQueue: () => fleetPaged(`${API}/workloadbindings`, bindingList),
  /** Team copilot's view; 403 outside the group, 404 unless it waits for team copilot. */
  operatorBinding: (namespace: string, name: string) =>
    fleetGet(`${wb(namespace, name)}/operatorapproval`, "GET", undefined, decodeWorkloadBinding),
  approveBindingAsOperator: (namespace: string, name: string, generation: number, contentHash: string) =>
    fleetGet<WorkloadBinding>(`${wb(namespace, name)}/operatorapproval`, "POST", { generation, contentHash }),
  /** The operator group only (groups claim in the token, no Console lookup). */
  killSwitches: () => fleetPaged(`${API}/killswitches`, killSwitchList),
  runtimeBindings: () => fleetPaged(`${API}/runtimebindings`, anyList<RuntimeBinding>()),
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
  /** ci stops Git deploys (applysets) only; team is then ignored. */
  setKillSwitch: (team: string | null, verb: "engage" | "release", reason: string, ci = false) =>
    fleetGet<KillSwitch>(
      ci
        ? `${API}/killswitches/ci/${verb}`
        : `${team === null ? API : ns(team)}/killswitches/${team === null ? "global" : "team"}/${verb}`,
      "POST",
      {
        reason,
      }
    ),
};
