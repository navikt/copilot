// Rule text for /fleet (#3071, #3087): who approves, and the message per fleet-control reason code.

/** fleet-control's OperatorTeam (the platform team). The only place my-copilot names it. */
export const PLATFORM_TEAM = "copilot";
export const APPROVER = "team copilot";
export const APPROVAL_RULE =
  "Team copilot godkjenner endringer som gir mer tilgang. Andre endringer blir publisert med en gang.";
/** Dev is not in the registry GitHub Copilot reads (mcp-registry.nav.no). Owner decision 2026-12-03. */
export const DEV_NOTE =
  "Dev-miljøet er bare for testing. Det er ikke i registeret, så GitHub Copilot kan ikke bruke det. Bare prod når GitHub Copilot.";
/** In dev-* fleet-control publishes every version at once; unknown cluster gets the prod rule. */
export const approvalRule = (cluster = process.env.NAIS_CLUSTER_NAME ?? "") =>
  cluster.startsWith("dev-")
    ? `I dev blir nye versjoner publisert med en gang, uten godkjenning. ${DEV_NOTE}`
    : APPROVAL_RULE;
export const CHANGE_RULE = "Gir endringen mer tilgang, må team copilot godkjenne den. Ellers gjelder den med en gang.";
export const ownVersionText = (generation: number) =>
  `Versjon ${generation} venter på team copilot. Vil du endre noe før det, bruk «Endre MCP-serveren» nederst på siden. Det blir en ny versjon som erstatter denne.`;
export const waitingText = (generation: number) => `Versjon ${generation} venter på team copilot.`;

export type ReasonContext = { team: string; name: string; generation: number };

/**
 * Message per reason in apps/fleet-control/internal/api/reasons.json; null keeps
 * the message fleet-errors.ts picks by HTTP status. fleet-approval.test.ts keeps
 * the keys and reasons.json in step.
 */
export const REASON_TEXT: Record<string, ((c: ReasonContext) => string) | null> = {
  AlreadyExists: (c) =>
    `Det finnes allerede en MCP-server som heter ${c.name} i ${c.team}. Velg et annet navn, eller åpne den som finnes.`,
  AlreadyGranted: null,
  AlreadyKilling: null,
  AppAlreadyKnown: () =>
    "Appen har allerede en publisert profil. Send inn profilen på nytt; teamets godkjenning er nok.",
  AppNotPreAuthorized: () =>
    "Agentappen har ikke tilgang til fleet-control. Appen må stå i inbound-reglene i Nais-manifestet til fleet-control. Ta kontakt med team copilot.",
  ApproverNoOid: () => "Fleet kjenner ikke igjen innloggingen din. Logg ut, logg inn og prøv igjen.",
  BadRequest: null,
  RequestTooLarge: null,
  ClientIDInUse: null,
  ConsoleUnavailable: null,
  ContentBlocked: null,
  ContentHashMismatch: null,
  ContentRefused: (c) =>
    `Versjon ${c.generation} har samme innhold som en versjon som er avpublisert eller sperret. Velg en annen versjon.`,
  Expired: null,
  Forbidden: null,
  FromGenerationMismatch: () => "Den publiserte versjonen er endret siden du åpnet siden. Last inn siden på nytt.",
  GenerationBlocked: (c) => `Versjon ${c.generation} er sperret og kan ikke brukes igjen.`,
  GenerationNotPending: null,
  GenerationRevoked: (c) => `Versjon ${c.generation} er avpublisert og kan ikke brukes igjen.`,
  GrantNotInGeneration: null,
  GrantRevokedSinceApproval: null,
  Invalid: null,
  InvalidSnapshot: null,
  IdentityLookupFailed: null,
  IssuerNotConfigured: null,
  JobNotActive: null,
  KillSwitchOn: null,
  KindMismatch: null,
  LeaseEnded: null,
  MethodNotAllowed: null,
  NameMismatch: null,
  NamespaceMismatch: null,
  NoActiveGrant: null,
  NotFound: null,
  NotOperatorTeam: null,
  NotPlatformTeam: (c) => `Team copilot godkjenner MCP-servere. Versjon ${c.generation} venter på dem.`,
  NotPublished: null,
  NotServerOwnerTeam: null,
  NotTeamMember: null,
  OrdererUnknown: null,
  OverSnapshotBudget: null,
  OverTeamBudget: null,
  PersonTokenRequired: null,
  ProfileRevoked: null,
  ReasonRequired: null,
  RegistryNameNotYours: null,
  RepositoryAlreadyBound: null,
  RegistryNameTaken: () => "Registernavnet er allerede i bruk av en annen MCP-server.",
  RollbackRevoked: () =>
    "MCP-serveren er avpublisert. Bruk «Publiser igjen» og send inn en ny versjon. Den må godkjennes av team copilot.",
  RollbackTargetNotApproved: (c) =>
    `Team copilot har ikke godkjent versjon ${c.generation}. Du kan bare bruke versjoner team copilot har godkjent.`,
  RollbackTargetNotEligible: (c) =>
    `Versjon ${c.generation} kan ikke brukes igjen. Du kan bare velge en eldre versjon som har vært publisert.`,
  RosRequired: null,
  SelfApproval: (c) => `Du sendte inn agentprofilen selv. En annen på ${c.team} må gi tilgang.`,
  ServerRevoked: null,
  ServiceUnavailable: null,
  StaleResourceVersion: () => "Noen andre har endret dette. Last inn siden på nytt.",
  SubmitterNotPerson: (c) =>
    `Ingen person sendte inn versjon ${c.generation}. Noen på ${c.team} må sende den inn på nytt.`,
  Unauthorized: null,
  UnknownClient: null,
  WorkflowNotAllowed: null,
};
