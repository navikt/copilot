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
  /** App-tilgang (WorkloadBinding, #3762): submit, approve and Fjern tilgang. */
  workload?: (c: ReasonContext) => string;
  /** Runtime bindings (fleet-control runtimebinding.go). */
  binding?: string;
  /** fleet-v1 status, code and cause field; absent means out of v1's scope. */
  v1?: readonly [number, V1Code, string?];
};

export const REASONS = {
  AlreadyExists: {
    text: (c) =>
      `Det finnes allerede en MCP-server som heter ${c.name} i ${c.team}. Velg et annet navn, eller åpne den som finnes.`,
    workload: (c) => `Det finnes allerede en App-tilgang som heter ${c.name} i ${c.team}. Velg et annet navn.`,
    binding:
      "Det finnes allerede en Runtime-tilgang for denne klient-ID-en. Fjern den gamle tilgangen før du foreslår en endring.",
    v1: [409, "already_exists"],
  },
  AlreadyGranted: {
    workload: (c) => `Versjon ${c.generation} er allerede godkjent.`,
    v1: [409, "already_exists"],
  },
  AppAlreadyKnown: {
    workload: () => "Appene har App-tilgang med samme klient-ID fra før, så team copilot trenger ikke godkjenne.",
    text: () => "Workloaden er allerede i bruk med samme klient-ID. Team copilot trenger ikke godkjenne.",
  },
  AppNotPreAuthorized: {
    text: () =>
      "Appen som bestiller, har ikke tilgang til fleet-control. Appen må stå i inbound-reglene i Nais-manifestet til fleet-control. Ta kontakt med team copilot.",
    workload: () =>
      "En av appene har ikke tilgang til fleet-control. Appen må stå i inbound-reglene i Nais-manifestet til fleet-control. Ta kontakt med team copilot.",
    v1: [403, "forbidden"],
  },
  ApproverNoOid: {
    text: () => "Fleet kjenner ikke igjen innloggingen din. Logg ut, logg inn og prøv igjen.",
    workload: () => "Fleet kjenner ikke igjen innloggingen din. Logg ut, logg inn og prøv igjen.",
    binding: "Innloggingen din mangler objekt-ID, som trengs for å sjekke hvem som godkjenner. Logg ut og inn igjen.",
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
      "Agentprofilen til workloaden er ikke publisert med aktive tilganger. Be teamet få agentprofilen godkjent før appen starter agentøkter.",
  },
  BindingRevoked: {},
  BranchNotProtected: { v1: [403, "forbidden"] },
  ChangedOutsideGit: {},
  ClientIDChanged: {
    text: () =>
      "Klient-ID-en til en workload er endret siden bindingen ble sendt inn. Send inn bindingen på nytt, og be teamet godkjenne den nye klient-ID-en.",
    workload: (c) =>
      `Klient-ID-en til en av appene er endret siden versjon ${c.generation} ble sendt inn. Velg «Endre» og send inn App-tilgangen på nytt.`,
  },
  ClientIDInUse: {
    binding: "Klient-ID-en har allerede en Runtime-tilgang. Fjern den gamle tilgangen før du foreslår en ny.",
    workload: () => "Klient-ID-en til en av appene er allerede knyttet til en annen app. Ta kontakt med team copilot.",
    v1: [409, "registry_name_taken", "spec.workloads"],
  },
  Conflict: {},
  ConsoleUnavailable: { v1: [503, "dependency_unavailable"] },
  ContentBlocked: {
    v1: [409, "blocked"],
  },
  ContentHashMismatch: {
    workload: () => "App-tilgangen er endret siden du åpnet siden. Last inn siden på nytt og se over endringene.",
    v1: [409, "stale_precondition"],
  },
  ContentRefused: {
    text: (c) =>
      `Versjon ${c.generation} har samme innhold som en versjon som er avpublisert eller sperret. Velg en annen versjon.`,
    v1: [409, "blocked"],
  },
  DeclarationMismatch: { v1: [403, "forbidden"] },
  DeclarationMissing: { v1: [403, "forbidden"] },
  EventsExpired: {},
  ExistsOutsideGit: {},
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
    workload: () => "Versjonen er endret eller allerede godkjent av en annen. Last inn siden på nytt.",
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
  IdentityLookupFailed: {
    workload: () => "Fleet fikk ikke slått opp klient-ID-en til appene. Prøv igjen om litt.",
    v1: [503, "dependency_unavailable"],
  },
  Invalid: { v1: [400, "invalid_request"] },
  InvalidSnapshot: { v1: [422, "invalid_spec"] },
  IssuerNotConfigured: { v1: [503, "dependency_unavailable"] },
  KillSwitchOn: {},
  KindMismatch: { v1: [400, "invalid_request"] },
  LeaseEnded: {},
  McpUnavailable: {},
  MethodNotAllowed: { v1: [400, "invalid_request"] },
  NameMismatch: { v1: [400, "invalid_request"] },
  NamespaceMismatch: { v1: [400, "invalid_request"] },
  NoActiveGrant: { v1: [404, "not_found"] },
  NotFound: {
    workload: () => "Fant ikke App-tilgangen, eller den venter ikke lenger på godkjenning. Last inn siden på nytt.",
    binding: "Fant ikke tilgangen. Last inn siden på nytt.",
    v1: [404, "not_found"],
  },
  NotOperatorTeam: {
    workload: () => "Bare team copilot kan godkjenne dette.",
    binding: "Bare team copilot kan endre Runtime-tilgang.",
    v1: [403, "forbidden"],
  },
  NotPlatformTeam: {
    text: (c) => `Team copilot godkjenner MCP-servere. Versjon ${c.generation} venter på dem.`,
    v1: [403, "forbidden"],
  },
  NotPublished: {
    workload: () => "App-tilgangen er ikke i bruk, så det er ingen tilgang å fjerne.",
    v1: [404, "not_found"],
  },
  NotServerOwnerTeam: { v1: [403, "forbidden"] },
  NotTeamMember: {},
  OperationConflict: {},
  OperatorApprovalNotNeeded: {
    text: () => "Endringen trenger ikke godkjenning fra team copilot.",
  },
  OverSnapshotBudget: {},
  OverTeamBudget: { v1: [429, "rate_limited"] },
  PendingExpired: {
    workload: (c) => `Versjon ${c.generation} er utløpt. Noen på ${c.team} må sende inn App-tilgangen på nytt.`,
    v1: [410, "approval_expired"],
  },
  PersonDraftPending: {},
  PersonTokenRequired: {
    v1: [401, "invalid_credentials"],
  },
  PrincipalMismatch: {
    text: () => "Agentprofilen er «På vegne av team» og tar ikke imot bestillinger på vegne av en person.",
  },
  ProfileChanged: { v1: [409, "stale_precondition"] },
  ProfilePrincipalChanged: {
    text: (c) =>
      `Agentprofilen har byttet type. Velg «Endre» og send inn App-tilgangen på nytt. En annen på ${c.team} må godkjenne den.`,
    workload: (c) =>
      `Agentprofilen har byttet type. Velg «Endre» og send inn App-tilgangen på nytt. En annen på ${c.team} må godkjenne den.`,
  },
  ProfileRevoked: {
    v1: [409, "blocked"],
  },
  RateLimited: { v1: [429, "rate_limited"] },
  ReasonRequired: { v1: [400, "invalid_request"] },
  RegistryNameNotYours: { v1: [409, "registry_name_taken", "spec.registry.name"] },
  RegistryNameTaken: {
    text: () => "Registernavnet er allerede i bruk av en annen MCP-server.",
    v1: [409, "registry_name_taken", "spec.registry.name"],
  },
  RemoteURLTaken: {
    text: () =>
      "En annen MCP-server publiserer allerede denne adressen. Bruk den, eller ta kontakt med teamet som eier den.",
    v1: [409, "already_exists", "spec.registry.remotes"],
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
  RunInProgress: { v1: [409, "stale_precondition"] },
  HarnessNotSupported: {
    text: () =>
      "Fleet støtter foreløpig bare harnessene opencode og openai-agents. Fjern spec.harness eller bruk preset: opencode eller openai-agents.",
    v1: [400, "invalid_request"],
  },
  SandboxNotSupported: {
    text: () => "Fleet støtter foreløpig bare standard sandkasse. Fjern spec.sandbox eller bruk preset: standard.",
    v1: [400, "invalid_request"],
  },
  SelfApproval: {
    workload: (c) => `Du sendte inn versjon ${c.generation}. En annen på team copilot må godkjenne den.`,
    text: (c) => `Du sendte inn agentprofilen selv. En annen på ${c.team} må godkjenne tilgangen.`,
    binding: "Du foreslo denne Runtime-tilgangen selv. En annen på team copilot må godkjenne den.",
    v1: [403, "forbidden"],
  },
  ServerRevoked: { v1: [409, "blocked"] },
  SessionExpired: { text: () => "Agentøkten har utløpt. Start en ny agentøkt.", v1: [409, "blocked"] },
  ServiceUnavailable: { v1: [503, "dependency_unavailable"] },
  StaleResourceVersion: {
    text: () => "Noen andre har endret dette. Last inn siden på nytt.",
    workload: () => "Noen andre har endret App-tilgangen. Last inn siden på nytt.",
    v1: [409, "stale_precondition"],
  },
  StaleRun: {},
  SubmitterNotPerson: {
    workload: (c) => `Ingen person sendte inn versjon ${c.generation}. Noen på ${c.team} må sende den inn på nytt.`,
    text: (c) => `Ingen person sendte inn versjon ${c.generation}. Noen på ${c.team} må sende den inn på nytt.`,
    v1: [403, "forbidden"],
  },
  WorkloadInUse: {
    text: () =>
      "Workloaden er allerede knyttet til en agentprofil i en annen binding. Fjern den fra den andre bindingen først.",
    workload: () =>
      "En av appene har allerede App-tilgang med en annen agentprofil. Fjern den fra den andre App-tilgangen først.",
  },
  Unauthorized: { v1: [401, "invalid_credentials"] },
  TokenTooShort: {},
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
