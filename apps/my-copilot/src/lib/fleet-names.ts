// No server imports here: client components use these too (fleet-control.ts pulls in next/headers).

/** Nais team and resource names are DNS labels. Anything else, `..` included, never reaches a URL. */
export const isName = (s: string) => /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(s);

/** True when the condition is there with status "True"; missing or unknown is false. */
export const hasCondition = (obj: { status: { conditions?: { type: string; status: string }[] } }, type: string) =>
  obj.status.conditions?.some((c) => c.type === type && c.status === "True") ?? false;

/** The person's name, or «en person på team-x» when fleet-control has no name. Never a NAVident. */
export const actorName = (a: { kind: string; name?: string; displayName?: string; team?: string }) => {
  if (a.displayName) return a.displayName;
  if (a.kind === "System") return "Fleet";
  if (a.kind === "Application") return a.team ? `en app på ${a.team}` : (a.name ?? "en app");
  return a.team ? `en person på ${a.team}` : "en person";
};

export const refKey = (r: { namespace: string; name: string }) => `${r.namespace}/${r.name}`;

/**
 * CSRF guard for the /fleet server actions: the request must carry an Origin
 * whose scheme, host and port are those it was sent to. A missing or unparsable
 * Origin fails closed. The scheme comes from x-forwarded-proto, which the Nais
 * ingress sets; without it https is assumed, except for localhost.
 */
export function isSameOrigin(h: Headers): boolean {
  const origin = h.get("origin");
  const host = h.get("x-forwarded-host") ?? h.get("host");
  if (!origin || !host) return false;
  if (!/^([A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.?|\[[0-9A-Fa-f:.]+\])(:\d{1,5})?$/.test(host)) return false;
  // A fully qualified host (trailing dot) is the same origin as the host without it.
  const bare = (value: string) => value.replace(/\.(?=(:\d{1,5})?$)/, "");
  const local = /^(localhost|127\.0\.0\.1|\[::1\])(:\d+)?$/.test(bare(host));
  const proto = h.get("x-forwarded-proto") ?? (local ? "http" : "https");
  if (proto !== "http" && proto !== "https") return false;
  try {
    const expected = new URL(`${proto}://${bare(host)}`);
    if (expected.username || expected.password || expected.pathname !== "/" || expected.search || expected.hash) {
      return false;
    }
    const given = new URL(origin);
    // The Origin header is a bare serialized origin; a path, credentials or an opaque "null" never match.
    return bare(given.origin) === expected.origin && origin === given.origin;
  } catch {
    return false;
  }
}

/** Cookie with the last team picked in /fleet. Read on the server, so it must not live in a client module. */
export const TEAM_COOKIE = "fleet-team";
