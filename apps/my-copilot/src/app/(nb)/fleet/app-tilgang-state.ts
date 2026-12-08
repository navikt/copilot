import type { WorkloadBinding } from "@/lib/fleet-control";
import { actorName } from "@/lib/fleet-names";
import type { TagVariant } from "./fleet-status";

/** A person by name or team only: a NAV ident is never shown. */
export const person = (a: Parameters<typeof actorName>[0] | undefined) => (a ? actorName(a) : "en person");

export const cond = (b: WorkloadBinding, type: string) => b.status.conditions?.find((c) => c.type === type);

export const isExpired = (b: WorkloadBinding, now = Date.now()) =>
  !!b.status.pending?.expiresAt && Date.parse(b.status.pending.expiresAt) <= now;

/** The status tag and the next step for each state; an unknown state says to reload, never guesses. */
export function bindingState(
  b: WorkloadBinding,
  now = Date.now()
): { label: string; variant: TagVariant; next: string } {
  const team = b.metadata.namespace;
  const p = b.status.pending;
  const profile = b.spec.profileRef.name;
  if (p && !isExpired(b, now)) {
    switch (cond(b, "PendingApproval")?.reason) {
      case "AwaitingTeamApproval":
        return {
          label: `Venter på ${team}`,
          variant: "warning",
          next: `En annen på ${team} enn den som sendte inn, godkjenner versjon ${p.generation}.`,
        };
      case "AwaitingOperatorApproval":
        return {
          label: "Venter på team copilot",
          variant: "warning",
          next: `${team} har godkjent. Team copilot godkjenner versjon ${p.generation}, fordi minst én app eller klient-ID er ny i Fleet.`,
        };
      case "AwaitingPublish":
        return { label: "Venter", variant: "info", next: `Versjon ${p.generation} tas i bruk straks.` };
    }
  }
  const published = !!b.status.publishedGeneration && cond(b, "Revoked")?.status !== "True";
  if (p && !published && isExpired(b, now))
    return {
      label: "Utløpt",
      variant: "neutral",
      next: `Versjon ${p.generation} er utløpt. Velg «Endre» og send inn App-tilgangen på nytt.`,
    };
  if (cond(b, "Revoked")?.status === "True")
    return {
      label: "Tilgang fjernet",
      variant: "neutral",
      next: `Velg «Endre» og send inn på nytt. En annen på ${team} og team copilot må godkjenne igjen.`,
    };
  if (published && cond(b, "Ready")?.status === "True")
    return {
      label: "I bruk",
      variant: "success",
      next: `Appene kan bestille agentjobber med agentprofilen ${profile}.`,
    };
  if (published && cond(b, "Ready")?.reason === "ProfilePrincipalChanged")
    return {
      label: "Agentprofilen har byttet type",
      variant: "warning",
      next: `Velg «Endre» og send inn App-tilgangen på nytt. En annen på ${team} må godkjenne den.`,
    };
  if (published && cond(b, "Ready")?.reason === "AgentProfileNotReady")
    return {
      label: "Agentprofilen er ikke klar",
      variant: "warning",
      next: `Få agentprofilen ${profile} godkjent før appene kan bestille agentjobber.`,
    };
  return { label: "Ukjent status", variant: "neutral", next: "Last inn siden på nytt." };
}

/** Team copilot cannot open another team's page, so its crumb goes back to its own queue. */
export const bindingCrumb = (namespace: string, operatorOnly: boolean) =>
  operatorOnly
    ? { label: "App-tilgang til godkjenning", href: "/fleet/app-tilgang" }
    : { label: namespace, href: `/fleet?team=${namespace}#app-tilgang` };
