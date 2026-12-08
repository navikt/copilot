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
      "Det finnes allerede en tilgang for denne klient-ID-en. Fjern den gamle tilgangen før du foreslår en endring.",
    v1: [409, "already_exists"],
  },
  AlreadyGranted: { team: () => "Profilen er allerede godkjent av teamet.", v1: [409, "already_exists"] },
  AlreadyKilling: {},
  AppNotPreAuthorized: {
    text: () =>
      "Agentappen har ikke tilgang til fleet-control. Appen må stå i inbound-reglene i Nais-manifestet til fleet-control. Ta kontakt med team copilot.",
    v1: [403, "forbidden"],
  },
  ApproverNoOid: {
    text: () => "Fleet kjenner ikke igjen innloggingen din. Logg ut, logg inn og prøv igjen.",
    binding: "Innloggingen din mangler objekt-ID, som trengs for å sjekke at to personer er med. Logg ut og inn igjen.",
    v1: [403, "forbidden"],
  },
  BadRequest: { v1: [400, "invalid_request"] },
  ClientIDInUse: {
    binding: "Klient-ID-en har allerede en tilgang. Fjern den gamle tilgangen før du foreslår en ny.",
    v1: [409, "registry_name_taken", "spec.identity.clientId"],
  },
  ConsoleUnavailable: { v1: [503, "dependency_unavailable"] },
  ContentBlocked: { v1: [409, "blocked"] },
  ContentHashMismatch: { v1: [409, "stale_precondition"] },
  ContentRefused: {
    text: (c) =>
      `Versjon ${c.generation} har samme innhold som en versjon som er avpublisert eller sperret. Velg en annen versjon.`,
    v1: [409, "blocked"],
  },
  Expired: { v1: [410, "approval_expired"] },
  FromGenerationMismatch: {
    text: () => "Den publiserte versjonen er endret siden du åpnet siden. Last inn siden på nytt.",
    v1: [409, "stale_precondition"],
  },
  GenerationBlocked: {
    text: (c) => `Versjon ${c.generation} er sperret og kan ikke brukes igjen.`,
    v1: [409, "blocked"],
  },
  GenerationNotPending: {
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
  MethodNotAllowed: { v1: [400, "invalid_request"] },
  NameMismatch: { v1: [400, "invalid_request"] },
  NamespaceMismatch: { v1: [400, "invalid_request"] },
  NoActiveGrant: { v1: [404, "not_found"] },
  NotFound: { binding: "Fant ikke tilgangen. Last inn siden på nytt.", v1: [404, "not_found"] },
  NotOperatorTeam: { binding: "Bare operatørgruppen kan endre tilgangen for runtime-apper.", v1: [403, "forbidden"] },
  NotPlatformTeam: {
    text: (c) => `Team copilot godkjenner MCP-servere. Versjon ${c.generation} venter på dem.`,
    v1: [403, "forbidden"],
  },
  NotPublished: { v1: [404, "not_found"] },
  NotServerOwnerTeam: { v1: [403, "forbidden"] },
  OrdererUnknown: {},
  OverSnapshotBudget: {},
  OverTeamBudget: { v1: [429, "rate_limited"] },
  PersonTokenRequired: { v1: [401, "invalid_credentials"] },
  ProfileRevoked: { v1: [409, "blocked"] },
  ReasonRequired: { v1: [400, "invalid_request"] },
  RegistryNameNotYours: { v1: [409, "registry_name_taken", "spec.registry.name"] },
  RegistryNameTaken: {
    text: () => "Registernavnet er allerede i bruk av en annen MCP-server.",
    v1: [409, "registry_name_taken", "spec.registry.name"],
  },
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
    text: (c) => `Du sendte inn agentprofilen selv. En annen på ${c.team} må gi tilgang.`,
    team: (c) => `Du sendte inn denne versjonen selv. En annen på ${c.team} må godkjenne den.`,
    binding: "Du foreslo denne tilgangen selv. En annen i operatørgruppen må godkjenne den.",
    v1: [403, "forbidden"],
  },
  ServerRevoked: { v1: [409, "blocked"] },
  ServiceUnavailable: { v1: [503, "dependency_unavailable"] },
  StaleResourceVersion: {
    text: () => "Noen andre har endret dette. Last inn siden på nytt.",
    v1: [409, "stale_precondition"],
  },
  SubmitterNotPerson: {
    text: (c) => `Ingen person sendte inn versjon ${c.generation}. Noen på ${c.team} må sende den inn på nytt.`,
    v1: [403, "forbidden"],
  },
  UnknownClient: {
    binding: "Klient-ID-en står ikke i FLEET_RUNTIME_CLIENT_IDS for fleet-control. Legg den til der med en PR først.",
    v1: [503, "dependency_unavailable"],
  },
} satisfies Record<string, Entry>;

export type Reason = keyof typeof REASONS;

/** The entry for a controller-supplied reason; the reason is data, never a property name on the table. */
export const reasonEntry = (reason: string | undefined): Entry | undefined =>
  reason && Object.hasOwn(REASONS, reason) ? (REASONS as Record<string, Entry>)[reason] : undefined;

/** fleet-v1 codes as the edit form shows them. */
export const V1_TEXT: Record<string, string> = {
  stale_precondition: "Noen andre har endret serveren. Last inn siden på nytt og gjør endringen igjen.",
  approval_expired: "Versjonen som ventet, har utløpt. Last inn siden på nytt og send inn på nytt.",
  already_exists: "Serveren finnes allerede.",
  registry_name_taken: "Navnet i registeret er tatt. Velg et annet navn.",
  blocked: "Endringen er stoppet av en regel i Fleet. Be team copilot om hjelp.",
  forbidden: "Du har ikke lov til å endre denne serveren. Bare eierteamet kan det.",
  invalid_credentials: "Innloggingen er utløpt. Last inn siden på nytt og logg inn.",
  invalid_spec: "Fleet avviste innholdet. Sjekk feltene og prøv igjen.",
  request_too_large: "Endringen er for stor. Korte ned teksten og prøv igjen.",
  rate_limited: "Det er for mange endringer akkurat nå. Prøv igjen om litt.",
  not_found: "Serveren finnes ikke i dette miljøet, eller du har ikke tilgang.",
  write_outcome_unknown:
    "Vi vet ikke om endringen ble lagret. Last inn siden på nytt og sjekk serveren før du prøver igjen.",
};
