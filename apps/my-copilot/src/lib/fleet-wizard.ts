// The /fleet registration wizard's state, per-step validation and the spec it
// submits. No server imports: the wizard (a client component) and /api/fleet use it.
import type { MCPServerSpec, RegistryEntry } from "@/lib/fleet-control";
import { isGatewayUrl } from "@/components/detail-drawer/mcp-meta";
import { isName } from "@/lib/fleet-names";
import { EFFECT } from "@/lib/mcp-labels";
import { APPROVER } from "@/lib/fleet-approval";
import type { DiscoveredTool } from "@/lib/fleet-tools";

export type Risk = "read" | "propose" | "write";
export const RISKS: Risk[] = ["read", "propose", "write"];
export const DATA_CATEGORIES = ["Aapen", "Intern", "Fortrolig"] as const;
/** fleet-control's toolNameRegex (seed.go), the charset the gateway routes on. */
export const TOOL_NAME = /^[A-Za-z0-9_.-]{1,128}$/;
export const MAX_TOOLS = 256;
const MAX_ROS_BYTES = 512;
const MAX_README_BYTES = 64 << 10;

export type WizardTool = {
  name: string;
  description?: string;
  allowed: boolean;
  /** "" follows defaultRisk. */
  risk: Risk | "";
  /** From annotations: hints for the labels, never a decision. */
  destructive?: boolean;
  suggested?: Risk;
};

export type WizardState = {
  team: string;
  name: string;
  app: string;
  url: string;
  tools: WizardTool[];
  defaultRisk: Risk | "";
  rosRef: string;
  dataCategory: string;
  /** spec.consumerAccess (F183); "" is ApproveAll. */
  consumerAccess: string;
  readme: string;
  /** Registry entry (#3330); empty regName means the server is not in the registry. */
  regName: string;
  regTitle: string;
  regDescription: string;
  websiteUrl: string;
  repoUrl: string;
  /** Comma separated. */
  tags: string;
  /** Other public addresses, one per line; the gateway address is added for you. */
  extraRemotes: string;
  /** spec.auth, only without upstream; "" is not set. */
  authMethod: string;
  authNote: string;
};

export const emptyState = (team: string): WizardState => ({
  team,
  name: "",
  app: "",
  url: "",
  tools: [],
  defaultRisk: "",
  rosRef: "",
  dataCategory: "",
  consumerAccess: "",
  readme: "",
  regName: "",
  regTitle: "",
  regDescription: "",
  websiteUrl: "",
  repoUrl: "",
  tags: "",
  extraRemotes: "",
  authMethod: "",
  authNote: "",
});

/** The address fleet-gateway answers on; fleet-control requires it in every registry entry of a route. */
export const gatewayRemote = (team: string, name: string) =>
  `https://fleet-gateway.{{domain_internal}}/mcp/${team}/${name}`;
const GATEWAY_PREFIX = "https://fleet-gateway.{{domain_internal}}";
export const isGatewayRemote = (u?: string) => !!u && u.startsWith(GATEWAY_PREFIX);
export const isRegistryOnly = (spec?: MCPServerSpec) => spec?.upstream === undefined;

const IPV4_LOOPBACK = /^127(\.\d{1,3}){3}$/;
const isLoopback = (u: URL) =>
  u.hostname === "localhost" || u.hostname === "localhost." || u.hostname === "[::1]" || IPV4_LOOPBACK.test(u.hostname);

/** How a registry-only server runs: remote hosts other than loopback make it external, otherwise it is local. */
export function registryRunLabel(registry?: RegistryEntry) {
  const remotes = registry?.remotes ?? [];
  if (!remotes.length) return "Lokal";
  const parsed = remotes.map((r) => ({ r, u: r.url ? URL.parse(r.url) : null }));
  if (parsed.every(({ u }) => u && isLoopback(u))) return "Lokal";
  const pick = parsed.find(({ u }) => !u || !isLoopback(u)) ?? parsed[0];
  const detail = pick.u?.host || pick.r.type;
  return detail ? `Ekstern: ${detail}` : "Ekstern";
}

export const REGISTRY_REQUIRED =
  "En MCP-server uten URL i fleet-gateway må ha en oppføring i registeret. Bruk «Avpubliser» for å fjerne den.";

/** mcp-registry's rules for a name, description and tag (internal/registry/validation.go); fleet-control checks again. */
export const REG_NAME = /^[a-zA-Z0-9][a-zA-Z0-9.-]*\/[a-zA-Z0-9][a-zA-Z0-9._-]*$/;
export const MAX_REG_DESCRIPTION = 100;
const MAX_TAGS = 10;
// mcp-registry's tagRegex. Ten tags and no duplicates are Fleet-only limits (fleet-control validateRegistryExtras).
const TAG = /^[a-z0-9]+(-[a-z0-9]+)*$/;
export const splitList = (s: string, sep: RegExp) =>
  s
    .split(sep)
    .map((x) => x.trim())
    .filter(Boolean);
const httpsUrl = (v: string) => {
  const u = URL.canParse(v) ? new URL(v) : null;
  // fleet-control: https on port 443 only.
  return (
    !!u &&
    u.protocol === "https:" &&
    (u.port === "" || u.port === "443") &&
    !u.username &&
    !u.password &&
    !/[\s{}]/.test(v)
  );
};
const LOOPBACK = /^(localhost|127(\.\d+){3}|\[::1\])$/;
export const newLoopback = (entry: RegistryEntry | null | undefined, held: RegistryEntry | undefined) =>
  !!entry?.remotes?.some(({ url }) => {
    if (!url || !/^http:/i.test(url) || held?.remotes?.some((remote) => remote.url === url)) return false;
    const parsed = URL.parse(url);
    if (!parsed) return false;
    const hostname = parsed.hostname.toLowerCase().replace(/\.$/, "");
    return LOOPBACK.test(hostname) || /^\[::ffff:7f[\da-f]{2}:[\da-f]{1,4}\]$/.test(hostname);
  });

/** An extra address: https, or plain http to loopback for a local IDE server, as fleet-control allows. */
const remoteUrl = (v: string) => {
  const u = URL.canParse(v) ? new URL(v) : null;
  if (u && LOOPBACK.test(u.hostname)) return u.protocol === "http:" && !u.username && !u.password && !/[\s{}]/.test(v);
  return httpsUrl(v);
};

export const STEPS = ["Navn", "Appen bak MCP-serveren", "URL", "Verktøy og risiko", "Data og beskrivelse", "Se over"];
/** The wizard for a server that does not run through Fleet (registry only). */
export const EXTERNAL_STEPS = ["Type og team", "Registeret", "Data og innlogging", "ROS", "Se over"];

/** spec.auth.method (fleet-control servers_validate.go). */
export const AUTH_METHODS = ["oauth", "pat", "none"] as const;
export const AUTH_LABEL: Record<string, [string, string]> = {
  oauth: ["OAuth", "Brukeren logger inn hos leverandøren, for eksempel med Entra ID eller GitHub."],
  pat: ["Personlig token", "Brukeren lager et token hos leverandøren og legger det inn i klienten."],
  none: ["Ingen innlogging", "Alle som når URL-en, kan bruke serveren."],
};
const MAX_AUTH_NOTE = 512;
// fleet-control: no control characters except newline, no surrounding spaces.
const BAD_NOTE = /[\u0000-\u0009\u000b-\u001f\u007f]/;

export function validateAuth(
  s: Pick<WizardState, "authMethod" | "authNote">,
  required: boolean
): Record<string, string> {
  const e: Record<string, string> = {};
  if (s.authMethod ? !(AUTH_METHODS as readonly string[]).includes(s.authMethod) : required)
    e.authMethod = "Velg hvordan brukerne logger inn.";
  if (s.authNote && !s.authMethod) e.authMethod = "Velg hvordan brukerne logger inn, eller fjern merknaden.";
  if (bytes(s.authNote) > MAX_AUTH_NOTE || BAD_NOTE.test(s.authNote))
    e.authNote = "Merknaden kan være høyst 512 byte, uten tabulator eller andre kontrolltegn.";
  return e;
}

/** spec.auth from the form, or undefined when no method is chosen (older fleet-control refuses the field). */
export const toAuth = (s: Pick<WizardState, "authMethod" | "authNote">): MCPServerSpec["auth"] =>
  s.authMethod ? { method: s.authMethod, ...(s.authNote.trim() && { note: s.authNote.trim() }) } : undefined;

/** A registry name outside the team's own prefixes: only for a server without upstream, and team copilot approves it. */
export function externalName(name: string, team: string) {
  const n = name.trim().toLowerCase();
  return !!n && !n.startsWith(`no.nav.${team}/`) && n !== `io.github.navikt/${team}`;
}
/** Another team's Nav prefix: fleet-control always refuses it. */
const otherNavName = (name: string, team: string) => {
  const n = name.trim().toLowerCase();
  return /^(no\.nav[./]|io\.github\.navikt)/.test(n) && externalName(n, team);
};
/** The Fleet name of an external server: the part after the slash, as fleet-control requires. */
export const nameFromRegistry = (regName: string) =>
  regName
    .slice(regName.lastIndexOf("/") + 1)
    .trim()
    .toLowerCase();

/** Field errors for one step (1-based) of the external wizard. fleet-control checks everything again. */
export function validateExternalStep(step: number, s: WizardState): Record<string, string> {
  const e: Record<string, string> = {};
  switch (step) {
    case 1:
      if (!isName(s.team)) e.team = "Velg et team.";
      break;
    case 2: {
      Object.assign(e, validateRegistry(s, true, true));
      const name = s.regName.trim();
      if (!e.regName && otherNavName(name, s.team))
        e.regName = `Navn under no.nav. og io.github.navikt tilhører teamet i navnet. Bruk no.nav.${s.team}/<navn> eller et navn utenfor Nav.`;
      else if (!e.regName && !isName(s.name))
        e.regName =
          "Delen etter skråstreken blir navnet i Fleet. Den kan bare ha bokstaver, tall og bindestrek, høyst 63 tegn.";
      if (!e.extraRemotes && splitList(s.extraRemotes, /\n/).some((u) => !u.startsWith("https://")))
        e.extraRemotes = "Bruk https-URL-er. En lokal server kan ikke registreres her.";
      break;
    }
    case 3:
      Object.assign(e, validateData(s), validateAuth(s, true));
      break;
    case 4:
      if (!s.rosRef.trim()) e.rosRef = "Lim inn lenken til ROS-en for MCP-serveren.";
      else if (s.rosRef !== s.rosRef.trim() || bytes(s.rosRef) > MAX_ROS_BYTES)
        e.rosRef = "Lenken til ROS-en kan være høyst 512 tegn, uten mellomrom først eller sist.";
      break;
  }
  return e;
}

/** The level a tool ends up on: its own, else defaultRisk, else write. */
export const effectiveRisk = (t: WizardTool, d: Risk | ""): Risk => t.risk || d || "write";

const bytes = (s: string) => new TextEncoder().encode(s).length;

/**
 * Field errors for one step (1-based); empty means the step is done. Field
 * keys match the form fields and /api/fleet's error fields. fleet-control
 * checks everything again.
 */
export function validateStep(step: number, s: WizardState, opts: { requireRos: boolean }): Record<string, string> {
  const e: Record<string, string> = {};
  switch (step) {
    case 1:
      if (!isName(s.team)) e.team = "Velg et team.";
      if (!s.name) e.name = "Skriv et navn.";
      else if (!isName(s.name)) e.name = "Navnet kan bare ha små bokstaver, tall og bindestrek, høyst 63 tegn.";
      break;
    case 2:
      if (!s.app) e.app = "Velg appen som kjører MCP-serveren.";
      else if (!isName(s.app)) e.app = "Appnavnet kan bare ha små bokstaver, tall og bindestrek.";
      break;
    case 3: {
      let u: URL | null = null;
      try {
        u = new URL(s.url);
      } catch {
        // handled below
      }
      if (!s.url) e.url = "Skriv den interne URL-en.";
      else if (!u || u.protocol !== "http:" || u.search || u.hash || s.url.includes("?") || s.url.includes("#"))
        e.url = `URL-en må begynne med http:// og gå til appen i ${s.team || "teamet"}, uten ? eller #.`;
      break;
    }
    case 4: {
      const names = s.tools.map((t) => t.name);
      if (s.tools.some((t) => !TOOL_NAME.test(t.name)))
        e.tools = "Verktøynavn kan bare ha bokstaver, tall, _, . og -, høyst 128 tegn.";
      else if (new Set(names).size !== names.length) e.tools = "Hvert verktøy kan bare stå én gang.";
      else if (!s.tools.some((t) => t.allowed)) e.tools = "Kryss av for minst ett verktøy.";
      else if (s.tools.filter((t) => t.allowed).length > MAX_TOOLS)
        e.tools = `Du kan tillate høyst ${MAX_TOOLS} verktøy.`;
      if (!s.defaultRisk) e.defaultRisk = "Velg hva verktøyene gjør som standard.";
      if (s.rosRef !== s.rosRef.trim() || bytes(s.rosRef) > MAX_ROS_BYTES)
        e.rosRef = "Lenken til ROS-en kan være høyst 512 tegn, uten mellomrom først eller sist.";
      else if (
        opts.requireRos &&
        !s.rosRef &&
        s.tools.some((t) => t.allowed && effectiveRisk(t, s.defaultRisk) === "write")
      )
        e.rosRef =
          "Verktøy som skriver krever en ROS i prod. Lim inn lenken, eller sett verktøy som ikke skriver til «Leser» eller «Foreslår».";
      break;
    }
    case 5:
      Object.assign(e, validateData(s), validateRegistry(s));
      break;
  }
  return e;
}

export function validateData(
  s: Pick<WizardState, "dataCategory" | "readme"> & Partial<Pick<WizardState, "consumerAccess">>
): Record<string, string> {
  const e: Record<string, string> = {};
  if (!(DATA_CATEGORIES as readonly string[]).includes(s.dataCategory)) e.dataCategory = "Velg en datakategori.";
  if (bytes(s.readme) > MAX_README_BYTES) e.readme = "Beskrivelsen kan være høyst 64 KiB.";
  if (s.consumerAccess === "Open" && !openAllowed(s.dataCategory)) e.consumerAccess = OPEN_REFUSED;
  return e;
}

export function validateRegistryOnly(s: WizardState, requireRemotes: boolean): Record<string, string> {
  const e = { ...validateData(s), ...validateRegistry(s, true, requireRemotes) };
  // This form has no level field: put the refusal on the data category the person just changed.
  if (e.consumerAccess) {
    e.dataCategory = `${OPEN_REFUSED} Fortrolige data krever minst «Godkjenn skriving». Endre nivået først.`;
    delete e.consumerAccess;
  }
  if (bytes(s.rosRef.trim()) > MAX_ROS_BYTES) e.rosRef = "Lenken til ROS-en kan være høyst 512 byte.";
  // Optional on edit: an entry from before spec.auth keeps working without one.
  Object.assign(e, validateAuth(s, false));
  return e;
}

export function validateRegistry(s: WizardState, registryOnly = false, requireRemotes = false): Record<string, string> {
  const e: Record<string, string> = {};
  const name = s.regName.trim();
  if (!name) return registryOnly ? { regName: REGISTRY_REQUIRED } : e;
  if (!REG_NAME.test(name) || name.length > 200)
    e.regName = registryOnly
      ? "Skriv et registernavn med prefiks og navn, skilt med skråstrek."
      : `Navnet må ha formen no.nav.${s.team || "team"}/navn, med bokstaver, tall, punktum og bindestrek.`;
  else if (registryOnly && name.slice(name.lastIndexOf("/") + 1).toLowerCase() !== s.name)
    e.regName = `Navnet etter skråstreken må være ${s.name}. Teamet kan bruke formen no.nav.${s.team}/${s.name}${s.name === s.team ? ` eller io.github.navikt/${s.team}` : ""}.`;
  const d = s.regDescription.trim();
  if (!d || bytes(d) > MAX_REG_DESCRIPTION) e.regDescription = "Skriv en beskrivelse på 1 til 100 tegn.";
  if (bytes(s.regTitle.trim()) > 100) e.regTitle = "Tittelen kan være høyst 100 byte.";
  if (s.websiteUrl.trim() && !httpsUrl(s.websiteUrl.trim())) e.websiteUrl = "Nettsiden må være en https-URL.";
  if (s.repoUrl.trim() && !httpsUrl(s.repoUrl.trim())) e.repoUrl = "Repoet må være en https-URL.";
  const tags = splitList(s.tags, /,/);
  if (tags.length > MAX_TAGS || !tags.every((t) => TAG.test(t)) || new Set(tags).size !== tags.length)
    e.tags = `Høyst ${MAX_TAGS} tagger med små bokstaver, tall og bindestrek, skilt med komma.`;
  const remotes = splitList(s.extraRemotes, /\n/);
  if (registryOnly && requireRemotes && !remotes.length) e.extraRemotes = "Skriv minst én URL.";
  else if (registryOnly && remotes.some((r) => isGatewayRemote(r) || isGatewayUrl(r)))
    e.extraRemotes = "En URL via fleet-gateway krever at MCP-serveren kjører gjennom Fleet.";
  else if (remotes.length > 10 || !remotes.every((r) => remoteUrl(r) && !isGatewayRemote(r)))
    e.extraRemotes =
      "Én https-URL per linje (eller http://localhost for en lokal server), høyst 10." +
      (registryOnly ? "" : " URL-en via fleet-gateway legges til for deg.");
  return e;
}

/** The registry entry the form describes, or undefined when regName is empty. */
export function toRegistry(s: WizardState, registryOnly = false): MCPServerSpec["registry"] {
  if (!s.regName.trim()) return undefined;
  const tags = splitList(s.tags, /,/);
  return {
    name: s.regName.trim(),
    ...(s.regTitle.trim() && { title: s.regTitle.trim() }),
    description: s.regDescription.trim(),
    ...(s.websiteUrl.trim() && { websiteUrl: s.websiteUrl.trim() }),
    ...(s.repoUrl.trim() && { repository: { url: s.repoUrl.trim(), source: "github" } }),
    ...(tags.length && { tags }),
    remotes: [...(registryOnly ? [] : [gatewayRemote(s.team, s.name)]), ...splitList(s.extraRemotes, /\n/)].map(
      (url) => ({
        type: "streamable-http",
        url,
      })
    ),
  };
}

export function toRegistryOnlySpec(s: WizardState): MCPServerSpec {
  return {
    dataCategory: s.dataCategory,
    ...(s.readme.trim() && { readme: s.readme }),
    ...(s.rosRef.trim() && { rosRef: s.rosRef.trim() }),
    // No field for it on this form; the held level goes back unchanged.
    ...(s.consumerAccess && { consumerAccess: s.consumerAccess }),
    ...(toAuth(s) && { auth: toAuth(s) }),
    registry: toRegistry(s, true),
  };
}

/** Registry fields a v1 PUT may clear with null; an omitted field keeps the held value. */
export const CLEARABLE_REGISTRY_FIELDS = ["title", "websiteUrl", "repository", "tags"] as const;

const EDITED_REGISTRY_FIELDS = ["name", "title", "description", "websiteUrl", "repository", "tags", "remotes"];

/**
 * The form builds a placeholder version and may send no remotes; the legacy callers keep the held version and
 * the held remotes, as before mergeHeld honoured submitted values.
 */
export const formEntry = (entry: RegistryEntry, held: RegistryEntry | undefined): RegistryEntry => ({
  ...entry,
  version: held?.version ?? entry.version,
  remotes: entry.remotes?.length ? entry.remotes : undefined,
});

/** Preserve metadata the form cannot edit, including on any retained address. */
export function mergeHeld(held: RegistryEntry | undefined, entry: RegistryEntry, registryOnly = false): RegistryEntry {
  const heldRepo = held?.repository;
  const submitted = entry.remotes ?? [];
  const wanted = new Set(submitted.map((r) => r.url));
  const kept = (held?.remotes ?? []).filter((r) => r.url && wanted.has(r.url));
  const have = new Set(kept.map((r) => r.url));
  // The first remote is the default. Only the registry-only form shows and can reorder all addresses.
  const remotes = registryOnly
    ? submitted.map((r) => {
        const index = kept.findIndex((held) => held.url === r.url);
        return index === -1 ? r : kept.splice(index, 1)[0];
      })
    : [...kept, ...submitted.filter((r) => !have.has(r.url))];
  return {
    ...Object.fromEntries(Object.entries(held ?? {}).filter(([k]) => !EDITED_REGISTRY_FIELDS.includes(k))),
    ...entry,
    version: entry.version ?? held?.version,
    remotes:
      registryOnly && entry.remotes === undefined && !remotes.length && !held?.remotes?.length
        ? held?.remotes
        : remotes,
    // Fleet treats an empty tag list and an omitted one as different values during approval.
    ...(registryOnly &&
      held &&
      "tags" in held &&
      !held.tags?.length &&
      entry.tags === undefined && { tags: held.tags }),
    ...(entry.repository && {
      repository: heldRepo?.url === entry.repository.url ? heldRepo : entry.repository,
    }),
  };
}

/** The first step with an error, or 0 when every step is done. */
export function firstInvalidStep(s: WizardState, opts: { requireRos: boolean }): number {
  for (let i = 1; i <= 5; i++) if (Object.keys(validateStep(i, s, opts)).length) return i;
  return 0;
}

/** The spec for fleet-control: only allowed tools, and toolRisk only where a tool differs from defaultRisk. */
export function toSpec(s: WizardState): MCPServerSpec {
  const allowed = s.tools.filter((t) => t.allowed);
  const toolRisk = Object.fromEntries(
    allowed.filter((t) => t.risk && t.risk !== s.defaultRisk).map((t) => [t.name, t.risk])
  );
  const docs = allowed.filter((t) => t.description).map((t) => ({ name: t.name, description: t.description }));
  return {
    dataCategory: s.dataCategory,
    upstream: { app: s.app, url: s.url.trim() },
    allowedTools: allowed.map((t) => t.name),
    ...(docs.length && { tools: docs }),
    ...(s.defaultRisk && { defaultRisk: s.defaultRisk }),
    // Always sent, so the BFF can tell «Godkjenn alle» from an older form that does not know the field.
    consumerAccess: s.consumerAccess || "ApproveAll",
    ...(Object.keys(toolRisk).length && { toolRisk }),
    ...(s.rosRef && { rosRef: s.rosRef }),
    ...(s.readme.trim() && { readme: s.readme }),
    ...(toRegistry(s) && { registry: toRegistry(s) }),
  };
}

// Servers behind fleet-gateway run remotely, so write is «Utfører», never «Endrer filer».
export const RISK_LABEL: Record<Risk, string> = {
  read: EFFECT.read.label,
  propose: EFFECT.propose.label,
  write: EFFECT.acts.label,
};
/** spec.consumerAccess (F183), loosest first. Mirrors AccessLevelRank in fleet-control's model/escalation.go. */
export const CONSUMER_ACCESS = ["Open", "ApproveWrites", "ApproveAll"] as const;
export const ACCESS_LABEL: Record<string, [string, string]> = {
  Open: ["Åpen", "Agentprofiler fra andre team får tilgang til verktøyene de ber om, uten at dere godkjenner."],
  ApproveWrites: [
    "Godkjenn skriving",
    "Agentprofiler som bare ber om verktøy med risikonivået «Leser», får tilgang uten at dere godkjenner. Andre må dere godkjenne. Med fortrolige data godkjenner dere alle.",
  ],
  ApproveAll: ["Godkjenn alle", "Dere godkjenner hver agentprofil fra andre team før den får tilgang."],
};
export const accessLabel = (a?: string) => ACCESS_LABEL[a || "ApproveAll"]?.[0] ?? a;
export const accessRank = (a?: string) => ["ApproveAll", "ApproveWrites", "Open"].indexOf(a || "ApproveAll");
/** Open is only for data below Fortrolig; a missing category counts as the strictest (openDataCategory). */
export const openAllowed = (dataCategory?: string) => dataCategory === "Aapen" || dataCategory === "Intern";
/** For someone picking a server for an agent profile. Mirrors levelCovers: above Intern every profile needs consent. */
export const consumerHint = (access?: string, dataCategory?: string) =>
  !openAllowed(dataCategory) || accessRank(access) < 1
    ? "Hver agentprofil må godkjennes av teamet bak serveren."
    : access === "Open"
      ? "Agentprofiler får tilgang uten godkjenning."
      : "Profiler som bare leser, får tilgang uten godkjenning. Andre må godkjennes.";
export const OPEN_REFUSED = "Bare servere med åpne eller interne data kan ha nivået «Åpen».";

export const DATA_LABEL: Record<string, [string, string]> = {
  Aapen: ["Åpne data", "Kan deles med alle, også utenfor Nav. For eksempel offentlige kodeverk og regelverk."],
  Intern: [
    "Interne data",
    "For ansatte i Nav. Ikke personopplysninger og ikke taushetsbelagt. For eksempel interne rutiner og systemdokumentasjon.",
  ],
  Fortrolig: [
    "Fortrolige data",
    "Kan skade personer eller Nav hvis det kommer på avveie, for eksempel personopplysninger. Velg Fortrolige data hvis du er i tvil.",
  ],
};

const isRisk = (r: unknown): r is Risk => typeof r === "string" && (RISKS as string[]).includes(r);

/** The edit form's state from the spec fleet-control holds. No defaultRisk means write (#2968), so say so. */
export function fromSpec(team: string, name: string, spec: MCPServerSpec = {}): WizardState {
  const docs = new Map((spec.tools ?? []).map((d) => [d.name, d.description]));
  const r = spec.registry ?? {};
  return {
    team,
    name,
    app: spec.upstream?.app ?? "",
    url: spec.upstream?.url ?? "",
    tools: (spec.allowedTools ?? []).map((t) => {
      const r = spec.toolRisk?.[t];
      return { name: t, description: docs.get(t), allowed: true, risk: isRisk(r) ? r : "" };
    }),
    defaultRisk: isRisk(spec.defaultRisk) ? spec.defaultRisk : "write",
    rosRef: spec.rosRef ?? "",
    dataCategory: spec.dataCategory ?? "",
    consumerAccess: spec.consumerAccess ?? "",
    readme: spec.readme ?? "",
    regName: r.name ?? "",
    regTitle: r.title ?? "",
    regDescription: r.description ?? "",
    websiteUrl: r.websiteUrl ?? "",
    repoUrl: r.repository?.url ?? "",
    tags: (r.tags ?? []).join(", "),
    extraRemotes: (r.remotes ?? [])
      .map((x) => x.url ?? "")
      .filter((u) => u && (isRegistryOnly(spec) || !isGatewayRemote(u)))
      .join("\n"),
    authMethod: spec.auth?.method ?? "",
    authNote: spec.auth?.note ?? "",
  };
}

/**
 * «Hent verktøy» into the list: a tool already there keeps its tick and level and gets the new hints; a new
 * tool gets the server's level and starts unticked if it can change something. Tools the server no longer
 * lists stay, so nothing allowed disappears without the team seeing it.
 */
export function mergeDiscovered(tools: WizardTool[], found: DiscoveredTool[]): WizardTool[] {
  const known = new Map(tools.map((t) => [t.name, t]));
  const seen = new Set(found.map((f) => f.name));
  return [
    ...found.map((f): WizardTool => {
      const hints = { suggested: f.suggestedRisk, destructive: f.destructive };
      const old = known.get(f.name);
      if (old) return { ...old, description: f.description ?? old.description, ...hints };
      const writes = f.destructive || f.suggestedRisk === "write";
      return { name: f.name, description: f.description, allowed: !writes, risk: f.suggestedRisk, ...hints };
    }),
    ...tools.filter((t) => !seen.has(t.name)),
  ];
}

/** narrows: a stricter consumer level, shown as «Strammer inn» when the generation waits anyway. */
export type SpecChange = { text: string; approval: boolean; narrows?: boolean };

/** The tag on one change. One change that needs team copilot holds the whole generation, so nothing in it publishes at once. */
export const changeTag = (c: SpecChange, waits: boolean) =>
  c.approval
    ? `Må godkjennes av ${APPROVER}`
    : !waits
      ? "Publiseres med en gang"
      : c.narrows
        ? "Strammer inn"
        : `Venter på ${APPROVER}`;

/** Each tool's level as fleet-control resolves it: toolRisk, else defaultRisk, else write. */
export const levels = (s: MCPServerSpec) => {
  const overrides = new Map(Object.entries(s.toolRisk ?? {}));
  return new Map((s.allowedTools ?? []).map((t) => [t, overrides.get(t) ?? (s.defaultRisk || "write")]));
};
export const riskLabel = (r: string) => (isRisk(r) ? RISK_LABEL[r] : r);
const dataLabel = (c?: string) => (c && DATA_LABEL[c]?.[0]) || c || "ingen";

// Match Go's JSON comparison: object key order is irrelevant, array order is meaningful.
export const jsonValue = (value: unknown) =>
  JSON.stringify(value, (_, v) =>
    v && typeof v === "object" && !Array.isArray(v)
      ? Object.fromEntries(
          Object.keys(v)
            .sort()
            .map((key) => [key, v[key]])
        )
      : v
  );
const SAFE_REGISTRY_FIELDS = ["title", "description", "version", "websiteUrl", "repository"];

/**
 * What an edit changes against the published spec, and which changes team copilot must approve. Mirrors
 * Classify in apps/fleet-control/internal/model/escalation.go; fleet-control decides, this only previews.
 * published undefined: no published version (or revoked), so everything waits for approval.
 */
export function specChanges(published: MCPServerSpec | undefined, next: MCPServerSpec, team?: string): SpecChange[] {
  if (!published) return [{ text: "Ingen versjon er publisert ennå", approval: true }];
  const out = changesOf(published, next);
  // fleet-control: on a server with an external name, every change waits for team copilot.
  const external = !!team && isRegistryOnly(next) && externalName(next.registry?.name ?? "", team);
  return external ? out.map((c) => ({ ...c, approval: true })) : out;
}

const CATEGORY_RANK: Record<string, number> = { Aapen: 1, Intern: 2, Fortrolig: 3, "": 4 };
const categoryRank = (c?: string) => CATEGORY_RANK[c ?? ""] ?? 5;

function changesOf(published: MCPServerSpec, next: MCPServerSpec): SpecChange[] {
  const out: SpecChange[] = [];
  const [p, n] = [published.upstream, next.upstream];
  if (p?.app !== n?.app) out.push({ text: `App: ${p?.app ?? "ingen"} til ${n?.app}`, approval: true });
  if (p?.url !== n?.url) out.push({ text: `Intern URL: ${p?.url ?? "ingen"} til ${n?.url}`, approval: true });
  const [pl, nl] = [levels(published), levels(next)];
  for (const [t, r] of nl) {
    const old = pl.get(t);
    if (old === undefined) out.push({ text: `Nytt verktøy: ${t} (${riskLabel(r)})`, approval: true });
    else if (old !== r) out.push({ text: `${t}: ${riskLabel(old)} til ${riskLabel(r)}`, approval: true });
  }
  for (const t of pl.keys()) if (!nl.has(t)) out.push({ text: `Fjernet verktøy: ${t}`, approval: false });
  if ((published.dataCategory ?? "") !== (next.dataCategory ?? ""))
    // Mirrors fleet-control: without upstream on both sides only a raise needs approval; setting a class where none
    // was counts as a raise unless it is Aapen.
    out.push({
      text: `Datakategori: ${dataLabel(published.dataCategory)} til ${dataLabel(next.dataCategory)}`,
      approval:
        published.upstream || next.upstream
          ? !(!published.dataCategory && next.dataCategory === "Fortrolig")
          : published.dataCategory
            ? categoryRank(next.dataCategory) > categoryRank(published.dataCategory)
            : next.dataCategory !== "Aapen",
    });
  if (jsonValue(published.auth ?? null) !== jsonValue(next.auth ?? null))
    // Adding a sign-in method tells the approver more; changing or removing one needs approval.
    out.push({ text: next.auth ? "Innlogging" : "Innloggingen er fjernet", approval: !!published.auth });
  if (accessRank(published.consumerAccess) !== accessRank(next.consumerAccess))
    // A looser level gives other teams more access: team copilot approves it (F183).
    out.push({
      text: `Tilgang for andre team: ${accessLabel(published.consumerAccess)} til ${accessLabel(next.consumerAccess)}`,
      approval: accessRank(next.consumerAccess) > accessRank(published.consumerAccess),
      narrows: accessRank(next.consumerAccess) < accessRank(published.consumerAccess),
    });
  if ((published.rosRef ?? "") !== (next.rosRef ?? ""))
    // Adding a ROS gives no access; changing or removing one does.
    out.push({ text: next.rosRef ? "Ny lenke til ROS" : "Lenken til ROS er fjernet", approval: !!published.rosRef });
  if ((published.readme ?? "") !== (next.readme ?? "")) out.push({ text: "Beskrivelsen", approval: false });
  // Mirrors safeRegistryFields (#3347): title, description, website and repo publish at once; name, tags and remotes need team copilot.
  const [pr, nr] = [published.registry, next.registry];
  const pairs = (r?: MCPServerSpec["registry"]) => [...new Set((r?.remotes ?? []).map((x) => x.url))].sort();
  const gated = (r?: MCPServerSpec["registry"]) => r && JSON.stringify([r.name, r.tags, pairs(r)]);
  const text = (r?: MCPServerSpec["registry"]) =>
    r && JSON.stringify([r.title, r.description, r.websiteUrl, r.repository?.url]);
  if (!pr && nr) out.push({ text: "Oppføring i MCP-registeret", approval: true });
  else if (pr && !nr) out.push({ text: "Oppføringen i MCP-registeret er fjernet", approval: true });
  else if (pr && nr && isRegistryOnly(published) && isRegistryOnly(next)) {
    const before = new Map(Object.entries(pr));
    const after = new Map(Object.entries(nr));
    const changed = [...new Set([...before.keys(), ...after.keys()])].filter(
      (key) => jsonValue(before.get(key)) !== jsonValue(after.get(key))
    );
    if (changed.length)
      out.push({
        text: "Oppføringen i MCP-registeret",
        approval: changed.some((key) => !SAFE_REGISTRY_FIELDS.includes(key)),
      });
  } else if (pr && nr && (gated(pr) !== gated(nr) || text(pr) !== text(nr)))
    out.push({ text: "Oppføringen i MCP-registeret", approval: gated(pr) !== gated(nr) });
  // Only tools both versions allow: a removed tool's description going with it is not news.
  const docs = (x: MCPServerSpec) => JSON.stringify((x.tools ?? []).filter((d) => pl.has(d.name) && nl.has(d.name)));
  if (docs(published) !== docs(next)) out.push({ text: "Beskrivelser av verktøy", approval: false });
  return out;
}
