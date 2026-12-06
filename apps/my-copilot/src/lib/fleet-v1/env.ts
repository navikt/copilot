import { isLocalDev } from "@/lib/backend-api";
import { FleetV1Error, unavailable } from "./errors";

export const FLEET_TARGETS = {
  "dev-gcp": {
    url: "http://fleet-control",
    audience: "api://dev-gcp.copilot.fleet-control/.default",
    remoteUrl: "https://fleet-control.intern.dev.nav.no",
  },
  "prod-gcp": { url: "http://fleet-control", audience: "api://prod-gcp.copilot.fleet-control/.default" },
} as const;

export type Environment = keyof typeof FLEET_TARGETS;
export const environments = Object.keys(FLEET_TARGETS) as Environment[];

export function isEnvironment(value: unknown): value is Environment {
  return typeof value === "string" && Object.hasOwn(FLEET_TARGETS, value);
}

const subHash = /^[a-f0-9]{64}$/;

export function devApiEnabled() {
  // A mock-user sub is not proof of an authenticated caller.
  return process.env.FLEET_DEV_API_ENABLED === "true" && !!process.env.NAIS_TOKEN_INTROSPECTION_ENDPOINT;
}

function canCallDev(sub: string | undefined) {
  if (!devApiEnabled() || !sub) return false;
  const allowed = process.env.FLEET_DEV_API_SUBS;
  if (allowed === "all") return true;
  const subs = allowed?.split(",").map((entry) => entry.trim());
  return !!subs && subs.every((entry) => subHash.test(entry)) && subs.includes(sub);
}

export function targetFor(env: Environment, localUrl: string, sub: string) {
  const unauthenticated = isLocalDev();
  const cluster = unauthenticated ? "dev-gcp" : process.env.NAIS_CLUSTER_NAME;
  if (!isEnvironment(cluster) || (!unauthenticated && localUrl !== FLEET_TARGETS[cluster].url)) throw unavailable();
  const { url, audience } = FLEET_TARGETS[env];
  if (env === cluster) return { url: unauthenticated ? localUrl : url, audience, unauthenticated };
  if (env === "dev-gcp" && cluster === "prod-gcp") {
    if (!canCallDev(sub)) throw new FleetV1Error(503, "not_enabled");
    return { url: FLEET_TARGETS[env].remoteUrl, audience, unauthenticated: false };
  }
  throw unavailable();
}

/** The environment this process runs in; local dev counts as dev. */
export function localEnvironment(): Environment | undefined {
  const cluster = isLocalDev() ? "dev-gcp" : process.env.NAIS_CLUSTER_NAME;
  return isEnvironment(cluster) ? cluster : undefined;
}

export function visibleEnvironments(sub: string | undefined): Environment[] {
  const cluster = localEnvironment();
  if (cluster === "dev-gcp") return ["dev-gcp"];
  if (cluster !== "prod-gcp") return [];
  return canCallDev(sub) ? [...environments] : ["prod-gcp"];
}
