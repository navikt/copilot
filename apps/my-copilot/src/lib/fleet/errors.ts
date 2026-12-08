import { NextResponse } from "next/server";
import { FleetControlError } from "@/lib/fleet-control";
import { reasonEntry, REASONS, type Reason } from "./reasons";

export const fail = (error: string, status: number, detail?: string, fields?: Record<string, string>) =>
  NextResponse.json({ error, detail, fields }, { status });

const NO_ACCESS = (team: string) =>
  `Du har ikke tilgang. Bare medlemmer av ${team} kan gjøre dette. Er du på teamet, be en administrator på teamet legge deg til i Nais Console.`;

// The 403 reasons with their own message; any other 403 is NO_ACCESS.
const FORBIDDEN_REASONS: string[] = [
  "NotPlatformTeam",
  "SubmitterNotPerson",
  "SelfApproval",
  "ApproverNoOid",
] satisfies Reason[];

// Fixed start of fleet-control's refusal (validateConfidentialToolRisk); the tool names quoted in other toolRisk errors never start so.
const CONFIDENTIAL_WRITE_PREFIX = "servers with spec.dataCategory Fortrolig cannot have write tools:";

/**
 * A 422 cause field as a message by the form field it belongs to; "" is the form as a whole.
 * Unknown fields return null so the caller keeps the generic message and the English detail.
 */
function fieldMessage(field: string, detail: string, team: string): [string, string] | null {
  if (field === "spec.toolRisk" && detail.startsWith(CONFIDENTIAL_WRITE_PREFIX))
    return [
      "",
      "Servere med fortrolige data kan ikke ha verktøy som gjør endringer. Fjern slike verktøy fra listen. Velg bare «Leser» eller «Foreslår» for verktøy som ikke gjør endringer.",
    ];
  switch (field) {
    case "metadata.name":
      return ["name", "Navnet kan bare ha små bokstaver, tall og bindestrek, høyst 63 tegn."];
    case "spec.upstream.app":
      return ["app", "Appnavnet kan bare ha små bokstaver, tall og bindestrek."];
    case "spec.allowedTools":
    case "spec.tools":
      return ["tools", "Sjekk verktøyene. Skriv minst ett verktøynavn, og hvert navn bare én gang."];
    case "spec.defaultRisk":
    case "spec.toolRisk":
      return ["defaultRisk", "Velg Leser, Foreslår eller Utfører for verktøyene."];
    case "spec.rosRef":
      return [
        "rosRef",
        "Endringen krever en ROS. Lim inn lenken til ROS-en. Gjelder det verktøy som utfører, kan du i stedet sette dem til «Leser» eller «Foreslår».",
      ];
    case "spec.readme":
      return ["readme", "Beskrivelsen kan være høyst 64 KiB."];
    case "spec.dataCategory":
      return detail.includes("StrengtFortrolig")
        ? [
            "dataCategory",
            "Strengt fortrolig krever egen risikovurdering og godkjenning først. Velg en annen datakategori.",
          ]
        : ["dataCategory", "Velg en datakategori fra listen."];
    case "spec.registry.name":
      return [
        "",
        `Navnet i MCP-registeret tilhører ikke ${team}. Bruk no.nav.${team}/<navn> eller io.github.navikt/${team}, eller be team copilot registrere navnet.`,
      ];
    case "spec":
      // The upstream URL check reports the whole spec; its message names route.upstream_url.
      if (detail.startsWith("route.upstream_url"))
        return [
          "url",
          `Den interne URL-en må gå til appen i ${team}, for eksempel http://min-app.${team}/mcp, uten ? eller #.`,
        ];
      if (detail.startsWith("registry"))
        return [
          "",
          "Fleet godtok ikke registerfeltene. Sjekk at navn, URL-er og tagger følger reglene, og send inn på nytt.",
        ];
      return null;
    default:
      return null;
  }
}

/** Maps fleet-control's Status (code, reason, message, causes) to a Norwegian message with the next step. */
export function failure(err: unknown, team: string, name: string, generation: number, what = "MCP-serveren") {
  const fce = err instanceof FleetControlError ? err : null;
  const status = fce?.status ?? 0;
  const detail = fce?.detail ?? "";
  const ctx = { team, name, generation };
  if (status === 401) return fail("Du er logget ut. Last inn siden på nytt og logg inn.", 401);
  if (status === 403) {
    const reason = fce?.reason;
    const text = reason && FORBIDDEN_REASONS.includes(reason) ? reasonEntry(reason)?.text?.(ctx) : undefined;
    return fail(text ?? NO_ACCESS(team), 403);
  }
  if (status === 404) return fail(`Fant ikke ${what}, eller du har ikke tilgang.`, 404);
  if (status === 409) {
    const text = reasonEntry(fce?.reason)?.text;
    if (text) return fail(text(ctx), 409);
    if (fce?.reason)
      return fail(`Fleet avviste endringen (${fce.reason}). Last inn siden på nytt og prøv igjen.`, 409, fce.detail);
    return fail("Noen andre har endret dette. Last inn siden på nytt.", 409);
  }
  if (status === 400 || status === 422) {
    const mapped = (fce?.fields ?? []).map((f) => fieldMessage(f, detail, team));
    if (mapped.length > 0 && mapped.every((m): m is [string, string] => m !== null)) {
      const fields = Object.fromEntries(mapped.filter(([k]) => k !== ""));
      const whole = mapped.find(([k]) => k === "");
      return fail(whole?.[1] ?? "Rett feltene som er merket, og send inn på nytt.", 422, undefined, fields);
    }
    return fail("Fleet godtok ikke endringen. Sjekk feltene og prøv igjen.", 422, fce?.detail);
  }
  return fail("Vi får ikke kontakt med Fleet akkurat nå. Prøv igjen om litt.", 502);
}

/** Team approval of an agent profile (#3583): each refusal says what to do next. */
export function teamApprovalFailure(err: unknown, team: string, name: string, generation: number) {
  const fce = err instanceof FleetControlError ? err : null;
  const status = fce?.status ?? 0;
  const reason = fce?.reason ?? "";
  if (status === 404)
    return fail(`Bare medlemmer av ${team} kan godkjenne agentprofilen. Be en på teamet godkjenne.`, 404);
  const ctx = { team, name, generation };
  if (status === 403 && reason === "SelfApproval") return fail(REASONS.SelfApproval.team(ctx), 403);
  if (status === 409 && reason === "AlreadyGranted") return fail(REASONS.AlreadyGranted.team(), 409);
  if (status === 409) return fail("Profilen er endret. Last inn siden på nytt og se over endringene.", 409);
  if (status === 410) return fail("Versjonen er utløpt. Noen på teamet må sende inn profilen på nytt.", 410);
  if (status === 422) return fail("Innholdet er sperret og kan ikke godkjennes. Send inn en endret profil.", 422);
  return failure(err, team, name, generation, "agentprofilen");
}

/** Team copilot's approval of an agent profile (F154): each refusal says what to do next. */
export function operatorApprovalFailure(err: unknown, team: string, name: string, generation: number) {
  const fce = err instanceof FleetControlError ? err : null;
  const status = fce?.status ?? 0;
  const reason = fce?.reason ?? "";
  const ctx = { team, name, generation };
  if (status === 403 && reason === "SelfApproval")
    return fail(`Du sendte inn eller godkjente versjon ${generation}. En annen på team copilot må godkjenne den.`, 403);
  if (status === 403) return fail("Bare team copilot kan godkjenne dette.", 403);
  if (status === 404) return fail("Agentprofilen venter ikke lenger på team copilot. Last inn siden på nytt.", 404);
  if (status === 409 && reason === "OperatorApprovalNotNeeded")
    return fail(REASONS.OperatorApprovalNotNeeded.text(ctx), 409);
  if (status === 409)
    return fail(
      `Versjon ${generation} er endret, allerede godkjent, eller ikke godkjent av ${team} ennå. Last inn siden på nytt.`,
      409
    );
  if (status === 410) return fail(`Versjonen er utløpt. Noen på ${team} må sende inn agentprofilen på nytt.`, 410);
  return failure(err, team, name, generation, "agentprofilen");
}

/**
 * App-tilgang (WorkloadBinding): the reason picks the message. An unknown reason never reaches the page: it gets a
 * safe default by status, since the reason is fleet-control's data.
 */
export function workloadFailure(err: unknown, team: string, name: string, generation: number, operator = false) {
  const fce = err instanceof FleetControlError ? err : null;
  const status = fce?.status ?? 0;
  if (status === 401) return fail("Du er logget ut. Last inn siden på nytt og logg inn.", 401);
  const text = reasonEntry(fce?.reason)?.workload?.({ team, name, generation });
  if (fce && text) return fail(text, status);
  if (status === 403)
    return fail(operator ? REASONS.NotOperatorTeam.workload() : `Bare medlemmer av ${team} kan gjøre dette.`, 403);
  if (status === 404) return fail(REASONS.NotFound.workload(), 404);
  if (status === 409) return fail(REASONS.StaleResourceVersion.workload(), 409);
  if (status === 410) return fail(REASONS.PendingExpired.workload({ team, name, generation }), 410);
  if (status === 400 || status === 422) {
    const f = fce?.fields ?? [];
    if (f.some((x) => x.startsWith("spec.profileRef")))
      return fail(`Velg en agentprofil i ${team}.`, 422, undefined, { profile: `Velg en agentprofil i ${team}.` });
    if (f.some((x) => x.startsWith("spec.workloads")))
      return fail(`Velg 1 til 20 apper i ${team}.`, 422, undefined, { workloads: `Velg 1 til 20 apper i ${team}.` });
    return fail("Fleet godtok ikke endringen. Last inn siden på nytt og prøv igjen.", 422);
  }
  return fail("Vi får ikke kontakt med Fleet akkurat nå. Prøv igjen om litt.", 502);
}

export function bindingFailure(err: unknown) {
  const fce = err instanceof FleetControlError ? err : null;
  const status = fce?.status ?? 0;
  if (status === 401) return fail("Du er logget ut. Last inn siden på nytt og logg inn.", 401);
  const text = reasonEntry(fce?.reason)?.binding;
  if (text) return fail(text, status);
  if (status === 403) return fail(REASONS.NotOperatorTeam.binding, 403);
  if (status === 404) return fail(REASONS.NotFound.binding, 404);
  if (status === 409) return fail("Noen andre har endret tilgangen. Last inn siden på nytt.", 409);
  if (status === 400 || status === 422) {
    if (fce?.fields.includes("spec.teams"))
      return fail("Skriv 1 til 50 teamnavn med små bokstaver, tall og bindestrek.", 422, undefined, {
        teams: "Skriv 1 til 50 teamnavn med små bokstaver, tall og bindestrek.",
      });
    return fail("Fleet godtok ikke skjemaet. Sjekk feltene og prøv igjen.", 422, fce?.detail);
  }
  return fail("Vi får ikke kontakt med Fleet akkurat nå. Prøv igjen om litt.", 502);
}
