// Client-safe readers for fleet-control conditions: fleet-control.ts pulls in server-only modules.
import type { Condition, RuntimeBinding } from "@/lib/fleet-control";

const isTrue = (conds: Condition[] | undefined, type: string) =>
  conds?.some((c) => c.type === type && c.status === "True") ?? false;

/** The binding's state from its conditions; "unknown" when they are missing, so nothing can be approved. */
export function runtimeBindingPhase(b: RuntimeBinding): "proposed" | "approved" | "revoked" | "unknown" {
  const c = b.status.conditions;
  if (isTrue(c, "Revoked")) return "revoked";
  if (isTrue(c, "Approved")) return "approved";
  return c?.some((x) => x.type === "Approved" && x.reason === "AwaitingApproval") ? "proposed" : "unknown";
}

/** A person must submit the pending generation again: it has no person as submitter (a seeded draft). */
export const resubmitRequired = (p: { status: { conditions?: Condition[] } }) =>
  isTrue(p.status.conditions, "ResubmitRequired");
