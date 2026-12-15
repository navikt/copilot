import { NextResponse } from "next/server";
import { getUser, getUserToken } from "@/lib/auth";
import { FleetControlError, fleetApi, requireFleet, type MCPServerSpec, type RegistryEntry } from "@/lib/fleet-control";
import { checkReason } from "@/lib/fleet/reason";
import {
  MAX_TOOLS,
  REGISTRY_REQUIRED,
  CONSUMER_ACCESS,
  RISKS,
  TOOL_NAME,
  gatewayRemote,
  isGatewayRemote,
  isRegistryOnly,
  formEntry,
  validateAuth,
  mergeHeld,
  newLoopback,
  splitList,
  validateData,
  validateRegistry,
  type WizardState,
} from "@/lib/fleet-wizard";
import { isName, isSameOrigin } from "@/lib/fleet-names";
import { jsonObject } from "@/lib/fleet/decode";
import { bindingFailure, fail, failure, operatorApprovalFailure, workloadFailure } from "@/lib/fleet/errors";

/**
 * Writes for /fleet: register, edit, approve, roll back and unpublish an MCP server, and «gi tilgang» to an agent profile. A route
 * handler, not a server action: an action id dies with each deploy (#1804).
 * fleet-control checks team membership and four eyes again with the OBO token.
 */
type Body = Record<string, unknown>;

const str = (b: Body, k: string) => (typeof b[k] === "string" ? (b[k] as string).trim() : "");

/** The wizard's or edit page's spec, or a message when its shape is wrong. Names, levels and sizes only: fleet-control validates the rest. */
type Parsed = Omit<MCPServerSpec, "registry"> & { registry?: RegistryEntry | null };
const BAD_FORM = "Noe er galt med skjemaet. Last inn siden på nytt.";

function parseRegisterSpec(v: unknown, ns: string, name: string): Parsed | string {
  const bad = BAD_FORM;
  if (!jsonObject(v)) return bad;
  const s = v;
  const up = s.upstream;
  if (!jsonObject(up) || typeof up.app !== "string" || !isName(up.app))
    return "App må være små bokstaver, tall og bindestrek, høyst 63 tegn.";
  if (typeof up.url !== "string" || typeof s.dataCategory !== "string" || !s.dataCategory) return bad;
  const tools = s.allowedTools;
  if (
    !Array.isArray(tools) ||
    tools.length === 0 ||
    tools.length > MAX_TOOLS ||
    !tools.every((t) => typeof t === "string" && TOOL_NAME.test(t)) ||
    new Set(tools).size !== tools.length
  )
    return "Verktøynavn kan bare ha bokstaver, tall, _, . og -. Velg minst ett, og hvert navn bare én gang.";
  const isRisk = (r: unknown) => typeof r === "string" && (RISKS as string[]).includes(r);
  if (s.defaultRisk !== undefined && !isRisk(s.defaultRisk)) return bad;
  const toolRisk = s.toolRisk ?? {};
  if (typeof toolRisk !== "object" || !Object.entries(toolRisk).every(([k, r]) => tools.includes(k) && isRisk(r)))
    return bad;
  const docs = s.tools ?? [];
  if (!Array.isArray(docs) || !docs.every((d) => d && typeof d.name === "string" && tools.includes(d.name))) return bad;
  if (s.rosRef !== undefined && typeof s.rosRef !== "string") return bad;
  if (s.consumerAccess !== undefined && !(CONSUMER_ACCESS as readonly unknown[]).includes(s.consumerAccess)) return bad;
  const registry = parseRegistry(s.registry, ns, name);
  if (typeof registry === "string") return registry;
  const readme = typeof s.readme === "string" ? s.readme : "";
  if (new TextEncoder().encode(readme).length > 64 << 10) return "Beskrivelsen kan være høyst 64 KiB.";
  return {
    dataCategory: s.dataCategory,
    upstream: { app: up.app, url: up.url.trim() },
    allowedTools: tools as string[],
    ...(docs.length && {
      tools: (docs as { name: string; description?: unknown }[]).map((d) => ({
        name: d.name,
        ...(typeof d.description === "string" && { description: d.description }),
      })),
    }),
    ...(isRisk(s.defaultRisk) && { defaultRisk: s.defaultRisk as string }),
    ...(Object.keys(toolRisk).length && { toolRisk: toolRisk as Record<string, string> }),
    ...(typeof s.consumerAccess === "string" && { consumerAccess: s.consumerAccess }),
    ...(s.rosRef && { rosRef: s.rosRef as string }),
    ...(readme && { readme }),
    ...(registry !== undefined && { registry }),
  };
}

/** spec.auth from the form: undefined keeps the held one (an older form), so an edit never drops it. */
function parseAuth(v: unknown, held: MCPServerSpec["auth"], required = false): MCPServerSpec["auth"] | string {
  // A new external server needs a sign-in method, as the wizard does.
  if (v === undefined) return required ? "Velg hvordan brukerne logger inn." : held;
  if (!jsonObject(v) || typeof v.method !== "string" || (v.note !== undefined && typeof v.note !== "string"))
    return BAD_FORM;
  const auth = { authMethod: v.method, authNote: strOf(v.note) };
  const error = Object.values(validateAuth(auth, true))[0];
  if (error) return error;
  return { method: v.method, ...(auth.authNote.trim() && { note: auth.authNote.trim() }) };
}

/** A server without upstream. held is {} for a new one: then remotes and a ROS are required, as fleet-control does. */
function parseRegistryOnlySpec(
  v: unknown,
  ns: string,
  name: string,
  held: MCPServerSpec,
  create = false
): Parsed | string {
  if (!jsonObject(v)) return BAD_FORM;
  const s = v;
  if (["upstream", "allowedTools", "tools", "toolRisk", "defaultRisk"].some((key) => key in s))
    return "En MCP-server uten URL i fleet-gateway kan ikke ha en app, intern URL eller verktøy i Fleet.";
  const registry = parseRegistry(s.registry, ns, name, false, create || !!held.registry?.remotes?.length);
  if (typeof registry === "string") return registry;
  if (!registry) return REGISTRY_REQUIRED;
  const dataCategory = strOf(s.dataCategory);
  const readme = strOf(s.readme);
  const error = Object.values(validateData({ dataCategory, readme }))[0];
  if (error) return error;
  if (s.rosRef !== undefined && typeof s.rosRef !== "string") return BAD_FORM;
  // fleet-control requires a ROS for a new name or new remotes; an older form that sends none keeps the held one.
  const rosRef = s.rosRef === undefined ? held.rosRef : strOf(s.rosRef) || undefined;
  if (create && !rosRef) return "Lim inn lenken til ROS-en for MCP-serveren.";
  const auth = parseAuth(s.auth, held.auth, create);
  if (typeof auth === "string") return auth;
  // The form has no level for these; keep the held one so an edit never changes it.
  return {
    dataCategory,
    ...(readme && { readme }),
    rosRef,
    registry,
    consumerAccess: held.consumerAccess,
    // Only when set: an older fleet-control refuses the field.
    ...(auth && { auth }),
  };
}

/** fleet-control stores ApproveAll as unset (same contentHash), so send it that way. */
const storedLevel = (level?: string) => (level === "ApproveAll" ? undefined : level);

/** mcp-registry rejects a snapshot with a loopback (http) remote that has no tools, and the form cannot set tools. */
const LOOPBACK_NEW = "URL-er med http://localhost kan ikke legges til her. Bruk en https-URL.";

const strOf = (v: unknown) => (typeof v === "string" ? v : "");

/**
 * The registry entry from the client's fields. Only the fields the form edits are read, and the same rules as the
 * form apply (validateRegistry); the gateway address is built here, never taken from the client. fleet-control
 * validates names, URLs and tags again.
 */
function parseRegistry(
  v: unknown,
  ns: string,
  name: string,
  gateway = true,
  requireRemotes = false
): RegistryEntry | null | undefined | string {
  // undefined: the form does not know registry, keep what is held. null or an empty name: remove the entry.
  if (v === undefined) return undefined;
  if (v === null) return null;
  const bad = BAD_FORM;
  if (!jsonObject(v)) return bad;
  const r = v;
  if (!gateway && (r.name == null || (typeof r.name === "string" && !r.name.trim()))) return REGISTRY_REQUIRED;
  if (typeof r.name !== "string") return bad;
  const repo = jsonObject(r.repository) ? r.repository : undefined;
  const remotes = r.remotes === undefined ? [] : r.remotes;
  const tags = r.tags === undefined ? [] : r.tags;
  if (
    !Array.isArray(remotes) ||
    !Array.isArray(tags) ||
    !remotes.every((x) => jsonObject(x) && typeof x.url === "string") ||
    !tags.every((t) => typeof t === "string")
  )
    return bad;
  const form = {
    team: ns,
    name,
    regName: strOf(r.name),
    regTitle: strOf(r.title),
    regDescription: strOf(r.description),
    websiteUrl: strOf(r.websiteUrl),
    repoUrl: strOf(repo?.url),
    tags: tags.join(","),
    extraRemotes: remotes
      .map((x) => strOf(x.url))
      .filter((u) => !gateway || !isGatewayRemote(u))
      .join("\n"),
  } as WizardState; // only the registry fields validateRegistry reads
  const errors = Object.values(validateRegistry(form, !gateway, requireRemotes));
  if (errors.length) return errors[0];
  if (!form.regName.trim()) return null;
  const addresses = gateway
    ? [gatewayRemote(ns, name), ...(form.extraRemotes ? form.extraRemotes.split("\n") : [])]
    : splitList(form.extraRemotes, /\n/);
  return {
    name: form.regName.trim(),
    description: form.regDescription.trim(),
    version: "1.0.0",
    remotes: addresses.map((url) => ({ type: "streamable-http", url })),
    ...(form.regTitle.trim() && { title: form.regTitle.trim() }),
    ...(form.websiteUrl.trim() && { websiteUrl: form.websiteUrl.trim() }),
    ...(form.repoUrl.trim() && { repository: { url: form.repoUrl.trim(), source: "github" } }),
    ...(form.tags && { tags: tags.map((t) => (t as string).trim()).filter(Boolean) }),
  };
}

/** The kill switch. namespace "" is the global switch, or with scope "ci" the Git deploy switch. fleet-control checks the operator group again. */
async function killSwitch(b: Body, verb: "engage" | "release") {
  // Only the literal "" is global: a missing or garbled team must never widen a stop to every team.
  const team = b.namespace;
  if (typeof team !== "string" || (team !== "" && !isName(team))) return fail(BAD_FORM, 400);
  // Only the literal "ci", and only without a team: anything else is refused, never read as another switch.
  const ci = b.scope === "ci";
  if ((b.scope !== undefined && !ci) || (ci && team !== "")) return fail(BAD_FORM, 400);
  const reason = str(b, "reason");
  const tooLong = checkReason(reason);
  if (tooLong) return fail(tooLong, 400);
  try {
    await fleetApi.setKillSwitch(team || null, verb, reason, ci);
  } catch (err) {
    if (err instanceof FleetControlError && err.status === 403) return fail("Bare team copilot kan bruke pausen.", 403);
    return failure(err, team, "", NaN, "pausen");
  }
  return NextResponse.json({ href: "/fleet/pause" });
}

/** RuntimeBinding (#3603): propose, approve the generation the page showed, or revoke. fleet-control checks the operator group and four eyes again. */
async function runtimeBinding(b: Body) {
  const clientID = str(b, "clientID");
  if (!isName(clientID))
    return fail("Klient-ID-en må være små bokstaver, tall og bindestrek, for eksempel en UUID.", 400);
  try {
    if (b.action === "bindingPropose") {
      const teams = splitList(str(b, "teams"), /[\s,]+/);
      if (teams.length === 0 || teams.length > 50 || !teams.every(isName))
        return fail("Skriv 1 til 50 teamnavn med små bokstaver, tall og bindestrek.", 400);
      await fleetApi.proposeRuntimeBinding(clientID, teams);
    } else if (b.action === "bindingApprove") {
      // The generation the approver saw, never refetched: a stale view must get 409.
      const raw = str(b, "generation");
      const generation = /^[1-9]\d*$/.test(raw) ? Number(raw) : NaN;
      if (!Number.isSafeInteger(generation)) return fail(BAD_FORM, 400);
      await fleetApi.approveRuntimeBinding(clientID, generation);
    } else {
      await fleetApi.revokeRuntimeBinding(clientID);
    }
  } catch (err) {
    return bindingFailure(err);
  }
  return NextResponse.json({ href: "/fleet/runtime" });
}

const MAX_WORKLOADS = 20;
const generationOf = (raw: unknown) =>
  typeof raw === "number" ? raw : typeof raw === "string" && /^[1-9]\d*$/.test(raw) ? Number(raw) : NaN;

/**
 * App-tilgang (WorkloadBinding, #3762). The form sends apps as "cluster/app"; the namespace is always the team's.
 * Approval sends the generation and hash the page showed, never refetched: a stale view must get 409.
 */
async function workloadBinding(b: Body, ns: string, name: string) {
  const href = `/fleet/app-tilgang/${ns}/${name}`;
  const generation = generationOf(b.generation);
  const operator = b.action === "wbOperatorApprove";
  try {
    switch (b.action) {
      case "wbSubmit": {
        const profile = str(b, "profile");
        if (!isName(profile))
          return fail(`Velg en agentprofil i ${ns}.`, 400, undefined, { profile: `Velg en agentprofil i ${ns}.` });
        const raw = Array.isArray(b.workloads) ? b.workloads : typeof b.workloads === "string" ? [b.workloads] : [];
        const pairs = raw.map((w) => (typeof w === "string" ? w.split("/") : []));
        const unique = new Set(raw);
        if (
          pairs.length === 0 ||
          pairs.length > MAX_WORKLOADS ||
          unique.size !== raw.length ||
          !pairs.every((p) => p.length === 2 && p.every(isName))
        )
          return fail(`Velg 1 til 20 apper i ${ns}.`, 400, undefined, { workloads: `Velg 1 til 20 apper i ${ns}.` });
        const spec = {
          profileRef: { name: profile },
          workloads: pairs.map(([cluster, app]) => ({ cluster, namespace: ns, app })),
        };
        const rv = str(b, "resourceVersion");
        const edit = b.edit === "true" || b.edit === true;
        // /fleet/app-tilgang/{team}/ny is the create page, so a binding named "ny" would have no page.
        if (!edit && name === "ny")
          return fail("Velg et annet navn enn «ny».", 400, undefined, { name: "Velg et annet navn enn «ny»." });
        if (edit) {
          if (!rv) return fail(BAD_FORM, 400);
          await fleetApi.updateBinding(ns, name, rv, spec);
        } else {
          await fleetApi.createBinding(ns, name, spec);
        }
        return NextResponse.json({ href });
      }
      case "wbOperatorApprove": {
        const hash = str(b, "contentHash");
        if (!(Number.isSafeInteger(generation) && generation > 0) || !hash) return fail(BAD_FORM, 400);
        await fleetApi.approveBindingAsOperator(ns, name, generation, hash);
        // Once approved, team copilot's view of the binding is gone: back to the queue.
        return NextResponse.json({ href: "/fleet/app-tilgang" });
      }
      default: {
        const reason = str(b, "reason");
        const tooLong = checkReason(reason);
        if (tooLong) return fail(tooLong, 400);
        await fleetApi.revokeBinding(ns, name, reason);
        return NextResponse.json({ href });
      }
    }
  } catch (err) {
    return workloadFailure(err, ns, name, generation, operator);
  }
}

export async function POST(request: Request) {
  requireFleet();
  // Same check as the other protected API routes: an introspected user, not only a token.
  if (!(await getUser(false)) || !(await getUserToken()))
    return fail("Du er logget ut. Last inn siden på nytt og logg inn.", 401);
  if (!isSameOrigin(request.headers))
    return fail("Vi kunne ikke bekrefte at skjemaet kom fra denne siden. Last inn siden på nytt.", 403);
  const b: unknown = await request.json().catch(() => null);
  if (!jsonObject(b)) return fail("Noe er galt med skjemaet. Last inn siden på nytt.", 400);
  if (b.action === "engage" || b.action === "release") return killSwitch(b, b.action);
  if (b.action === "bindingPropose" || b.action === "bindingApprove" || b.action === "bindingRevoke")
    return runtimeBinding(b);
  const [ns, name] = [str(b, "namespace"), str(b, "name")];
  if (!isName(ns) || !isName(name))
    return fail("Team og navn må være små bokstaver, tall og bindestrek, høyst 63 tegn.", 400);
  if (["wbSubmit", "wbOperatorApprove", "wbRevoke"].includes(b.action as string)) return workloadBinding(b, ns, name);
  const href = `/fleet/mcp-servere/${ns}/${name}`;
  try {
    switch (b.action) {
      case "register": {
        // The wizard sends the spec it built (toSpec or toRegistryOnlySpec in fleet-wizard.ts); check its shape before
        // fleet-control does. No upstream key: an external server, registry only.
        const external = jsonObject(b.spec) && !("upstream" in b.spec);
        const spec = external ? parseRegistryOnlySpec(b.spec, ns, name, {}, true) : parseRegisterSpec(b.spec, ns, name);
        if (typeof spec === "string") return fail(spec, 400);
        if (newLoopback(spec.registry, undefined)) return fail(LOOPBACK_NEW, 400);
        spec.consumerAccess = storedLevel(spec.consumerAccess);
        await fleetApi.createServer(ns, name, { ...spec, registry: spec.registry ?? undefined });
        break;
      }
      case "edit": {
        const rv = str(b, "resourceVersion");
        if (!rv) return fail(BAD_FORM, 400);
        const server = await fleetApi.server(ns, name);
        const heldSpec = server.status.pending?.spec ?? server.spec;
        const registryOnly = isRegistryOnly(heldSpec);
        const spec =
          heldSpec && registryOnly
            ? parseRegistryOnlySpec(b.spec, ns, name, heldSpec)
            : parseRegisterSpec(b.spec, ns, name);
        if (typeof spec === "string") return fail(spec, 400);
        // An older form without the field keeps the held level, so an unrelated edit never narrows it.
        spec.consumerAccess = storedLevel(spec.consumerAccess ?? heldSpec?.consumerAccess);
        const held = heldSpec?.registry;
        if (newLoopback(spec.registry, held)) return fail(LOOPBACK_NEW, 400);
        const registry =
          spec.registry === undefined
            ? held
            : spec.registry && mergeHeld(held, formEntry(spec.registry, held), registryOnly);
        await fleetApi.updateServer(ns, name, rv, { ...spec, registry: registry ?? undefined }, server.metadata);
        break;
      }
      case "approve": {
        const generation = generationOf(b.generation);
        const hash = str(b, "contentHash");
        if (!(Number.isSafeInteger(generation) && generation > 0) || !hash) return fail(BAD_FORM, 400);
        await fleetApi.approveServer(ns, name, generation, hash);
        break;
      }
      case "revoke": {
        const reason = str(b, "reason");
        const tooLong = checkReason(reason);
        if (tooLong) return fail(tooLong, 400);
        // Empty when the page had no published generation. Anything else that is not a version number
        // is refused: dropping it would turn a conditional revoke into an unconditional one.
        const raw: unknown = b.generation;
        const generation =
          typeof raw === "number" ? raw : typeof raw === "string" && /^[1-9]\d*$/.test(raw) ? Number(raw) : NaN;
        const conditional = !(raw === undefined || raw === "");
        if (conditional && !(Number.isSafeInteger(generation) && generation > 0))
          return fail("Noe er galt med skjemaet. Last inn siden på nytt.", 400);
        await fleetApi.revokeServer(ns, name, reason, b.block === true, conditional ? generation : undefined);
        break;
      }
      case "rollback": {
        const [from, to] = [generationOf(b.fromGeneration), generationOf(b.generation)];
        if (!(Number.isSafeInteger(from) && from > 0) || !(Number.isSafeInteger(to) && to > 0))
          return fail(BAD_FORM, 400);
        const reason = str(b, "reason");
        const tooLong = checkReason(reason);
        if (tooLong) return fail(tooLong, 400);
        await fleetApi.rollbackServer(ns, name, from, to, reason);
        break;
      }
      case "grant": {
        // namespace and name are the agent profile; the MCP server is serverNamespace/serverName.
        const [sns, sname] = [str(b, "serverNamespace"), str(b, "serverName")];
        const generation = generationOf(b.generation);
        const hash = str(b, "contentHash");
        if (!isName(sns) || !isName(sname) || !(Number.isSafeInteger(generation) && generation > 0) || !hash)
          return fail(BAD_FORM, 400);
        try {
          await fleetApi.grantAccess(
            ns,
            name,
            generation,
            { group: "fleet.nav.no", kind: "MCPServer", namespace: sns, name: sname },
            hash
          );
        } catch (err) {
          return failure(err, sns, sname, generation, "agentprofilen");
        }
        return NextResponse.json({ href: `/fleet/agenter/${ns}/${name}` });
      }
      case "profileOperatorApprove": {
        // The generation and hash the approver saw, never refetched: a stale view must get 409.
        const raw: unknown = b.generation;
        const generation =
          typeof raw === "number" ? raw : typeof raw === "string" && /^[1-9]\d*$/.test(raw) ? Number(raw) : NaN;
        const hash = str(b, "contentHash");
        if (!(Number.isSafeInteger(generation) && generation > 0) || !hash) return fail(BAD_FORM, 400);
        try {
          await fleetApi.approveProfileAsOperator(ns, name, generation, hash);
        } catch (err) {
          return operatorApprovalFailure(err, ns, name, generation);
        }
        // Team copilot's view of the profile is gone once approved.
        return NextResponse.json({ href: "/fleet/app-tilgang" });
      }
      default:
        return fail("Noe er galt med skjemaet. Last inn siden på nytt.", 400);
    }
  } catch (err) {
    return failure(err, ns, name, Number(b.generation));
  }
  // ?sendt=1 shows the receipt on the MCP server page: «sendt til godkjenning», or «publisert» when nothing waits.
  return NextResponse.json({ href: b.action === "register" || b.action === "edit" ? `${href}?sendt=1` : href });
}
