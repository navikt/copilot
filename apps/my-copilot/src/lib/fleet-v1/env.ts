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

export function targetFor(env: Environment, localUrl: string) {
  const unauthenticated = isLocalDev();
  const cluster = unauthenticated ? "dev-gcp" : process.env.NAIS_CLUSTER_NAME;
  if (!isEnvironment(cluster) || (!unauthenticated && localUrl !== FLEET_TARGETS[cluster].url)) throw unavailable();
  const { url, audience } = FLEET_TARGETS[env];
  if (env === cluster) return { url: unauthenticated ? localUrl : url, audience, unauthenticated, remote: false };
  if (env === "dev-gcp" && cluster === "prod-gcp") {
    if (process.env.FLEET_DEV_API_ENABLED !== "true") throw new FleetV1Error(503, "not_enabled");
    return { url: FLEET_TARGETS[env].remoteUrl, audience, unauthenticated: false, remote: true };
  }
  throw unavailable();
}

/** The environment this process runs in; local dev counts as dev. */
export function localEnvironment(): Environment | undefined {
  const cluster = isLocalDev() ? "dev-gcp" : process.env.NAIS_CLUSTER_NAME;
  return isEnvironment(cluster) ? cluster : undefined;
}

/** The environments a page may show and call. Switch off (or unset) in prod: only prod, and no call to dev. */
export function visibleEnvironments(): Environment[] {
  const cluster = localEnvironment();
  if (cluster === "dev-gcp") return ["dev-gcp"];
  if (cluster !== "prod-gcp") return [];
  return process.env.FLEET_DEV_API_ENABLED === "true" ? [...environments] : ["prod-gcp"];
}
