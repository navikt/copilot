import type { Metadata } from "next";
import { notFound } from "next/navigation";
import { BodyLong, Heading, VStack } from "@navikt/ds-react";
import { fullName, getUser } from "@/lib/auth";
import { fleetApi, fleetDevWhoami, fleetLoad, requireFleet, type MCPServer } from "@/lib/fleet-control";
import { refKey } from "@/lib/fleet-names";
import { PLATFORM_TEAM } from "@/lib/fleet-approval";
import { FleetFrame, fleetRobots, teamNavLoader } from "../frame";
import { LinkText } from "../nav";
import { FleetProblemAlert, KortFortalt } from "../fleet-ui";
import { PendingInbox, ServerInbox } from "../inbox";
import { waitingGrants } from "../fleet-status";

const TITLE = "Oversikt for team copilot";
const DESCRIPTION = "Det som venter på team copilot, på tvers av alle team.";
const DAY = 86_400_000;
/** Pending versions that expire within this many days are counted in «Kort fortalt». */
const SOON_DAYS = 14;

export const metadata: Metadata = { title: `${TITLE} – Fleet`, robots: fleetRobots };

/** No or unreadable expiresAt: NaN, not counted. */
function expiringSoon(servers: MCPServer[]): number {
  const limit = Date.now() + SOON_DAYS * DAY;
  return servers.filter((s) => Date.parse(s.status.pending?.expiresAt ?? "") < limit).length;
}

const count = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`;

/** The platform team's view across every team. Others get 404, as fleet-control's teamReader does. */
export default async function AdminPage() {
  requireFleet();
  const navFor = teamNavLoader(PLATFORM_TEAM);
  const result = await fleetLoad(async () => {
    const me = await fleetApi.whoami();
    if (!me.teams.includes(PLATFORM_TEAM)) return null;
    const [servers, pending] = await Promise.all([
      fleetApi.allServers().then((l) => l.items),
      fleetApi.pending().then((l) => l.items),
    ]);
    const waiting = servers.filter((s) => s.status.pending);
    return { teams: me.teams, me: me.name, waiting, soon: expiringSoon(waiting), pending };
  });
  if ("data" in result && !result.data) notFound();
  if ("problem" in result)
    return (
      <FleetFrame title={TITLE} description={DESCRIPTION}>
        <FleetProblemAlert problem={result.problem} />
      </FleetFrame>
    );
  const { teams, me, waiting, soon, pending } = result.data!;
  // Only the MCP server's owner team may give access (#3071): team copilot acts on its own servers only.
  const ours = (ref: { namespace: string }) => ref.namespace === PLATFORM_TEAM;
  const forUs = pending.filter((a) => waitingGrants(a).some((g) => ours(g.serverRef)));
  const forOthers = pending.filter((a) => !forUs.includes(a));
  const nothing = waiting.length === 0 && pending.length === 0;
  const devProbe =
    process.env.NAIS_CLUSTER_NAME === "prod-gcp" && process.env.FLEET_DEV_PROBE === "true"
      ? await fleetDevWhoami()
      : null;
  return (
    <FleetFrame
      title={TITLE}
      description={DESCRIPTION}
      crumbs={[{ label: PLATFORM_TEAM, href: `/fleet?team=${PLATFORM_TEAM}` }]}
      nav={await navFor(teams, {}, PLATFORM_TEAM)}
    >
      <KortFortalt>
        {nothing ? (
          <BodyLong>Ingenting venter på team copilot nå.</BodyLong>
        ) : (
          <BodyLong>
            {count(waiting.length, "MCP-server venter", "MCP-servere venter")} på godkjenning.{" "}
            {count(forUs.length, "agentprofil venter", "agentprofiler venter")} på at dere gir tilgang.
            {soon > 0 && ` ${count(soon, "godkjenning går", "godkjenninger går")} ut innen ${SOON_DAYS} dager.`}
          </BodyLong>
        )}
      </KortFortalt>
      <VStack gap="space-8">
        <Heading level="2" size="medium">
          Venter på godkjenning
        </Heading>
        <ServerInbox servers={waiting} me={me} myName={fullName(await getUser(false))} approver showTeam />
        {waiting.length === 0 ? (
          <BodyLong>Ingen MCP-servere venter på godkjenning.</BodyLong>
        ) : (
          <BodyLong>
            <LinkText href={`/fleet/godkjenning?team=${PLATFORM_TEAM}`}>Filtrer etter team på Til godkjenning</LinkText>
          </BodyLong>
        )}
      </VStack>
      <PendingInbox agents={forUs} grantNamespace={PLATFORM_TEAM} />
      {forOthers.length > 0 && (
        <VStack gap="space-8">
          <Heading level="2" size="medium">
            Venter på andre team
          </Heading>
          <BodyLong>Eierteamet til MCP-serveren gir tilgang. Disse agentprofilene venter på et annet team:</BodyLong>
          <VStack as="ul" gap="space-4">
            {forOthers.map((a) => (
              <li key={refKey(a.metadata)}>
                <LinkText href={`/fleet/agenter/${refKey(a.metadata)}`}>{refKey(a.metadata)}</LinkText>
              </li>
            ))}
          </VStack>
        </VStack>
      )}
      <VStack gap="space-8">
        <Heading level="2" size="medium">
          Nødstopp
        </Heading>
        <BodyLong>
          <LinkText href="/fleet/nodstopp">Stopp Fleet-jobber for alle team eller ett team</LinkText>
        </BodyLong>
      </VStack>
      <VStack gap="space-8">
        <Heading level="2" size="medium">
          Runtime-tilgang
        </Heading>
        <BodyLong>
          <LinkText href="/fleet/runtime">
            Bestem hvilke runtime-arbeidere som kan hente agentjobbene til hvilke team
          </LinkText>
        </BodyLong>
      </VStack>
      {devProbe && (
        <VStack gap="space-8">
          <Heading level="2" size="medium">
            Diagnose: dev-fleet-control
          </Heading>
          <BodyLong>
            {devProbe.state === "ok"
              ? `Dev svarte ${devProbe.status}. Identitet: ${devProbe.ident}, ${devProbe.teams} team.`
              : `Dev svarte ikke (${devProbe.status ?? "ingen svar"}).`}
          </BodyLong>
        </VStack>
      )}
    </FleetFrame>
  );
}
