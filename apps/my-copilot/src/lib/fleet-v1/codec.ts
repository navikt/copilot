import { createCipheriv, createDecipheriv, randomBytes } from "node:crypto";
import { isEnvironment, type Environment } from "./env";
import { FleetV1Error } from "./errors";

type Scope = {
  env: Environment;
  kind: string;
  team: string;
  name: string;
  op: string;
  gen?: string;
  digest?: string;
  fromGen?: string;
  serverRef?: string;
};
type Claims = Scope & { v: number; sub: string; exp: number; rev?: string; q?: string; after?: string };
type Purpose = "fleet-v1-handle" | "fleet-v1-cursor";
const epoch = () => Math.floor(Date.now() / 1000);

export function readKeys(value = process.env.FLEET_V1_KEYS): Map<string, Buffer> | undefined {
  if (!value) return;
  const ring = new Map<string, Buffer>();
  for (const entry of value.split(",")) {
    const match = /^([^.=,\s]+)=([A-Za-z0-9+/]{43}=)$/.exec(entry);
    if (!match || match[0] !== entry) return;
    const [, id, encoded] = match;
    const key = Buffer.from(encoded, "base64");
    if (ring.has(id) || key.length !== 32 || key.toString("base64") !== encoded) return;
    ring.set(id, key);
  }
  return ring;
}

type Keys = ReturnType<typeof readKeys>;

function seal(ring: Keys, purpose: Purpose, claims: Omit<Claims, "exp" | "v">) {
  const first = ring?.entries().next().value;
  if (!first || !isEnvironment(claims.env) || !claims.sub) return;
  const [kid, key] = first;
  const nonce = randomBytes(12);
  const cipher = createCipheriv("aes-256-gcm", key, nonce).setAAD(Buffer.from(purpose));
  const ciphertext = cipher.update(JSON.stringify({ ...claims, v: 1, exp: epoch() + 900 }));
  return `${kid}.${Buffer.concat([nonce, ciphertext, cipher.final(), cipher.getAuthTag()]).toString("base64url")}`;
}

function open(ring: Keys, purpose: Purpose, token: unknown): Claims | undefined {
  if (typeof token !== "string") return;
  const [kid, body, extra] = token.split(".", 3);
  const key = ring?.get(kid);
  if (!key || !body || extra !== undefined) return;
  const raw = Buffer.from(body, "base64url");
  if (raw.length < 28 || raw.toString("base64url") !== body) return;
  try {
    const decipher = createDecipheriv("aes-256-gcm", key, raw.subarray(0, 12))
      .setAAD(Buffer.from(purpose))
      .setAuthTag(raw.subarray(-16));
    const claims = JSON.parse(Buffer.concat([decipher.update(raw.subarray(12, -16)), decipher.final()]).toString());
    if (claims?.v === 1 && isEnvironment(claims.env) && Number.isSafeInteger(claims.exp)) return claims;
  } catch {
    return;
  }
}

export const issueHandle = (ring: Keys, scope: Scope, sub: string, rev: string) =>
  seal(ring, "fleet-v1-handle", { ...scope, sub, rev });

/** Checks signature, owner and scope like verifyHandle, but reports expiry (checked when called) instead of throwing. */
export function readHandle(
  ring: Keys,
  token: unknown,
  want: Scope,
  sub: string
): { rev: string; expired: () => boolean } {
  const scopeMismatch = () => new FleetV1Error(409, "action_scope_mismatch");
  const c = open(ring, "fleet-v1-handle", token);
  if (!c || !sub || c.sub !== sub) throw scopeMismatch();
  if (
    c.env !== want.env ||
    c.kind !== want.kind ||
    c.team !== want.team ||
    c.name !== want.name ||
    c.op !== want.op ||
    (c.gen ?? "") !== (want.gen ?? "") ||
    (c.digest ?? "") !== (want.digest ?? "") ||
    (c.fromGen ?? "") !== (want.fromGen ?? "") ||
    (c.serverRef ?? "") !== (want.serverRef ?? "") ||
    typeof c.rev !== "string" ||
    !c.rev
  )
    throw scopeMismatch();
  return { rev: c.rev, expired: () => epoch() >= c.exp };
}

export function verifyHandle(ring: Keys, token: unknown, want: Scope, sub: string): string {
  const { rev, expired } = readHandle(ring, token, want, sub);
  if (expired()) throw new FleetV1Error(409, "stale_precondition");
  return rev;
}

export const issueCursor = (ring: Keys, env: Environment, kind: string, q: string, sub: string, after: string) =>
  seal(ring, "fleet-v1-cursor", { env, kind, q, sub, after, team: "", name: "", op: "" });

export function openCursor(ring: Keys, token: string, env: Environment, kind: string, q: string, sub: string) {
  const c = open(ring, "fleet-v1-cursor", token);
  if (
    !c ||
    c.env !== env ||
    c.kind !== kind ||
    c.q !== q ||
    !sub ||
    c.sub !== sub ||
    epoch() >= c.exp ||
    typeof c.after !== "string" ||
    !c.after
  )
    throw new FleetV1Error(400, "invalid_cursor");
  return c.after;
}
