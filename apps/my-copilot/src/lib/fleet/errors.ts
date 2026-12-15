import { NextResponse } from "next/server";
import { FleetControlError } from "@/lib/fleet-control";
import { OPEN_REFUSED } from "@/lib/fleet-wizard";
import { isName } from "@/lib/fleet-names";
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
// fleet-control's two RollbackTargetNotApproved refusals share a reason; only the level one says this (F183).
const LOOSER_LEVEL_ROLLBACK = "gives other teams more access without consent";
export const LOOSER_LEVEL_ROLLBACK_TEXT =
  "Versjonen gir andre team mer tilgang enn den som gjelder nå. Send den inn som en ny versjon, så kan team copilot godkjenne den.";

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
    case "spec.consumerAccess":
      return ["consumerAccess", detail.includes("cannot be Open") ? OPEN_REFUSED : "Velg et nivå fra listen."];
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
        "regName",
        `Navnet i MCP-registeret kan ikke brukes av ${team}. Bruk no.nav.${team}/<navn> eller io.github.navikt/${team}. Et leverandørnavn, som com.atlassian/mcp, kan bare brukes for en ekstern MCP-server registrert her på siden.`,
      ];
    case "spec.auth":
    case "spec.auth.method":
      return ["authMethod", "Velg hvordan brukerne logger inn. Innlogging gjelder bare eksterne MCP-servere."];
    case "spec.auth.note":
      return [
        "authNote",
        "Merknaden er for lang eller har tegn som ikke er tillatt. Den kan være høyst 512 byte (æ, ø og å teller som to) og ikke ha tabulator eller andre kontrolltegn.",
      ];
    case "spec.upstream.url":
      return [
        "url",
        `Den interne URL-en må gå til appen i ${team}, for eksempel http://min-app.${team}/mcp, uten ? eller #.`,
      ];
    case "spec.registry.remotes":
      return ["extraRemotes", "Hver URL må være https, uten ? eller #, og ikke gå via fleet-gateway."];
    case "spec":
      if (detail.startsWith("registry"))
        return [
          "",
          "Fleet godtok ikke registerfeltene. Sjekk at navn, URL-er og tagger følger reglene, og send inn på nytt.",
        ];
      return null;
    default:
      // Remote-only (fleet-control remoteOnlyRegistry): a key an external server may not publish, or a bad remote.
      if (field.startsWith("spec.registry.remotes"))
        return [
          "extraRemotes",
          "Hver URL må være https, uten ? eller #. En header kan bare ha navn og beskrivelse, aldri en verdi, fordi registeret er offentlig.",
        ];
      if (field.startsWith("spec.registry."))
        return [
          "",
          "En ekstern MCP-server kan bare publisere navn, tittel, beskrivelse, nettside, repo, tagger og URL-er i registeret. Fjern resten og send inn på nytt.",
        ];
      return null;
  }
}

// fleet-control's RemoteURLTaken detail names the other server: "... published by MCP server <ns>/<name>; ...".
// Anchored on the end of the text: the URL comes first and is the submitter's, so it could hold a fake match.
const TAKEN_BY = / is already published by MCP server ([^/\s]+)\/([^;\s]+); use that entry or ask its team$/;

/** The page of the server that already publishes the URL, or undefined. The detail is fleet-control's text: check it. */
export function remoteOwner(detail: string) {
  const m = TAKEN_BY.exec(detail);
  return m && isName(m[1]) && isName(m[2]) ? `/fleet/mcp-servere/${m[1]}/${m[2]}` : undefined;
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
    if (fce?.reason === "RollbackTargetNotApproved" && detail.includes(LOOSER_LEVEL_ROLLBACK))
      return fail(LOOSER_LEVEL_ROLLBACK_TEXT, 409);
    const text = reasonEntry(fce?.reason)?.text;
    if (fce?.reason === "RemoteURLTaken" && text) {
      const existing = remoteOwner(detail);
      return NextResponse.json(
        // No field: the wizard stays on «Se over», where the link to the existing server shows.
        { error: text(ctx), ...(existing && { existing }) },
        { status: 409 }
      );
    }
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

/** Team copilot's approval of an agent profile (F154): each refusal says what to do next. */
export function operatorApprovalFailure(err: unknown, team: string, name: string, generation: number) {
  const fce = err instanceof FleetControlError ? err : null;
  const status = fce?.status ?? 0;
  const reason = fce?.reason ?? "";
  if (status === 403 && reason === "SelfApproval")
    return fail(`Du sendte inn versjon ${generation}. En annen på team copilot må godkjenne den.`, 403);
  if (status === 403) return fail("Bare team copilot kan godkjenne dette.", 403);
  if (status === 404) return fail("Agentprofilen venter ikke lenger på team copilot. Last inn siden på nytt.", 404);
  if (status === 409 && reason === "OperatorApprovalNotNeeded")
    return fail(REASONS.OperatorApprovalNotNeeded.text(), 409);
  if (status === 409)
    return fail(`Versjon ${generation} er endret eller allerede godkjent. Last inn siden på nytt.`, 409);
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
