// The one table of fleet-control refusals, keyed by metav1.Status reason (apps/fleet-control/internal/api/reasons.json).
// Client-safe: no server imports. fleet-contract.test.ts keeps the keys and reasons.json in step.

export type ReasonContext = { team: string; name: string; generation: number };

/** Codes the fleet-v1 service answers with. */
export type V1Code =
  | "stale_precondition"
  | "approval_expired"
  | "already_exists"
  | "registry_name_taken"
  | "blocked"
  | "forbidden"
  | "invalid_credentials"
  | "invalid_request"
  | "invalid_spec"
  | "not_found"
  | "request_too_large"
  | "rate_limited"
  | "dependency_unavailable";

type Entry = {
  /** MCP server and agent profile pages; absent keeps the message picked by HTTP status. */
  text?: (c: ReasonContext) => string;
  /** Team approval of an agent profile, where it differs from text. */
  team?: (c: ReasonContext) => string;
  /** Team copilot approval of a new app (#3674). */
  app?: (c: ReasonContext) => string;
  /** Runtime bindings (fleet-control runtimebinding.go). */
  binding?: string;
  /** fleet-v1 status, code and cause field; absent means out of v1's scope. */
  v1?: readonly [number, V1Code, string?];
};

export const REASONS = {
  AlreadyExists: {
    text: (c) =>
      `Det finnes allerede en MCP-server som heter ${c.name} i ${c.team}. Velg et annet navn, eller åpne den som finnes.`,
    binding:
      "Det finnes allerede en Runtime-tilgang for denne klient-ID-en. Fjern den gamle tilgangen før du foreslår en endring.",
    v1: [409, "already_exists"],
  },
  AlreadyGranted: {
    app: () => "Appen er allerede godkjent.",
    team: () => "Profilen er allerede godkjent av teamet.",
    v1: [409, "already_exists"],
  },
  AlreadyKilling: {},
  AppAlreadyKnown: {
    app: () => "Workloaden er allerede i bruk med samme klient-ID, så teamets godkjenning er nok.",
    text: () => "Workloaden er allerede i bruk med samme klient-ID. Teamets godkjenning er nok.",
  },
  AppNotPreAuthorized: {
    text: () =>
      "Appen som bestiller, har ikke tilgang til fleet-control. Appen må stå i inbound-reglene i Nais-manifestet til fleet-control. Ta kontakt med team copilot.",
    v1: [403, "forbidden"],
  },
  ApproverNoOid: {
    text: () => "Fleet kjenner ikke igjen innloggingen din. Logg ut, logg inn og prøv igjen.",
    binding: "Innloggingen din mangler objekt-ID, som trengs for å sjekke at to personer er med. Logg ut og inn igjen.",
    v1: [403, "forbidden"],
  },
  AutonomousNoMCP: {
    text: () =>
      "En agentprofil «På vegne av team» kan ikke ha MCP-verktøy ennå. Fjern tilgangene, eller velg «På vegne av person».",
  },
  BadRequest: { v1: [400, "invalid_request"] },
  BindingNarrowed: {},
  BindingNotReady: {
    text: () =>
      "Agentprofilen til workloaden er ikke publisert med aktive tilganger. Be teamet få agentprofilen godkjent før appen bestiller jobber.",
  },
  BindingRevoked: {},
  BranchNotProtected: { v1: [403, "forbidden"] },
  ClientIDChanged: {
    text: () =>
      "Klient-ID-en til en workload er endret siden bindingen ble sendt inn. Send inn bindingen på nytt, og be teamet godkjenne den nye klient-ID-en.",
  },
  ClientIDInUse: {
    binding: "Klient-ID-en har allerede en Runtime-tilgang. Fjern den gamle tilgangen før du foreslår en ny.",
    v1: [409, "registry_name_taken", "spec.workloads"],
  },
  ConsoleUnavailable: { v1: [503, "dependency_unavailable"] },
  ContentBlocked: {
    app: (c) => `Innholdet er sperret og kan ikke godkjennes. Noen på ${c.team} må sende inn en endret profil.`,
    v1: [409, "blocked"],
  },
  ContentHashMismatch: {
    app: () => "Profilen er endret siden du åpnet siden. Last inn siden på nytt og se over endringene.",
    v1: [409, "stale_precondition"],
  },
  ContentRefused: {
    text: (c) =>
      `Versjon ${c.generation} har samme innhold som en versjon som er avpublisert eller sperret. Velg en annen versjon.`,
    v1: [409, "blocked"],
  },
  DeclarationMismatch: { v1: [403, "forbidden"] },
  DeclarationMissing: { v1: [403, "forbidden"] },
  Expired: {
    app: (c) => `Versjonen er utløpt. Noen på ${c.team} må sende inn profilen på nytt.`,
    v1: [410, "approval_expired"],
  },
  Forbidden: { v1: [403, "forbidden"] },
  FromGenerationMismatch: {
    text: () => "Den publiserte versjonen er endret siden du åpnet siden. Last inn siden på nytt.",
    v1: [409, "stale_precondition"],
  },
  GenerationBlocked: {
    text: (c) => `Versjon ${c.generation} er sperret og kan ikke brukes igjen.`,
    v1: [409, "blocked"],
  },
  GenerationNotPending: {
    app: () =>
      "Versjonen er endret eller allerede avgjort, kanskje av en annen på team copilot. Last inn siden på nytt.",
    text: () => "Noen andre har endret eller avgjort denne versjonen. Last inn siden på nytt.",
    binding: "Forslaget er endret eller avgjort siden du lastet siden. Last inn siden på nytt og se over det.",
    v1: [409, "stale_precondition"],
  },
  GenerationRevoked: {
    text: (c) => `Versjon ${c.generation} er avpublisert og kan ikke brukes igjen.`,
    binding: "Tilgangen er allerede fjernet.",
    v1: [409, "blocked"],
  },
  GrantNotInGeneration: { v1: [404, "not_found"] },
  GrantRevokedSinceApproval: { v1: [409, "stale_precondition"] },
  IdentityLookupFailed: { v1: [503, "dependency_unavailable"] },
  Invalid: { v1: [400, "invalid_request"] },
  InvalidSnapshot: { v1: [422, "invalid_spec"] },
  IssuerNotConfigured: { v1: [503, "dependency_unavailable"] },
  JobNotActive: {},
  KillSwitchOn: {},
  KindMismatch: { v1: [400, "invalid_request"] },
  LeaseEnded: {},
  McpUnavailable: {},
  MethodNotAllowed: { v1: [400, "invalid_request"] },
  NameMismatch: { v1: [400, "invalid_request"] },
  NamespaceMismatch: { v1: [400, "invalid_request"] },
  NoActiveGrant: { v1: [404, "not_found"] },
  NotFound: { binding: "Fant ikke tilgangen. Last inn siden på nytt.", v1: [404, "not_found"] },
  NotOperatorTeam: {
    app: () => "Bare team copilot kan godkjenne appen som bestiller.",
    binding: "Bare team copilot kan endre Runtime-tilgang.",
    v1: [403, "forbidden"],
  },
  NotPlatformTeam: {
    text: (c) => `Team copilot godkjenner MCP-servere. Versjon ${c.generation} venter på dem.`,
    v1: [403, "forbidden"],
  },
  NotPublished: { v1: [404, "not_found"] },
  NotServerOwnerTeam: { v1: [403, "forbidden"] },
  NotTeamMember: {},
  OperatorApprovalNotNeeded: {
    text: (c) => `Endringen trenger ikke godkjenning fra team copilot. Team ${c.team} godkjenner den alene.`,
  },
  OrdererUnknown: {},
  OverSnapshotBudget: {},
  OverTeamBudget: { v1: [429, "rate_limited"] },
  PersonTokenRequired: {
    app: () => "Fleet kjenner ikke igjen innloggingen din. Logg ut, logg inn og prøv igjen.",
    v1: [401, "invalid_credentials"],
  },
  PrincipalMismatch: {
    text: () => "Agentprofilen er «På vegne av team» og tar ikke imot bestillinger på vegne av en person.",
  },
  ProfilePrincipalChanged: {
    text: (c) => `Agentprofilen har byttet type. Send inn bindingen på nytt, og be team ${c.team} godkjenne den.`,
  },
  ProfileRevoked: {
    app: (c) => `Profilen er avpublisert og kan ikke godkjennes. Noen på ${c.team} må sende inn en ny versjon.`,
    v1: [409, "blocked"],
  },
  ReasonRequired: { v1: [400, "invalid_request"] },
  RegistryNameNotYours: { v1: [409, "registry_name_taken", "spec.registry.name"] },
  RegistryNameTaken: {
    text: () => "Registernavnet er allerede i bruk av en annen MCP-server.",
    v1: [409, "registry_name_taken", "spec.registry.name"],
  },
  RepositoryAlreadyBound: { v1: [409, "already_exists", "spec.repositoryID"] },
  RequestTooLarge: { v1: [413, "request_too_large"] },
  RollbackRevoked: {
    text: () =>
      "MCP-serveren er avpublisert. Bruk «Publiser igjen» og send inn en ny versjon. Den må godkjennes av team copilot.",
    v1: [409, "blocked"],
  },
  RollbackTargetNotApproved: {
    text: (c) =>
      `Team copilot har ikke godkjent versjon ${c.generation}. Du kan bare bruke versjoner team copilot har godkjent.`,
    v1: [400, "invalid_request"],
  },
  RollbackTargetNotEligible: {
    text: (c) =>
      `Versjon ${c.generation} kan ikke brukes igjen. Du kan bare velge en eldre versjon som har vært publisert.`,
    v1: [400, "invalid_request"],
  },
  RosRequired: { v1: [422, "invalid_spec", "spec.rosRef"] },
  SelfApproval: {
    app: () => "Du sendte inn denne versjonen selv. En annen på team copilot må godkjenne appen som bestiller.",
    text: (c) => `Du sendte inn agentprofilen selv. En annen på ${c.team} må godkjenne tilgangen.`,
    team: (c) => `Du sendte inn denne versjonen selv. En annen på ${c.team} må godkjenne den.`,
    binding: "Du foreslo denne Runtime-tilgangen selv. En annen på team copilot må godkjenne den.",
    v1: [403, "forbidden"],
  },
  ServerRevoked: { v1: [409, "blocked"] },
  ServiceUnavailable: { v1: [503, "dependency_unavailable"] },
  StaleResourceVersion: {
    text: () => "Noen andre har endret dette. Last inn siden på nytt.",
    v1: [409, "stale_precondition"],
  },
  SubmitterNotPerson: {
    app: (c) => `Ingen person sendte inn versjon ${c.generation}. Noen på ${c.team} må sende den inn på nytt.`,
    text: (c) => `Ingen person sendte inn versjon ${c.generation}. Noen på ${c.team} må sende den inn på nytt.`,
    v1: [403, "forbidden"],
  },
  WorkloadInUse: {
    text: () =>
      "Workloaden er allerede knyttet til en agentprofil i en annen binding. Fjern den fra den andre bindingen først.",
  },
  Unauthorized: { v1: [401, "invalid_credentials"] },
  UnknownClient: {
    binding:
      "Fleet kjenner ikke denne klient-ID-en ennå. Be team copilot legge den til i konfigurasjonen til fleet-control.",
    v1: [503, "dependency_unavailable"],
  },
  WorkflowNotAllowed: { v1: [403, "forbidden"] },
} satisfies Record<string, Entry>;

export type Reason = keyof typeof REASONS;

/** The entry for a controller-supplied reason; the reason is data, never a property name on the table. */
export const reasonEntry = (reason: string | undefined): Entry | undefined =>
  reason && Object.hasOwn(REASONS, reason) ? (REASONS as Record<string, Entry>)[reason] : undefined;
