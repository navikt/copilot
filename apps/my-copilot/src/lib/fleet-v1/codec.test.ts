import { afterEach, expect, it, vi } from "vitest";
import { issueCursor, issueHandle, openCursor, readKeys, verifyHandle } from "./codec";
import { sha256 } from "./identity";

const old = `old=${Buffer.alloc(32, 1).toString("base64")}`;
const fresh = `new=${Buffer.alloc(32, 2).toString("base64")}`;
const keys = readKeys(old);
const scope = { env: "dev-gcp", team: "team-a", name: "svc", kind: "MCPServer", op: "edit" } as const;
const sub = sha256("oid");

afterEach(() => vi.useRealTimers());

it("issues with the first key and verifies with every listed key during rotation", () => {
  const token = issueHandle(keys, scope, sub, "17");
  const rotated = readKeys(`${fresh},${old}`);
  expect(issueHandle(rotated, scope, sub, "18")).toMatch(/^new\./);
  expect(verifyHandle(rotated, token, scope, sub)).toBe("17");
  expect(() => verifyHandle(readKeys(fresh), token, scope, sub)).toThrow("action_scope_mismatch");
});

it.each([`${old},${old}`, `old.bad=${Buffer.alloc(32, 1).toString("base64")}`, `${old},broken`, "a=AAAA"])(
  "rejects the whole key set when any entry is malformed: %s",
  (encoded) => expect(readKeys(encoded)).toBeUndefined()
);

it("authenticates ciphertext before using claims", () => {
  const [, body] = issueHandle(keys, scope, sub, "17")!.split(".");
  const raw = Buffer.from(body, "base64url");
  raw[13] ^= 1;
  expect(() => verifyHandle(keys, `old.${raw.toString("base64url")}`, scope, sub)).toThrow("action_scope_mismatch");
});

it.each(["kind", "op", "gen", "digest", "fromGen", "serverRef"] as const)("binds the handle to %s", (field) => {
  const token = issueHandle(keys, { ...scope, [field]: "different" }, sub, "17");
  expect(() => verifyHandle(keys, token, scope, sub)).toThrow("action_scope_mismatch");
});

it("checks handle scope before reporting expiry", () => {
  vi.useFakeTimers();
  const token = issueHandle(keys, scope, sub, "17");
  vi.setSystemTime(Date.now() + 900_000);
  expect(() => verifyHandle(keys, token, { ...scope, env: "prod-gcp" }, sub)).toThrow("action_scope_mismatch");
});

const cursorScope = ["dev-gcp", "MCPServer", sha256("limit=50"), sub] as const;

it.each([
  ["environment", ["prod-gcp", ...cursorScope.slice(1)]],
  ["kind", [cursorScope[0], "AgentProfile", ...cursorScope.slice(2)]],
  ["query", [cursorScope[0], cursorScope[1], sha256("limit=200"), sub]],
  ["subject", [cursorScope[0], cursorScope[1], cursorScope[2], sha256("other-oid")]],
] as const)("binds the cursor to %s", (_field, other) => {
  const token = issueCursor(keys, ...cursorScope, "next")!;
  expect(openCursor(keys, token, ...cursorScope)).toBe("next");
  expect(() => openCursor(keys, token, other[0], other[1], other[2], other[3])).toThrow("invalid_cursor");
});

it("expires the cursor at 15 minutes", () => {
  vi.useFakeTimers();
  const token = issueCursor(keys, ...cursorScope, "next")!;
  vi.setSystemTime(Date.now() + 900_000);
  expect(() => openCursor(keys, token, ...cursorScope)).toThrow("invalid_cursor");
});

it("uses different AEAD purposes for handles and cursors", () => {
  const crossPurpose = { ...scope, q: cursorScope[2], after: "next" };
  const token = issueHandle(keys, crossPurpose, sub, "17")!;
  expect(() => openCursor(keys, token, ...cursorScope)).toThrow("invalid_cursor");
});
