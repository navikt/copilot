import { createHash } from "node:crypto";
import { getUserOid, getUserToken } from "@/lib/auth";
import { FleetV1Error } from "./errors";

export const sha256 = (value: string) => createHash("sha256").update(value).digest("hex");

export async function identity() {
  const [oid, token] = await Promise.all([getUserOid(), getUserToken()]);
  if (!oid || !token) throw new FleetV1Error(401, "invalid_credentials");
  return { sub: sha256(oid), token };
}
