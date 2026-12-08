// Rule text for /fleet (#3071, #3087): who approves. Refusal texts are in fleet/reasons.ts.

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
