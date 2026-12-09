// One guard per KRM resource at the BFF boundary: a mixed-version or broken fleet-control answer
// is rejected here instead of crashing a render. Checks the fields the pages and forms read.
import type { AgentProfile, List, MCPServer, WorkloadBinding } from "@/lib/fleet-control";
import { isName } from "@/lib/fleet-names";
import { CLEARABLE_REGISTRY_FIELDS } from "@/lib/fleet-wizard";

export const jsonObject = (value: unknown): value is Record<string, unknown> =>
  !!value && typeof value === "object" && !Array.isArray(value);
const optionalString = (value: unknown) => value === undefined || typeof value === "string";
const strings = (v: unknown) => v === undefined || (Array.isArray(v) && v.every((x) => typeof x === "string"));
const optionalObject = (v: unknown) => v === undefined || jsonObject(v);
const validName = (value: unknown): value is string => typeof value === "string" && isName(value);

/** Drops the fields a form cleared (null), which the registry entry leaves out. */
export const clearable = (value: Record<string, unknown>) =>
  Object.fromEntries(
    Object.entries(value).filter(
      ([k, v]) => !(v === null && (CLEARABLE_REGISTRY_FIELDS as readonly string[]).includes(k))
    )
  );

const registryFields = (value: Record<string, unknown>) =>
  ["name", "title", "description", "version", "websiteUrl"].every((key) => optionalString(value[key])) &&
  strings(value.tags) &&
  (value.repository === undefined ||
    (jsonObject(value.repository) &&
      optionalString(value.repository.url) &&
      optionalString(value.repository.source))) &&
  (value.remotes === undefined ||
    (Array.isArray(value.remotes) &&
      value.remotes.every(
        (remote) => jsonObject(remote) && typeof remote.url === "string" && optionalString(remote.type)
      )));
export const registryObject = (raw: unknown) => jsonObject(raw) && registryFields(clearable(raw));

function readableSpec(spec: unknown) {
  if (spec === undefined) return true;
  if (!jsonObject(spec)) return false;
  const { allowedTools, tools, toolRisk, upstream, registry, readme, dataCategory, rosRef, defaultRisk } = spec;
  return (
    [readme, dataCategory, rosRef, defaultRisk].every(optionalString) &&
    optionalObject(upstream) &&
    (!jsonObject(upstream) || (optionalString(upstream.app) && optionalString(upstream.url))) &&
    strings(allowedTools) &&
    (tools === undefined ||
      (Array.isArray(tools) &&
        tools.every((t) => jsonObject(t) && typeof t.name === "string" && optionalString(t.description)))) &&
    optionalObject(toolRisk) &&
    (registry === undefined || registryObject(registry))
  );
}

const metadata = (v: unknown) => jsonObject(v) && validName(v.namespace) && validName(v.name);
const conditions = (v: unknown) => v === undefined || (Array.isArray(v) && v.every(jsonObject));

export function decodeMCPServer(value: unknown): MCPServer | null {
  if (!jsonObject(value) || !metadata(value.metadata) || !jsonObject(value.status)) return null;
  const { status } = value;
  const { pending, route } = status;
  const ok =
    conditions(status.conditions) &&
    optionalObject(pending) &&
    (!jsonObject(pending) || readableSpec(pending.spec)) &&
    optionalObject(route) &&
    (!jsonObject(route) || optionalString(route.path)) &&
    (status.publishedGeneration === undefined || Number.isFinite(status.publishedGeneration)) &&
    readableSpec(value.spec);
  // The checks above cover every field a page reads.
  return ok ? (value as MCPServer) : null;
}

export function decodeAgentProfile(value: unknown): AgentProfile | null {
  if (!jsonObject(value) || !metadata(value.metadata) || !jsonObject(value.spec) || !jsonObject(value.status))
    return null;
  const { spec, status } = value;
  const ok =
    (spec.grants === undefined ||
      (Array.isArray(spec.grants) &&
        spec.grants.every((g) => jsonObject(g) && Array.isArray(g.allowedTools) && strings(g.allowedTools)))) &&
    jsonObject(spec.quota) &&
    optionalObject(status.pending) &&
    (status.grants === undefined || (Array.isArray(status.grants) && status.grants.every(jsonObject))) &&
    conditions(status.conditions);
  return ok ? (value as AgentProfile) : null;
}

const workloads = (v: unknown) =>
  v === undefined ||
  (Array.isArray(v) &&
    v.every((w) => jsonObject(w) && [w.cluster, w.namespace, w.app].every((x) => typeof x === "string")));
const bindingSpec = (v: unknown) =>
  jsonObject(v) &&
  jsonObject(v.profileRef) &&
  typeof v.profileRef.name === "string" &&
  Array.isArray(v.workloads) &&
  workloads(v.workloads);

export function decodeWorkloadBinding(value: unknown): WorkloadBinding | null {
  if (!jsonObject(value) || !metadata(value.metadata) || !bindingSpec(value.spec) || !jsonObject(value.status))
    return null;
  const { status } = value;
  const p = status.pending;
  const ok =
    conditions(status.conditions) &&
    workloads(status.workloads) &&
    workloads(status.pendingWorkloads) &&
    (p === undefined ||
      (jsonObject(p) &&
        Number.isSafeInteger(p.generation) &&
        optionalString(p.contentHash) &&
        optionalString(p.expiresAt) &&
        (p.spec === undefined || bindingSpec(p.spec))));
  return ok ? (value as WorkloadBinding) : null;
}

export const decodeList =
  <T>(item: (v: unknown) => T | null) =>
  (value: unknown): List<T> | null => {
    if (!jsonObject(value) || !Array.isArray(value.items) || !optionalObject(value.metadata)) return null;
    const items = value.items.map(item);
    if (!items.every((i): i is T => i !== null)) return null;
    const next = jsonObject(value.metadata) ? value.metadata.continue : undefined;
    // A malformed continue would end the read early and pass a partial list off as whole.
    if (next !== undefined && typeof next !== "string") return null;
    return { items, ...(typeof next === "string" && { metadata: { continue: next } }) };
  };
